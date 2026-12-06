// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package ovnwebhook

import (
	"strings"

	authenticationv1 "k8s.io/api/authentication/v1"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/types"
)

type nodeIdentity string

const (
	fullNodeIdentity nodeIdentity = "ovnkube-node"
	dpuHostIdentity  nodeIdentity = "ovnkube-node-dpu-host"
	dpuIdentity      nodeIdentity = "ovnkube-node-dpu"
)

// nodeCertificateIdentity extracts the certificate identity and node name from the
// authenticated username. The two certificate prefixes both start with
// "system:ovn-node", so the match includes the colon before the node name.
// Callers use the identity to choose the admission rules and the name to check
// which node the request is allowed to act for.
func nodeCertificateIdentity(username string) (nodeIdentity, string) {
	if name, ok := strings.CutPrefix(username, types.OVNNodeCertPrefix+":"); ok {
		return fullNodeIdentity, name
	}
	if name, ok := strings.CutPrefix(username, types.DPUHostCertPrefix+":"); ok {
		return dpuHostIdentity, name
	}
	return "", ""
}

// checkNodeIdentity matches the username against the full-node and DPU-host certificate
// prefixes first, then the configured Pod admission prefixes. It returns the node name
// together with either the built-in identity or the first matching admission condition.
// If no prefix matches, all three results have their zero values.
func checkNodeIdentity(podAdmissions []PodAdmissionConditionOption, user authenticationv1.UserInfo) (nodeIdentity, *PodAdmissionConditionOption, string) {
	if identity, name := nodeCertificateIdentity(user.Username); identity != "" {
		return identity, nil, name
	}
	for i, condition := range podAdmissions {
		if name, ok := strings.CutPrefix(user.Username, condition.CommonNamePrefix+":"); ok {
			return "", &podAdmissions[i], name
		}
	}
	return "", nil, ""
}
