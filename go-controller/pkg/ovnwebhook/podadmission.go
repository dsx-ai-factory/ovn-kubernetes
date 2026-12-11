// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package ovnwebhook

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"

	nadlisters "github.com/k8snetworkplumbingwg/network-attachment-definition-client/pkg/client/listers/k8s.cni.cncf.io/v1"
	"golang.org/x/exp/maps"

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/util/sets"
	listers "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/cache"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	ovncnitypes "github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/cni/types"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/config"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/kubevirt"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/types"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/util"
)

// checkPodAnnot defines additional checks for the allowed annotations
type checkPodAnnot func(nodeLister listers.NodeLister, boundNode *corev1.Node, v annotationChange, pod *corev1.Pod) error

// interconnectPodAnnotations contains all protected Pod annotations, including the split DPU annotations.
var interconnectPodAnnotations = map[string]checkPodAnnot{
	types.OvnPodAnnotationName: func(nodeLister listers.NodeLister, node *corev1.Node, v annotationChange, pod *corev1.Pod) error {
		// Ignore kubevirt pods with live migration, the IP can cross node-subnet boundaries
		if kubevirt.IsPodLiveMigratable(pod) {
			return nil
		}

		if pod.Spec.HostNetwork {
			return fmt.Errorf("the annotation is not allowed on host networked pods")
		}

		podAnnot, err := util.UnmarshalPodAnnotation(map[string]string{types.OvnPodAnnotationName: v.value}, types.DefaultNetworkName)
		if err != nil {
			if util.IsAnnotationNotSetError(err) {
				return nil
			}
			return err
		}
		nodeName := pod.Spec.NodeName
		if node == nil {
			node, err = nodeLister.Get(nodeName)
			if err != nil {
				return fmt.Errorf("could not get info on node %s from client: %w", nodeName, err)
			}
		}

		subnets, err := util.ParseNodeHostSubnetAnnotation(node, types.DefaultNetworkName)
		if err != nil {
			return err
		}
		for _, ip := range podAnnot.IPs {
			if !util.IsContainedInAnyCIDR(ip, subnets...) {
				return fmt.Errorf("%s does not belong to %s node", ip, nodeName)
			}
		}
		return nil
	},
	util.DPUConnectionDetailsAnnot: nil,
	util.DPUConnectionStatusAnnot:  nil,
}

// PodAdmissionConditionOption allows an external per-node component to reuse the
// ovnkube-identity webhook for its own pod updates. Entries are loaded from the
// --pod-admission-conditions file and usually pair with a --csr-acceptance-conditions
// entry for the same prefix. A matching user is held to the same rules as
// ovnkube-node: it may only update pods scheduled on its own node and may only
// change the annotations listed here. Unlike ovnkube-node-owned annotations, the
// annotations from this list can be updated by other identities.
type PodAdmissionConditionOption struct {
	// CommonNamePrefix is the username prefix that selects this entry, for example
	// "system:multus". The node name is the remainder after "<prefix>:".
	// Matching users should not overlap with --extra-allowed-user.
	CommonNamePrefix string `json:"commonNamePrefix"`
	// AllowedPodAnnotations lists the only annotation keys this identity may add,
	// change or remove on a pod. Annotations owned by ovnkube-node cannot be listed.
	AllowedPodAnnotations []string `json:"allowedPodAnnotations"`
	// AllowedPodAnnotationKeys is AllowedPodAnnotations as a set, built by
	// InitPodAdmissionConditionOptions
	AllowedPodAnnotationKeys sets.Set[string]
}

// InitPodAdmissionConditionOptions initializes PodAdmissionConditionOption: Load json from fileName
func InitPodAdmissionConditionOptions(fileName string) (podAdmissions []PodAdmissionConditionOption, err error) {
	if fileName != "" {
		file, err := os.ReadFile(fileName)
		if err != nil {
			return nil, err
		}

		if err = json.Unmarshal(file, &podAdmissions); err != nil {
			return nil, err
		}
	}

	ovnkubeNodeAnnotations := sets.New[string](maps.Keys(interconnectPodAnnotations)...)
	for i, v := range podAdmissions {
		if protected := ovnkubeNodeAnnotations.Intersection(sets.New[string](v.AllowedPodAnnotations...)); protected.Len() > 0 {
			return nil, fmt.Errorf("pod admission condition %q must not allow ovnkube-node annotations %v",
				v.CommonNamePrefix, sets.List(protected))
		}
		podAdmissions[i].AllowedPodAnnotationKeys = sets.New[string](v.AllowedPodAnnotations...)
	}

	return podAdmissions, nil
}

