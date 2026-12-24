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

package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

const (
	// WorktreeConditionVolumeReady reports whether the cloned child PVC can be
	// mounted. Temporary Workspace Worktrees may become volume-ready before the
	// runtime initializes their Git branch.
	WorktreeConditionVolumeReady = "VolumeReady"

	// WorktreeConditionCheckoutReady reports whether the isolated Git checkout
	// in the child volume is initialized, by the bootstrap Job or by the
	// Workspace runtime of a Temporary Workspace Worktree. Once True it stays
	// True: the checkout is never redone.
	WorktreeConditionCheckoutReady = "CheckoutReady"

	// WorktreeConditionReady reports whether the child volume and its isolated
	// Git checkout are ready for a workload to mount. It is derived from
	// VolumeReady and CheckoutReady, and copies the reason of the first one
	// that is not True.
	WorktreeConditionReady = "Ready"

	// WorktreeConditionDeletionBlocked is True only while the Worktree has a
	// deletionTimestamp and its controller's finalizer is waiting. It is absent
	// otherwise. Reasons are the DeletionBlockedReason* constants.
	WorktreeConditionDeletionBlocked = "DeletionBlocked"

	// WorktreeConditionInUse reports whether a Workspace, a WorktreeExec or a
	// Pod currently uses the Worktree. status.usedBy lists admitted holders.
	WorktreeConditionInUse = "InUse"
)

// Reasons of the InUse condition.
const (
	// WorktreeReasonMountedByWorkspace means a Workspace holds a mount.
	WorktreeReasonMountedByWorkspace = "MountedByWorkspace"
	// WorktreeReasonWriterExec means a WorktreeExec holds the Worktree writer.
	WorktreeReasonWriterExec = "WriterExec"
	// WorktreeReasonPodConsumer means only a Pod outside rc's hold set uses
	// the volume.
	WorktreeReasonPodConsumer = "PodConsumer"
	// WorktreeReasonIdle means nothing uses the Worktree.
	WorktreeReasonIdle = "Idle"
)

// Storage failure reasons. Both VolumeReady and Ready are False with these
// reasons. Other storage-owning kinds use the same reason names on their
// storage condition (for example StorageReady).
const (
	// WorktreeReasonVolumeClaimLost means the recorded child PVC is missing.
	// The controller does not create a replacement checkout.
	WorktreeReasonVolumeClaimLost = "VolumeClaimLost"
	// WorktreeReasonVolumeClaimConflict means the PVC selected for this
	// Worktree is not controlled by this Worktree incarnation.
	WorktreeReasonVolumeClaimConflict = "VolumeClaimConflict"
)

// WorktreeStorageSpec optionally overrides the storage inherited from the
// actual source PVC, with the Repository size as a desired default.
type WorktreeStorageSpec struct {
	// storageClassName is the StorageClass used to provision the child volume.
	// When omitted, it inherits the actual source PVC class. A different class
	// requires compatible CSI cloning support; rc does not infer capabilities.
	// +kubebuilder:validation:MinLength=1
	// +optional
	StorageClassName string `json:"storageClassName,omitempty"`

	// size is the requested capacity of the child volume. When omitted, it is
	// the maximum of Repository size, source PVC request, and source capacity.
	// An explicit size below either source value is rejected before PVC creation.
	// Planning waits until the source is Bound and reports a positive capacity.
	// +kubebuilder:validation:XValidation:rule="quantity(self).isGreaterThan(quantity('0'))",message="size must be greater than zero"
	// +optional
	Size *resource.Quantity `json:"size,omitempty"`

	// accessModes controls how workloads may mount the child volume. When
	// omitted, it inherits the actual source PVC access modes (normally RWO).
	// Explicit RWX remains available for drivers that support it. The previous
	// parallel inspection Pod default was removed because it assumed CSI RWX
	// support; inspection must respect the volume's mount and scheduling limits.
	// +kubebuilder:validation:Items:Enum=ReadWriteOnce;ReadOnlyMany;ReadWriteMany;ReadWriteOncePod
	// +optional
	AccessModes []corev1.PersistentVolumeAccessMode `json:"accessModes,omitempty"`
}

