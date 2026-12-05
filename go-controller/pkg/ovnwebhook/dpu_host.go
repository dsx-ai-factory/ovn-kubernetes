// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package ovnwebhook

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/sets"
	kjson "sigs.k8s.io/json"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/types"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/util"
)

// CNI stages the MAC and MTU, then fills in the IP addresses and gateways.
var dpuHostDHCPFields = sets.New("role", "ipam_mode", "mac_address", "mtu",
	"ip_addresses", "ip_address", "gateway_ips", "gateway_ip")

type podNetworkEntry map[string]any

// isHostDHCP reports whether an entry declares a secondary DHCP attachment and
// contains only fields the host CNI writes when it stages the MAC or records a
// lease. These fields come from the Pod annotation. The caller must also check
// the field values, the Pod's network selection, and the attachment's DHCP config.
func (entry podNetworkEntry) isHostDHCP() bool {
	return entry["role"] == types.NetworkRoleSecondary && entry["ipam_mode"] == types.IPAMTypeDHCP &&
		dpuHostDHCPFields.IsSuperset(sets.KeySet(entry))
}

// podNetworkEntries decodes k8s.ovn.org/pod-networks for comparison across a Pod
// update. It keeps every field, including ones this version of the webhook does
// not recognize, so admission can detect changes to controller-managed
// (non-DPU-host) entries.
func podNetworkEntries(value string) (map[string]podNetworkEntry, error) {
	var entries map[string]podNetworkEntry
	// Reject duplicate keys so the old and new network entries each have one value per field.
	strictErrs, err := kjson.UnmarshalStrict([]byte(value), &entries, kjson.DisallowDuplicateFields)
	if err != nil {
		return nil, err
	}
	if len(strictErrs) != 0 {
		return nil, errors.Join(strictErrs...)
	}
	if entries == nil {
		return nil, fmt.Errorf("expected %s to contain a JSON object", types.OvnPodAnnotationName)
	}
	// Keep numbers in their original JSON form. Converting a large integer to
	// float64 could make two distinct values compare equal.
	decoder := json.NewDecoder(strings.NewReader(value))
	decoder.UseNumber()
	err = decoder.Decode(&entries)
	return entries, err
}

// checkDPUHostPodNetworks validates a DPU host's changes to the Pod's network
// entries. The host CNI stages a MAC-only entry, then publishes or clears the
// DHCP lease. For each new or changed entry, the Pod must already select that
// attachment and its NetworkAttachmentDefinition must configure secondary localnet DHCP.
//
// The host CNI must preserve controller-managed entries. For example, ovnkube-controller
// on the DPU writes the default entry, and ovnkube-cluster-manager in the host cluster
// writes entries for secondary Layer 2 networks. Clearing a lease keeps the
// attachment entry in place so the host can use its MAC again.
func (p PodAdmission) checkDPUHostPodNetworks(oldPod, newPod *corev1.Pod) error {
	value, present := newPod.Annotations[types.OvnPodAnnotationName]
	if newPod.Spec.HostNetwork || !present {
		return fmt.Errorf("DPU-host may only publish DHCP entries on networked pods")
	}
	newEntries, err := podNetworkEntries(value)
	if err != nil {
		return err
	}
	var oldEntries map[string]podNetworkEntry
	if oldValue, found := oldPod.Annotations[types.OvnPodAnnotationName]; found {
		oldEntries, err = podNetworkEntries(oldValue)
		if err != nil {
			return err
		}
	}
	for key := range oldEntries {
		if _, found := newEntries[key]; !found {
			return fmt.Errorf("DPU-host cannot remove pod network %q", key)
		}
	}
	if len(newEntries) == 0 {
		return fmt.Errorf("DPU-host must publish a DHCP entry")
	}
	typedEntries, err := util.UnmarshalPodAnnotationAllNetworks(newPod.Annotations)
	if err != nil {
		return err
	}
	// The host may write a DHCP entry only for an attachment the Pod already
	// requested. Read the Multus selections from the stored Pod so this check
	// uses the selections in effect before the update. If the Pod requested
	// the same NAD twice, "ns/lan" and "ns/lan/1" identify the two attachments.
	selections, err := util.GetIndexedPodNetworkSelections(oldPod)
	if err != nil {
		return err
	}
	for key, entry := range newEntries {
		oldEntry, existed := oldEntries[key]
		if existed && reflect.DeepEqual(oldEntry, entry) {
			continue
		}
		if key == types.DefaultNetworkName {
			return fmt.Errorf("DPU-host cannot modify the default pod network")
		}
		if existed && !oldEntry.isHostDHCP() {
			return fmt.Errorf("DPU-host cannot modify controller-managed pod network %q", key)
		}
		if !entry.isHostDHCP() {
			return fmt.Errorf("pod network %q must contain only secondary DHCP fields", key)
		}
		if _, err := typedEntries[key].Parse(); err != nil {
			return fmt.Errorf("invalid DHCP entry for %q: %w", key, err)
		}
		selection := selections[key]
		if selection == nil {
			return fmt.Errorf("pod does not select network attachment %q", key)
		}
		nadName := util.GetNADName(selection.Namespace, selection.Name)
		conf, err := p.networkConfig(nadName)
		if err != nil {
			return err
		}
		if conf.NADName != nadName || conf.Topology != types.LocalnetTopology ||
			conf.IPAM.Type != types.IPAMTypeDHCP || conf.Subnets != "" || (conf.Role != "" && conf.Role != types.NetworkRoleSecondary) {
			return fmt.Errorf("NetworkAttachmentDefinition for %q must configure secondary localnet DHCP", key)
		}
	}
	return nil
}
