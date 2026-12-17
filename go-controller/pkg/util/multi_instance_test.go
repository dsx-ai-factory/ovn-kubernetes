// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package util

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/config"
)

func TestMultiInstanceNames(t *testing.T) {
	originalID := config.Default.InstanceID
	originalChassis := config.Default.OvnChassisName
	t.Cleanup(func() {
		config.Default.InstanceID = originalID
		config.Default.OvnChassisName = originalChassis
	})

	for _, tc := range []struct {
		id, chassis, bridge, remoteKey string
	}{
		{"", "", "br-int", "ovn-remote"},
		{"dpu", "node-a-dpu", "br-int-dpu", "ovn-remote-node-a-dpu"},
		{"int", "node-a-int", "br-int-int", "ovn-remote-node-a-int"},
		{"ext", "node-a-ext", "br-int-ext", "ovn-remote-node-a-ext"},
		{"a-234567", "node-a-a-234567", "br-int-a-234567", "ovn-remote-node-a-a-234567"},
	} {
		t.Run(tc.bridge, func(t *testing.T) {
			config.Default.InstanceID = tc.id
			config.Default.OvnChassisName = tc.chassis
			assert.Equal(t, tc.bridge, GetOVSIntegrationBridgeName())
			assert.Equal(t, tc.remoteKey, OvnExternalIDKey("ovn-remote"))
			assert.Equal(t, "patch-br-ex_node-a-to-"+tc.bridge, GetPatchPortName("br-ex", "node-a"))
		})
	}
}
