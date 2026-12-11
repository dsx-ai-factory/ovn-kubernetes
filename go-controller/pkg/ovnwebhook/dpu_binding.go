// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package ovnwebhook

import (
	"context"
	"fmt"
	"slices"
	"strings"

	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/node/dpulease"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/util"
)

// DPUAdmission authorizes requests routed to the dedicated DPU webhooks.
// The API server derives the group and serial from the authenticated workload.
type DPUAdmission struct {
	Group string
	Nodes coreclient.NodeInterface
}

// AdmitLease authorizes health Lease writes using the API request name. The
// heartbeat reader identifies the host by this key, independent of the Lease spec.
func (d DPUAdmission) AdmitLease(ctx context.Context, req admission.Request) admission.Response {
	if req.Operation != admissionv1.Create && req.Operation != admissionv1.Update {
		return admission.Denied("DPU workloads may only create or update health Leases")
	}
	nodeName, ok := strings.CutPrefix(req.Name, dpulease.NamePrefix)
	if !ok || nodeName == "" {
		return admission.Denied(fmt.Sprintf("expected DPU health Lease name %s<host-node-name>", dpulease.NamePrefix))
	}
	if _, err := d.getBoundHost(ctx, req.UserInfo, nodeName); err != nil {
		return admission.Denied(err.Error())
	}
	return admission.Allowed("")
}

func (d DPUAdmission) checkBinding(user authenticationv1.UserInfo, node *corev1.Node) error {
	if d.Group == "" || !slices.Contains(user.Groups, d.Group) {
		return fmt.Errorf("user %q is outside the configured DPU workload group", user.Username)
	}
	if id, _ := nodeCertificateIdentity(user.Username); id != "" || strings.HasPrefix(user.Username, "system:node:") {
		return fmt.Errorf("node credential %q cannot act as a DPU workload", user.Username)
	}
	serials := user.Extra[util.OVNNodeDPUSerial]
	if len(serials) != 1 {
		return fmt.Errorf("DPU user %q must have exactly one %s extra value", user.Username, util.OVNNodeDPUSerial)
	}
	// Parsing the stored binding requires canonical lowercase ASCII. Compare
	// the authenticated value literally so a malformed claim cannot match.
	serial, err := util.ParseNodeDPUSerial(node)
	if err != nil {
		return err
	}
	if serials[0] != serial {
		return fmt.Errorf("DPU user %q is not bound to node %q", user.Username, node.Name)
	}
	return nil
}

func (d DPUAdmission) getBoundHost(ctx context.Context, user authenticationv1.UserInfo, nodeName string) (*corev1.Node, error) {
	if nodeName == "" {
		return nil, fmt.Errorf("DPU user %q requires an assigned host", user.Username)
	}
	// Read from the API server so informer lag cannot hide binding removal or replacement.
	node, err := d.Nodes.Get(ctx, nodeName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("reading DPU binding on node %q: %w", nodeName, err)
	}
	if err := d.checkBinding(user, node); err != nil {
		return nil, err
	}
	return node, nil
}
