// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/types"
)

// The bridge also names a Linux interface, whose name is limited to 15 bytes.
const maxOVNBridgeNameLength = 15

const maxInstanceIDLength = maxOVNBridgeNameLength - len(types.DefaultIntegrationBridge+"-")

const reassemblyConntrackZoneOffset = 5

func validateOVNInstanceConfig(cfg DefaultConfig) error {
	if id := cfg.InstanceID; id != "" {
		if len(id) > maxInstanceIDLength || len(validation.IsDNS1123Label(id)) != 0 {
			return fmt.Errorf("invalid instance-id %q: expected a DNS label of at most %d characters", id, maxInstanceIDLength)
		}
		// Without a chassis name, OvnExternalIDKey would write the default instance's keys.
		if cfg.OvnChassisName == "" {
			return fmt.Errorf("ovn-chassis-name is required when instance-id is set")
		}
	} else if cfg.OvnChassisName != "" {
		// A chassis without an ID would share the default instance's integration bridge.
		return fmt.Errorf("instance-id is required when ovn-chassis-name is set")
	}
	if cfg.CTZoneRange != "" {
		return ValidateCTZoneRange(cfg.CTZoneRange, cfg.ConntrackZone)
	}
	return nil
}

// ValidateCTZoneRange checks that OVN's allocation range excludes the local gateway zones.
func ValidateCTZoneRange(zoneRange string, gatewayBase int) error {
	lower, upper, ok := strings.Cut(zoneRange, "-")
	min, minErr := strconv.ParseUint(lower, 10, 16)
	max, maxErr := strconv.ParseUint(upper, 10, 16)
	if !ok || minErr != nil || maxErr != nil || min == 0 || min > max {
		return fmt.Errorf("invalid ct-zone-range %q: expected decimal min-max with 1 <= min <= max <= 65535", zoneRange)
	}
	if gatewayBase < 0 || gatewayBase > math.MaxUint16-reassemblyConntrackZoneOffset {
		return fmt.Errorf("invalid conntrack-zone %d: gateway zone block must fit within 0-65535", gatewayBase)
	}
	gatewayLast := gatewayBase + reassemblyConntrackZoneOffset
	if int(min) <= gatewayLast && int(max) >= gatewayBase {
		return fmt.Errorf("ct-zone-range %q overlaps gateway conntrack zones %d-%d", zoneRange, gatewayBase, gatewayLast)
	}
	return nil
}
