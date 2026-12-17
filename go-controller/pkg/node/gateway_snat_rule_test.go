// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package node

import (
	"errors"
	"testing"

	libovsdbclient "github.com/ovn-kubernetes/libovsdb/client"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/config"
	libovsdbtest "github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/testing/libovsdb"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/vswitchd"
)

func TestGetCustomGwSnatRules(t *testing.T) {
	const (
		legacyRules = "203.0.113.20=198.51.100.0/24"
		namedRules  = "203.0.113.30=192.0.2.0/24;2001:db8::30=2001:db8:1::/64"
		staticRules = "203.0.113.40=192.0.2.128/25"
		legacyKey   = "custom-gwsnat-rules"
		namedKey    = "custom-gwsnat-rules-dpu0-dpf"
	)
	for _, tc := range []struct {
		name        string
		chassis     string
		externalIDs map[string]string
		want        string
	}{
		{
			name: "unnamed reads legacy key", externalIDs: map[string]string{legacyKey: legacyRules, namedKey: namedRules},
			want: legacyRules,
		},
		{
			name: "unnamed missing key still clears rules", externalIDs: map[string]string{namedKey: namedRules},
		},
		{
			name: "named ignores peer and preserves explicit rules", chassis: "dpu0-dpf",
			externalIDs: map[string]string{legacyKey: legacyRules}, want: staticRules,
		},
		{
			name: "named reads its IPv4 and IPv6 rules", chassis: "dpu0-dpf",
			externalIDs: map[string]string{legacyKey: legacyRules, namedKey: namedRules}, want: namedRules,
		},
		{
			name: "named empty value clears rules", chassis: "dpu0-dpf",
			externalIDs: map[string]string{legacyKey: legacyRules, namedKey: ""},
		},
		{
			name: "named ignores another named instance", chassis: "tenant-dpu0",
			externalIDs: map[string]string{legacyKey: legacyRules, namedKey: namedRules}, want: staticRules,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := config.PrepareTestConfig(); err != nil {
				t.Fatalf("prepare config: %v", err)
			}
			t.Cleanup(func() {
				if err := config.PrepareTestConfig(); err != nil {
					t.Errorf("restore config: %v", err)
				}
			})
			config.Default.OvnChassisName = tc.chassis
			config.Gateway.CustomSnatRules = staticRules
			ovsClient, cleanup, err := libovsdbtest.NewOVSTestHarness(libovsdbtest.TestSetup{
				OVSData: []libovsdbtest.TestData{&vswitchd.OpenvSwitch{UUID: "root-ovs", ExternalIDs: tc.externalIDs}},
			})
			if err != nil {
				t.Fatalf("create OVS harness: %v", err)
			}
			t.Cleanup(cleanup.Cleanup)
			got, err := getCustomGwSnatRules(ovsClient)
			if err != nil {
				t.Fatalf("read gateway SNAT rules: %v", err)
			}
			if got != tc.want {
				t.Errorf("gateway SNAT rules = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGetCustomGwSnatRulesMissingOVS(t *testing.T) {
	ovsClient, cleanup, err := libovsdbtest.NewOVSTestHarness(libovsdbtest.TestSetup{})
	if err != nil {
		t.Fatalf("create OVS harness: %v", err)
	}
	t.Cleanup(cleanup.Cleanup)
	if _, err := getCustomGwSnatRules(ovsClient); !errors.Is(err, libovsdbclient.ErrNotFound) {
		t.Errorf("missing OVS row: got %v, want ErrNotFound", err)
	}
}