// PodAdmission restricts node agents and bound DPUs to their scheduled Pods.
// It also enforces external per-node rules and protects OVN annotations.
type PodAdmission struct {
	DPU               *DPUAdmission // Set only on the dedicated DPU webhook.
	nodeLister        listers.NodeLister
	nadLister         nadlisters.NetworkAttachmentDefinitionLister
	nadSynced         cache.InformerSynced
	annotations       map[string]checkPodAnnot
	annotationKeys    sets.Set[string]
	extraAllowedUsers sets.Set[string]
	podAdmissions     []PodAdmissionConditionOption
}

// NewPodAdmissionWebhook returns a PodAdmission protecting the ovnkube-node pod
// annotations. extraAllowedUsers may change those annotations on any pod.
// nadLister resolves the networks referenced by the pod network annotation.
// It is nil when multi-network is disabled. DPU-host DHCP writes require a synced lister.
// nadSynced reports whether the cache behind nadLister can be used yet.
func NewPodAdmissionWebhook(nodeLister listers.NodeLister, nadLister nadlisters.NetworkAttachmentDefinitionLister, nadSynced cache.InformerSynced, podAdmissions []PodAdmissionConditionOption, extraAllowedUsers ...string) *PodAdmission {
	return &PodAdmission{
		nodeLister:        nodeLister,
		nadLister:         nadLister,
		nadSynced:         nadSynced,
		annotations:       interconnectPodAnnotations,
		annotationKeys:    sets.New[string](maps.Keys(interconnectPodAnnotations)...),
		extraAllowedUsers: sets.New[string](extraAllowedUsers...),
		podAdmissions:     podAdmissions,
	}
}

// ValidateCreate reserves protected pod annotations for post-creation network setup.
func (p PodAdmission) ValidateCreate(_ context.Context, pod *corev1.Pod) (warnings admission.Warnings, err error) {
	if p.DPU != nil {
		return nil, fmt.Errorf("DPU workloads may only update existing, scheduled pods")
	}
	// Protected annotations are written by network components after creation.
	// No creator, including a controller copying a pod template, may supply them.
	for key := range pod.Annotations {
		if p.annotationKeys.Has(key) {
			return nil, fmt.Errorf("annotation %s must not be supplied on pod creation", key)
		}
	}
	return nil, nil
}

// ValidateDelete allows pod deletion without annotation validation.
func (p PodAdmission) ValidateDelete(_ context.Context, _ *corev1.Pod) (warnings admission.Warnings, err error) {
	// Pod deletion does not introduce or modify network configuration.
	return nil, nil
}

var _ admission.Validator[*corev1.Pod] = &PodAdmission{}

