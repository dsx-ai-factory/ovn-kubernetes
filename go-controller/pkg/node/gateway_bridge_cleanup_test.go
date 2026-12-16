// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package node

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onsi/gomega"

	libovsdbclient "github.com/ovn-kubernetes/libovsdb/client"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/config"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/libovsdb"
	ovsops "github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/libovsdb/ops"
	ovntest "github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/testing"
	libovsdbtest "github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/testing/libovsdb"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/types"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/util"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/vswitchd"
)

func TestCleanupSharedGatewayPreservesOtherInstance(t *testing.T) {
	for _, foreignClaim := range []bool{false, true} {
		name := "preserves peer ports"
		if foreignClaim {
			name = "rejects conflicting owner before deleting anything"
		}
		t.Run(name, func(t *testing.T) {
			if err := config.PrepareTestConfig(); err != nil {
				t.Fatalf("prepare test configuration: %v", err)
			}
			t.Cleanup(func() { _ = config.PrepareTestConfig(); util.ResetRunner() })
			config.OvnKubeNode.Mode = types.NodeModeFull
			config.Default.OvnChassisName = "blue"
			config.Default.InstanceID = "blue"
			root := &vswitchd.OpenvSwitch{UUID: "root-ovs", ExternalIDs: map[string]string{
				"system-id":                "legacy",
				"ovn-bridge-mappings-blue": "physnet:br-gw-blue,udn:br-udn-blue,localnet:br-localnet",
				"ovn-bridge-mappings-red":  "physnet:br-gw-red",
			}}
			data := []libovsdbtest.TestData{root}
			for _, name := range []string{"br-int", "br-int-blue", "br-int-red", "br-gw-blue", "br-gw-red", "br-udn-blue", "br-localnet"} {
				root.Bridges = append(root.Bridges, name+"-uuid")
				bridge := &vswitchd.Bridge{UUID: name + "-uuid", Name: name, Ports: []string{name + "-patch-uuid"}}
				if name == "br-gw-blue" {
					owner := "blue"
					if foreignClaim {
						owner = "red"
					}
					bridge.ExternalIDs = map[string]string{types.GatewayBridgeOwnerExternalID: owner}
				}
				if name == "br-udn-blue" {
					bridge.ExternalIDs = map[string]string{types.GatewayBridgeOwnerExternalID: "blue"}
				}
				if name == "br-gw-red" {
					bridge.ExternalIDs = map[string]string{types.GatewayBridgeOwnerExternalID: "red"}
				}
				data = append(data, bridge,
					&vswitchd.Port{UUID: name + "-patch-uuid", Name: name + "-patch", ExternalIDs: map[string]string{"ovn-localnet-port": "localnet"}, Interfaces: []string{name + "-iface-uuid"}},
					&vswitchd.Interface{UUID: name + "-iface-uuid", Name: name + "-patch", Type: "patch"})
			}
			c, cleanup, err := libovsdbtest.NewOVSTestHarness(libovsdbtest.TestSetup{OVSData: data})
			if err != nil {
				t.Fatalf("create OVS test harness: %v", err)
			}
			t.Cleanup(cleanup.Cleanup)
			fexec := ovntest.NewFakeExec()
			if !foreignClaim {
				fexec.AddFakeCmd(&ovntest.ExpectedCmd{Cmd: "ovs-ofctl -O OpenFlow13 replace-flows br-gw-blue -"})
			}
			if err := util.SetExec(fexec); err != nil {
				t.Fatalf("set up fake command runner: %v", err)
			}
			err = cleanupSharedGateway(c)
			if (err != nil) != foreignClaim {
				t.Fatalf("unexpected cleanup result: %v", err)
			}
			g := gomega.NewWithT(t)
			for _, name := range []string{"br-int", "br-int-blue", "br-int-red", "br-gw-blue", "br-gw-red", "br-udn-blue", "br-localnet"} {
				wantDeleted := !foreignClaim && (name == "br-int-blue" || name == "br-gw-blue" || name == "br-udn-blue")
				if wantDeleted {
					g.Eventually(func() bool {
						_, err := ovsops.GetOVSPort(c, name+"-patch")
						return errors.Is(err, libovsdbclient.ErrNotFound)
					}, 3*time.Second, 10*time.Millisecond).Should(gomega.BeTrue(), "own port %s was not deleted", name)
				} else if _, err := ovsops.GetOVSPort(c, name+"-patch"); err != nil {
					t.Fatalf("port %s should be preserved: %v", name, err)
				}
			}
			bridge, err := ovsops.GetBridge(c, "br-gw-blue")
			if err != nil {
				t.Fatalf("read br-gw-blue after cleanup: %v", err)
			}
			if bridge.ExternalIDs[types.GatewayBridgeOwnerExternalID] == "" {
				t.Fatal("cleanup released ownership")
			}
			if !fexec.CalledMatchesExpected() {
				t.Fatal(fexec.ErrorDesc())
			}
		})
	}
}

