// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package node

import (
	"bytes"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/vishvananda/netlink"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/config"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/types"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/util"
	utilmock "github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/util/mocks"
)

func TestDPUHostGatewayOptsIntoSerialPublication(t *testing.T) {
	originalNetlink, originalGateway := util.GetNetLinkOps(), config.Gateway
	originalNode := config.OvnKubeNode
	t.Cleanup(func() {
		util.SetNetLinkOpMockInst(originalNetlink)
		config.Gateway, config.OvnKubeNode = originalGateway, originalNode
	})
	config.OvnKubeNode.Mode = types.NodeModeDPUHost
	nodeIP := net.ParseIP("192.0.2.10")
	link := &netlink.Dummy{LinkAttrs: netlink.LinkAttrs{Name: "host0"}}
	links := &utilmock.NetLinkOps{}
	links.On("LinkList").Return([]netlink.Link{link}, nil)
	links.On("LinkByName", "host0").Return(link, nil)
	links.On("AddrList", link, mock.Anything).Return([]netlink.Addr{{IPNet: &net.IPNet{IP: nodeIP, Mask: net.CIDRMask(24, 32)}}}, nil)
	util.SetNetLinkOpMockInst(links)

	netSysDir := t.TempDir()
	const gatewayInterface = "gateway0"
	config.Gateway.Interface = gatewayInterface
	// Stop gateway setup after the publication step when publication is disabled.
	config.Gateway.NextHop = "invalid-next-hop"
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-a", ResourceVersion: "10",
		Annotations: map[string]string{util.OVNNodeDPUSerial: "oldserial"}}}
	client := fake.NewClientset(node)
	nc := &DefaultNodeNetworkController{}
	nc.name, nc.client = node.Name, client

	config.OvnKubeNode.PublishDPUSerial = false
	err := nc.initGatewayDPUHostPreStart(t.Context(), nodeIP, nil, netSysDir)
	require.ErrorContains(t, err, config.Gateway.NextHop)
	require.Empty(t, client.Actions())

	config.OvnKubeNode.PublishDPUSerial = true
	err = nc.initGatewayDPUHostPreStart(t.Context(), nodeIP, nil, netSysDir)
	require.ErrorContains(t, err, gatewayInterface)
	current, err := client.CoreV1().Nodes().Get(t.Context(), node.Name, metav1.GetOptions{})
	require.NoError(t, err)
	require.NotContains(t, current.Annotations, util.OVNNodeDPUSerial)

	// If the API cannot clear the stale binding, startup reports both failures.
	client = fake.NewClientset(node)
	nc.client = client
	clearErr := errors.New("API unavailable")
	client.PrependReactor("patch", "nodes", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, clearErr
	})
	err = nc.initGatewayDPUHostPreStart(t.Context(), nodeIP, nil, netSysDir)
	require.ErrorContains(t, err, gatewayInterface)
	require.ErrorIs(t, err, clearErr)

	// Expose the replacement's VPD on the selected gateway interface.
	pci := filepath.Join(t.TempDir(), "0000:03:00.0")
	require.NoError(t, os.Mkdir(pci, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(pci, "vpd"), []byte(testDPUReadOnlyVPD+"\x78"), 0600))
	require.NoError(t, os.Mkdir(filepath.Join(netSysDir, gatewayInterface), 0755))
	require.NoError(t, os.Symlink(pci, filepath.Join(netSysDir, gatewayInterface, "device")))
	const replacement = "mt2501602qvn"
	t.Run("replacement conflicts leave the old binding eligible for removal", func(t *testing.T) {
		client := fake.NewClientset(node)
		nc.client = client
		conflict := apierrors.NewConflict(corev1.Resource("nodes"), node.Name, errors.New("resource version changed"))
		client.PrependReactor("patch", "nodes", func(action ktesting.Action) (bool, runtime.Object, error) {
			if bytes.Contains(action.(ktesting.PatchAction).GetPatch(), []byte(replacement)) {
				return true, nil, conflict
			}
			return false, nil, nil
		})
		err := nc.initGatewayDPUHostPreStart(t.Context(), nodeIP, nil, netSysDir)
		require.ErrorIs(t, err, conflict)
		current, err := client.CoreV1().Nodes().Get(t.Context(), node.Name, metav1.GetOptions{})
		require.NoError(t, err)
		require.NotContains(t, current.Annotations, util.OVNNodeDPUSerial)
	})
	t.Run("later routing failure preserves the published replacement", func(t *testing.T) {
		client := fake.NewClientset(node)
		nc.client = client
		err := nc.initGatewayDPUHostPreStart(t.Context(), nodeIP, nil, netSysDir)
		require.ErrorContains(t, err, config.Gateway.NextHop)
		current, err := client.CoreV1().Nodes().Get(t.Context(), node.Name, metav1.GetOptions{})
		require.NoError(t, err)
		require.Equal(t, replacement, current.Annotations[util.OVNNodeDPUSerial])
	})
}

func TestDPUHostSerialOnGatewayLookupFailure(t *testing.T) {
	originalNetlink := util.GetNetLinkOps()
	originalGateway, originalNode := config.Gateway.Interface, config.OvnKubeNode
	t.Cleanup(func() {
		util.SetNetLinkOpMockInst(originalNetlink)
		config.Gateway.Interface, config.OvnKubeNode = originalGateway, originalNode
	})
	config.OvnKubeNode.Mode = types.NodeModeDPUHost
	lookupErr := errors.New("cannot list interfaces")
	netlink := &utilmock.NetLinkOps{}
	netlink.On("LinkList").Return(nil, lookupErr)
	util.SetNetLinkOpMockInst(netlink)
	config.OvnKubeNode.PublishDPUSerial = true
	for _, gateway := range []string{"", "explicit0"} {
		config.Gateway.Interface = gateway
		client := fake.NewClientset()
		nc := &DefaultNodeNetworkController{}
		nc.name, nc.client = "worker-a", client
		err := nc.initGatewayDPUHostPreStart(t.Context(), nil, nil, util.NetSysDir)
		require.ErrorIs(t, err, lookupErr)
		require.Empty(t, client.Actions())
	}
}