// ValidateUpdate authorizes annotation changes and restricts network-node writers
// to their assigned pods and permitted fields.
func (p PodAdmission) ValidateUpdate(ctx context.Context, oldPod, newPod *corev1.Pod) (warnings admission.Warnings, err error) {

	req, err := admission.RequestFromContext(ctx)
	if err != nil {
		return nil, err
	}
	identity, podAdmission, nodeName := checkNodeIdentity(p.podAdmissions, req.UserInfo)
	var boundNode *corev1.Node
	if p.DPU != nil {
		boundNode, err = p.DPU.getBoundHost(ctx, req.UserInfo, oldPod.Spec.NodeName)
		if err != nil {
			return nil, err
		}
		identity = dpuIdentity
		if podAdmission == nil {
			nodeName = oldPod.Spec.NodeName
		}
	}

	changes := mapDiff(oldPod.Annotations, newPod.Annotations)
	changedKeys := maps.Keys(changes)

	// user is in additional acceptance condition list
	if podAdmission != nil {
		// additional acceptance condition check
		if !podAdmission.AllowedPodAnnotationKeys.HasAll(changedKeys...) {
			return nil, fmt.Errorf("%s node: %q is not allowed to set the following annotations on pod: %q: %v", podAdmission.CommonNamePrefix, nodeName, newPod.Name, sets.New[string](changedKeys...).Difference(podAdmission.AllowedPodAnnotationKeys).UnsortedList())
		}
	}

	// Full-mode and DPU-host node certificates, bound DPUs, and callers matched
	// by a configured Pod admission condition identify a writer for a specific
	// node. On every update, the Pod must be assigned to that node both before
	// and after the update. The field checks below must still reject changes
	// to Pod status even when all annotations stay the same.
	//
	// For other callers, this webhook only checks changes to protected annotations.
	// If any changed, the username must be in extraAllowedUsers and the changes
	// must pass any checks defined for those annotations.
	isNodeScopedWriter := identity != "" || podAdmission != nil
	prefixName := string(identity)
	if isNodeScopedWriter {
		if podAdmission != nil {
			prefixName = podAdmission.CommonNamePrefix
		}
		if nodeName == "" || oldPod.Spec.NodeName != nodeName || newPod.Spec.NodeName != nodeName {
			return nil, fmt.Errorf("%s on node: %q is not allowed to modify pods %q annotations", prefixName, nodeName, newPod.Name)
		}
	} else {
		protected := p.annotationKeys.Intersection(sets.New(changedKeys...))
		if protected.Len() == 0 {
			return nil, nil
		}
		if !p.extraAllowedUsers.Has(req.UserInfo.Username) {
			return nil, fmt.Errorf("user %q is not allowed to set the following annotations on pod: %q: %v",
				req.UserInfo.Username, newPod.Name, sets.List(protected))
		}
		nodeName = newPod.Spec.NodeName
	}

	// The full-mode, DPU-host, and DPU agents may update their entries in pod-networks.
	// The DPU host also writes dpu.connection-details so the DPU can configure
	// the Pod's interface. The DPU reports the result in dpu.connection-status.
	// A DPU caller can also match a configured Pod admission condition. Its
	// allowlist was checked above and excludes protected OVN annotations.
	// Applying the built-in list too would reject every configured key.
	if identity != "" && podAdmission == nil {
		allowed := sets.New(types.OvnPodAnnotationName)
		if identity == dpuHostIdentity {
			allowed.Insert(util.DPUConnectionDetailsAnnot)
		} else if identity == dpuIdentity {
			allowed.Insert(util.DPUConnectionStatusAnnot)
		}
		if !allowed.HasAll(changedKeys...) {
			return nil, fmt.Errorf("%s on node: %q is not allowed to set the following annotations on pod: %q: %v",
				identity, nodeName, newPod.Name, sets.List(sets.New(changedKeys...).Difference(allowed)))
		}
	}

	// The pod-networks check in interconnectPodAnnotations checks Pod IPs
	// against the assigned node's subnets only for the default network.
	// For each changed user-defined network entry, use the topology and IPAM
	// settings in its NAD to determine who may write it. Full-mode nodes and
	// remote DPUs must preserve entries that cluster manager allocates on
	// layer2 networks and on localnet networks with configured subnets and
	// non-DHCP IPAM.
	//
	// In split mode, the DPU host writes the localnet DHCP entries for the
	// Pod's selected attachments. The remote DPU must preserve those entries.
	// checkDPUHostPodNetworks below validates changes made by the DPU host.
	if _, changed := changes[types.OvnPodAnnotationName]; changed && (identity == dpuIdentity || (identity == fullNodeIdentity && p.nadLister != nil)) {
		if err := p.checkNodeNetworkEntries(oldPod, newPod); err != nil {
			return nil, fmt.Errorf("user: %q is not allowed to set %s on pod %q: %v",
				req.UserInfo.Username, types.OvnPodAnnotationName, newPod.Name, err)
		}
	}

	for _, key := range changedKeys {
		if key == types.OvnPodAnnotationName && identity == dpuHostIdentity {
			err = p.checkDPUHostPodNetworks(oldPod, newPod)
		} else if check := p.annotations[key]; check != nil {
			err = check(p.nodeLister, boundNode, changes[key], newPod)
		}
		if err != nil {
			return nil, fmt.Errorf("user: %q is not allowed to set %s on pod %q: %v", req.UserInfo.Username, key, newPod.Name, err)
		}
	}

	// A caller outside the per-node rules reaches this point only if its username
	// is in extraAllowedUsers and its protected annotation changes passed validation.
	// The remaining checks on Pod metadata, spec, and status apply only to
	// full-mode nodes, DPU hosts, remote DPUs bound to the Pod's node, and
	// writers matched by a configured Pod admission condition.
	if !isNodeScopedWriter {
		return nil, nil
	}

	// Verify that only permitted annotations and the downstream node-name label changed.
	// Check Spec as well because the webhook also handles the main pod resource.
	// Ignore .ManagedFields fields which are modified on every update.
	oldPodCopy := oldPod.DeepCopy()
	newPodCopy := newPod.DeepCopy()
	// The OVN default network controller copies spec.nodeName to the
	// k8s.ovn.org/nodeName label so tools such as ovn-sdn-debug can select
	// Pods by node. The controller runs on the node in full mode and on the
	// DPU in split mode, where it labels Pods scheduled on its bound host.
	// Allow either controller to add or correct the label to that node name.
	// A writer matched by a configured Pod admission condition is limited to
	// its allowed annotations, even if it also authenticates as a DPU.
	if (identity == fullNodeIdentity || (identity == dpuIdentity && podAdmission == nil)) && newPod.Labels[util.OvnPodNodeNameLabel] == nodeName {
		if oldPodCopy.Labels == nil {
			oldPodCopy.Labels = map[string]string{}
		}
		oldPodCopy.Labels[util.OvnPodNodeNameLabel] = nodeName
	}
	oldPodCopy.Annotations = nil
	newPodCopy.Annotations = nil
	oldPodCopy.ManagedFields = nil
	newPodCopy.ManagedFields = nil
	if !apiequality.Semantic.DeepEqual(oldPodCopy.ObjectMeta, newPodCopy.ObjectMeta) ||
		!apiequality.Semantic.DeepEqual(oldPodCopy.Status, newPodCopy.Status) ||
		!apiequality.Semantic.DeepEqual(oldPodCopy.Spec, newPodCopy.Spec) {
		return nil, fmt.Errorf("%s on node: %q is not allowed to modify anything other than annotations", prefixName, nodeName)
	}

	return nil, nil
}

