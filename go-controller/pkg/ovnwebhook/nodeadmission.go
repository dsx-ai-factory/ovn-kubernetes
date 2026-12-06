// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package ovnwebhook

import (
	"context"
	"fmt"
	"maps"
	"net"
	"reflect"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/sets"
	listers "k8s.io/client-go/listers/core/v1"
	nodeutil "k8s.io/component-helpers/node/util"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	hotypes "github.com/ovn-kubernetes/ovn-kubernetes/go-controller/hybrid-overlay/pkg/types"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/util"
)

// checkNodeAnnot defines additional checks for the allowed annotations
type checkNodeAnnot func(v annotationChange, nodeName string) error

// commonNodeAnnotationChecks holds annotations allowed for ovnkube-node:<nodeName> users in all environments.
var commonNodeAnnotationChecks = map[string]checkNodeAnnot{
	util.OVNNodeBridgeEgressIPs:        nil,
	util.OVNNodeHostCIDRs:              nil,
	util.OVNNodeSecondaryHostEgressIPs: nil,
	util.OvnNodeL3GatewayConfig:        nil,
	//util.OvnNodeManagementPortMacAddress:   nil,
	util.OvnNodeManagementPortMacAddresses: nil,
	util.OvnNodeIfAddr:                     nil,
	util.OvnNodeMasqCIDR:                   nil,
	util.OvnNodeGatewayMtuSupport:          nil,
	util.OvnNodeManagementPort:             nil,
	util.OvnNodeDontSNATSubnets:            nil,
	util.OVNNodePrimaryDPUHostAddr:         nil,
	util.OvnNodeChassisID: func(v annotationChange, _ string) error {
		if v.action == removed {
			return fmt.Errorf("%s cannot be removed", util.OvnNodeChassisID)
		}
		if v.action == changed {
			return fmt.Errorf("%s cannot be changed once set", util.OvnNodeChassisID)
		}
		return nil
	},
	util.OvnNodeZoneName: func(v annotationChange, nodeName string) error {
		if (v.action == added || v.action == changed) && v.value == nodeName {
			return nil
		}

		return fmt.Errorf("%s can only be set to %s, it cannot be removed", util.OvnNodeZoneName, nodeName)
	},
	util.OVNNodeEncapIPs: nil,
	util.OVNNodeVTEPs:    nil,
}

// interconnectNodeAnnotationChecks holds annotations allowed for ovnkube-node:<nodeName> users.
var interconnectNodeAnnotationChecks = map[string]checkNodeAnnot{
	util.Layer2TopologyVersion: func(v annotationChange, _ string) error {
		// it is allowed for the annotation to be added or removed
		if v.action == added || v.action == removed {
			return nil
		}
		return fmt.Errorf("%s can only be added or removed, not updated", util.Layer2TopologyVersion)
	},
}

// hybridOverlayNodeAnnotationChecks holds annotations allowed for ovnkube-node:<nodeName> users hybrid overlay environments
var hybridOverlayNodeAnnotationChecks = map[string]checkNodeAnnot{
	hotypes.HybridOverlayDRMAC: nil,
	hotypes.HybridOverlayDRIP:  nil,
}

// DPU-host runs the host gateway, management port and secondary-interface EgressIP controller.
var dpuHostNodeAnnotations = sets.New(
	util.OVNNodeDPUSerial,
	util.OVNNodePrimaryDPUHostAddr, util.OVNNodeHostCIDRs, util.OvnNodeMasqCIDR,
	util.OvnNodeManagementPort, util.OVNNodeSecondaryHostEgressIPs, util.OvnNodeZoneName,
)

// The remote controller owns OVS, encapsulation, the gateway, and the
// interconnect topology annotation on the host Node.
var dpuNodeAnnotations = sets.New(
	util.OvnNodeChassisID, util.OVNNodeEncapIPs, util.OVNNodeVTEPs, util.OvnNodeIfAddr,
	util.OvnNodeL3GatewayConfig, util.OvnNodeManagementPortMacAddresses, util.OVNNodeBridgeEgressIPs,
	util.OvnNodeGatewayMtuSupport, util.Layer2TopologyVersion,
)

type NodeAdmission struct {
	nodeLister        listers.NodeLister
	DPU               *DPUAdmission // Set only on the dedicated DPU webhook.
	annotationChecks  map[string]checkNodeAnnot
	annotationKeys    sets.Set[string]
	extraAllowedUsers sets.Set[string]
}