func TestPublishDPUSerialAtStartup(t *testing.T) {
	for _, tc := range []struct {
		name        string
		annotations map[string]string
		serial      string
		wantPatch   bool
	}{
		{"first boot", nil, "serial1", true},
		{"restart", map[string]string{util.OVNNodeDPUSerial: "serial1"}, "serial1", false},
		{"replacement", map[string]string{util.OVNNodeDPUSerial: "serial1"}, "serial2", true},
		{"clear stale binding", map[string]string{util.OVNNodeDPUSerial: "serial1"}, "", true},
		{"clear existing empty annotation", map[string]string{util.OVNNodeDPUSerial: ""}, "", true},
		{"clear absent binding", nil, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-a", ResourceVersion: "10", Annotations: tc.annotations}}
			client := fake.NewClientset(node)
			err := updateDPUSerialBinding(t.Context(), client.CoreV1().Nodes(), node.Name, tc.serial)
			require.NoError(t, err)
			actions := client.Actions()
			require.Equal(t, "get", actions[0].GetVerb())
			if !tc.wantPatch {
				require.Len(t, actions, 1)
				return
			}
			require.Len(t, actions, 2)
			patch := actions[1].(ktesting.PatchAction)
			require.Equal(t, node.Name, patch.GetName())
			require.Equal(t, "status", patch.GetSubresource())
			wantValue := "null"
			if tc.serial != "" {
				wantValue = `"` + tc.serial + `"`
			}
			require.JSONEq(t, `{"metadata":{"resourceVersion":"10","annotations":{"k8s.ovn.org/dpu-serial":`+wantValue+`}}}`, string(patch.GetPatch()))
			current, err := client.CoreV1().Nodes().Get(t.Context(), node.Name, metav1.GetOptions{})
			require.NoError(t, err)
			if tc.serial == "" {
				require.NotContains(t, current.Annotations, util.OVNNodeDPUSerial)
			} else {
				require.Equal(t, tc.serial, current.Annotations[util.OVNNodeDPUSerial])
			}
		})
	}
}

func TestPublishDPUSerialHandlesAPIError(t *testing.T) {
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-a", ResourceVersion: "10",
		Annotations: map[string]string{util.OVNNodeDPUSerial: "old"}}}
	client := fake.NewClientset(node)
	nodes := client.CoreV1().Nodes()
	writeErr := errors.New("replacement rejected")
	clearErr := errors.New("removal rejected")
	client.PrependReactor("patch", "nodes", func(action ktesting.Action) (bool, runtime.Object, error) {
		if bytes.Contains(action.(ktesting.PatchAction).GetPatch(), []byte("replacement")) {
			return true, nil, writeErr
		}
		return true, nil, clearErr
	})
	require.ErrorIs(t, updateDPUSerialBinding(t.Context(), nodes, node.Name, ""), clearErr)
	err := updateDPUSerialBinding(t.Context(), nodes, node.Name, "replacement")
	require.ErrorIs(t, err, writeErr)
	require.ErrorIs(t, err, clearErr)
	require.True(t, apierrors.IsNotFound(updateDPUSerialBinding(t.Context(), nodes, "missing", "serial")))
}

func TestPublishDPUSerialPreservesAppliedReplacementAfterTimeout(t *testing.T) {
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-a", Annotations: map[string]string{util.OVNNodeDPUSerial: "old"}}}
	client := fake.NewClientset(node)
	timeout := apierrors.NewTimeoutError("patch response timed out", 0)
	client.PrependReactor("patch", "nodes", func(action ktesting.Action) (bool, runtime.Object, error) {
		updated := node.DeepCopy()
		updated.Annotations[util.OVNNodeDPUSerial] = "replacement"
		require.NoError(t, client.Tracker().Update(action.GetResource(), updated, ""))
		return true, nil, timeout
	})
	err := updateDPUSerialBinding(t.Context(), client.CoreV1().Nodes(), node.Name, "replacement")
	require.ErrorIs(t, err, timeout)
	// Cleanup reads the Node again and leaves the confirmed replacement alone.
	require.Len(t, client.Actions(), 3)
	require.Equal(t, "get", client.Actions()[2].GetVerb())
}

func TestPublishDPUSerialRereadsAfterConflict(t *testing.T) {
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-a", ResourceVersion: "10"}}
	client := fake.NewClientset(node)
	client.PrependReactor("patch", "nodes", func(action ktesting.Action) (bool, runtime.Object, error) {
		// The Node changed after our GET. Another startup already wrote the
		// discovered serial, so a fresh GET should avoid a second patch.
		updated := node.DeepCopy()
		updated.ResourceVersion = "11"
		updated.Annotations = map[string]string{util.OVNNodeDPUSerial: "serial"}
		require.NoError(t, client.Tracker().Update(action.GetResource(), updated, ""))
		return true, nil, apierrors.NewConflict(corev1.Resource("nodes"), node.Name, errors.New("resource version changed"))
	})
	require.NoError(t, updateDPUSerialBinding(t.Context(), client.CoreV1().Nodes(), node.Name, "serial"))
	require.Len(t, client.Actions(), 3)
	require.Equal(t, "get", client.Actions()[2].GetVerb())
}
