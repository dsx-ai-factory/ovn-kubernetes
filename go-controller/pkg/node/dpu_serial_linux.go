// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package node

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/util"
)

const (
	pciVPDLargeResource     = 0x80
	pciVPDReadOnlyResource  = 0x90
	pciVPDEndTag            = 0x78
	pciVPDSmallLengthMask   = 0x07
	pciVPDLargeHeaderSize   = 3
	pciVPDKeywordHeaderSize = 3
	pciVPDSerialNumberField = "SN"
)

// discoverDPUHostSerial reads the serial of the PCI device backing the selected
// host gateway interface. netSysDir is /sys/class/net in production.
func discoverDPUHostSerial(netdev, netSysDir string) (string, error) {
	if netdev == "" || netdev == "." || netdev == ".." || filepath.Base(netdev) != netdev {
		return "", fmt.Errorf("invalid DPU host gateway interface %q", netdev)
	}
	device, err := filepath.EvalSymlinks(filepath.Join(netSysDir, netdev, "device"))
	if err != nil {
		return "", fmt.Errorf("failed to resolve PCI device for DPU host interface %q: %w", netdev, err)
	}
	if !util.IsPCIDeviceName(filepath.Base(device)) {
		return "", fmt.Errorf("DPU host interface %q is not backed by a PCI device: %s", netdev, device)
	}

	// A VF exposes its physical device's VPD through the parent PF.
	pf := filepath.Join(device, "physfn")
	_, err = os.Lstat(pf)
	if err == nil {
		device = pf
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("failed to resolve parent PF for DPU host interface %q: %w", netdev, err)
	}

	vpdPath := filepath.Join(device, "vpd")
	vpd, err := os.ReadFile(vpdPath)
	if err != nil {
		return "", fmt.Errorf("failed to read PCI VPD for DPU host interface %q from %s: %w", netdev, vpdPath, err)
	}
	serial, err := parsePCIVPDSerial(vpd)
	if err != nil {
		return "", fmt.Errorf("invalid PCI VPD for DPU host interface %q at %s: %w", netdev, vpdPath, err)
	}
	return serial, nil
}

// parsePCIVPDSerial extracts SN from the PCI VPD read-only resource. Resource
// headers use a one-byte tag followed by a little-endian length for large
// resources, or a length in the low three tag bits for small resources.
func parsePCIVPDSerial(vpd []byte) (string, error) {
	var serial string
	for len(vpd) > 0 {
		tag := vpd[0]
		if tag == pciVPDEndTag {
			if serial == "" {
				return "", fmt.Errorf("missing read-only serial number (SN)")
			}
			return serial, nil
		}
		headerSize, length := 1, int(tag&pciVPDSmallLengthMask)
		if tag&pciVPDLargeResource != 0 {
			if len(vpd) < pciVPDLargeHeaderSize {
				return "", fmt.Errorf("truncated VPD resource header")
			}
			headerSize = pciVPDLargeHeaderSize
			length = int(binary.LittleEndian.Uint16(vpd[1:headerSize]))
		}
		if length > len(vpd)-headerSize {
			return "", fmt.Errorf("truncated VPD resource")
		}
		resource := vpd[headerSize : headerSize+length]
		vpd = vpd[headerSize+length:]
		if tag != pciVPDReadOnlyResource {
			continue
		}
		for len(resource) > 0 {
			if len(resource) < pciVPDKeywordHeaderSize {
				return "", fmt.Errorf("truncated VPD keyword header")
			}
			keyword := string(resource[:2])
			length := int(resource[2])
			if length > len(resource)-pciVPDKeywordHeaderSize {
				return "", fmt.Errorf("truncated VPD keyword %q", keyword)
			}
			value := resource[pciVPDKeywordHeaderSize : pciVPDKeywordHeaderSize+length]
			resource = resource[pciVPDKeywordHeaderSize+length:]
			if keyword == pciVPDSerialNumberField {
				if serial != "" {
					return "", fmt.Errorf("multiple read-only serial numbers (SN)")
				}
				// Hardware fields may be padded with spaces or NUL bytes.
				var err error
				serial, err = util.NormalizeDPUSerial(strings.TrimRight(string(value), " \x00"))
				if err != nil {
					return "", err
				}
			}
		}
	}
	return "", fmt.Errorf("missing VPD end tag")
}
