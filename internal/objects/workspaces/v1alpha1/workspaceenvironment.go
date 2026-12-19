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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/podresize"
)

// EnvironmentManagedByLabel marks every object a WorkspaceEnvironment owns.
const (
	EnvironmentManagedByLabel           = workspacesv1alpha1.EnvironmentLabel
	EnvironmentEditorTopologyAnnotation = "workspaces.rc.ayaka.io/editor-topology"
)

// ReasonImageRequired reports a Workspace or an Environment without an
// image to run.
const ReasonImageRequired = "ImageRequired"

func ApplyEnvironmentDraftCondition(environment *workspacesv1alpha1.WorkspaceEnvironment, reason string, message string) {
	meta.SetStatusCondition(&environment.Status.Conditions, metav1.Condition{
		Type:               workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: environment.Generation,
		Reason:             reason,
		Message:            message,
	})
}

func NewEnvironmentClaim(environment *workspacesv1alpha1.WorkspaceEnvironment, name, source string, volumeMode corev1.PersistentVolumeMode, storageClassName string) *corev1.PersistentVolumeClaim {
	storage := environment.Spec.Storage
	claim := &corev1.PersistentVolumeClaim{
		Name:      name,
		Namespace: environment.Namespace,
		Labels: map[string]string{
			EnvironmentManagedByLabel: environment.Name,
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      storage.AccessModesOrDefault(),
			StorageClassName: StorageClassNamePointer(storageClassName),
			VolumeMode:       &volumeMode,
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: storage.Size},
			},
		},
	}
	if source != "" {
		claim.Spec.DataSource = &corev1.TypedLocalObjectReference{Kind: PersistentVolumeClaimKind, Name: source}
	}

	return claim
}

func EnvironmentClaimMatches(claim *corev1.PersistentVolumeClaim, storage workspacesv1alpha1.PersistentStorageSpec, source string) bool {
	if !environmentStorageMatches(claim, storage) {
		return false
	}

	if source == "" {
		return claim.Spec.DataSource == nil
	}

	return claim.Spec.DataSource != nil && claim.Spec.DataSource.Kind == "PersistentVolumeClaim" && claim.Spec.DataSource.Name == source
}

func EnvironmentStorageShapeMatches(claim *corev1.PersistentVolumeClaim, storage workspacesv1alpha1.PersistentStorageSpec) bool {
	if storage.StorageClassName != "" && (claim.Spec.StorageClassName == nil || *claim.Spec.StorageClassName != storage.StorageClassName) {
		return false
	}

	if storage.VolumeMode != nil && ptr.Deref(claim.Spec.VolumeMode, corev1.PersistentVolumeFilesystem) != *storage.VolumeMode {
		return false
	}

	if !equalAccessModes(claim.Spec.AccessModes, storage.AccessModesOrDefault()) {
		return false
	}

	quantity, ok := claim.Spec.Resources.Requests[corev1.ResourceStorage]
	if !ok || storage.Size.Cmp(quantity) < 0 {
		return false
	}

	return true
}

func environmentStorageMatches(claim *corev1.PersistentVolumeClaim, storage workspacesv1alpha1.PersistentStorageSpec) bool {
	if !EnvironmentStorageShapeMatches(claim, storage) {
		return false
	}

	quantity, ok := claim.Spec.Resources.Requests[corev1.ResourceStorage]

	return ok && quantity.Cmp(storage.Size) == 0
}

//nolint:tagliatelle // topology hash preserves existing Go field names
func EnvironmentEditorTopologyHash(environment *workspacesv1alpha1.WorkspaceEnvironment) (string, error) {
	topology := struct {
		OS               corev1.OSName
		Image            string
		Scope            workspacesv1alpha1.EnvironmentScope
		NodeSelector     map[string]string
		Tolerations      []corev1.Toleration
		Resources        corev1.ResourceRequirements
		ResourceQoSClass corev1.PodQOSClass             `json:",omitempty"`
		ResizePolicy     []corev1.ContainerResizePolicy `json:",omitempty"`
	}{
		OS:               environment.Spec.OS,
		Image:            environment.EditorImage(),
		Scope:            environment.Spec.Scope,
		NodeSelector:     environment.Spec.NodeSelector,
		Tolerations:      environment.Spec.Tolerations,
		Resources:        podresize.NonResizableResources(environment.Spec.Resources),
		ResourceQoSClass: resourceQoSClass(environment.Spec.Resources),
		ResizePolicy:     environment.Spec.ResizePolicy,
	}

	data, err := json.Marshal(topology) //nolint:musttag // topology hash preserves existing Go field names
	if err != nil {
		return "", fmt.Errorf("marshal WorkspaceEnvironment editor topology: %w", err)
	}

	sum := sha256.Sum256(data)

	return hex.EncodeToString(sum[:]), nil
}

func ApplyEnvironmentStorageResizeStatus(
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	capacity *resource.Quantity,
	condition *metav1.Condition,
) {
	if capacity != nil {
		environment.Status.StorageCapacity = capacity
	}

	if condition != nil {
		updated := *condition
		updated.ObservedGeneration = environment.Generation
		meta.SetStatusCondition(&environment.Status.Conditions, updated)
	} else {
		meta.RemoveStatusCondition(&environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionStorageResizing)
	}
}

func ApplyEnvironmentResourceResizeStatus(
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	allocated *corev1.ResourceRequirements,
	condition *metav1.Condition,
) {
	environment.Status.AllocatedResources = allocated

	if condition != nil {
		updated := *condition
		updated.ObservedGeneration = environment.Generation
		meta.SetStatusCondition(&environment.Status.Conditions, updated)
	} else {
		meta.RemoveStatusCondition(&environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionResourcesResizing)
	}
}

func equalAccessModes(left []corev1.PersistentVolumeAccessMode, right []corev1.PersistentVolumeAccessMode) bool {
	if len(left) != len(right) {
		return false
	}

	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}

	return true
}

func ApplyEnvironmentStatus(
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	revision int64,
	image string,
	claimName string,
	conditionStatus metav1.ConditionStatus,
	reason string,
	message string,
	storage *metav1.Condition,
) {
	environment.Status.ObservedGeneration = environment.Generation
	environment.Status.CurrentRevision = revision
	environment.Status.CurrentImage = image
	environment.Status.CurrentVolumeClaimName = claimName
	EnsureCurrentEnvironmentRevision(environment)
	meta.SetStatusCondition(&environment.Status.Conditions, metav1.Condition{
		Type:               workspacesv1alpha1.WorkspaceEnvironmentConditionReady,
		Status:             conditionStatus,
		ObservedGeneration: environment.Generation,
		Reason:             reason,
		Message:            message,
	})

	if storage != nil {
		storage.ObservedGeneration = environment.Generation
		meta.SetStatusCondition(&environment.Status.Conditions, *storage)
	}
}
