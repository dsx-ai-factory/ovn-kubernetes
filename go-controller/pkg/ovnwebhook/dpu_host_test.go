// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package ovnwebhook

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	nadv1 "github.com/k8snetworkplumbingwg/network-attachment-definition-client/pkg/apis/k8s.cni.cncf.io/v1"
	nadlisters "github.com/k8snetworkplumbingwg/network-attachment-definition-client/pkg/client/listers/k8s.cni.cncf.io/v1"

	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	listers "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/cache"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/csrapprover"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/types"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/util"
)

// identityContext supplies the authenticated username that the API server would
// include in an admission request. This lets each test submit the same object
// change under different identities and exercise the webhook's caller checks.
func identityContext(username string) context.Context {
	return admission.NewContextWithRequest(context.Background(), admission.Request{
		AdmissionRequest: admissionv1.AdmissionRequest{UserInfo: authenticationv1.UserInfo{Username: username}},
	})
}

// TestDPUHostAddressProtectionAndModeChange covers ownership of the primary
// DPU-host address annotation. A host publishes the address on its own Node.
// Full-mode startup needs permission to remove a stale address on that Node,
// while publishing an address remains the DPU host's responsibility.
func TestDPUHostAddressProtectionAndModeChange(t *testing.T) {
	for _, tt := range []struct {
		name, user, old, new string
		allowed              bool
	}{
		{"host publishes address", types.DPUHostCertPrefix + ":node", "", "10.0.0.1/24", true},
		{"full mode removes stale address", csrapprover.NamePrefix + ":node", "10.0.0.1/24", "", true},
		{"full mode cannot publish host address", csrapprover.NamePrefix + ":node", "", "10.0.0.1/24", false},
		{"kubelet cannot publish host address", "system:node:node", "", "10.0.0.1/24", false},
		{"kubelet cannot remove host address", "system:node:node", "10.0.0.1/24", "", false},
		{"other host cannot remove address", types.DPUHostCertPrefix + ":other", "10.0.0.1/24", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			oldNode := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", Annotations: map[string]string{}}}
			newNode := oldNode.DeepCopy()
			if tt.old != "" {
				oldNode.Annotations[util.OVNNodePrimaryDPUHostAddr] = tt.old
			}
			if tt.new != "" {
				newNode.Annotations[util.OVNNodePrimaryDPUHostAddr] = tt.new
			}
			_, err := NewNodeAdmissionWebhook(listers.NewNodeLister(cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{})), false).ValidateUpdate(identityContext(tt.user), oldNode, newNode)
			if (err == nil) != tt.allowed {
				t.Fatalf("allowed=%v, want %v: %v", err == nil, tt.allowed, err)
			}
		})
	}
}

// TestDPUHostPrimaryMACLabel checks the exception that lets a DPU host publish
// its primary MAC on its own Node. The update must carry a canonical MAC and
// preserve unrelated labels. The test also checks that comparing the labels
// leaves the original Node intact.
func TestDPUHostPrimaryMACLabel(t *testing.T) {
	for _, tt := range []struct {
		name, user string
		value      *string
		unrelated  bool
		allowed    bool
	}{
		{"own host", types.DPUHostCertPrefix + ":host", ptr.To("02-00-00-00-00-01"), false, true},
		{"other host", types.DPUHostCertPrefix + ":other", ptr.To("02-00-00-00-00-01"), false, false},
		{"full mode", csrapprover.NamePrefix + ":host", ptr.To("02-00-00-00-00-01"), false, false},
		{"unrelated label", types.DPUHostCertPrefix + ":host", ptr.To("02-00-00-00-00-01"), true, false},
		{"invalid MAC", types.DPUHostCertPrefix + ":host", ptr.To("invalid"), false, false},
		{"empty MAC", types.DPUHostCertPrefix + ":host", ptr.To(""), false, false},
		{"removal", types.DPUHostCertPrefix + ":host", nil, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			oldNode := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "host", Labels: map[string]string{
				util.OvnNodeMacAddr: "02-00-00-00-00-02",
			}}}
			updated := oldNode.DeepCopy()
			if tt.value == nil {
				delete(updated.Labels, util.OvnNodeMacAddr)
			} else {
				updated.Labels[util.OvnNodeMacAddr] = *tt.value
			}
			if tt.unrelated {
				updated.Labels["example.test/unrelated"] = "value"
			}
			before := oldNode.DeepCopy()
			_, err := NewNodeAdmissionWebhook(listers.NewNodeLister(cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{})), false).ValidateUpdate(identityContext(tt.user), oldNode, updated)
			if (err == nil) != tt.allowed {
				t.Fatalf("allowed=%t want %t: %v", err == nil, tt.allowed, err)
			}
			if !reflect.DeepEqual(oldNode, before) {
				t.Fatal("validator modified the old node")
			}
		})
	}
}

