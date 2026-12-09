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

package workspaces

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

// reconcilePersistentVolumeClaimSize expands claim online when desired exceeds
// the PVC's requested storage size, and reports the actual capacity and any
// active or rejected expansion condition.
func reconcilePersistentVolumeClaimSize(
	ctx context.Context,
	cur client.Client,
	claim *corev1.PersistentVolumeClaim,
	desired resource.Quantity,
) (*resource.Quantity, *metav1.Condition, error) {
	capacity := observedStorageCapacity(claim)
	if desired.Sign() <= 0 {
		return capacity, observedPVCResizeCondition(claim, desired, capacity), nil
	}

	current, hasCurrent := claim.Spec.Resources.Requests[corev1.ResourceStorage]
	if hasCurrent && desired.Cmp(current) < 0 {
		return capacity, &metav1.Condition{
			Type:    workspacesv1alpha1.ConditionStorageResizing,
			Status:  metav1.ConditionFalse,
			Reason:  workspacesv1alpha1.ReasonStorageShrinkUnsupported,
			Message: fmt.Sprintf("Requested storage size %s is smaller than PersistentVolumeClaim %s size %s", desired.String(), claim.Name, current.String()),
		}, nil
	}

	if !hasCurrent || desired.Cmp(current) > 0 {
		before := claim.DeepCopy()

		if claim.Spec.Resources.Requests == nil {
			claim.Spec.Resources.Requests = corev1.ResourceList{}
		}

		claim.Spec.Resources.Requests[corev1.ResourceStorage] = desired.DeepCopy()

		err := cur.Patch(ctx, claim, client.MergeFrom(before))
		if err != nil {
			if isPVCResizeRejectedError(err) {
				log.FromContext(ctx).Info("API server rejected PersistentVolumeClaim expansion", "pvc", claim.Name, "message", err.Error())

				return capacity, &metav1.Condition{
					Type:    workspacesv1alpha1.ConditionStorageResizing,
					Status:  metav1.ConditionFalse,
					Reason:  workspacesv1alpha1.ReasonStorageResizeUnsupported,
					Message: err.Error(),
				}, nil
			}

			return nil, nil, fmt.Errorf("expand PersistentVolumeClaim %s to %s: %w", claim.Name, desired.String(), err)
		}

		log.FromContext(ctx).Info("Expanded PersistentVolumeClaim", "pvc", claim.Name, "size", desired.String())
	}

	capacity = observedStorageCapacity(claim)

	return capacity, observedPVCResizeCondition(claim, desired, capacity), nil
}

func observedStorageCapacity(claim *corev1.PersistentVolumeClaim) *resource.Quantity {
	if claim == nil {
		return nil
	}

	quantity, ok := claim.Status.Capacity[corev1.ResourceStorage]
	if !ok || quantity.Sign() <= 0 {
		return nil
	}

	copied := quantity.DeepCopy()

	return &copied
}

func observedPVCResizeCondition(
	claim *corev1.PersistentVolumeClaim,
	desired resource.Quantity,
	capacity *resource.Quantity,
) *metav1.Condition {
	for index := range claim.Status.Conditions {
		condition := &claim.Status.Conditions[index]
		if condition.Status != corev1.ConditionTrue {
			continue
		}

		switch condition.Type {
		case corev1.PersistentVolumeClaimResizing:
			message := condition.Message
			if message == "" {
				message = fmt.Sprintf("PersistentVolumeClaim %s is expanding to %s", claim.Name, desired.String())
			}

			return &metav1.Condition{
				Type:    workspacesv1alpha1.ConditionStorageResizing,
				Status:  metav1.ConditionTrue,
				Reason:  workspacesv1alpha1.ReasonStorageResizing,
				Message: message,
			}
		case corev1.PersistentVolumeClaimFileSystemResizePending:
			message := condition.Message
			if message == "" {
				message = fmt.Sprintf("PersistentVolumeClaim %s is waiting for online filesystem expansion to %s", claim.Name, desired.String())
			}

			return &metav1.Condition{
				Type:    workspacesv1alpha1.ConditionStorageResizing,
				Status:  metav1.ConditionTrue,
				Reason:  workspacesv1alpha1.ReasonStorageFileSystemResizePending,
				Message: message,
			}
		default:
		}
	}

	if capacity != nil && desired.Sign() > 0 && desired.Cmp(*capacity) > 0 {
		return &metav1.Condition{
			Type:    workspacesv1alpha1.ConditionStorageResizing,
			Status:  metav1.ConditionTrue,
			Reason:  workspacesv1alpha1.ReasonStorageResizing,
			Message: fmt.Sprintf("PersistentVolumeClaim %s is expanding from %s to %s", claim.Name, capacity.String(), desired.String()),
		}
	}

	return nil
}

func isPVCResizeRejectedError(err error) bool {
	return errors.IsInvalid(err) || errors.IsBadRequest(err) || errors.IsForbidden(err)
}
