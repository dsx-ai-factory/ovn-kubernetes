// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package util

import (
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

// OVNNodeDPUSerial records the attached DPU's serial number on its host Node.
// The value is a plain lowercase string, for example "mt2501602qvn".
const OVNNodeDPUSerial = "k8s.ovn.org/dpu-serial"

// NormalizeDPUSerial converts a hardware serial to the lowercase form used by
// DPU identities. Serials must be nonempty and contain only ASCII letters and digits.
func NormalizeDPUSerial(serial string) (string, error) {
	if serial == "" {
		return "", fmt.Errorf("DPU serial must not be empty")
	}
	for _, c := range serial {
		if !(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') && !(c >= '0' && c <= '9') {
			return "", fmt.Errorf("DPU serial %q must contain only ASCII letters and digits", serial)
		}
	}
	return strings.ToLower(serial), nil
}

// ParseNodeDPUSerial reads the Node's DPU serial annotation, requiring the
// canonical lowercase form so ownership checks can compare serials exactly.
// A missing annotation returns an error recognized by IsAnnotationNotSetError.
func ParseNodeDPUSerial(node *corev1.Node) (string, error) {
	serial, ok := node.Annotations[OVNNodeDPUSerial]
	if !ok {
		return "", newAnnotationNotSetError("%s annotation not found for node %q", OVNNodeDPUSerial, node.Name)
	}
	normalized, err := NormalizeDPUSerial(serial)
	if err != nil {
		return "", fmt.Errorf("invalid %s annotation on node %q: %w", OVNNodeDPUSerial, node.Name, err)
	}
	if serial != normalized {
		return "", fmt.Errorf("%s annotation on node %q must be lowercase", OVNNodeDPUSerial, node.Name)
	}
	return serial, nil
}
