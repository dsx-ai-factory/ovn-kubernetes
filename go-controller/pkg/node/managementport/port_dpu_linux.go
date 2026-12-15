// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux
// +build linux

package managementport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	nadapi "github.com/k8snetworkplumbingwg/network-attachment-definition-client/pkg/apis/k8s.cni.cncf.io/v1"
	"github.com/vishvananda/netlink"

	"k8s.io/klog/v2"

	libovsdbclient "github.com/ovn-kubernetes/libovsdb/client"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/config"
	ovsops "github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/libovsdb/ops"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/node/routemanager"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/types"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/util"
)

var errMgmtPortDeviceNotFound = errors.New("management port PCI device not found")

const ovnOrigMgmtPortRepNameExternalID = "ovn-orig-mgmt-port-rep-name"

type managementPortRepresentor struct {
	cfg        *managementPortConfig
	ifName     string
	repDevName string
	link       netlink.Link
	ovsClient  libovsdbclient.Client
}

// newManagementPortRepresentor creates a new managementPort representor
// For management port representor only.
// name is the native representor name on a DPU mode node or types.K8sMgmtIntfName+"_0" on a full mode node.
// repDevName is the representor VF device name
func newManagementPortRepresentor(name, repDevName string, cfg *managementPortConfig, ovsClient libovsdbclient.Client) *managementPortRepresentor {
	return &managementPortRepresentor{
		cfg:        cfg,
		ifName:     name,
		repDevName: repDevName,
		ovsClient:  ovsClient,
	}
}

func (mp *managementPortRepresentor) create(ctx context.Context) error {
	if !config.OvnKubeNode.IsPrimaryDPU {
		return nil
	}
	if err := mp.migrateLegacyRepresentorName(); err != nil {
		return err
	}

	klog.V(5).Infof("Lookup representor link and existing management port for '%v'", mp.repDevName)
	// Get management port representor netdevice
	link, err := util.GetNetLinkOps().LinkByName(mp.repDevName)
	if err != nil {
		return err
	}

	if link.Attrs().Name != mp.ifName {
		if err := syncMgmtPortInterface(ctx, mp.ovsClient, mp.ifName, false); err != nil {
			return fmt.Errorf("failed to check existing management port: %v", err)
		}
	}

	klog.V(5).Infof("Setup representor management port: %s", link.Attrs().Name)
	// Configure the management port representor and bring the link up. In DPU mode
	// mp.ifName is the native representor name, so the link is not renamed.
	err = bringupManagementPortLink(types.DefaultNetworkName, link, nil, mp.ifName, config.Default.MTU)
	if err != nil {
		return fmt.Errorf("update management port for default network failed: %v", err)
	}
	// connect representor port to br-int, set OvnManagementPortNameExternalID external-id to indicate its
	// associated network name and management port device name
	externalIDs := map[string]string{types.OvnManagementPortNameExternalID: types.K8sMgmtIntfName}
	if mp.repDevName != mp.ifName {
		externalIDs[types.OvnOriginalManagementPortRepNameExternalID] = mp.repDevName
	}
	err = createManagementPortOVSRepresentor(mp.ovsClient, types.DefaultNetworkName, mp.ifName, types.K8sPrefix+mp.cfg.nodeName, config.Default.MTU, externalIDs)
	if err != nil {
		return err
	}

	mp.link = link
	return nil
}