// WorktreeSpec defines one independent child volume and the Git checkout that
// is initialized in its cloned Repository root.
// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec is immutable; recreate the Worktree to change its source or Git checkout options"
// +kubebuilder:validation:XValidation:rule="!(has(self.branch) && has(self.resetBranch))",message="branch and resetBranch are mutually exclusive"
// +kubebuilder:validation:XValidation:rule="!has(self.lockReason) || (has(self.lock) && self.lock)",message="lockReason requires lock=true"
type WorktreeSpec struct {
	// repositoryRef selects the Repository parent PVC to clone.
	// +required
	RepositoryRef RepositoryReference `json:"repositoryRef"`

	// branch creates a new local branch in the child Git repository.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=1024
	// +optional
	Branch string `json:"branch,omitempty"`

	// resetBranch creates or resets a local branch in the child Git repository.
	// This is the destructive -B equivalent.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=1024
	// +optional
	ResetBranch string `json:"resetBranch,omitempty"`

	// ref is the commit-ish selected for the isolated checkout.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=1024
	// +optional
	Ref string `json:"ref,omitempty"`

	// detach creates a detached HEAD checkout.
	// +optional
	Detach bool `json:"detach,omitempty"`

	// orphan creates an unborn branch.
	// +optional
	Orphan bool `json:"orphan,omitempty"`

	// noCheckout initializes Git metadata without populating files.
	// +optional
	NoCheckout bool `json:"noCheckout,omitempty"`

	// lock records Git worktree lock intent. An isolated checkout root cannot be
	// pruned as linked-worktree metadata, so it needs no additional Git lock.
	// +optional
	Lock bool `json:"lock,omitempty"`

	// lockReason records why lock intent was requested.
	// +kubebuilder:validation:MaxLength=1024
	// +optional
	LockReason string `json:"lockReason,omitempty"`

	// storage optionally overrides creation-time clone storage defaults.
	// Subsequent parent changes do not alter an existing independent child PVC.
	// +optional
	Storage *WorktreeStorageSpec `json:"storage,omitempty"`
}

// WorktreeStatus defines the observed state of Worktree.
type WorktreeStatus struct {
	// observedGeneration is the latest Worktree API generation reflected by
	// this status. It is Kubernetes object bookkeeping, not a Repository data
	// generation.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// sourceVolumeClaimName is the parent PVC cloned when this Worktree was
	// created.
	// +optional
	SourceVolumeClaimName string `json:"sourceVolumeClaimName,omitempty"`

	// volumeClaimName is the child PVC containing the independent Git copy.
	// +optional
	VolumeClaimName string `json:"volumeClaimName,omitempty"`

	// worktreePath is the path inside the child PVC containing the isolated Git
	// checkout.
	// +optional
	WorktreePath string `json:"worktreePath,omitempty"`

	// jobName is the bootstrap Job that initialized the cloned Repository root.
	// It is empty when a Temporary Workspace runtime performs initialization.
	// +optional
	JobName string `json:"jobName,omitempty"`

	// usedBy mirrors the Worktree hold set: admitted Workspace mounts and
	// writers. It is written by the Worktree controller and is not a lock.
	// +listType=atomic
	// +optional
	UsedBy []UsageReference `json:"usedBy,omitempty"`

	// conditions represent the current state of the Worktree resource.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:selectablefield:JSONPath=".spec.repositoryRef.name"
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="Repository",type=string,JSONPath=".spec.repositoryRef.name"
// +kubebuilder:printcolumn:name="Volume",type=string,JSONPath=".status.volumeClaimName"
// +kubebuilder:printcolumn:name="Path",type=string,JSONPath=".status.worktreePath"
// +kubebuilder:printcolumn:name="In-Use",type=string,JSONPath=".status.conditions[?(@.type=='InUse')].status"
// +kubebuilder:printcolumn:name="Usage",type=string,JSONPath=".status.conditions[?(@.type=='InUse')].reason",priority=1
// +kubebuilder:printcolumn:name="Blocked",type=string,JSONPath=".status.conditions[?(@.type=='DeletionBlocked')].reason",priority=1
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=".metadata.creationTimestamp"
type Worktree struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of Worktree
	// +required
	Spec WorktreeSpec `json:"spec"`

	// status defines the observed state of Worktree
	// +optional
	Status WorktreeStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// WorktreeList contains a list of Worktree.
type WorktreeList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`

	Items []Worktree `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Worktree{}, &WorktreeList{})
		return nil
	})
}