// TestDPUHostNodeWrites exercises the Node updates needed by the host gateway,
// management port, and secondary-interface EgressIP controller. It also covers
// the limits of that permission, including Node creation, writes to the DPU's
// chassis annotation, and changes to the Node's spec or status.
func TestDPUHostNodeWrites(t *testing.T) {
	ctx := identityContext(types.DPUHostCertPrefix + ":host")
	validator := NewNodeAdmissionWebhook(listers.NewNodeLister(cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{})), true)
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "host"}, Spec: corev1.NodeSpec{ProviderID: "gce://node"}}
	if _, err := validator.ValidateCreate(ctx, node); err == nil {
		t.Fatal("accepted Node creation by a DPU host")
	}
	for _, tc := range []struct {
		name   string
		mutate func(*corev1.Node)
		allow  bool
	}{
		{"gateway and management port", func(n *corev1.Node) {
			n.Annotations = map[string]string{util.OVNNodeHostCIDRs: "cidrs", util.OvnNodeMasqCIDR: "masq",
				util.OvnNodeManagementPort: "port", util.OVNNodeSecondaryHostEgressIPs: "egress", util.OvnNodeZoneName: "host"}
		}, true},
		{"other zone", func(n *corev1.Node) { n.Annotations = map[string]string{util.OvnNodeZoneName: "other"} }, false},
		{"DPU chassis", func(n *corev1.Node) { n.Annotations = map[string]string{util.OvnNodeChassisID: "chassis"} }, false},
		{"node spec", func(n *corev1.Node) { n.Spec.Unschedulable = true }, false},
		{"node status", func(n *corev1.Node) { n.Status.Phase = corev1.NodeRunning }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			updated := node.DeepCopy()
			tc.mutate(updated)
			if _, err := validator.ValidateUpdate(ctx, node, updated); (err == nil) != tc.allow {
				t.Fatalf("want allowed=%v, got %v", tc.allow, err)
			}
		})
	}
}