// migrateLegacyRepresentorName restores a DPU management-port representor that was
// renamed to ovn-k8s-mp0 by an earlier version. An existing OVS interface must be
// non-internal, carry a saved original name, and belong to this instance's
// integration bridge. If the OVS row is gone, use the alias on the representor
// identified by device discovery.
func (mp *managementPortRepresentor) migrateLegacyRepresentorName() error {
	if !config.IsModeDPU() || mp.ovsClient == nil {
		return nil
	}

	// In DPU mode, mp.repDevName and mp.ifName both start with the representor's
	// current Linux name. If it is still named ovn-k8s-mp0, both fields contain
	// that legacy name. DPU may have been rebooted and that may have resulted in
	// both containing its native name.
	legacyIface, err := ovsops.GetOVSInterface(mp.ovsClient, types.K8sMgmtIntfName)
	if errors.Is(err, libovsdbclient.ErrNotFound) {
		// An earlier cleanup may have removed the OVS row before renaming the
		// Linux link. Its alias can still tell us the original name.
		return mp.migrateLegacyRepresentorNameFromAlias()
	}
	if err != nil {
		return fmt.Errorf("failed to look up legacy management port representor %s: %w", types.K8sMgmtIntfName, err)
	}

	// In the supported shared-OVS deployment, this DPU-mode instance and its
	// full-mode peer each have their own integration bridge.
	bridge, err := ovsops.GetPortBridge(mp.ovsClient, types.K8sMgmtIntfName)
	if err != nil {
		return fmt.Errorf("failed to determine bridge for legacy management port %s: %w", types.K8sMgmtIntfName, err)
	}
	if expectedBridge := util.GetOVSIntegrationBridgeName(); bridge.Name != expectedBridge {
		// Full mode normally creates an internal ovn-k8s-mp0. If our management
		// VF has a different Linux name, create() can use it and leave the peer alone.
		if legacyIface.Type == "internal" && mp.repDevName != types.K8sMgmtIntfName {
			return nil
		}
		// A foreign representor can record the same native name that create()
		// would configure. If our VF still uses ovn-k8s-mp0, that name also
		// collides with the peer's port. Stop before touching either link.
		return fmt.Errorf("legacy management port %s is on bridge %s, expected %s", types.K8sMgmtIntfName, bridge.Name, expectedBridge)
	}

	// On our DPU bridge, ovn-k8s-mp0 should be a VF representor
	// renamed by the old code. An internal port here needs operator attention.
	if legacyIface.Type == "internal" {
		return fmt.Errorf("unexpected internal interface %s on DPU integration bridge %s: expected a management port representor", types.K8sMgmtIntfName, bridge.Name)
	}

	// The old code saved the name it replaced in this external ID. Without
	// a usable name, setup could succeed while ovn-k8s-mp0 stays occupied.
	savedRepName := legacyIface.ExternalIDs[ovnOrigMgmtPortRepNameExternalID]
	if savedRepName == "" || savedRepName == types.K8sMgmtIntfName {
		return fmt.Errorf("cannot restore %s on bridge %s: external ID %s=%q does not identify its original name",
			types.K8sMgmtIntfName, bridge.Name, ovnOrigMgmtPortRepNameExternalID, savedRepName)
	}

	// Looking up the representor for the host's management VF can return
	// either the legacy name or the restored name.
	// A third name means the OVS record and the lookup disagree.
	if mp.repDevName != types.K8sMgmtIntfName && mp.repDevName != savedRepName {
		return fmt.Errorf("legacy management port %s records original name %s, but discovered representor is %s",
			types.K8sMgmtIntfName, savedRepName, mp.repDevName)
	}

	ops := util.GetNetLinkOps()
	link, err := ops.LinkByName(types.K8sMgmtIntfName)
	switch {
	case err == nil:
		// The link still has the legacy name. The saved name must be free
		// because create() will use it to look up this same link again.
		if err = checkRepresentorNameAvailable(savedRepName); err != nil {
			return err
		}
		// Keep the OVS row and its saved name available for retry until the
		// kernel has renamed this link to the exact target.
		klog.Infof("Restoring management port representor name from %s to %s", types.K8sMgmtIntfName, savedRepName)
		if err = tearDownAndRenameManagementPortLink(types.DefaultNetworkName, link, savedRepName); err != nil {
			return err
		}
	case ops.IsLinkNotFoundError(err) && mp.repDevName == savedRepName:
		// A reboot can restore the representor's native name while leaving
		// the legacy OVS port behind. Verify that link before deleting the row.
		if _, err = ops.LinkByName(savedRepName); err != nil {
			return fmt.Errorf("failed to look up restored management port representor %s: %w", savedRepName, err)
		}
	default:
		return fmt.Errorf("failed to look up legacy management port representor %s: %w", types.K8sMgmtIntfName, err)
	}

	// create() and the health check now need the native name. Record it before
	// deleting the stale port so a retry can recognize the already-renamed link.
	mp.repDevName = savedRepName
	mp.ifName = savedRepName

	// After migration succeeds, create() will try to bring up the representor
	// and add it to the integration bridge under its native name.
	return deleteManagementPortOVSInterface(mp.ovsClient, types.DefaultNetworkName, types.K8sMgmtIntfName)
}

