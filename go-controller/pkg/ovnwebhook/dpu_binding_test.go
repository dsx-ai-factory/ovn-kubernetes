// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package ovnwebhook

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/sets"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	corelisters "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/cache"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	uplinkv1alpha1 "github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/crd/uplink/v1alpha1"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/types"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/util"
)

const workloadGroup = "example:dpu, agents"

func workloadContext(username, group string, serials ...string) context.Context {
	return admission.NewContextWithRequest(context.Background(), admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
		UserInfo: authenticationv1.UserInfo{Username: username, Groups: []string{"system:authenticated", group},
			Extra: map[string]authenticationv1.ExtraValue{util.OVNNodeDPUSerial: serials}},
	}})
}

func boundHost(name, serial string) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Annotations: map[string]string{util.OVNNodeDPUSerial: serial}}}
}

func TestDPUNodeBinding(t *testing.T) {
	node := boundHost("host", "sn1")
	validator := NewNodeAdmissionWebhook(corelisters.NewNodeLister(cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{})), false, "workload")
	validator.DPU = &DPUAdmission{Group: workloadGroup}
	owner := workloadContext("workload", workloadGroup, "sn1")
	if _, err := validator.ValidateCreate(owner, &corev1.Node{}); err == nil {
		t.Fatal("allowed Node creation")
	}
	for _, tc := range []struct {
		name  string
		ctx   context.Context
		allow bool
	}{
		{"owner", owner, true},
		{"other DPU", workloadContext("peer", workloadGroup, "sn2"), false},
		{"partial group", workloadContext("workload", "example:dpu", "sn1"), false},
		{"missing group", workloadContext("workload", "", "sn1"), false},
		{"missing claim", workloadContext("workload", workloadGroup), false},
		{"empty claim", workloadContext("workload", workloadGroup, ""), false},
		{"ambiguous claim", workloadContext("workload", workloadGroup, "sn1", "sn1"), false},
		{"noncanonical claim", workloadContext("workload", workloadGroup, "SN1"), false},
		{"kubelet overlap", workloadContext("system:node:host", workloadGroup, "sn1"), false},
		{"full-mode overlap", workloadContext("system:ovn-node:host", workloadGroup, "sn1"), false},
		{"DPU-host overlap", workloadContext("system:ovn-node-dpu-host:host", workloadGroup, "sn1"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			updated := node.DeepCopy()
			updated.Annotations[util.OvnNodeChassisID] = "chassis"
			if _, err := validator.ValidateUpdate(tc.ctx, node, updated); (err == nil) != tc.allow {
				t.Fatalf("allowed=%v, want %v: %v", err == nil, tc.allow, err)
			}
		})
	}
	for _, tc := range []struct {
		name   string
		change func(*corev1.Node)
	}{
		{"binding", func(n *corev1.Node) { n.Annotations[util.OVNNodeDPUSerial] = "sn2" }},
		{"binding removal", func(n *corev1.Node) { delete(n.Annotations, util.OVNNodeDPUSerial) }},
		{"host annotation", func(n *corev1.Node) { n.Annotations[util.OVNNodeHostCIDRs] = "cidrs" }},
		{"metadata", func(n *corev1.Node) { n.Labels = map[string]string{"app": "other"} }},
		{"spec", func(n *corev1.Node) { n.Spec.Unschedulable = true }},
		{"status", func(n *corev1.Node) { n.Status.Phase = corev1.NodeRunning }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			updated := node.DeepCopy()
			tc.change(updated)
			if _, err := validator.ValidateUpdate(owner, node, updated); err == nil {
				t.Fatal("allowed restricted Node update")
			}
		})
	}
	for _, stored := range []string{"sn2", "", "SN1"} {
		old := boundHost("host", stored)
		if _, err := validator.ValidateUpdate(owner, old, node); err == nil {
			t.Fatalf("accepted proposed binding over stored serial %q", stored)
		}
	}
}

