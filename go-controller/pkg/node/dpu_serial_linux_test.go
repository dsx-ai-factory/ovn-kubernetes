// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package node

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// A read-only VPD resource with one SN keyword containing a 12-byte serial.
const testDPUReadOnlyVPD = "\x90\x0f\x00SN\x0cMT2501602QVN"

func TestParsePCIVPDSerial(t *testing.T) {
	for _, tt := range []struct {
		name, vpd, want, wantErr string
	}{
		{"serial", "\x82\x03\x00DPU" + testDPUReadOnlyVPD + "\x78", "mt2501602qvn", ""},
		{"padded serial", "\x90\x11\x00SN\x0eMT2501602QVN \x00\x78", "mt2501602qvn", ""},
		{"writable serial only", "\x91\x0f\x00SN\x0cMT2501602QVN\x78", "", "missing read-only serial"},
		{"duplicate serial", testDPUReadOnlyVPD + testDPUReadOnlyVPD + "\x78", "", "multiple read-only serial numbers"},
		{"truncated resource header", "\x90\x0f", "", "truncated VPD resource header"},
		{"truncated resource", "\x90\x0f\x00SN", "", "truncated VPD resource"},
		{"truncated keyword header", "\x90\x02\x00SN\x78", "", "truncated VPD keyword header"},
		{"truncated keyword value", "\x90\x04\x00SN\x0cM\x78", "", "truncated VPD keyword"},
		{"invalid serial", "\x90\x04\x00SN\x01/\x78", "", "must contain only ASCII"},
		{"missing end tag", testDPUReadOnlyVPD, "", "missing VPD end tag"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			serial, err := parsePCIVPDSerial([]byte(tt.vpd))
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tt.want, serial)
		})
	}
}

func TestDiscoverDPUHostSerial(t *testing.T) {
	for _, useVF := range []bool{false, true} {
		name := "PF"
		if useVF {
			name = "VF"
		}
		t.Run(name, func(t *testing.T) {
			sysfs := t.TempDir()
			pf := filepath.Join(sysfs, "bus/pci/devices/0006:03:00.0")
			require.NoError(t, os.MkdirAll(pf, 0755), "create PF directory")
			require.NoError(t, os.WriteFile(filepath.Join(pf, "vpd"), []byte(testDPUReadOnlyVPD+"\x78"), 0600), "write PF VPD")
			device := pf
			if useVF {
				device = filepath.Join(sysfs, "bus/pci/devices/0006:03:00.2")
				require.NoError(t, os.MkdirAll(device, 0755), "create VF directory")
				require.NoError(t, os.Symlink(pf, filepath.Join(device, "physfn")), "link VF physfn to parent PF")
			}
			netSysDir := filepath.Join(sysfs, "class/net")
			require.NoError(t, os.MkdirAll(filepath.Join(netSysDir, "en0"), 0755), "create en0 directory")
			require.NoError(t, os.Symlink(device, filepath.Join(netSysDir, "en0/device")), "link en0 to its PCI device")

			serial, err := discoverDPUHostSerial("en0", netSysDir)
			require.NoError(t, err, "discover the DPU serial for en0")
			require.Equal(t, "mt2501602qvn", serial, "en0 should use the serial from the PF VPD")

			require.NoError(t, os.Remove(filepath.Join(pf, "vpd")), "remove PF VPD")
			_, err = discoverDPUHostSerial("en0", netSysDir)
			require.ErrorContains(t, err, "failed to read PCI VPD", "serial discovery must fail when the PF VPD is missing")
			if useVF {
				// A dangling physfn link still identifies a VF. Its own VPD
				// cannot stand in for the missing parent device's serial.
				require.NoError(t, os.Remove(pf), "remove parent PF to leave a dangling physfn link")
				require.NoError(t, os.WriteFile(filepath.Join(device, "vpd"), []byte(testDPUReadOnlyVPD+"\x78"), 0600), "write VF VPD")
				_, err = discoverDPUHostSerial("en0", netSysDir)
				require.ErrorContains(t, err, "failed to read PCI VPD", "serial discovery must reject the VF's VPD when its parent PF is missing")
			}
		})
	}
}
