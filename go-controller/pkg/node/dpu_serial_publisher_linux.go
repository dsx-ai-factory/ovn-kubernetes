// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/util/retry"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/util"
)

// updateDPUSerialBinding publishes the discovered serial. If discovery or
// publication failed, clear any binding the host could not confirm.
func updateDPUSerialBinding(ctx context.Context, nodes coreclient.NodeInterface, nodeName, serial string) error {
	var publishErr error
	if serial != "" {
		publishErr = patchDPUSerialBinding(ctx, nodes, nodeName, serial, &serial)
		if publishErr == nil {
			return nil
		}
	}

	// Startup may have timed out. Give revocation its own bounded API attempt.
	clearErr := patchDPUSerialBinding(context.WithoutCancel(ctx), nodes, nodeName, serial, nil)
	return errors.Join(publishErr, clearErr)
}

func patchDPUSerialBinding(ctx context.Context, nodes coreclient.NodeInterface, nodeName, discovered string, desired *string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		node, err := nodes.Get(ctx, nodeName, metav1.GetOptions{})
		if err != nil {
			return err
		}
		current, present := node.Annotations[util.OVNNodeDPUSerial]
		// A timed-out publication, or another startup, may already have
		// installed the discovered serial. Preserve it even during cleanup.
		if (desired == nil && !present) || (discovered != "" && current == discovered) {
			return nil
		}

		// Guard against concurrent updates and Node recreation. On conflict,
		// read the new object before deciding whether it needs a patch.
		patch, err := json.Marshal(map[string]any{"metadata": map[string]any{
			"resourceVersion": node.ResourceVersion,
			"annotations":     map[string]*string{util.OVNNodeDPUSerial: desired},
		}})
		if err != nil {
			return err
		}
		_, err = nodes.Patch(ctx, nodeName, types.MergePatchType, patch, metav1.PatchOptions{}, "status")
		return err
	})
	if err != nil {
		return fmt.Errorf("updating %s on node %s: %w", util.OVNNodeDPUSerial, nodeName, err)
	}
	return nil
}
