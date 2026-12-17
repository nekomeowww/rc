/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package volumeclaim

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ResizeState classifies the observed or attempted expansion state of a
// PersistentVolumeClaim.
type ResizeState string

const (
	// Ready indicates the PVC meets the desired capacity with no active resize.
	Ready ResizeState = "Ready"
	// ShrinkUnsupported indicates desired storage is smaller than the PVC's requested size.
	ShrinkUnsupported ResizeState = "ShrinkUnsupported"
	// Rejected indicates the API server permanently rejected the expansion patch.
	Rejected ResizeState = "Rejected"
	// Expanding indicates the volume controller is still expanding the volume.
	Expanding ResizeState = "Expanding"
	// FileSystemResizePending indicates the underlying volume grew and awaits node filesystem expansion.
	FileSystemResizePending ResizeState = "FileSystemResizePending"
	// ResizeError indicates the controller or node reported a resize error condition.
	ResizeError ResizeState = "ResizeError"
)

// ResizeResult reports the observed capacity and expansion state of a
// PersistentVolumeClaim.
type ResizeResult struct {
	State    ResizeState
	Capacity *resource.Quantity
	Message  string
}

// AllowsExpansion reports whether pvc's StorageClass sets allowVolumeExpansion
// to true. A nil PVC, unset StorageClassName, or missing StorageClass returns
// (false, nil).
func AllowsExpansion(
	ctx context.Context,
	reader client.Reader,
	pvc *corev1.PersistentVolumeClaim,
) (bool, error) {
	if pvc == nil || pvc.Spec.StorageClassName == nil || *pvc.Spec.StorageClassName == "" {
		return false, nil
	}

	name := *pvc.Spec.StorageClassName
	class := new(storagev1.StorageClass)

	err := reader.Get(ctx, client.ObjectKey{Name: name}, class)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}

		return false, fmt.Errorf("get StorageClass %s: %w", name, err)
	}

	return class.AllowVolumeExpansion != nil && *class.AllowVolumeExpansion, nil
}

// ObserveResize inspects pvc's status conditions and observed capacity relative
// to desired without mutating the claim.
func ObserveResize(pvc *corev1.PersistentVolumeClaim, desired resource.Quantity) ResizeResult {
	if pvc == nil {
		return ResizeResult{
			State: Ready,
		}
	}

	capacity := ObservedCapacity(pvc)

	var (
		hasFSPending    bool
		fsPendingMsg    string
		hasResizing     bool
		resizingMessage string
	)

	for index := range pvc.Status.Conditions {
		condition := &pvc.Status.Conditions[index]
		if condition.Status != corev1.ConditionTrue {
			continue
		}

		switch condition.Type {
		case corev1.PersistentVolumeClaimControllerResizeError, corev1.PersistentVolumeClaimNodeResizeError:
			msg := string(condition.Type)
			if condition.Message != "" {
				msg = fmt.Sprintf("%s: %s", condition.Type, condition.Message)
			}

			return ResizeResult{
				State:    ResizeError,
				Capacity: capacity,
				Message:  msg,
			}
		case corev1.PersistentVolumeClaimFileSystemResizePending:
			hasFSPending = true
			fsPendingMsg = condition.Message
		case corev1.PersistentVolumeClaimResizing:
			hasResizing = true
			resizingMessage = condition.Message
		default:
		}
	}

	if hasFSPending {
		if fsPendingMsg == "" {
			fsPendingMsg = fmt.Sprintf("PersistentVolumeClaim %s is waiting for online filesystem expansion to %s", pvc.Name, desired.String())
		}

		return ResizeResult{
			State:    FileSystemResizePending,
			Capacity: capacity,
			Message:  fsPendingMsg,
		}
	}

	if hasResizing {
		if resizingMessage == "" {
			resizingMessage = fmt.Sprintf("PersistentVolumeClaim %s is expanding to %s", pvc.Name, desired.String())
		}

		return ResizeResult{
			State:    Expanding,
			Capacity: capacity,
			Message:  resizingMessage,
		}
	}

	if capacity != nil && desired.Sign() > 0 && desired.Cmp(*capacity) > 0 {
		return ResizeResult{
			State:    Expanding,
			Capacity: capacity,
			Message:  fmt.Sprintf("PersistentVolumeClaim %s is expanding from %s to %s", pvc.Name, capacity.String(), desired.String()),
		}
	}

	return ResizeResult{
		State:    Ready,
		Capacity: capacity,
	}
}

// EnsureSize patches pvc's storage request upward to desired when needed and
// returns the resulting ResizeResult. Permanent API rejection (Invalid,
// BadRequest, Forbidden) is returned as ResizeResult{State: Rejected} with a
// nil error; transient API failures are returned as errors.
func EnsureSize(
	ctx context.Context,
	kubeClient client.Client,
	pvc *corev1.PersistentVolumeClaim,
	desired resource.Quantity,
) (ResizeResult, error) {
	if pvc == nil {
		return ResizeResult{
			State: Ready,
		}, nil
	}

	capacity := ObservedCapacity(pvc)
	if desired.Sign() <= 0 {
		return ObserveResize(pvc, desired), nil
	}

	current, hasCurrent := pvc.Spec.Resources.Requests[corev1.ResourceStorage]
	if hasCurrent && desired.Cmp(current) < 0 {
		return ResizeResult{
			State:    ShrinkUnsupported,
			Capacity: capacity,
			Message:  fmt.Sprintf("Requested storage size %s is smaller than PersistentVolumeClaim %s size %s", desired.String(), pvc.Name, current.String()),
		}, nil
	}

	if !hasCurrent || desired.Cmp(current) > 0 {
		before := pvc.DeepCopy()

		if pvc.Spec.Resources.Requests == nil {
			pvc.Spec.Resources.Requests = corev1.ResourceList{}
		}

		pvc.Spec.Resources.Requests[corev1.ResourceStorage] = desired.DeepCopy()

		err := kubeClient.Patch(ctx, pvc, client.MergeFrom(before))
		if err != nil {
			if IsResizeRejectedError(err) {
				return ResizeResult{
					State:    Rejected,
					Capacity: capacity,
					Message:  err.Error(),
				}, nil
			}

			return ResizeResult{}, fmt.Errorf("expand PersistentVolumeClaim %s to %s: %w", pvc.Name, desired.String(), err)
		}
	}

	return ObserveResize(pvc, desired), nil
}
