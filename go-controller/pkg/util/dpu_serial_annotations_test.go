// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package util

import (
	"testing"

	"github.com/stretchr/testify/require"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestNormalizeDPUSerial(t *testing.T) {
	for _, tt := range []struct {
		name, serial, want string
	}{
		{"lowercase", "mt2501602qvn", "mt2501602qvn"},
		{"uppercase hardware serial", "MT2501602QVN", "mt2501602qvn"},
		{"empty", "", ""},
		{"whitespace", " mt2501602qvn ", ""},
		{"path separator", "mt2501602qvn/other", ""},
		{"non-ASCII", "mt2501602qv\u212a", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			serial, err := NormalizeDPUSerial(tt.serial)
			if tt.want == "" {
				require.Errorf(t, err, "reject hardware serial %q", tt.serial)
			} else {
				require.NoErrorf(t, err, "normalize hardware serial %q", tt.serial)
			}
			require.Equalf(t, tt.want, serial, "normalized serial for %q", tt.serial)
		})
	}
}

func TestParseNodeDPUSerial(t *testing.T) {
	for _, tt := range []struct {
		name        string
		annotations map[string]string
		want        string
	}{
		{"valid", map[string]string{OVNNodeDPUSerial: "mt2501602qvn"}, "mt2501602qvn"},
		{"missing", nil, ""},
		{"empty", map[string]string{OVNNodeDPUSerial: ""}, ""},
		{"uppercase", map[string]string{OVNNodeDPUSerial: "MT2501602QVN"}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{
				Name: "worker-a", Annotations: tt.annotations,
			}}
			serial, err := ParseNodeDPUSerial(node)
			if tt.want == "" {
				require.Error(t, err, "reject a missing or invalid Node serial annotation")
			} else {
				require.NoError(t, err, "parse the Node serial annotation")
			}
			require.Equal(t, tt.want, serial, "serial read from the Node annotation")
			require.Equal(t, tt.annotations == nil, IsAnnotationNotSetError(err), "only an absent annotation should report an unset serial")
		})
	}
}