func startNodeCleanupTestServer(t *testing.T, mode config.GatewayMode, rows []libovsdbtest.TestData) {
	t.Helper()
	originalMode, originalGateway := config.OvnKubeNode.Mode, config.Gateway.Mode
	originalChassis, originalRunDir := config.Default.OvnChassisName, config.OvsPaths.RunDir
	t.Cleanup(func() {
		config.OvnKubeNode.Mode, config.Gateway.Mode = originalMode, originalGateway
		config.Default.OvnChassisName, config.OvsPaths.RunDir = originalChassis, originalRunDir
	})
	config.OvnKubeNode.Mode = types.NodeModeDPU
	config.Gateway.Mode = mode
	config.Default.OvnChassisName = "blue"
	config.OvsPaths.RunDir = t.TempDir()

	dbModel, err := vswitchd.FullDatabaseModel()
	if err != nil {
		t.Fatalf("load OVS database model: %v", err)
	}
	server, err := libovsdbtest.NewOVSDBTestServer(filepath.Join(config.OvsPaths.RunDir, "db.sock"),
		dbModel, vswitchd.Schema(), rows, false)
	if err != nil {
		t.Fatalf("start OVS test server: %v", err)
	}
	t.Cleanup(server.Close)
}

func TestCleanupClusterNodeMappingError(t *testing.T) {
	for _, tc := range []struct {
		name    string
		rows    []libovsdbtest.TestData
		wantErr bool
	}{
		{name: "missing OVS row"},
		// The mapping update requires a single Open_vSwitch row.
		{name: "ambiguous OVS row", rows: []libovsdbtest.TestData{
			&vswitchd.OpenvSwitch{UUID: "first"},
			&vswitchd.OpenvSwitch{UUID: "second"},
		}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			startNodeCleanupTestServer(t, config.GatewayModeDisabled, tc.rows)
			err := CleanupClusterNode("node1")
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "ovn-bridge-mappings-blue") {
					t.Fatalf("expected an error clearing blue's bridge mappings, got %v", err)
				}
			} else if err != nil {
				t.Fatalf("clean up missing bridge mappings: %v", err)
			}
		})
	}
}

func TestCleanupClusterNodeGatewayErrors(t *testing.T) {
	const key = "ovn-bridge-mappings-blue"
	const localnetErr = `gateway bridge "br-local" is referenced by another instance`
	const sharedErr = `gateway bridge "br-ex" is owned by chassis "red"`
	for _, tc := range []struct {
		name     string
		mappings string
		wantErrs []string
	}{
		{"localnet", "locnet:br-local", []string{localnetErr}},
		{"shared", "physnet:br-ex", []string{sharedErr}},
		{"both", "locnet:br-local,physnet:br-ex", []string{localnetErr, sharedErr}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The peer maps the unmarked localnet bridge and owns the shared
			// gateway bridge. Each mapping exercises a different cleanup failure.
			startNodeCleanupTestServer(t, config.GatewayModeShared, []libovsdbtest.TestData{
				&vswitchd.OpenvSwitch{Bridges: []string{"local", "shared"}, ExternalIDs: map[string]string{
					key: tc.mappings, "ovn-bridge-mappings-red": "locnet:br-local",
				}},
				&vswitchd.Bridge{UUID: "local", Name: "br-local"},
				&vswitchd.Bridge{UUID: "shared", Name: "br-ex", ExternalIDs: map[string]string{types.GatewayBridgeOwnerExternalID: "red"}},
			})
			g := gomega.NewWithT(t)
			err := CleanupClusterNode("node1")
			for _, want := range tc.wantErrs {
				g.Expect(err).To(gomega.MatchError(gomega.ContainSubstring(want)))
			}

			// A fresh client reads the committed mappings that a retry would see.
			stop := make(chan struct{})
			t.Cleanup(func() { close(stop) })
			c, err := libovsdb.NewOVSClient(stop)
			g.Expect(err).NotTo(gomega.HaveOccurred())
			ovs, err := ovsops.GetOpenvSwitch(c)
			g.Expect(err).NotTo(gomega.HaveOccurred())
			g.Expect(ovs.ExternalIDs[key]).To(gomega.Equal(tc.mappings))
		})
	}
}

func TestClearGatewayBridgeMappings(t *testing.T) {
	const legacyKey = "ovn-bridge-mappings"
	const namedKey = "ovn-bridge-mappings-blue"
	for _, tc := range []struct {
		name, chassis string
		want          map[string]string
	}{
		{"named instance keeps empty mapping", "blue", map[string]string{legacyKey: "physnet:br-dpu", namedKey: ""}},
		{"unnamed instance removes mapping", "", map[string]string{namedKey: "physnet:br-blue"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			originalChassis := config.Default.OvnChassisName
			t.Cleanup(func() { config.Default.OvnChassisName = originalChassis })
			config.Default.OvnChassisName = tc.chassis

			g := gomega.NewWithT(t)
			c, cleanup, err := libovsdbtest.NewOVSTestHarness(libovsdbtest.TestSetup{OVSData: []libovsdbtest.TestData{
				&vswitchd.OpenvSwitch{UUID: "root-ovs", ExternalIDs: map[string]string{
					legacyKey: "physnet:br-dpu", namedKey: "physnet:br-blue",
				}},
			}})
			g.Expect(err).NotTo(gomega.HaveOccurred())
			t.Cleanup(cleanup.Cleanup)

			g.Expect(clearGatewayBridgeMappings(c)).To(gomega.Succeed())
			g.Eventually(c).Should(libovsdbtest.HaveData(&vswitchd.OpenvSwitch{UUID: "root-ovs", ExternalIDs: tc.want}))
		})
	}
}