// TestDPUHostPodWrites checks which parts of a Pod the host may update when it
// publishes connection details for the DPU. The Pod must already be scheduled
// on that host. Listing the certificate username as explicitly trusted must
// still preserve that scheduling check and the restrictions on writable fields.
func TestDPUHostPodWrites(t *testing.T) {
	ctx := identityContext(types.DPUHostCertPrefix + ":host")
	validator := NewPodAdmissionWebhook(nil, nil, nil, nil, types.DPUHostCertPrefix+":host")
	for _, tc := range []struct {
		name, node string
		mutate     func(*corev1.Pod)
		allow      bool
	}{
		{"connection details", "host", func(p *corev1.Pod) { p.Annotations[util.DPUConnectionDetailsAnnot] = "details" }, true},
		{"connection status", "host", func(p *corev1.Pod) { p.Annotations[util.DPUConnectionStatusAnnot] = "status" }, false},
		{"unrelated annotation", "host", func(p *corev1.Pod) { p.Annotations["example.org/key"] = "value" }, false},
		{"node name label", "host", func(p *corev1.Pod) { p.Labels = map[string]string{util.OvnPodNodeNameLabel: "host"} }, false},
		{"spec", "host", func(p *corev1.Pod) { p.Spec.HostNetwork = true }, false},
		{"status", "host", func(p *corev1.Pod) { p.Status.Phase = corev1.PodFailed }, false},
		{"other node", "other", func(p *corev1.Pod) { p.Annotations[util.DPUConnectionDetailsAnnot] = "details" }, false},
		{"other identity pod status", "other", func(p *corev1.Pod) { p.Status.Phase = corev1.PodFailed }, false},
		{"unscheduled pod", "", func(p *corev1.Pod) { p.Spec.NodeName = "host" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "identity", Namespace: "ovn-kubernetes", Annotations: map[string]string{}},
				Spec: corev1.PodSpec{NodeName: tc.node, ServiceAccountName: "ovn-identity"}}
			updated := pod.DeepCopy()
			tc.mutate(updated)
			if _, err := validator.ValidateUpdate(ctx, pod, updated); (err == nil) != tc.allow {
				t.Fatalf("want allowed=%v, got %v", tc.allow, err)
			}
		})
	}
}

