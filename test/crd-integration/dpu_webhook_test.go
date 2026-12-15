// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package crdintegration

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/yaml"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/cmd/ovnkube-identity/webhook"
	uplinkv1alpha1 "github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/crd/uplink/v1alpha1"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/util"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const dpuGroup = "test:dpus"

// Install the chart's DPU RBAC, admission policies and webhook registrations.
// Keep the rendered paths and match conditions when pointing them at envtest.
func installDPUAdmission() {
	GinkgoHelper()
	chart := filepath.Join(crdDir(), "..", "..", "..")
	cmd := exec.Command("helm", "template", "test", chart,
		"--set", "tags.ovnkube-identity=true,tags.ovnkube-node-dpu-host=true,global.enableOvnKubeIdentity=true,global.enableUplink=true",
		"--set-string", "global.dpuWorkloadGroup="+dpuGroup,
		"--set-string", "global.namespace=default",
		"--set", "global.image.repository=example.test/ovn,global.image.tag=test,global.corednsClusterIP=10.96.0.10,k8sAPIServer=https://example.test:6443,podNetwork=10.128.0.0/14/23",
		"--show-only", "templates/rbac-ovnkube-node-dpu.yaml",
		"--show-only", "templates/rbac-ovnkube-node-dpu-host.yaml",
		"--show-only", "charts/ovnkube-identity/templates/uplinkstate-admission-policy.yaml",
		"--show-only", "charts/ovnkube-identity/templates/webhook.yaml")
	cmd.Stderr = os.Stderr
	rendered, err := cmd.Output()
	Expect(err).NotTo(HaveOccurred())

	decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(rendered), 4096)
	for {
		var doc runtime.RawExtension
		err := decoder.Decode(&doc)
		if err == io.EOF {
			break
		}
		Expect(err).NotTo(HaveOccurred())
		if len(doc.Raw) == 0 {
			continue
		}
		obj, _, err := clientgoscheme.Codecs.UniversalDeserializer().Decode(doc.Raw, nil, nil)
		Expect(err).NotTo(HaveOccurred())
		switch config := obj.(type) {
		case *admissionv1.ValidatingWebhookConfiguration:
			for i := range config.Webhooks {
				cc := &config.Webhooks[i].ClientConfig
				Expect(cc.URL).NotTo(BeNil())
				endpoint, err := url.Parse(*cc.URL)
				Expect(err).NotTo(HaveOccurred())
				endpoint.Host = net.JoinHostPort("localhost", strconv.Itoa(testEnv.WebhookInstallOptions.LocalServingPort))
				cc.URL = ptr.To(endpoint.String())
				cc.CABundle = testEnv.WebhookInstallOptions.LocalServingCAData
			}
		case *admissionv1.ValidatingAdmissionPolicy, *admissionv1.ValidatingAdmissionPolicyBinding,
			*rbacv1.ClusterRole, *rbacv1.ClusterRoleBinding, *rbacv1.Role, *rbacv1.RoleBinding:
		default:
			continue
		}
		resource := obj.(client.Object)
		Expect(k8sClient.Create(ctx, resource)).To(Succeed())
		DeferCleanup(func() error { return k8sClient.Delete(ctx, resource) })
	}
}