func NewNodeAdmissionWebhook(nodeLister listers.NodeLister, enableHybridOverlay bool, extraAllowedUsers ...string) *NodeAdmission {
	checks := make(map[string]checkNodeAnnot)
	maps.Copy(checks, commonNodeAnnotationChecks)
	maps.Copy(checks, interconnectNodeAnnotationChecks)
	if enableHybridOverlay {
		maps.Copy(checks, hybridOverlayNodeAnnotationChecks)
	}
	return &NodeAdmission{
		nodeLister:        nodeLister,
		annotationChecks:  checks,
		annotationKeys:    sets.New[string](slices.Collect(maps.Keys(checks))...),
		extraAllowedUsers: sets.New[string](extraAllowedUsers...),
	}
}

var _ admission.Validator[*corev1.Node] = &NodeAdmission{}

func (p NodeAdmission) ValidateCreate(ctx context.Context, node *corev1.Node) (warnings admission.Warnings, err error) {
	req, err := admission.RequestFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if _, present := node.Annotations[util.OVNNodeDPUSerial]; present {
		return nil, fmt.Errorf("%s must not be supplied on node creation", util.OVNNodeDPUSerial)
	}
	if identity, _ := nodeCertificateIdentity(req.UserInfo.Username); identity != "" || p.DPU != nil {
		// Node credentials only have update permissions on nodes/status.
		return nil, fmt.Errorf("user %q is not allowed to create nodes", req.UserInfo.Username)
	}
	return nil, p.validateProtectedAnnotations(req.UserInfo.Username, node.Name, slices.Collect(maps.Keys(node.Annotations)))
}

func (p NodeAdmission) ValidateDelete(_ context.Context, _ *corev1.Node) (warnings admission.Warnings, err error) {
	// Node deletion is outside the webhook rules.
	return nil, nil
}

