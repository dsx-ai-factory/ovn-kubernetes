// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package csrapprover

import (
	"crypto/x509"
	"crypto/x509/pkix"
	"testing"

	certificatesv1 "k8s.io/api/certificates/v1"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/types"
)

// TestDPUHostCSRAcceptance covers the two credentials a node uses over its
// lifetime. Its kubelet can bootstrap a certificate for either OVN node mode.
// Once issued, the DPU-host certificate can renew for the same node and mode.
// The cases vary the authenticated requester and the requested certificate
// subject independently, as the approver sees both in a signing request.
func TestDPUHostCSRAcceptance(t *testing.T) {
	conditions, err := InitCSRAcceptanceConditions("")
	if err != nil {
		t.Fatalf("initialize built-in CSR acceptance conditions: %v", err)
	}
	byPrefix := map[string]CSRAcceptanceCondition{}
	for _, c := range conditions {
		byPrefix[c.CommonNamePrefix] = c
	}
	for _, tt := range []struct {
		name, prefix, username, node, org string
		groups                            []string
		allowed                           bool
	}{
		{"host bootstrap", types.DPUHostCertPrefix, "system:node:node", "node", types.DPUHostCertGroup, []string{"system:nodes", "system:authenticated"}, true},
		{"host renewal", types.DPUHostCertPrefix, types.DPUHostCertPrefix + ":node", "node", types.DPUHostCertGroup, []string{types.DPUHostCertGroup, "system:authenticated"}, true},
		{"full mode bootstrap", NamePrefix, "system:node:node", "node", types.OVNNodeCertGroup, []string{"system:nodes", "system:authenticated"}, true},
		{"full mode renewal", NamePrefix, NamePrefix + ":node", "node", types.OVNNodeCertGroup, []string{types.OVNNodeCertGroup, "system:authenticated"}, true},
		{"different node", types.DPUHostCertPrefix, types.DPUHostCertPrefix + ":node", "other", types.DPUHostCertGroup, []string{types.DPUHostCertGroup}, false},
		{"host cannot become full node", NamePrefix, types.DPUHostCertPrefix + ":node", "node", types.OVNNodeCertGroup, []string{types.DPUHostCertGroup}, false},
		{"wrong organization", types.DPUHostCertPrefix, "system:node:node", "node", types.OVNNodeCertGroup, []string{"system:nodes"}, false},
		{"DPU token cannot request host cert", types.DPUHostCertPrefix, "spiffe://example.test/dpu", "node", types.DPUHostCertGroup, []string{"ovn:dpu"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			condition, ok := byPrefix[tt.prefix]
			if !ok {
				t.Fatalf("missing built-in condition for %s", tt.prefix)
			}
			req := &certificatesv1.CertificateSigningRequest{Spec: certificatesv1.CertificateSigningRequestSpec{
				Username: tt.username, Groups: tt.groups, Usages: Usages.UnsortedList(),
			}}
			csr := &x509.CertificateRequest{Subject: pkix.Name{CommonName: tt.prefix + ":" + tt.node, Organization: []string{tt.org}}}
			err := condition.validateCSR(req, csr, Usages)
			if (err == nil) != tt.allowed {
				t.Fatalf("allowed=%v, want %v: %v", err == nil, tt.allowed, err)
			}
		})
	}
}
