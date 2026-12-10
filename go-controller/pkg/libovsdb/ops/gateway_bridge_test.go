// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package ops

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onsi/gomega"

	libovsdbclient "github.com/ovn-kubernetes/libovsdb/client"
	"github.com/ovn-kubernetes/libovsdb/ovsdb"

	libovsdbtest "github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/testing/libovsdb"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/types"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/vswitchd"
)

func gatewayOwnershipHarness(t *testing.T, ids map[string]string, bridgeIDs map[string]string, ovnPort, existing bool) libovsdbclient.Client {
	t.Helper()
	root := &vswitchd.OpenvSwitch{UUID: "root-ovs", ExternalIDs: ids}
	data := []libovsdbtest.TestData{root}
	if existing {
		root.Bridges = []string{"gateway-uuid"}
		bridge := &vswitchd.Bridge{UUID: "gateway-uuid", Name: "br-ex", ExternalIDs: bridgeIDs}
		data = append(data, bridge)
		if ovnPort {
			bridge.Ports = []string{"patch-uuid"}
			data = append(data, &vswitchd.Port{UUID: "patch-uuid", Name: "patch", ExternalIDs: map[string]string{"ovn-localnet-port": "localnet"}})
		}
	}
	c, cleanup, err := libovsdbtest.NewOVSTestHarness(libovsdbtest.TestSetup{OVSData: data})
	if err != nil {
		t.Fatalf("create OVS test harness: %v", err)
	}
	t.Cleanup(cleanup.Cleanup)
	return c
}

func TestClaimGatewayBridge(t *testing.T) {
	tests := []struct {
		name, chassis, claimed, mappingKey, mapping, wantOwner, wantErr string
		ovnPort, noSystemID                                             bool
	}{
		{name: "unnamed instance uses system ID", wantOwner: "legacy"},
		{name: "named instance claims provisioned bridge", chassis: "blue", wantOwner: "blue"},
		{name: "named instance does not require system ID", chassis: "blue", noSystemID: true, wantOwner: "blue"},
		{name: "same owner restarts", chassis: "blue", claimed: "blue", wantOwner: "blue"},
		{name: "foreign owner rejected", chassis: "blue", claimed: "red", wantErr: "owned by chassis"},
		{name: "legacy owner adopts bridge with patch ports", mappingKey: "ovn-bridge-mappings", mapping: "physnet:br-ex", ovnPort: true, wantOwner: "legacy"},
		{name: "named owner adopts its existing mapping", chassis: "blue", mappingKey: "ovn-bridge-mappings-blue", mapping: "physnet:br-ex", ovnPort: true, wantOwner: "blue"},
		{name: "legacy mapping protects unmarked bridge", chassis: "blue", mappingKey: "ovn-bridge-mappings", mapping: "physnet:br-ex", wantErr: "another instance"},
		{name: "named mapping protects unmarked bridge", mappingKey: "ovn-bridge-mappings-blue", mapping: "physnet:br-ex", wantErr: "another instance"},
		{name: "mapping conflict rejected even with own marker", chassis: "blue", claimed: "blue", mappingKey: "ovn-bridge-mappings-red", mapping: "physnet:br-ex", wantErr: "another instance"},
		{name: "bridge names matched exactly", chassis: "blue", mappingKey: "ovn-bridge-mappings-red", mapping: "physnet:br-ex2", wantOwner: "blue"},
		{name: "ambiguous OVN bridge needs adoption", chassis: "blue", ovnPort: true, wantErr: "establish ownership"},
		{name: "missing identity rejected", noSystemID: true, wantErr: "cannot determine"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ids := map[string]string{}
			if !tc.noSystemID {
				ids["system-id"] = "legacy"
			}
			if tc.mappingKey != "" {
				ids[tc.mappingKey] = tc.mapping
			}
			bridgeIDs := map[string]string{"bridge-uplink": "eth0"}
			if tc.claimed != "" {
				bridgeIDs[types.GatewayBridgeOwnerExternalID] = tc.claimed
			}
			c := gatewayOwnershipHarness(t, ids, bridgeIDs, tc.ovnPort, true)
			err := ClaimGatewayBridge(c, "br-ex", tc.chassis)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expected %q, got %v", tc.wantErr, err)
				}
				bridge, readErr := GetBridge(c, "br-ex")
				if readErr != nil {
					t.Fatalf("read br-ex after rejected claim: %v", readErr)
				}
				if !reflect.DeepEqual(bridge.ExternalIDs, bridgeIDs) {
					t.Fatalf("rejected claim changed metadata: %v", bridge.ExternalIDs)
				}
				return
			}
			if err != nil {
				t.Fatalf("claim br-ex: %v", err)
			}
			waitGatewayOwner(t, c, tc.wantOwner)
			if err := ClaimGatewayBridge(c, "br-ex", tc.chassis); err != nil {
				t.Fatalf("repeat claim: %v", err)
			}
			bridge, err := GetBridge(c, "br-ex")
			if err != nil {
				t.Fatalf("read br-ex after repeat claim: %v", err)
			}
			if bridge.ExternalIDs["bridge-uplink"] != "eth0" {
				t.Fatal("claim lost existing metadata")
			}
			if err := CheckGatewayBridgeOwnership(c, "br-ex", tc.chassis); err != nil {
				t.Fatalf("owner cannot clean up: %v", err)
			}
		})
	}
}