// Both identities belong to the same group. Replacing or deleting the host
// Node must change who can act on existing Pods and UplinkStates immediately.
func TestDPUScheduledPodAndUplinkBinding(t *testing.T) {
	ctx := context.Background()
	host := boundHost("host", "sn1")
	nodes := k8sfake.NewClientset(host, boundHost("peer", "sn2")).CoreV1().Nodes()
	binding := &DPUAdmission{Group: workloadGroup, Nodes: nodes}
	pods := NewPodAdmissionWebhook(nil, nil, nil, nil, "dpu1", "dpu2")
	pods.DPU = binding
	states := &UplinkStateAdmission{DPU: binding}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "identity", Namespace: "ovn-kubernetes"},
		Spec: corev1.PodSpec{NodeName: host.Name, ServiceAccountName: "ovn-identity"}}
	updatedPod := pod.DeepCopy()
	updatedPod.Annotations = map[string]string{util.DPUConnectionStatusAnnot: "ready"}
	updatedPod.Labels = map[string]string{util.OvnPodNodeNameLabel: host.Name}
	state := &uplinkv1alpha1.UplinkState{ObjectMeta: metav1.ObjectMeta{Name: "blue.host"},
		Spec: uplinkv1alpha1.UplinkStateSpec{UplinkName: "blue", NodeName: host.Name}}
	updatedState := state.DeepCopy()
	updatedState.Status.HostInterfaceName = "eth0"
	first := workloadContext("dpu1", workloadGroup, "sn1")
	second := workloadContext("dpu2", workloadGroup, "sn2")
	check := func(user context.Context, allow bool) {
		t.Helper()
		for _, op := range []struct {
			name string
			run  func() (admission.Warnings, error)
		}{
			{"Pod update", func() (admission.Warnings, error) { return pods.ValidateUpdate(user, pod, updatedPod) }},
			{"Pod no-op", func() (admission.Warnings, error) { return pods.ValidateUpdate(user, pod, pod) }},
			{"UplinkState create", func() (admission.Warnings, error) { return states.ValidateCreate(user, state) }},
			{"UplinkState update", func() (admission.Warnings, error) { return states.ValidateUpdate(user, state, updatedState) }},
			{"UplinkState delete", func() (admission.Warnings, error) { return states.ValidateDelete(user, state) }},
		} {
			if _, err := op.run(); (err == nil) != allow {
				t.Fatalf("%s: allowed=%v, want %v: %v", op.name, err == nil, allow, err)
			}
		}
	}
	check(first, true)
	check(second, false)
	check(workloadContext("dpu1", workloadGroup), false)
	check(workloadContext("dpu1", "other", "sn1"), false)
	if _, err := pods.ValidateCreate(first, pod); err == nil {
		t.Fatal("allowed Pod creation")
	}
	changedOwner := state.DeepCopy()
	changedOwner.Spec.NodeName = "peer"
	if _, err := states.ValidateUpdate(second, state, changedOwner); err == nil {
		t.Fatal("accepted changed UplinkState owner")
	}
	if _, err := states.ValidateCreate(second, changedOwner); err == nil {
		t.Fatal("accepted noncanonical UplinkState name")
	}
	finalized := state.DeepCopy()
	finalized.Finalizers = []string{"example.test/retain"}
	if _, err := states.ValidateCreate(first, finalized); err == nil {
		t.Fatal("accepted UplinkState finalizer")
	}

	host.Annotations[util.OVNNodeDPUSerial] = "sn3"
	if _, err := nodes.Update(ctx, host, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("rotate DPU serial on Node %q: %v", host.Name, err)
	}
	check(first, false)
	rotated := workloadContext("dpu3", workloadGroup, "sn3")
	check(rotated, true)
	if err := nodes.Delete(ctx, host.Name, metav1.DeleteOptions{}); err != nil {
		t.Fatalf("delete Node %q: %v", host.Name, err)
	}
	check(rotated, false)
	if _, err := nodes.Create(ctx, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: host.Name}}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("recreate Node %q without a DPU binding: %v", host.Name, err)
	}
	check(rotated, false)
}

func TestDPUPodFieldOwnership(t *testing.T) {
	node := boundHost("host", "sn1")
	validator := NewPodAdmissionWebhook(nil, nil, nil, []PodAdmissionConditionOption{{
		CommonNamePrefix: "external", AllowedPodAnnotationKeys: sets.New("example.test/network"),
	}}, "dpu1")
	validator.DPU = &DPUAdmission{Group: workloadGroup, Nodes: k8sfake.NewClientset(node).CoreV1().Nodes()}
	owner := workloadContext("dpu1", workloadGroup, "sn1")
	for _, tc := range []struct {
		name, before string
		change       func(*corev1.Pod)
	}{
		{"unscheduled", "", func(p *corev1.Pod) { p.Spec.NodeName = "host" }},
		{"reassigned", "host", func(p *corev1.Pod) { p.Spec.NodeName = "other" }},
		{"host details", "host", func(p *corev1.Pod) { p.Annotations[util.DPUConnectionDetailsAnnot] = "details" }},
		{"Pod status", "host", func(p *corev1.Pod) { p.Status.Phase = corev1.PodFailed }},
		{"wrong label", "host", func(p *corev1.Pod) { p.Labels = map[string]string{util.OvnPodNodeNameLabel: "peer"} }},
		{"unrelated field", "host", func(p *corev1.Pod) { p.Spec.HostNetwork = true }},
		{"null networks", "host", func(p *corev1.Pod) { p.Annotations[types.OvnPodAnnotationName] = "null" }},
		{"unknown secondary network", "host", func(p *corev1.Pod) { p.Annotations[types.OvnPodAnnotationName] = `{"ns/net":{}}` }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Annotations: map[string]string{}}, Spec: corev1.PodSpec{NodeName: tc.before}}
			updated := pod.DeepCopy()
			tc.change(updated)
			if _, err := validator.ValidateUpdate(owner, pod, updated); err == nil {
				t.Fatal("allowed restricted Pod update")
			}
		})
	}
	pod := &corev1.Pod{Spec: corev1.PodSpec{NodeName: "host"}}
	updated := pod.DeepCopy()
	matchedOwner := workloadContext("external:host", workloadGroup, "sn1")
	updated.Annotations = map[string]string{"example.test/network": "ready"}
	_, err := validator.ValidateUpdate(matchedOwner, pod, updated)
	require.NoError(t, err)
	_, err = validator.ValidateUpdate(owner, pod, updated)
	require.ErrorContains(t, err, "example.test/network")
	_, err = validator.ValidateUpdate(workloadContext("external:host", workloadGroup, "sn2"), pod, updated)
	require.ErrorContains(t, err, "is not bound")

	updated.Annotations = map[string]string{util.DPUConnectionStatusAnnot: "ready"}
	if _, err := validator.ValidateUpdate(matchedOwner, pod, updated); err == nil {
		t.Fatal("DPU bypassed external annotation restrictions")
	}
	if _, err := validator.ValidateUpdate(workloadContext("external:peer", workloadGroup, "sn1"), pod, pod); err == nil {
		t.Fatal("DPU bypassed external node restriction")
	}
}

