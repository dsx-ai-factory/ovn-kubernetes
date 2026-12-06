// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package ovnwebhook

import (
	"context"
	"fmt"
	"slices"
	"strings"

	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/util"
)

// DPUAdmission authorizes requests routed to the dedicated DPU webhooks.
// The API server derives the group and serial from the authenticated workload.
type DPUAdmission struct {
	Group string
	Nodes coreclient.NodeInterface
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

func (d DPUAdmission) checkHost(ctx context.Context, user authenticationv1.UserInfo, nodeName string) error {
	if nodeName == "" {
		return fmt.Errorf("DPU user %q requires an assigned host", user.Username)
	}
	// A fresh API read observes binding removal or replacement even when the
	// Node informer used for subnet validation has not processed it yet.
	node, err := d.Nodes.Get(ctx, nodeName, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("reading DPU binding on node %q: %w", nodeName, err)
	}
	return d.checkBinding(user, node)
}