func waitGatewayOwner(t *testing.T, c libovsdbclient.Client, owner string) {
	t.Helper()
	g := gomega.NewWithT(t)
	g.Eventually(func() (string, error) {
		bridge, err := GetBridge(c, "br-ex")
		if err != nil {
			return "", err
		}
		return bridge.ExternalIDs[types.GatewayBridgeOwnerExternalID], nil
	}, 3*time.Second, 10*time.Millisecond).Should(gomega.Equal(owner), "owner of br-ex")
}

func TestSequentialGatewayBridgeClaims(t *testing.T) {
	for _, existing := range []bool{true, false} {
		name := "create"
		if existing {
			name = "adopt"
		}
		t.Run(name, func(t *testing.T) {
			c := gatewayOwnershipHarness(t, map[string]string{"system-id": "legacy"}, nil, false, existing)
			claim := func(owner string) error {
				if existing {
					return ClaimGatewayBridge(c, "br-ex", owner)
				}
				return CreateOrUpdateGatewayNicBridge(c, "br-ex", "eth0", "02:00:00:00:00:01", owner)
			}
			if err := claim("blue"); err != nil {
				t.Fatalf("first instance could not claim bridge: %v", err)
			}
			// The next instance starts only after the previous claim is visible.
			waitGatewayOwner(t, c, "blue")
			if err := claim("blue"); err != nil {
				t.Fatalf("same instance could not reuse bridge: %v", err)
			}
			if err := claim("red"); err == nil || !strings.Contains(err.Error(), "owned by chassis") {
				t.Fatalf("second instance should be rejected by the existing owner: %v", err)
			}
			waitGatewayOwner(t, c, "blue")
		})
	}
}

func TestGatewayBridgeCleanupDoesNotClaimUnownedBridge(t *testing.T) {
	c := gatewayOwnershipHarness(t, map[string]string{"system-id": "legacy"}, nil, false, true)
	if err := CheckGatewayBridgeOwnership(c, "br-ex", "blue"); err == nil {
		t.Fatal("cleanup accepted an unowned, unmapped bridge")
	}
}

func TestGatewayNicBridgeRejectsForeignOwnerBeforeReconfiguration(t *testing.T) {
	c := gatewayOwnershipHarness(t, map[string]string{"system-id": "legacy"}, map[string]string{types.GatewayBridgeOwnerExternalID: "red"}, false, true)
	if err := CreateOrUpdateGatewayNicBridge(c, "br-ex", "eth0", "02:00:00:00:00:01", "blue"); err == nil {
		t.Fatal("foreign owner accepted")
	}
	bridge, err := GetBridge(c, "br-ex")
	if err != nil {
		t.Fatalf("read br-ex after rejected reconfiguration: %v", err)
	}
	if len(bridge.Ports) != 0 || bridge.FailMode != nil || len(bridge.OtherConfig) != 0 {
		t.Fatalf("foreign bridge reconfigured: %+v", bridge)
	}
}

