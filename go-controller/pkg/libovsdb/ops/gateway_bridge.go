// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package ops

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"

	libovsdbclient "github.com/ovn-kubernetes/libovsdb/client"
	"github.com/ovn-kubernetes/libovsdb/model"
	"github.com/ovn-kubernetes/libovsdb/ovsdb"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/types"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/vswitchd"
)

// GatewayBridgeOwner returns the same identity as GetNodeChassisID, using the
// already monitored OVS row for the unnamed instance instead of invoking ovs-vsctl.
func GatewayBridgeOwner(ovs *vswitchd.OpenvSwitch, chassisName string) (string, error) {
	if chassisName != "" {
		return chassisName, nil
	}
	if owner := ovs.ExternalIDs["system-id"]; owner != "" {
		return owner, nil
	}
	return "", fmt.Errorf("cannot determine gateway bridge owner: OVS system-id is not set")
}

func gatewayBridgeMappingKey(chassisName string) string {
	key := "ovn-bridge-mappings"
	if chassisName != "" {
		key += "-" + chassisName
	}
	return key
}

// gatewayBridgeOwnership checks the supplied bridge and OVS mappings for
// conflicts with the current chassis. It returns the chassis ID for the current
// instance and whether that instance's existing bridge mappings reference the
// bridge. For example,
// Open_vSwitch external_ids:ovn-bridge-mappings-node1-blue="physnet:br-ex"
// records that chassis node1-blue already uses br-ex. This allows an upgrading
// instance to claim its existing bridge even if the older version did not write
// an ovn-k8s-gateway-owner marker. A conflicting owner or another instance's
// mapping still causes rejection.
// A nil bridge is allowed when validating a bridge that has yet to be created.
// This function only checks the supplied state; it does not record ownership.
func gatewayBridgeOwnership(ovs *vswitchd.OpenvSwitch, bridge *vswitchd.Bridge, bridgeName, chassisName string) (string, bool, error) {
	owner, err := GatewayBridgeOwner(ovs, chassisName)
	if err != nil {
		return "", false, err
	}
	if bridge != nil {
		if claimed := bridge.ExternalIDs[types.GatewayBridgeOwnerExternalID]; claimed != "" && claimed != owner {
			return "", false, fmt.Errorf("gateway bridge %q is owned by chassis %q; chassis %q cannot use it", bridgeName, claimed, owner)
		}
	}

	// Older versions did not mark bridges. Their mappings still establish use,
	// so a new instance must not claim a bridge configured by an older version.
	// Inspect exact bridge names, not substrings (br-ex and br-ex2 are distinct).
	ownMapping := false
	for key, mappings := range ovs.ExternalIDs {
		if key != "ovn-bridge-mappings" && !strings.HasPrefix(key, "ovn-bridge-mappings-") {
			continue
		}
		for _, mapping := range strings.Split(mappings, ",") {
			parts := strings.SplitN(strings.TrimSpace(mapping), ":", 2)
			if len(parts) != 2 || parts[1] != bridgeName {
				continue
			}
			if key != gatewayBridgeMappingKey(chassisName) {
				return "", false, fmt.Errorf("gateway bridge %q is referenced by another instance's %q; chassis %q cannot use it", bridgeName, key, owner)
			}
			ownMapping = true
		}
	}
	return owner, ownMapping, nil
}

// CheckGatewayBridgeOwnership checks that either the bridge's ownership marker
// contains the current instance's chassis ID, or the instance's
// ovn-bridge-mappings external ID on Open_vSwitch lists the bridge. For example,
// external_ids:ovn-bridge-mappings-node1-blue="physnet:br-ex" records that
// chassis node1-blue uses br-ex to reach the physical network physnet.
// Accepting this entry supports older versions that did not write ownership
// markers. Conflicting owners or mappings from other instances are rejected.
// This function only validates ownership; it does not claim the bridge.
func CheckGatewayBridgeOwnership(c libovsdbclient.Client, bridgeName, chassisName string) error {
	ovs, err := GetOpenvSwitch(c)
	if err != nil {
		return err
	}
	bridge, err := GetBridge(c, bridgeName)
	if err != nil {
		return err
	}
	owner, ownMapping, err := gatewayBridgeOwnership(ovs, bridge, bridgeName, chassisName)
	if err != nil {
		return err
	}
	if bridge.ExternalIDs[types.GatewayBridgeOwnerExternalID] != owner && !ownMapping {
		return fmt.Errorf("gateway bridge %q has no ownership evidence for chassis %q", bridgeName, owner)
	}
	return nil
}