// checkNodeNetworkEntries checks which user-defined network entries a full-mode
// node or a bound remote DPU may change in the Pod's pod-networks annotation.
// Each entry describes one attachment. For each entry added, changed, or
// removed, checkChangedNetworkEntries looks up the NetworkAttachmentDefinition
// (NAD) to determine who writes it. The default network is checked separately.
//
//   - Cluster manager allocates layer2 entries and localnet entries with
//     configured subnets and non-DHCP IPAM. Both callers must preserve them
//     so the Pod cannot claim an address that cluster manager never assigned.
//   - Full-mode nodes and remote DPUs may write layer3 entries and localnet
//     entries without IPAM.
//   - For localnet DHCP, the full-mode node may write the entry. In split
//     mode, the DPU host records the DHCP lease, so the remote DPU must
//     preserve that entry even on a Pod scheduled on its bound host.
func (p PodAdmission) checkNodeNetworkEntries(oldPod, newPod *corev1.Pod) error {
	if p.DPU != nil {
		// This is the remote DPU webhook. Decode each entry as a map so the
		// comparison includes fields this version of the webhook does not
		// recognize. For example, removing a field from a host-owned DHCP
		// entry must count as a change even if the typed decoder ignores it.
		readEntries := func(pod *corev1.Pod) (map[string]podNetworkEntry, error) {
			// An absent annotation means there are no entries on this side
			// of the update. A present annotation must decode successfully.
			if value, ok := pod.Annotations[types.OvnPodAnnotationName]; ok {
				return podNetworkEntries(value)
			}
			return nil, nil
		}
		// Reject the update if either version is unreadable. Without both
		// sets of entries we cannot tell whether the DPU preserved entries
		// owned by the host or cluster manager.
		oldEntries, err := readEntries(oldPod)
		if err != nil {
			return err
		}
		newEntries, err := readEntries(newPod)
		if err != nil {
			return err
		}
		return checkChangedNetworkEntries(p, oldEntries, newEntries)
	}
	// Full-mode nodes keep the existing comparison of known annotation fields.
	// If the stored annotation is unreadable, treat it as empty so the node
	// can repair it. Each proposed user-defined entry then goes through the
	// ownership check as an addition. An unreadable proposed value is rejected.
	oldNetworks, _ := util.UnmarshalPodAnnotationAllNetworks(oldPod.Annotations)
	newNetworks, err := util.UnmarshalPodAnnotationAllNetworks(newPod.Annotations)
	if err != nil {
		return err
	}
	return checkChangedNetworkEntries(p, oldNetworks, newNetworks)
}