// simultaneousGatewayClaims pauses each claim at Transact, after its cache reads
// and operation construction but before anything is sent to the server. Waiting
// for both ready signals forces blue and red to validate the same unclaimed state;
// neither can rely on seeing the other's owner in its initial cache lookup.
// Closing release lets both submit their transactions. Only the timing is wrapped:
// the test harness's in-memory OVSDB server executes the actual waits and mutations.
type simultaneousGatewayClaims struct {
	libovsdbclient.Client
	ready   chan struct{}
	release chan struct{}
}

func (c *simultaneousGatewayClaims) Transact(ctx context.Context, ops ...ovsdb.Operation) ([]ovsdb.OperationResult, error) {
	select {
	case c.ready <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case <-c.release:
		return c.Client.Transact(ctx, ops...)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// TestConcurrentGatewayBridgeClaims verifies that two instances which both pass
// initial validation cannot both claim the same bridge. Cover a missing owner key,
// an explicitly empty value, configuration of an existing NIC bridge, and creation
// of a new bridge. The NIC cases also check that the losing transaction leaves no
// bridge settings, uplink ports, or interfaces behind.
func TestConcurrentGatewayBridgeClaims(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		existing, nic, emptyOwner bool
	}{
		{name: "claim provisioned bridge", existing: true},
		{name: "claim explicitly empty owner", existing: true, emptyOwner: true},
		{name: "configure existing NIC bridge", existing: true, nic: true},
		{name: "create NIC bridge", nic: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ids := map[string]string{"provisioned-by": "operator"}
			if tc.emptyOwner {
				ids[types.GatewayBridgeOwnerExternalID] = ""
			}
			base := gatewayOwnershipHarness(t, map[string]string{"system-id": "legacy"}, ids, false, tc.existing)
			c := &simultaneousGatewayClaims{Client: base, ready: make(chan struct{}, 2), release: make(chan struct{})}
			// Release blocked calls even if an assertion fails before the normal
			// release. OnceFunc makes cleanup safe after an explicit release too.
			release := sync.OnceFunc(func() { close(c.release) })
			t.Cleanup(release)
			type result struct {
				owner string
				err   error
			}
			done := make(chan result, 2)
			// Distinct uplink names and MACs let us attribute committed settings
			// and any leaked rows to the winning or losing instance.
			macs := map[string]string{"blue": "02:00:00:00:00:01", "red": "02:00:00:00:00:02"}
			for _, owner := range []string{"blue", "red"} {
				go func() {
					var err error
					if tc.nic {
						err = CreateOrUpdateGatewayNicBridge(c, "br-ex", "eth-"+owner, macs[owner], owner)
					} else {
						err = ClaimGatewayBridge(c, "br-ex", owner)
					}
					done <- result{owner: owner, err: err}
				}()
			}
			// Both calls must reach Transact before either can commit. Without
			// this barrier, scheduling could let one finish before the other
			// validates, testing only the ordinary cached-owner rejection.
			for range 2 {
				select {
				case <-c.ready:
				case early := <-done:
					t.Fatalf("claim returned before reaching the transaction barrier: %v", early.err)
				case <-time.After(5 * time.Second):
					t.Fatal("claim did not reach the transaction barrier")
				}
			}
			release()
			var results []result
			for range 2 {
				select {
				case r := <-done:
					results = append(results, r)
				case <-time.After(5 * time.Second):
					t.Fatal("claim did not finish")
				}
			}
			// Either instance may win. Both succeeding would allow conflicting
			// gateway setup; both failing would reject a valid initial claim.
			if (results[0].err == nil) == (results[1].err == nil) {
				t.Fatalf("expected exactly one successful claim: %+v", results)
			}
			winner, loser := results[0].owner, results[1].owner
			if results[0].err != nil {
				winner, loser = loser, winner
			}
			bridge := readGatewayBridgeFromDB(t, base)
			if bridge.ExternalIDs[types.GatewayBridgeOwnerExternalID] != winner {
				t.Fatalf("bridge owner does not match successful claimant %s: %+v", winner, bridge)
			}
			if tc.existing && bridge.ExternalIDs["provisioned-by"] != "operator" {
				t.Fatal("claim lost unrelated bridge metadata")
			}
			if tc.nic {
				// The bridge must contain the winner's MAC and uplink and exactly
				// two ports: the bridge's local port and the winning uplink.
				// Query Port and Interface as well: checking bridge references
				// alone would miss orphan rows left by a partially applied claim.
				if bridge.ExternalIDs["bridge-uplink"] != "eth-"+winner || bridge.OtherConfig["hwaddr"] != macs[winner] || len(bridge.Ports) != 2 {
					t.Fatalf("bridge does not contain only the winner's configuration: %+v", bridge)
				}
				for _, table := range []string{"Port", "Interface"} {
					if rows := readGatewayRows(t, base, table, "eth-"+loser); len(rows) != 0 {
						t.Fatalf("losing claim left %s rows behind: %v", table, rows)
					}
					if rows := readGatewayRows(t, base, table, "eth-"+winner); len(rows) != 1 {
						t.Fatalf("winning claim did not create its %s: %v", table, rows)
					}
				}
			}
		})
	}
}