func (p NodeAdmission) ValidateUpdate(ctx context.Context, oldNode, newNode *corev1.Node) (warnings admission.Warnings, err error) {

	req, err := admission.RequestFromContext(ctx)
	if err != nil {
		return nil, err
	}
	identity, nodeName := nodeCertificateIdentity(req.UserInfo.Username)
	if p.DPU != nil {
		if err := p.DPU.checkBinding(req.UserInfo, oldNode); err != nil {
			return nil, err
		}
		identity, nodeName = dpuIdentity, oldNode.Name
	}

	changes := mapDiff(oldNode.Annotations, newNode.Annotations)
	changedKeys := slices.Collect(maps.Keys(changes))

	// The host establishes the hardware binding. Even an extra-allowed user
	// must preserve it when updating other annotations or reporting status.
	if change, ok := changes[util.OVNNodeDPUSerial]; ok {
		if identity != dpuHostIdentity || nodeName != oldNode.Name {
			return nil, fmt.Errorf("user %q is not allowed to modify %s on node %q", req.UserInfo.Username, util.OVNNodeDPUSerial, oldNode.Name)
		}
		if change.action != removed {
			if _, err := util.ParseNodeDPUSerial(newNode); err != nil {
				return nil, err
			}
		}
	}

	if identity == "" {
		if err := p.validateProtectedAnnotations(req.UserInfo.Username, newNode.Name, changedKeys); err != nil {
			return nil, err
		}

		// The user is not ovnkube-node, in this case the nodeName comes from the object
		nodeName = newNode.Name
	}

	for _, key := range changedKeys {
		if check := p.annotationChecks[key]; check != nil {
			if err := check(changes[key], nodeName); err != nil {
				return nil, fmt.Errorf("user: %q is not allowed to set %s on node %q: %v", req.UserInfo.Username, key, newNode.Name, err)
			}
		}
	}

	if change, ok := changes[util.OvnNodeChassisID]; req.SubResource == "status" && ok && change.action == added {
		nodes, err := p.nodeLister.List(labels.Everything())
		if err != nil {
			return nil, fmt.Errorf("failed to check chassis ID uniqueness: %w", err)
		}
		if err := util.ValidateNodeChassisID(newNode.Name, change.value, nodes); err != nil {
			return nil, err
		}
	}

	// Full-mode agents, DPU hosts and bound DPUs each own a subset of the
	// fields on their Node. Other callers have completed annotation validation.
	if identity == "" {
		return nil, nil
	}
	if nodeName == "" || newNode.Name != nodeName {
		return nil, fmt.Errorf("%s on node: %q is not allowed to modify nodes %q annotations", identity, nodeName, newNode.Name)
	}

	// Start with the protected Node annotation keys used in full mode. A DPU host
	// may change only the host-side annotations in dpuHostNodeAnnotations. In full
	// mode, the only permitted change to primary-dpu-host-addr is removal, so
	// the agent can clear a stale address during startup.
	allowed := p.annotationKeys
	if identity == dpuIdentity {
		allowed = dpuNodeAnnotations
	} else if identity == dpuHostIdentity {
		allowed = dpuHostNodeAnnotations
	} else if change, ok := changes[util.OVNNodePrimaryDPUHostAddr]; ok && change.action != removed {
		return nil, fmt.Errorf("%s can only be removed by a full-mode node", util.OVNNodePrimaryDPUHostAddr)
	}
	if !allowed.HasAll(changedKeys...) {
		return nil, fmt.Errorf("%s on node: %q is not allowed to set the following annotations: %v",
			identity, nodeName, sets.List(sets.New(changedKeys...).Difference(allowed)))
	}

	// Ignore managed fields and the metadata writes each agent needs at startup.
	oldNodeShallowCopy := *oldNode
	newNodeShallowCopy := *newNode
	oldNodeShallowCopy.Annotations = nil
	newNodeShallowCopy.Annotations = nil
	oldNodeShallowCopy.ManagedFields = nil
	newNodeShallowCopy.ManagedFields = nil

	// During gateway setup, the DPU host publishes its primary interface MAC on
	// its own Node. Require six lowercase hex pairs separated by dashes, the
	// format used by the label writer. Apply the validated value to a copy of
	// the old labels so the metadata comparison below accepts this change and
	// still detects any other label edits. Cloning keeps the original Node intact.
	if identity == dpuHostIdentity && oldNode.Labels[util.OvnNodeMacAddr] != newNode.Labels[util.OvnNodeMacAddr] {
		value := newNode.Labels[util.OvnNodeMacAddr]
		mac, err := net.ParseMAC(strings.ReplaceAll(value, "-", ":"))
		if err != nil || len(mac) != 6 || strings.ReplaceAll(mac.String(), ":", "-") != value {
			return nil, fmt.Errorf("%s must be a canonical six-byte MAC label", util.OvnNodeMacAddr)
		}
		oldNodeShallowCopy.Labels = maps.Clone(oldNode.Labels)
		if oldNodeShallowCopy.Labels == nil {
			oldNodeShallowCopy.Labels = map[string]string{}
		}
		oldNodeShallowCopy.Labels[util.OvnNodeMacAddr] = value
	}

	// Use the existing (old) ProviderID so a status update cannot unlock this
	// exception by presenting a crafted gce:// ProviderID on the new object.
	if identity == fullNodeIdentity && strings.HasPrefix(oldNode.Spec.ProviderID, "gce") {
		oldId, oldCondition := nodeutil.GetNodeCondition(&(oldNodeShallowCopy.Status), corev1.NodeNetworkUnavailable)
		_, newCondition := nodeutil.GetNodeCondition(&(newNodeShallowCopy.Status), corev1.NodeNetworkUnavailable)

		// In GCP OVN-Kubernetes modifies NodeNetworkUnavailable condition on the nodes, allow an update of the condition
		// https://github.com/ovn-kubernetes/ovn-kubernetes/blob/e2e442133f16699671bb6564c4b8863229841fd9/go-controller/pkg/ovn/master.go#L507
		if oldId >= 0 && newCondition != nil && !reflect.DeepEqual(oldCondition, newCondition) {
			// Replace the old NodeNetworkUnavailable condition with the new one to make DeepEqual happy
			conditionsDeepCopy := make([]corev1.NodeCondition, len(oldNodeShallowCopy.Status.Conditions))
			copy(conditionsDeepCopy, oldNodeShallowCopy.Status.Conditions)
			conditionsDeepCopy[oldId] = *newCondition

			oldNodeShallowCopy.Status.Conditions = conditionsDeepCopy
		}
	}
	if !apiequality.Semantic.DeepEqual(oldNodeShallowCopy.ObjectMeta, newNodeShallowCopy.ObjectMeta) ||
		!apiequality.Semantic.DeepEqual(oldNodeShallowCopy.Status, newNodeShallowCopy.Status) ||
		(identity != fullNodeIdentity && !apiequality.Semantic.DeepEqual(oldNode.Spec, newNode.Spec)) {
		return nil, fmt.Errorf("%s on node: %q is not allowed to modify anything other than annotations", identity, nodeName)
	}

	return nil, nil
}

// validateProtectedAnnotations restricts non-node users to explicitly trusted
// identities. Node credentials are checked against annotationKeys separately.
// Controller-owned allocations are protected by the node annotation admission policy.
func (p NodeAdmission) validateProtectedAnnotations(username, nodeName string, changedKeys []string) error {
	changedProtectedKeys := p.annotationKeys.Intersection(sets.New(changedKeys...))
	if changedProtectedKeys.Len() == 0 || p.extraAllowedUsers.Has(username) {
		return nil
	}
	return fmt.Errorf("user %q is not allowed to set the following annotations on node: %q: %v",
		username, nodeName, sets.List(changedProtectedKeys))
}