func checkChangedNetworkEntries[T any](p PodAdmission, oldNetworks, newNetworks map[string]T) error {
	nadKeys := sets.KeySet(oldNetworks).Union(sets.KeySet(newNetworks))
	nadKeys.Delete(types.DefaultNetworkName)
	for _, nadKey := range sets.List(nadKeys) {
		oldEntry, hadEntry := oldNetworks[nadKey]
		newEntry, hasEntry := newNetworks[nadKey]
		if hadEntry == hasEntry && reflect.DeepEqual(oldEntry, newEntry) {
			continue
		}
		// A second attachment to the same NAD uses "namespace/name/1".
		nadName, _, err := util.GetNadFromIndexedNADKey(nadKey)
		if err != nil {
			return err
		}
		netConf, err := p.networkConfig(nadName)
		if err != nil {
			return err
		}
		switch netConf.Topology {
		case types.Layer2Topology:
			return fmt.Errorf("the %s entry of layer2 network %q is allocated by cluster manager", nadKey, netConf.Name)
		case types.LocalnetTopology:
			if p.DPU != nil && netConf.IPAM.Type == types.IPAMTypeDHCP {
				return fmt.Errorf("the %s DHCP entry of localnet network %q is owned by the DPU host", nadKey, netConf.Name)
			}
			if netConf.Subnets != "" && netConf.IPAM.Type != types.IPAMTypeDHCP {
				return fmt.Errorf("the %s entry of localnet network %q is allocated by cluster manager", nadKey, netConf.Name)
			}
		case types.Layer3Topology:
			// ovnkube-node allocates these entries and their IPs are not
			// checked here. A compromised node can therefore write an IP
			// outside its node subnet. Other zones do not route to it, but
			// they do add it to the address sets that network policies
			// match, which are built from this annotation.
		default:
			return fmt.Errorf("NetworkAttachmentDefinition %s does not define a user defined network", nadKey)
		}
	}
	return nil
}

// networkConfig looks up a NetworkAttachmentDefinition by namespace/name and
// parses its OVN configuration. Admission uses its topology and IPAM settings
// to decide which component may write the corresponding Pod network entry.
// The webhook starts serving before the NAD cache has synced. Until then,
// this lookup returns an error so admission cannot approve a write on
// incomplete information.
func (p PodAdmission) networkConfig(nadNamespacedName string) (*ovncnitypes.NetConf, error) {
	if p.nadLister == nil || p.nadSynced == nil || !p.nadSynced() {
		return nil, fmt.Errorf("the NetworkAttachmentDefinition cache is not synced yet")
	}
	nadNamespace, nadName, err := cache.SplitMetaNamespaceKey(nadNamespacedName)
	if err != nil {
		return nil, fmt.Errorf("invalid network key %q: %w", nadNamespacedName, err)
	}
	nad, err := p.nadLister.NetworkAttachmentDefinitions(nadNamespace).Get(nadName)
	if err != nil {
		return nil, fmt.Errorf("failed to get NetworkAttachmentDefinition %s: %w", nadNamespacedName, err)
	}
	netConf, err := config.ParseNetConf([]byte(nad.Spec.Config))
	if err != nil {
		return nil, fmt.Errorf("failed to parse NetworkAttachmentDefinition %s: %w", nadNamespacedName, err)
	}
	return netConf, nil
}