func TestDPUPodNetworkOwnership(t *testing.T) {
	const (
		ipv4Subnets    = `{"default":"192.0.2.0/24"}`
		ipv6Subnets    = `{"default":"2001:db8:1::/64"}`
		dualSubnets    = `{"default":["192.0.2.0/24","2001:db8:1::/64"]}`
		ipv4           = "192.0.2.5/24"
		ipv6           = "2001:db8:1::5/64"
		outsideIPv4    = "198.51.100.5/24"
		outsideIPv6    = "2001:db8:2::5/64"
		hostAndCluster = `"ns/lan":{"ipam_mode":"dhcp","future":7},"ns/l2":{"tunnel_id":2}`
	)
	allocation := func(ips ...string) string {
		return `"default":{"mac_address":"02:00:00:00:00:01","ip_addresses":["` + strings.Join(ips, `","`) + `"]}`
	}
	nads := splitNetworkLister(t)
	owner := workloadContext("dpu1", workloadGroup, "sn1")
	old := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Annotations: map[string]string{
		types.OvnPodAnnotationName: "{" + hostAndCluster + "}",
	}}, Spec: corev1.PodSpec{NodeName: "host"}}
	// The informer still has the previous binding and the subnets containing outsideIPv4 and outsideIPv6.
	cachedNode := boundHost(old.Spec.NodeName, "oldserial")
	cachedNode.Annotations[types.NodeSubnetsAnnotation] = `{"default":["198.51.100.0/24","2001:db8:2::/64"]}`
	indexer := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{})
	require.NoError(t, indexer.Add(cachedNode))
	nodeLister := corelisters.NewNodeLister(indexer)
	for _, tc := range []struct {
		name, subnets, entries, wantError string
	}{
		{"allocate default network", ipv4Subnets, hostAndCluster + "," + allocation(ipv4), ""},
		{"outside host subnet", ipv4Subnets, hostAndCluster + "," + allocation(outsideIPv4), outsideIPv4 + " does not belong"},
		{"IPv6 allocation", ipv6Subnets, hostAndCluster + "," + allocation(ipv6), ""},
		{"IPv6 outside host subnet", ipv6Subnets, hostAndCluster + "," + allocation(outsideIPv6), outsideIPv6 + " does not belong"},
		{"dual-stack allocation", dualSubnets, hostAndCluster + "," + allocation(ipv4, ipv6), ""},
		{"dual-stack IPv4 outside host subnet", dualSubnets, hostAndCluster + "," + allocation(outsideIPv4, ipv6), outsideIPv4 + " does not belong"},
		{"dual-stack IPv6 outside host subnet", dualSubnets, hostAndCluster + "," + allocation(ipv4, outsideIPv6), outsideIPv6 + " does not belong"},
		{"change unknown host DHCP field", ipv4Subnets, strings.ReplaceAll(hostAndCluster, "7", "8"), "owned by the DPU host"},
		{"change layer2 allocation", ipv4Subnets, strings.ReplaceAll(hostAndCluster, "2}", "3}"), "allocated by cluster manager"},
		{"remove managed entries", ipv4Subnets, allocation(ipv4), "is not allowed to set " + types.OvnPodAnnotationName},
		{"duplicate network key", ipv4Subnets, hostAndCluster + "," + hostAndCluster, "duplicate field"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := boundHost(old.Spec.NodeName, "sn1")
			node.Annotations[types.NodeSubnetsAnnotation] = tc.subnets
			client := k8sfake.NewClientset(node)
			validator := NewPodAdmissionWebhook(nodeLister, nads, func() bool { return true }, nil)
			validator.DPU = &DPUAdmission{Group: workloadGroup, Nodes: client.CoreV1().Nodes()}
			updated := old.DeepCopy()
			updated.Annotations[types.OvnPodAnnotationName] = "{" + tc.entries + "}"
			_, err := validator.ValidateUpdate(owner, old, updated)
			require.Len(t, client.Actions(), 1, "admission should read the bound Node once")
			if tc.wantError == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantError)
			}
		})
	}
}