// migrateLegacyRepresentorNameFromAlias recovers the native Linux name when
// the legacy OVS Interface row is already gone.
func (mp *managementPortRepresentor) migrateLegacyRepresentorNameFromAlias() error {
	// mp.repDevName is the Linux name found for the host's management VF.
	// If it already has a different name, there is no legacy rename to undo.
	if mp.repDevName != types.K8sMgmtIntfName {
		return nil
	}

	link, err := util.GetNetLinkOps().LinkByName(mp.repDevName)
	if err != nil {
		return fmt.Errorf("failed to look up legacy management port representor %s: %w", mp.repDevName, err)
	}

	// When older versions renamed this link to ovn-k8s-mp0, they saved its
	// previous name in the link alias. An empty alias or ovn-k8s-mp0 itself
	// gives us no name to restore.
	savedRepName := link.Attrs().Alias
	if savedRepName == "" || savedRepName == types.K8sMgmtIntfName {
		return fmt.Errorf("cannot restore management port representor %s: OVS interface is missing and link alias %q does not identify its original name", mp.repDevName, savedRepName)
	}

	// Check before taking the link down so a name collision or a lookup
	// error leaves the representor in its current state.
	if err = checkRepresentorNameAvailable(savedRepName); err != nil {
		return err
	}

	klog.Infof("Restoring management port representor name from %s to alias %s", mp.repDevName, savedRepName)
	// The legacy OVS port record is already gone. Bring the Linux link down so
	// the kernel can rename it to the name saved in the alias.
	if err = util.GetNetLinkOps().LinkSetDown(link); err != nil {
		return fmt.Errorf("failed to bring down legacy management port representor %s: %w", mp.repDevName, err)
	}
	if err = util.GetNetLinkOps().LinkSetName(link, savedRepName); err != nil {
		return fmt.Errorf("failed to restore management port representor name from %s to %s: %w", mp.repDevName, savedRepName, err)
	}

	// The kernel accepted the rename. create() will use the native name to
	// try to bring the link up and add it to the integration bridge. Later
	// health checks will look up the representor by this name too.
	mp.repDevName = savedRepName
	mp.ifName = savedRepName
	return nil
}

func checkRepresentorNameAvailable(savedRepName string) error {
	ops := util.GetNetLinkOps()
	if _, err := ops.LinkByName(savedRepName); err == nil {
		return fmt.Errorf("cannot restore management port representor %s: original name %s is already in use", types.K8sMgmtIntfName, savedRepName)
	} else if !ops.IsLinkNotFoundError(err) {
		return fmt.Errorf("failed to check original management port representor name %s: %w", savedRepName, err)
	}
	return nil
}

func (mp *managementPortRepresentor) checkRepresentorPortHealth() error {
	// A DPU reboot recreates the management-port representor under its native name.
	link, err := util.GetNetLinkOps().LinkByName(mp.ifName)
	if err != nil {
		klog.Warningf("Failed to get link device %s: %v", mp.ifName, err)
		// Get management port representor by name
		link, err := util.GetNetLinkOps().LinkByName(mp.repDevName)
		if err != nil {
			klog.Fatalf("Can't find neither renamed management port %s nor original representor device %s: %v, inconsistent state, crashing to recover with fresh start", mp.ifName, mp.repDevName, err)
		}
		err = bringupManagementPortLink(types.DefaultNetworkName, link, nil, mp.ifName, config.Default.MTU)
		if err != nil {
			return err
		}
		mp.link = link
	} else if (link.Attrs().Flags & net.FlagUp) != net.FlagUp {
		if err = util.GetNetLinkOps().LinkSetUp(link); err != nil {
			return fmt.Errorf("failed to set link up for device %s: %w", mp.ifName, err)
		}
	}
	return nil
}

func (mp *managementPortRepresentor) reconcilePeriod() time.Duration {
	if !config.OvnKubeNode.IsPrimaryDPU {
		return 0
	}
	return 5 * time.Second
}

func (mp *managementPortRepresentor) doReconcile(_ context.Context) error {
	if !config.OvnKubeNode.IsPrimaryDPU {
		return nil
	}
	return mp.checkRepresentorPortHealth()
}

type managementPortNetdev struct {
	ifName       string
	deviceID     string
	cfg          *managementPortConfig
	routeManager *routemanager.Controller
	ovsClient    libovsdbclient.Client
}

