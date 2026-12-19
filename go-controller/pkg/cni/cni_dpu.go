// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cni

import (
	"encoding/json"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	corev1listers "k8s.io/client-go/listers/core/v1"
	"k8s.io/klog/v2"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/kube"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/types"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/util"
)

// updatePodDPUConnDetailsWithRetry update the pod annotation with the given connection details for the NAD in
// the PodRequest. If the dpuConnDetails argument is nil, delete the NAD's DPU connection details annotation instead.
func (pr *PodRequest) updatePodDPUConnDetailsWithRetry(kube kube.Interface, podLister corev1listers.PodLister, pod *corev1.Pod, dpuConnDetails *util.DPUConnectionDetails) error {
	klog.Infof("Updating pod %s/%s with connection details (%+v) for NAD %s", pod.Namespace, pod.Name, dpuConnDetails, pr.nadKey)
	err := util.UpdatePodDPUConnDetailsWithRetry(
		pr.ctx,
		podLister,
		kube,
		pod,
		dpuConnDetails,
		pr.nadKey,
	)
	return err
}

// removeDPUConnDetailsForSandbox checks sandbox ownership on each update attempt.
// The same pod UID can acquire a new sandbox while an old DEL is still running.
func (pr *PodRequest) removeDPUConnDetailsForSandbox(pod *corev1.Pod) (*corev1.Pod, func(), error) {
	details, err := util.UnmarshalPodDPUConnDetailsAllNetworks(pod.Annotations)
	if err != nil {
		return nil, nil, err
	}

	// Default-network DEL also cleans up the primary UDN for this sandbox.
	// A secondary-network DEL owns only its requested NAD.
	changed := false
	for nadKey, entry := range details {
		if pr.netName != types.DefaultNetworkName && nadKey != pr.nadKey {
			continue
		}
		if entry.SandboxId == pr.SandboxID {
			delete(details, nadKey)
			changed = true
		}
	}
	if !changed {
		return nil, nil, nil
	}

	if len(details) == 0 {
		delete(pod.Annotations, util.DPUConnectionDetailsAnnot)
	} else {
		value, err := json.Marshal(details)
		if err != nil {
			return nil, nil, err
		}
		pod.Annotations[util.DPUConnectionDetailsAnnot] = string(value)
	}
	return pod, nil, nil
}

// allocateDPUConnectionDetails allocates the connection details of the request's
// VF; ovnkube-node running on the DPU plumbs the pod's representor from them.
func (pr *PodRequest) allocateDPUConnectionDetails(vfNetdevName string) (*util.DPUConnectionDetails, error) {
	if pr.CNIConf.DeviceID == "" {
		return nil, fmt.Errorf("DeviceID must be set for Pod request with DPU")
	}

	details, err := util.GetDPUOps().ResolveDeviceDetails(pr.CNIConf.DeviceID)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve device details for %s: %v", pr.CNIConf.DeviceID, err)
	}

	// Get pfMAC
	pfPciAddress, err := util.GetSriovnetOps().GetPfPciFromVfPci(pr.CNIConf.DeviceID)
	if err != nil {
		return nil, err
	}

	pfNetdev, err := util.GetNetdevNameFromDeviceId(pfPciAddress, pr.deviceInfo)
	if err != nil {
		return nil, fmt.Errorf("failed to get the PF name from the PCI Address: %s, %v", pfPciAddress, err)
	}
	pfLink, err := util.GetNetLinkOps().LinkByName(pfNetdev)
	if err != nil {
		return nil, fmt.Errorf("failed to get netlink object for link name: %s, %v", pfNetdev, err)
	}

	return &util.DPUConnectionDetails{
		PfId:         fmt.Sprint(details.PfId),
		VfId:         fmt.Sprint(details.FuncId),
		PfMAC:        pfLink.Attrs().HardwareAddr.String(),
		SandboxId:    pr.SandboxID,
		VfNetdevName: vfNetdevName,
	}, nil
}
