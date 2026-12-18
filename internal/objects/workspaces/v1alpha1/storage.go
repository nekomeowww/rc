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
	"fmt"

	storagev1 "k8s.io/api/storage/v1"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func IsWaitForFirstConsumer(class *storagev1.StorageClass) bool {
	return class.VolumeBindingMode != nil && *class.VolumeBindingMode == storagev1.VolumeBindingWaitForFirstConsumer
}

func ObservedPVCResizeCondition(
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

func (cfg ReconciledManagerConfig) ArchivePlacement(workspace *workspacesv1alpha1.Workspace, resolved *ResolvedWorkspace) rcplatform.Placement {
	if resolved != nil && resolved.RuntimeDef != nil {
		placement := resolved.RuntimeDef.Placement
		// Archive hold Pods and push/restore Jobs always run on native runc.
		placement.RuntimeClassName = nil

		return placement
	}

	// Suspended Workspaces may have no active runtime plan. Keep the Docker
	// node constraints without inheriting the runner's RuntimeClass.
	in := runtimeDefinitionInput{
		NodeSelector: workspace.Spec.NodeSelector,
		Tolerations:  workspace.Spec.Tolerations,
		Affinity:     workspace.Spec.Affinity,
	}
	if cfg.DockerEnabled().ToValue() {
		in.Docker = &cfg.Docker
	}

	return in.resolvePlacement(runtimedef.PodRequirements{})
}

func ApplyStorageArchiveStatus(current *workspacesv1alpha1.Workspace, resolved *ResolvedWorkspace) {
	if resolved != nil && resolved.StorageArchiveStatus != nil {
		current.Status.StorageArchive = resolved.StorageArchiveStatus.DeepCopy()
	}
}