// readGatewayRows queries committed state directly from the server after the
// claim transactions finish. A monitor cache may still show the old state and
// hide a write that should have rolled back, making a rollback assertion pass
// incorrectly. Concurrent-claim tests pass the underlying client here so these
// verification reads do not participate in the claim transaction barrier.
func readGatewayRows(t *testing.T, c libovsdbclient.Client, table, name string) []ovsdb.Row {
	t.Helper()
	results, err := TransactAndCheck(c, []ovsdb.Operation{{
		Op: ovsdb.OperationSelect, Table: table,
		Where: []ovsdb.Condition{ovsdb.NewCondition("name", ovsdb.ConditionEqual, name)},
	}})
	if err != nil {
		t.Fatalf("select %s rows named %q: %v", table, name, err)
	}
	return results[0].Rows
}

func readGatewayBridgeFromDB(t *testing.T, c libovsdbclient.Client) *vswitchd.Bridge {
	t.Helper()
	rows := readGatewayRows(t, c, "Bridge", "br-ex")
	if len(rows) != 1 {
		t.Fatalf("expected one gateway bridge, got %v", rows)
	}
	bridge := &vswitchd.Bridge{}
	// Use only the cache's schema/mapper to decode the server's selected row;
	// the bridge values themselves still come from the direct database read.
	dbModel := c.Cache().DatabaseModel()
	info, err := dbModel.NewModelInfo(bridge)
	if err != nil {
		t.Fatalf("initialize bridge model for decoding: %v", err)
	}
	if err := dbModel.Mapper.GetRowData(&rows[0], info); err != nil {
		t.Fatalf("decode br-ex row: %v", err)
	}
	return bridge
}