// ClaimGatewayBridge atomically claims an existing gateway bridge before changing
// its configuration. If another instance claims it after validation, the OVSDB
// transaction fails without changing the bridge.
// Retained bridges keep the marker through restart and cleanup; reassignment
// requires stopping the old instance, removing its mappings, and explicitly
// clearing the marker. Older binaries do not enforce ownership; upgrade the
// existing owner before starting an additional instance.
func ClaimGatewayBridge(c libovsdbclient.Client, bridgeName, chassisName string) error {
	ops, _, err := gatewayBridgeOwnershipOps(c, bridgeName, chassisName, false)
	if err != nil {
		return err
	}
	if _, err := TransactAndCheck(c, ops); err != nil {
		return fmt.Errorf("failed to claim gateway bridge %q (bridge or mappings may have changed; retry): %w", bridgeName, err)
	}
	return nil
}

// gatewayBridgeOwnershipOps validates the cached bridge configuration and
// builds operations to verify that state and claim ownership in one transaction.
// If allowCreate is true, a missing bridge is permitted: the returned operations
// verify that it is still absent, and the caller must create it with the returned
// owner in the same transaction.
//
// Wait and Mutate below only build operations; they do not contact the server.
// Their errors report failures to build operations. Conflicts or state changes
// after the cache reads are detected when the caller submits the operations with
// TransactAndCheck.
// All returned operations, together with any bridge creation/configuration, must
// run in one transaction so a failed check rolls back every change in that claim.
func gatewayBridgeOwnershipOps(c libovsdbclient.Client, bridgeName, chassisName string, allowCreate bool) ([]ovsdb.Operation, string, error) {
	ovs, err := GetOpenvSwitch(c)
	if err != nil {
		return nil, "", err
	}
	bridge, err := GetBridge(c, bridgeName)
	if err != nil && !(allowCreate && errors.Is(err, libovsdbclient.ErrNotFound)) {
		return nil, "", err
	}
	owner, ownMapping, err := gatewayBridgeOwnership(ovs, bridge, bridgeName, chassisName)
	if err != nil {
		return nil, "", err
	}

	// Two instances can both read an unclaimed bridge from their caches before
	// either records its owner. Recheck the state used above inside the claim
	// transaction. An explicit zero timeout makes each OVSDB wait an assertion:
	// if its condition is false, fail immediately instead of waiting for a change.
	timeout := 0

	// Select the same Open_vSwitch row by UUID and require its external_ids to
	// match the cached snapshot. This protects both the chassis identity and the
	// bridge mappings used to reject another instance or adopt an older setup.
	// The comparison covers the whole map, so even an unrelated external ID
	// change can reject this attempt; a later attempt must read the updated state.
	ops, err := c.Where(&vswitchd.OpenvSwitch{UUID: ovs.UUID}).Wait(ovsdb.WaitConditionEqual, &timeout, ovs, &ovs.ExternalIDs)
	if err != nil {
		return nil, "", err
	}
	if bridge == nil {
		// Select bridges with this name and compare their names against one
		// expected row. With no bridge, the empty result differs from that row,
		// so WaitConditionNotEqual succeeds. If a bridge now exists, the result
		// matches and the wait fails, preventing us from claiming a bridge that
		// appeared after validation. This model only describes the check; the
		// caller must append creation with the returned owner in this transaction.
		missing := &vswitchd.Bridge{Name: bridgeName}
		guard, err := c.Where(missing).Wait(ovsdb.WaitConditionNotEqual, &timeout, missing, &missing.Name)
		return append(ops, guard...), owner, err
	}
	// A newly attached OVN patch port would bypass inspection of the cached
	// ports. Require the same bridge row and port UUID set in the transaction.
	guard, err := c.Where(&vswitchd.Bridge{UUID: bridge.UUID}).Wait(ovsdb.WaitConditionEqual, &timeout, bridge, &bridge.Ports)
	if err != nil {
		return nil, "", err
	}
	ops = append(ops, guard...)

	// An unmarked, unmapped bridge can be adopted on first use only if none
	// of its ports carries the OVN localnet marker.
	if bridge.ExternalIDs[types.GatewayBridgeOwnerExternalID] == "" && !ownMapping {
		ctx, cancel := context.WithTimeout(context.Background(), types.OVSDBTimeout)
		defer cancel()
		for _, portUUID := range bridge.Ports {
			port := &vswitchd.Port{UUID: portUUID}
			if err := c.Get(ctx, port); err != nil {
				return nil, "", fmt.Errorf("inspect port %s on gateway bridge %q: %w", portUUID, bridgeName, err)
			}
			if _, marked := port.ExternalIDs["ovn-localnet-port"]; marked {
				return nil, "", fmt.Errorf("gateway bridge %q has OVN ports but no owner or mapping for chassis %q; establish ownership before adoption", bridgeName, owner)
			}
			// Marking an existing port does not change Bridge.ports. Require its
			// external IDs to still match the map we just inspected.
			guard, err := c.Where(&vswitchd.Port{UUID: portUUID}).Wait(ovsdb.WaitConditionEqual, &timeout, port, &port.ExternalIDs)
			if err != nil {
				return nil, "", fmt.Errorf("guard port %s on gateway bridge %q: %w", portUUID, bridgeName, err)
			}
			ops = append(ops, guard...)
		}
	}

	// OVSDB map deletion with a key/value pair removes only that exact pair.
	// Delete an explicitly empty owner, but preserve every nonempty owner,
	// including one another instance wrote after our cache read. Map insertion
	// then adds our owner only if the key is absent; it never replaces an existing
	// value. A competing owner's value therefore survives these mutations and
	// must be detected by the final wait below.
	claim, err := c.Where(&vswitchd.Bridge{UUID: bridge.UUID}).Mutate(bridge, model.Mutation{
		Field: &bridge.ExternalIDs, Mutator: ovsdb.MutateOperationDelete,
		Value: map[string]string{types.GatewayBridgeOwnerExternalID: ""},
	}, model.Mutation{
		Field: &bridge.ExternalIDs, Mutator: ovsdb.MutateOperationInsert,
		Value: map[string]string{types.GatewayBridgeOwnerExternalID: owner},
	})
	if err != nil {
		return nil, "", err
	}
	ops = append(ops, claim...)

	// Build the expected result from our original snapshot without changing it:
	// all previous metadata plus our owner. Clone can return nil for a nil map,
	// so allocate a writable map before assigning the owner in that case.
	expected := &vswitchd.Bridge{UUID: bridge.UUID, ExternalIDs: maps.Clone(bridge.ExternalIDs)}
	if expected.ExternalIDs == nil {
		expected.ExternalIDs = map[string]string{}
	}
	expected.ExternalIDs[types.GatewayBridgeOwnerExternalID] = owner

	// This wait sees the result of the preceding mutations in the same transaction.
	// For example, if blue commits first, red's insertion preserves blue's owner;
	// the comparison against red then fails and red's entire transaction rolls back.
	// Compare the complete map so unrelated metadata changes also reject a claim
	// based on stale state. Any NIC/port changes appended by the caller are part of
	// the same transaction and cannot commit when this ownership check fails.
	guard, err = c.Where(expected).Wait(ovsdb.WaitConditionEqual, &timeout, expected, &expected.ExternalIDs)
	return append(ops, guard...), owner, err
}