// TestDPUHostDHCPAnnotations follows a secondary localnet attachment from its
// staged MAC through lease publication and lease clearing. Each update must
// agree with the Pod's selected attachment and the NAD in the webhook cache.
// The cases also check that updating one attachment preserves every field of
// entries written by other components, including fields unknown to the webhook.
func TestDPUHostDHCPAnnotations(t *testing.T) {
	const (
		dhcp    = `{"mac_address":"02:00:00:00:00:01","role":"secondary","ipam_mode":"dhcp"}`
		lease   = `{"mac_address":"02:00:00:00:00:01","ip_addresses":["192.0.2.5/24"],"gateway_ips":["192.0.2.1"],"role":"secondary","ipam_mode":"dhcp"}`
		managed = `"default":{"mac_address":"02:00:00:00:00:03","future":9007199254740993}`
	)
	// Wrap a raw entry in the network-keyed object stored in pod-networks.
	// Keeping the JSON text lets the cases below exercise duplicate keys and
	// large integers exactly as the webhook receives them.
	entry := func(key, value string) string { return fmt.Sprintf("{%q:%s}", key, value) }
	staged, leased := entry("ns/lan", dhcp), entry("ns/lan", lease)
	lister := splitNetworkLister(t)
	validator := NewPodAdmissionWebhook(nil, lister, func() bool { return true }, nil)
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "ns"}, Spec: corev1.PodSpec{NodeName: "host"}}
	// Use the same Multus selection on both Pod versions and vary the reported
	// pod-networks value. An empty string represents an absent annotation.
	// Include connection details because the host CNI can publish them in the
	// same update that stages the MAC.
	validate := func(t *testing.T, webhook *PodAdmission, pod *corev1.Pod, selected, old, newValue string, allow bool) {
		t.Helper()
		oldPod := pod.DeepCopy()
		oldPod.Annotations = map[string]string{nadv1.NetworkAttachmentAnnot: selected}
		if old != "" {
			oldPod.Annotations[types.OvnPodAnnotationName] = old
		}
		updated := oldPod.DeepCopy()
		if newValue == "" {
			delete(updated.Annotations, types.OvnPodAnnotationName)
		} else {
			updated.Annotations[types.OvnPodAnnotationName] = newValue
		}
		updated.Annotations[util.DPUConnectionDetailsAnnot] = `{"ns/lan":{"pfId":"0","vfId":"1"}}`
		if _, err := webhook.ValidateUpdate(identityContext(types.DPUHostCertPrefix+":host"), oldPod, updated); (err == nil) != allow {
			t.Fatalf("want allowed=%v, got %v", allow, err)
		}
	}
	t.Run("unsynced cache", func(t *testing.T) {
		validate(t, NewPodAdmissionWebhook(nil, lister, func() bool { return false }, nil), pod, "lan", "", staged, false)
	})
	t.Run("multi-network disabled", func(t *testing.T) {
		validate(t, NewPodAdmissionWebhook(nil, nil, nil, nil), pod, "lan", "", staged, false)
	})
	t.Run("host network", func(t *testing.T) {
		hostPod := pod.DeepCopy()
		hostPod.Spec.HostNetwork = true
		validate(t, validator, hostPod, "lan", "", staged, false)
	})
	for _, tc := range []struct {
		name, selected, old, new string
		allow                    bool
	}{
		{"stage MAC", "lan", "", staged, true},
		{"report lease", "lan", staged, leased, true},
		{"clear stale lease", "lan", leased, staged, true},
		{"indexed attachment", "lan@net1,lan@net2", "", entry("ns/lan/1", dhcp), true},
		{"nonexistent index", "lan", "", entry("ns/lan/1", dhcp), false},
		{"unselected attachment", "static", "", staged, false},
		{"missing NAD", "absent", "", entry("ns/absent", dhcp), false},
		{"controller localnet", "static", "", entry("ns/static", dhcp), false},
		{"controller layer2", "l2", "", entry("ns/l2", dhcp), false},
		{"conflicting IPAM", "invalid", "", entry("ns/invalid", dhcp), false},
		{"default network", "lan", "", entry("default", dhcp), false},
		{"managed entry", "lan", entry("ns/lan", `{"role":"secondary"}`), staged, false},
		{"preserve allocation", "lan", "{" + managed + "}", "{" + managed + "," + staged[1:], true},
		{"change unknown field", "lan", "{" + managed + "}", "{" + strings.Replace(managed, "993", "992", 1) + "," + staged[1:], false},
		{"delete allocation", "lan", "{" + managed + "}", staged, false},
		{"delete DHCP", "lan", staged, "{}", false},
		{"delete annotation", "lan", staged, "", false},
		{"empty map", "lan", "", "{}", false},
		{"null", "lan", "", "null", false},
		{"invalid JSON", "lan", "", "[", false},
		{"duplicate key", "lan", "", `{"ns/lan":{},` + staged[1:], false},
		{"controller tunnel ID", "lan", "", strings.Replace(staged, `"role"`, `"tunnel_id":3,"role"`, 1), false},
		{"invalid MAC", "lan", "", strings.Replace(staged, "02:00:00:00:00:01", "invalid", 1), false},
		{"null network selection", "[null]", "", staged, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			validate(t, validator, pod, tc.selected, tc.old, tc.new, tc.allow)
		})
	}
}

func splitNetworkLister(t *testing.T) nadlisters.NetworkAttachmentDefinitionLister {
	t.Helper()
	indexer := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	for _, n := range []struct{ name, topology, settings string }{
		{"lan", "localnet", `,"ipam":{"type":"dhcp"},"uplink":"physical"`},
		{"static", "localnet", `,"subnets":"10.0.0.0/24"`},
		{"invalid", "localnet", `,"subnets":"10.0.0.0/24","ipam":{"type":"dhcp"}`},
		{"l2", "layer2", `,"subnets":"10.0.0.0/24"`},
	} {
		nad := &nadv1.NetworkAttachmentDefinition{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: n.name},
			Spec: nadv1.NetworkAttachmentDefinitionSpec{Config: fmt.Sprintf(
				`{"name":%q,"type":"ovn-k8s-cni-overlay","netAttachDefName":%q,"topology":%q%s}`,
				n.name, "ns/"+n.name, n.topology, n.settings)}}
		if err := indexer.Add(nad); err != nil {
			t.Fatalf("add NAD fixture %s/%s: %v", nad.Namespace, nad.Name, err)
		}
	}
	return nadlisters.NewNetworkAttachmentDefinitionLister(indexer)
}