// newManagementPortNetdev creates a new managementPortNetdev.
// deviceID is the PCI device ID (e.g., "0000:03:00.2") used to identify the VF.
func newManagementPortNetdev(deviceID string, cfg *managementPortConfig, routeManager *routemanager.Controller, ovsClient libovsdbclient.Client) *managementPortNetdev {
	return &managementPortNetdev{
		ifName:       types.K8sMgmtIntfName,
		deviceID:     deviceID,
		cfg:          cfg,
		routeManager: routeManager,
		ovsClient:    ovsClient,
	}
}

// findNetdevByDeviceID resolves the current interface name from the PCI device ID.
func (mp *managementPortNetdev) findNetdevByDeviceID() (netlink.Link, error) {
	if mp.deviceID == "" {
		return nil, fmt.Errorf("no device ID available")
	}

	netdevName, err := util.GetNetdevNameFromDeviceId(mp.deviceID, nadapi.DeviceInfo{})
	if err != nil {
		return nil, fmt.Errorf("%w: device ID %s lookup failed: %v", errMgmtPortDeviceNotFound, mp.deviceID, err)
	}
	if netdevName == "" {
		return nil, fmt.Errorf("%w: device ID %s resolved to empty netdev name", errMgmtPortDeviceNotFound, mp.deviceID)
	}

	link, err := util.LinkByNameOrAlias(netdevName)
	if err != nil {
		return nil, fmt.Errorf("device ID %s resolved to %s but the link lookup failed: %w", mp.deviceID, netdevName, err)
	}

	return link, nil
}

func (mp *managementPortNetdev) create(ctx context.Context) error {
	klog.Infof("Management port netdev create: deviceID=%s, ifName=%s", mp.deviceID, mp.ifName)
	link, err := mp.findNetdevByDeviceID()
	if err != nil {
		return err
	}

	if link.Attrs().Name != mp.ifName {
		err = syncMgmtPortInterface(ctx, mp.ovsClient, mp.ifName, false)
		if err != nil {
			return fmt.Errorf("failed to sync management port: %v", err)
		}
	}

	// configure management port: name, mac, MTU, nftables
	// mac addr, derived from the first entry in host subnets using the .2 address as mac with a fixed prefix.
	klog.V(5).Infof("Setup netdevice management port: %s (deviceID: %s)", link.Attrs().Name, mp.deviceID)
	mgmtPortMac := util.IPAddrToHWAddr(util.GetNodeManagementIfAddr(mp.cfg.hostSubnets[0]).IP)
	err = bringupManagementPortLink(types.DefaultNetworkName, link, &mgmtPortMac, mp.ifName, config.Default.MTU)
	if err != nil {
		return err
	}

	if link.Attrs().Name != mp.ifName && (config.IsModeDPU() || config.IsModeFull()) {
		if err := ovsops.UpdateOpenvSwitchSettings(mp.ovsClient, map[string]string{
			"ovn-orig-mgmt-port-netdev-name": link.Attrs().Name,
		}, nil); err != nil {
			return fmt.Errorf("failed to store original mgmt port interface name: %w", err)
		}
	}

	err = createPlatformManagementPort(ctx, mp.ifName, mp.cfg, mp.routeManager)
	if err != nil {
		return err
	}
	return nil
}

func (mp *managementPortNetdev) reconcilePeriod() time.Duration {
	return 30 * time.Second
}

func (mp *managementPortNetdev) doReconcile(ctx context.Context) error {
	if err := createPlatformManagementPort(ctx, mp.ifName, mp.cfg, mp.routeManager); err != nil {
		klog.Warningf("Failed to reconcile management port netdev, attempting to recreate: %v", err)
		if err := mp.create(ctx); err != nil {
			if errors.Is(err, errMgmtPortDeviceNotFound) {
				// The VF's PCI device is no longer present on the bus.
				// For example, a DPU reboot while the host container is
				// still running destroys all VFs and recreates them from
				// scratch — potentially under different PCI addresses
				// (e.g., after a firmware settings change).
				// We cannot safely pick a replacement VF at runtime; only a
				// container restart allows the device plugin to re-allocate
				// the correct device.
				klog.Fatalf("Failed to recreate management port netdev, terminating so device plugin can re-allocate the correct VF on restart: %v", err)
			}
			return fmt.Errorf("failed to recreate management port: %w", err)
		}
	}
	return nil
}
