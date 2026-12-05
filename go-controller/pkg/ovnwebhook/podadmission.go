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
type checkPodAnnot func(nodeLister listers.NodeLister, v annotationChange, pod *corev1.Pod, nodeName string) error

// interconnectPodAnnotations contains all protected Pod annotations, including the split DPU annotations.
var interconnectPodAnnotations = map[string]checkPodAnnot{
	types.OvnPodAnnotationName: func(nodeLister listers.NodeLister, v annotationChange, pod *corev1.Pod, nodeName string) error {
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
		node, err := nodeLister.Get(nodeName)
		if err != nil {
			return fmt.Errorf("could not get info on node %s from client: %w", nodeName, err)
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

// PodAdmission validates pod updates for the node identities: ovnkube-node, the
// identities configured through PodAdmissionConditionOption and the extra allowed
// users. Everyone else is only prevented from changing ovnkube-node annotations.
type PodAdmission struct {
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

	changes := mapDiff(oldPod.Annotations, newPod.Annotations)
	changedKeys := maps.Keys(changes)

	// user is in additional acceptance condition list
	if podAdmission != nil {
		// additional acceptance condition check
		if !podAdmission.AllowedPodAnnotationKeys.HasAll(changedKeys...) {
			return nil, fmt.Errorf("%s node: %q is not allowed to set the following annotations on pod: %q: %v", podAdmission.CommonNamePrefix, nodeName, newPod.Name, sets.New[string](changedKeys...).Difference(podAdmission.AllowedPodAnnotationKeys).UnsortedList())
		}
	}

	// Full-mode and DPU-host node certificates, and callers matched by a configured
	// Pod admission condition, identify a writer for a specific node. On every
	// update, the Pod must be assigned to that node both before and after the
	// update. The field checks below must still reject changes to Pod status
	// even when all annotations stay the same.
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

	// Both full-mode and DPU-host node certificates may update pod-networks.
	// The DPU host also writes dpu.connection-details so the DPU can configure
	// the Pod's interface. The DPU reports the result in dpu.connection-status.
	// Reject the update if it changes any annotation outside the caller's set.
	// The checks below validate the individual network entries in pod-networks.
	if identity != "" {
		allowed := sets.New(types.OvnPodAnnotationName)
		if identity == dpuHostIdentity {
			allowed.Insert(util.DPUConnectionDetailsAnnot)
		}
		if !allowed.HasAll(changedKeys...) {
			return nil, fmt.Errorf("%s on node: %q is not allowed to set the following annotations on pod: %q: %v",
				identity, nodeName, newPod.Name, sets.List(sets.New(changedKeys...).Difference(allowed)))
		}
	}

	// For full-mode nodes, the pod-networks check in interconnectPodAnnotations
	// covers only the default network entry. Check changed user-defined network
	// entries against their NADs here so the node preserves allocations made by
	// the cluster manager. DPU-host updates use checkDPUHostPodNetworks further below.
	if _, changed := changes[types.OvnPodAnnotationName]; changed && identity == fullNodeIdentity && p.nadLister != nil {
		if err := p.checkNodeNetworkEntries(oldPod, newPod); err != nil {
			return nil, fmt.Errorf("user: %q is not allowed to set %s on pod %q: %v",
				req.UserInfo.Username, types.OvnPodAnnotationName, newPod.Name, err)
		}
	}

	for _, key := range changedKeys {
		if key == types.OvnPodAnnotationName && identity == dpuHostIdentity {
			err = p.checkDPUHostPodNetworks(oldPod, newPod)
		} else if check := p.annotations[key]; check != nil {
			err = check(p.nodeLister, changes[key], newPod, nodeName)
		}
		if err != nil {
			return nil, fmt.Errorf("user: %q is not allowed to set %s on pod %q: %v", req.UserInfo.Username, key, newPod.Name, err)
		}
	}

	// A caller outside the per-node rules reaches this point only if its username
	// is in extraAllowedUsers and its protected annotation changes passed validation.
	// The remaining checks on Pod metadata, spec, and status apply only to full-mode
	// nodes, DPU hosts, and writers matched by a configured Pod admission condition.
	if !isNodeScopedWriter {
		return nil, nil
	}

	// Verify that only permitted annotations and the downstream node-name label changed.
	// Check Spec as well because the webhook also handles the main pod resource.
	// Ignore .ManagedFields fields which are modified on every update.
	oldPodCopy := oldPod.DeepCopy()
	newPodCopy := newPod.DeepCopy()
	// Downstream controllers label their own-node pods for node-based selection.
	if identity == fullNodeIdentity && newPod.Labels[util.OvnPodNodeNameLabel] == nodeName {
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

// checkNodeNetworkEntries validates the entries of networks other than the
// default one that ovnkube-node changes in the pod network annotation. Other
// zones and cluster manager act on these entries, so a node must not be able
// to claim addresses it was not given:
//   - cluster manager allocates on layer2 networks and on localnet networks
//     with IPAM, so ovnkube-node may not add, change or remove those entries.
//   - layer3 entries, and localnet entries without IPAM or with DHCP IPAM,
//     are written on the node and are not validated here.
func (p PodAdmission) checkNodeNetworkEntries(oldPod, newPod *corev1.Pod) error {
	// An unreadable old value marks every entry as changed.
	oldNetworks, _ := util.UnmarshalPodAnnotationAllNetworks(oldPod.Annotations)
	newNetworks, err := util.UnmarshalPodAnnotationAllNetworks(newPod.Annotations)
	if err != nil {
		return err
	}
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