// TestGatewayBridgeClaimRejectsChangedState separates building a claim from
// executing it so another writer can deterministically change the validated state
// in between. Each case exercises a different wait: Open_vSwitch.external_ids,
// Bridge.ports, or Bridge.external_ids. The old claim must fail and leave the
// other writer's committed state intact, with no ownership marker added.
func TestGatewayBridgeClaimRejectsChangedState(t *testing.T) {
	for _, change := range []string{"mapping", "ports", "metadata"} {
		t.Run(change, func(t *testing.T) {
			// Existing mapping permits adoption of the unmarked bridge and its
			// OVN patch port, as when upgrading an older instance.
			c := gatewayOwnershipHarness(t, map[string]string{
				"system-id": "legacy", "ovn-bridge-mappings-blue": "physnet:br-ex",
			}, map[string]string{"provisioned-by": "operator"}, true, true)
			// Build but do not submit the claim. The operations now contain the
			// snapshot blue validated, even if its cache receives later updates.
			ops, _, err := gatewayBridgeOwnershipOps(c, "br-ex", "blue", false)
			if err != nil {
				t.Fatalf("build claim operations for br-ex: %v", err)
			}
			// Commit an intervening change before submitting the saved claim.
			switch change {
			case "mapping":
				// Another instance now maps br-ex; the original mapping snapshot
				// must no longer authorize blue's adoption of the bridge.
				err = UpdateOpenvSwitchSettings(c, map[string]string{"ovn-bridge-mappings-red": "physnet:br-ex"}, nil)
			case "ports":
				// Attaching a port changes the set of UUIDs on the bridge, which
				// the port-membership wait must detect before recording ownership.
				err = CreateOrUpdatePortWithInterface(c, "br-ex", "new-patch", map[string]string{"ovn-localnet-port": "localnet"}, nil)
			case "metadata":
				// Change an unrelated external ID. The final whole-map wait runs
				// after the owner mutation, so its failure must roll back that
				// mutation while preserving this already committed metadata.
				bridge := &vswitchd.Bridge{Name: "br-ex", ExternalIDs: map[string]string{"provisioned-by": "updated"}}
				m := newModelClient(c)
				_, err = m.CreateOrUpdate(operationModel{Model: bridge, OnModelMutations: []interface{}{&bridge.ExternalIDs}, ErrNotFound: true})
			}
			if err != nil {
				t.Fatalf("apply intervening %s change: %v", change, err)
			}
			// Take the baseline after the intervening commit: the failed claim
			// must neither add its owner nor undo the other writer's changes.
			before := readGatewayBridgeFromDB(t, c)
			if _, err := TransactAndCheck(c, ops); err == nil {
				t.Fatalf("claim ignored concurrently changed %s", change)
			}
			if after := readGatewayBridgeFromDB(t, c); !reflect.DeepEqual(before, after) {
				t.Fatalf("failed claim changed bridge: before=%+v, after=%+v", before, after)
			}
		})
	}
}

// Prepare a claim for an unmarked, unmapped bridge, then mark an attached
// port as localnet without changing the set of ports on the bridge.
func TestGatewayBridgeAdoptionRejectsNewLocalnetMarker(t *testing.T) {
	c, cleanup, err := libovsdbtest.NewOVSTestHarness(libovsdbtest.TestSetup{
		OVSData: []libovsdbtest.TestData{
			&vswitchd.OpenvSwitch{UUID: "root-ovs", Bridges: []string{"gateway-uuid"}},
			&vswitchd.Bridge{UUID: "gateway-uuid", Name: "br-ex", Ports: []string{"uplink-uuid"}},
			&vswitchd.Port{UUID: "uplink-uuid", Name: "uplink", ExternalIDs: map[string]string{"provisioner": "test"}},
		},
	})
	if err != nil {
		t.Fatalf("create OVS test harness: %v", err)
	}
	t.Cleanup(cleanup.Cleanup)

	ops, _, err := gatewayBridgeOwnershipOps(c, "br-ex", "blue", false)
	if err != nil {
		t.Fatalf("prepare bridge claim: %v", err)
	}
	port := &vswitchd.Port{Name: "uplink", ExternalIDs: map[string]string{"ovn-localnet-port": "localnet"}}
	m := newModelClient(c)
	if _, err := m.CreateOrUpdate(operationModel{Model: port, OnModelMutations: []interface{}{&port.ExternalIDs}, ErrNotFound: true}); err != nil {
		t.Fatalf("mark existing port as localnet: %v", err)
	}
	if _, err := TransactAndCheck(c, ops); err == nil {
		t.Fatal("claim succeeded after an existing port gained a localnet marker")
	}
	if owner := readGatewayBridgeFromDB(t, c).ExternalIDs[types.GatewayBridgeOwnerExternalID]; owner != "" {
		t.Fatalf("rejected claim recorded owner %q", owner)
	}
}
