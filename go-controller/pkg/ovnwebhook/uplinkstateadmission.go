// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package ovnwebhook

import (
	"context"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	uplinkv1alpha1 "github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/crd/uplink/v1alpha1"
	uplinkutil "github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/uplink"
)

// UplinkStateAdmission validates creation and bound DPU operations. The
// admission policy also protects finalizers and owner references on updates.
type UplinkStateAdmission struct {
	DPU *DPUAdmission // Set only on the dedicated DPU webhook.
}

// NewUplinkStateAdmissionWebhook creates the UplinkState creation validator.
func NewUplinkStateAdmissionWebhook() *UplinkStateAdmission {
	return &UplinkStateAdmission{}
}

var _ admission.Validator[*uplinkv1alpha1.UplinkState] = &UplinkStateAdmission{}

// ValidateCreate checks ownership and the canonical key before a node can reserve it.
func (a UplinkStateAdmission) ValidateCreate(ctx context.Context, state *uplinkv1alpha1.UplinkState) (admission.Warnings, error) {
	if err := a.validateWriter(ctx, state); err != nil {
		return nil, err
	}
	if len(state.Finalizers) != 0 {
		return nil, fmt.Errorf("OVN node identities may not set UplinkState finalizers")
	}
	return nil, nil
}

// ValidateUpdate checks that the DPU is bound to the host named in the existing UplinkState's spec.nodeName.
func (a UplinkStateAdmission) ValidateUpdate(ctx context.Context, oldState, newState *uplinkv1alpha1.UplinkState) (admission.Warnings, error) {
	if a.DPU == nil {
		return nil, nil // The admission policy handles ordinary updates.
	}
	if oldState.Spec != newState.Spec || oldState.Name != newState.Name {
		return nil, fmt.Errorf("UplinkState identity is immutable")
	}
	return nil, a.validateWriter(ctx, oldState)
}

// ValidateDelete checks the DPU binding of the object being deleted.
func (a UplinkStateAdmission) ValidateDelete(ctx context.Context, state *uplinkv1alpha1.UplinkState) (admission.Warnings, error) {
	if a.DPU == nil {
		return nil, nil // Includes RBAC-authorized garbage collection.
	}
	return nil, a.validateWriter(ctx, state)
}

func (a UplinkStateAdmission) validateWriter(ctx context.Context, state *uplinkv1alpha1.UplinkState) error {
	req, err := admission.RequestFromContext(ctx)
	if err != nil {
		return err
	}
	if state.Name != uplinkutil.StateName(state.Spec.UplinkName, state.Spec.NodeName) {
		return fmt.Errorf("UplinkState name must match its Uplink and node identity")
	}
	if a.DPU != nil {
		_, err = a.DPU.getBoundHost(ctx, req.UserInfo, state.Spec.NodeName)
		return err
	}
	identity, nodeName := nodeCertificateIdentity(req.UserInfo.Username)
	if identity == "" || nodeName == "" || nodeName != state.Spec.NodeName {
		return fmt.Errorf("only the owning OVN node identity may write UplinkState %q", state.Name)
	}
	return nil
}