var _ = Describe("DPU webhook admission", func() {
	It("enforces serial ownership and fails closed on status patches, UplinkState and Lease writes", func() {
		host := &corev1.Node{ObjectMeta: metav1.ObjectMeta{
			Name: "dpu-admission-host", Annotations: map[string]string{util.OVNNodeDPUSerial: "sn1"},
		}}
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "dpu-admission-pod", Namespace: "default"},
			Spec:       corev1.PodSpec{NodeName: host.Name, Containers: []corev1.Container{{Name: "test", Image: "example.test/pod"}}},
		}
		newState := func() *uplinkv1alpha1.UplinkState {
			return &uplinkv1alpha1.UplinkState{
				ObjectMeta: metav1.ObjectMeta{Name: "blue." + host.Name},
				Spec:       uplinkv1alpha1.UplinkStateSpec{UplinkName: "blue", NodeName: host.Name},
			}
		}
		state := newState()
		for _, obj := range []client.Object{host, pod, state} {
			Expect(k8sClient.Create(ctx, obj)).To(Succeed())
			DeferCleanup(func() error { return client.IgnoreNotFound(k8sClient.Delete(ctx, obj)) })
		}

		options := testEnv.WebhookInstallOptions
		serverCtx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() {
			done <- webhook.Run(serverCtx, cfg, webhook.Config{
				DPUWorkloadGroup: dpuGroup, CertDir: options.LocalServingCertDir,
				Host: options.LocalServingHost, Port: options.LocalServingPort, ApplyTLSOptions: func(*tls.Config) {},
			})
		}()
		stop := sync.OnceFunc(func() {
			cancel()
			var err error
			Eventually(done, 10*time.Second).Should(Receive(&err))
			Expect(err).NotTo(HaveOccurred())
		})
		DeferCleanup(stop)
		installDPUAdmission()

		dpu := func(serial string) client.Client {
			config := rest.CopyConfig(cfg)
			config.Impersonate = rest.ImpersonationConfig{
				UserName: "dpu-workload", Groups: []string{dpuGroup},
				Extra: map[string][]string{util.OVNNodeDPUSerial: {serial}},
			}
			c, err := client.New(config, client.Options{Scheme: k8sClient.Scheme()})
			Expect(err).NotTo(HaveOccurred())
			return c
		}
		owner, peer := dpu("sn1"), dpu("sn2")
		newLease := func() *coordinationv1.Lease {
			return &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: "ovn-dpu-" + host.Name, Namespace: "default"}}
		}
		renewLease := func(c client.Client) error {
			lease := newLease()
			if err := c.Get(ctx, client.ObjectKeyFromObject(lease), lease); err != nil {
				return err
			}
			now := metav1.NowMicro()
			lease.Spec.RenewTime = &now
			return c.Update(ctx, lease)
		}
		By("requiring the bound DPU to create the host's heartbeat")
		denied := MatchError(ContainSubstring(`is not bound to node "` + host.Name + `"`))
		Eventually(func() error { return client.NewDryRunClient(peer).Create(ctx, newLease()) }, 15*time.Second).Should(denied)
		Expect(peer.Create(ctx, newLease())).To(denied)
		Expect(owner.Create(ctx, newLease())).To(Succeed())
		DeferCleanup(func() error { return client.IgnoreNotFound(k8sClient.Delete(ctx, newLease())) })
		otherLease := newLease()
		otherLease.Name = "unrelated"
		Expect(owner.Create(ctx, otherLease)).To(MatchError(ContainSubstring("expected DPU health Lease name")))
		patch := func(body string) client.Patch { return client.RawPatch(types.MergePatchType, []byte(body)) }
		annotationPatch := func(key, value string) client.Patch {
			return patch(fmt.Sprintf(`{"metadata":{"annotations":{%q:%q}}}`, key, value))
		}
		const chassisID = "3f287762-940c-4a38-88c3-e08e458278ef"
		const connectionStatus = `{"default":{"Status":"Ready"}}`
		writes := []struct {
			name, route string
			write       func(client.Client) error
		}{
			{"patch nodes/status", "node", func(c client.Client) error {
				return c.Status().Patch(ctx, host.DeepCopy(), annotationPatch(util.OvnNodeChassisID, chassisID))
			}},
			{"patch pods/status", "pod", func(c client.Client) error {
				return c.Status().Patch(ctx, pod.DeepCopy(), annotationPatch(util.DPUConnectionStatusAnnot, connectionStatus))
			}},
			{"update UplinkState", "uplinkstate", func(c client.Client) error {
				return c.Patch(ctx, state.DeepCopy(), patch(`{"status":{"hostInterfaceName":"br-blue"}}`))
			}},
			{"renew Lease", "lease", renewLease},
			{"delete UplinkState", "uplinkstate", func(c client.Client) error {
				return c.Delete(ctx, state)
			}},
		}

		for _, tc := range writes {
			By(tc.name + " with a mismatched serial")
			// Admission registration and RBAC propagate asynchronously. A dry run
			// can probe even DELETE without losing the fixture during propagation.
			Eventually(func() error { return tc.write(client.NewDryRunClient(peer)) }, 15*time.Second).Should(denied)
			Expect(tc.write(peer)).To(denied)
			By(tc.name + " with the bound serial")
			Expect(tc.write(owner)).To(Succeed())
		}
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(host), host)).To(Succeed())
		Expect(host.Annotations).To(HaveKeyWithValue(util.OvnNodeChassisID, chassisID))
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(pod), pod)).To(Succeed())
		Expect(pod.Annotations).To(HaveKeyWithValue(util.DPUConnectionStatusAnnot, connectionStatus))
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, client.ObjectKeyFromObject(state), newState()))).To(BeTrue())

		By("rejecting the same bound caller while the webhook is unavailable")
		Expect(owner.Create(ctx, newState())).To(Succeed())
		stop()
		expectUnavailable := func(route string, err error) {
			GinkgoHelper()
			Expect(apierrors.IsInternalError(err)).To(BeTrue(), "%v", err)
			Expect(err).To(MatchError(ContainSubstring(`failed calling webhook "dpu-` + route + `.ovnkube-identity.k8s.io"`)))
		}
		for _, tc := range writes {
			expectUnavailable(tc.route, tc.write(owner))
		}
		// Writes that change only status must also reach the DPU endpoint,
		// even though none of the protected annotations changed.
		statusOnly := patch(`{"status":{"phase":"Running"}}`)
		expectUnavailable("node", owner.Status().Patch(ctx, host.DeepCopy(), statusOnly))
		expectUnavailable("pod", owner.Status().Patch(ctx, pod.DeepCopy(), statusOnly))
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(state), newState())).To(Succeed())

		Expect(k8sClient.Delete(ctx, newLease())).To(Succeed())
		expectUnavailable("lease", owner.Create(ctx, newLease()))

		By("enforcing host Lease ownership even while the DPU webhook is down")
		hostClient := func(username string) client.Client {
			hostCfg := rest.CopyConfig(cfg)
			hostCfg.Impersonate = rest.ImpersonationConfig{
				UserName: username, Groups: []string{"system:ovn-node-dpu-hosts"},
			}
			c, err := client.New(hostCfg, client.Options{Scheme: k8sClient.Scheme()})
			Expect(err).NotTo(HaveOccurred())
			return c
		}
		hostUser := "system:ovn-node-dpu-host:" + host.Name
		hostOwner, hostPeer := hostClient(hostUser), hostClient(hostUser+"-peer")
		hostDenied := MatchError(ContainSubstring("DPU hosts may only write their own health Lease"))
		Eventually(func() error { return client.NewDryRunClient(hostPeer).Create(ctx, newLease()) }, 15*time.Second).Should(hostDenied)
		Expect(hostPeer.Create(ctx, newLease())).To(hostDenied)
		Expect(hostClient("system:ovn-node:"+host.Name).Create(ctx, newLease())).To(hostDenied)
		Expect(hostOwner.Create(ctx, otherLease)).To(hostDenied)
		Expect(hostOwner.Create(ctx, newLease())).To(Succeed())
		Expect(renewLease(hostPeer)).To(hostDenied)
		Expect(renewLease(hostOwner)).To(Succeed())
	})
})
