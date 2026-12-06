// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package ovnwebhook

import (
	"testing"

	"github.com/stretchr/testify/require"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	corelisters "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/cache"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/types"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/util"
)

func TestDPUSerialAnnotationOwnership(t *testing.T) {
	const (
		owner = types.DPUHostCertPrefix + ":worker-a"
		key   = util.OVNNodeDPUSerial
	)
	validator := NewNodeAdmissionWebhook(corelisters.NewNodeLister(cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{})), false, "trusted-user")
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-a"}}
	bound := node.DeepCopy()
	bound.Annotations = map[string]string{key: "sn123"}
	replacement := bound.DeepCopy()
	replacement.Annotations[key] = "sn456"

	for _, user := range []string{
		owner, types.DPUHostCertPrefix + ":worker-b", types.OVNNodeCertPrefix + ":worker-a",
		"system:node:worker-a", "system:serviceaccount:ovn-kubernetes:ovn-node-dpu", "trusted-user",
	} {
		t.Run(user, func(t *testing.T) {
			ctx := identityContext(user)
			_, err := validator.ValidateCreate(ctx, bound)
			require.ErrorContains(t, err, key)
			for _, update := range []struct {
				name     string
				old, new *corev1.Node
			}{
				{"add", node, bound},
				{"replace", bound, replacement},
				{"remove", bound, node},
			} {
				t.Run(update.name, func(t *testing.T) {
					_, err := validator.ValidateUpdate(ctx, update.old, update.new)
					if user == owner {
						require.NoError(t, err)
					} else {
						require.ErrorContains(t, err, key)
					}
				})
			}
		})
	}

	t.Run("owner must preserve other annotations", func(t *testing.T) {
		proposed := bound.DeepCopy()
		proposed.Annotations[util.OvnNodeChassisID] = "chassis"
		_, err := validator.ValidateUpdate(identityContext(owner), node, proposed)
		require.ErrorContains(t, err, util.OvnNodeChassisID)
	})

	for _, serial := range []string{"", "SN123", "sn-123", "sn123\n", "snK"} {
		t.Run("invalid value/"+serial, func(t *testing.T) {
			proposed := bound.DeepCopy()
			proposed.Annotations[key] = serial
			_, err := validator.ValidateUpdate(identityContext(owner), node, proposed)
			require.ErrorContains(t, err, key)
		})
	}

	t.Run("kubelet may report status with unchanged legacy serial", func(t *testing.T) {
		stored := bound.DeepCopy()
		stored.Annotations[key] = "SN123"
		proposed := stored.DeepCopy()
		proposed.Status.Phase = corev1.NodeRunning
		_, err := validator.ValidateUpdate(identityContext("system:node:worker-a"), stored, proposed)
		require.NoError(t, err)
	})
}
