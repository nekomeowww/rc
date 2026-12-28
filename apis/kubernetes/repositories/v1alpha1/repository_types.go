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
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// EDIT THIS FILE!  THIS IS SCAFFOLDING FOR YOU TO OWN!
// NOTE: json tags are required.  Any new fields you add must have json tags for the fields to be serialized.

const (
	// RepositoryConditionStorageReady reports whether the parent volume can
	// accept an exec request.
	RepositoryConditionStorageReady = "StorageReady"

	// RepositoryConditionReady summarizes the conditions that make a
	// Repository usable. It is True when StorageReady is True for the
	// current generation, and otherwise carries the reason of the first
	// condition that is not.
	RepositoryConditionReady = "Ready"

	// RepositoryConditionSubmodulesReady reports whether the last checkout
	// updated every submodule to its recorded commit. It is present only when
	// submodules are enabled, and a False message names each failed path.
	// StorageReady stays True only with failurePolicy Continue.
	RepositoryConditionSubmodulesReady = "SubmodulesReady"

	// RepositoryConditionDeletionBlocked is True only while a Repository with a
	// deletionTimestamp is still present and rc observes what it waits on. It
	// is absent otherwise. rc holds no finalizer on Repository, so it reports
	// Kubernetes garbage-collection waits: live Pods that use the parent volume
	// and the owned parent PVC itself.
	RepositoryConditionDeletionBlocked = "DeletionBlocked"
)

// Reasons of the DeletionBlocked condition on Worktree and Repository. The
// condition message names the blocking objects.
const (
	// DeletionBlockedReasonWaitingForMounts means Workspaces still reference or
	// hold admitted mounts of the volume.
	DeletionBlockedReasonWaitingForMounts = "WaitingForMounts"
	// DeletionBlockedReasonWaitingForWriter means a writer holds the volume
	// exclusively.
	DeletionBlockedReasonWaitingForWriter = "WaitingForWriter"
	// DeletionBlockedReasonWaitingForPods means non-terminal Pods still use the
	// volume.
	DeletionBlockedReasonWaitingForPods = "WaitingForPods"
	// DeletionBlockedReasonWaitingForVolume means the owned PVC is still
	// provisioning or is being deleted.
	DeletionBlockedReasonWaitingForVolume = "WaitingForVolume"
)

// RepositoryCredentialReference selects a Credential in the same namespace as
// the Repository.
type RepositoryCredentialReference struct {
	// name is the name of the Credential.
	// +kubebuilder:validation:MinLength=1
	// +required
	Name string `json:"name"`
}

// RepositoryRemoteSpec identifies the Git remote synchronized into a
// Repository.
// +kubebuilder:validation:XValidation:rule="!self.url.matches('(?i)^http://') || (has(self.allowInsecureHTTP) && self.allowInsecureHTTP)",message="allowInsecureHTTP must be true for an http:// remote"
// +kubebuilder:validation:XValidation:rule="!has(self.allowInsecureHTTP) || !self.allowInsecureHTTP || self.url.matches('(?i)^http://')",message="allowInsecureHTTP may only be set for an http:// remote"
type RepositoryRemoteSpec struct {
	// url is the Git remote URL.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=4096
	// +required
	URL string `json:"url"`

	// credentialRef selects a Credential in the same namespace.
	// +optional
	CredentialRef *RepositoryCredentialReference `json:"credentialRef,omitempty"`

	// allowInsecureHTTP explicitly permits an unencrypted HTTP remote.
	// +optional
	AllowInsecureHTTP bool `json:"allowInsecureHTTP,omitempty"`

	// TODO(repository-source-validation): Complete Git URL validation and
	// Credential compatibility checks are deferred until the sync controller
	// consumes this source contract.
}

// RepositorySubmodulesSpec configures Git submodule initialization during
// Repository synchronization. The presence of this object enables submodules.
type RepositorySubmodulesSpec struct {
	// recursive initializes nested submodules in addition to direct submodules.
	// +optional
	Recursive bool `json:"recursive,omitempty"`

	// failurePolicy decides what a submodule that cannot be updated, such as
	// one whose recorded commit no longer exists upstream, does to a checkout.
	// Fail, the default, leaves the Repository not ready rather than publishing
	// incomplete source state. Continue keeps the parent checkout ready and
	// reports each failed path on the SubmodulesReady condition.
	// +kubebuilder:default=Fail
	// +optional
	FailurePolicy RepositorySubmoduleFailurePolicy `json:"failurePolicy,omitempty"`
}

// RepositorySubmoduleFailurePolicy selects how a checkout treats a submodule
// that cannot be updated.
// +kubebuilder:validation:Enum=Fail;Continue
type RepositorySubmoduleFailurePolicy string

const (
	// RepositorySubmoduleFailurePolicyFail fails the checkout.
	RepositorySubmoduleFailurePolicyFail RepositorySubmoduleFailurePolicy = "Fail"
	// RepositorySubmoduleFailurePolicyContinue keeps the parent checkout ready.
	RepositorySubmoduleFailurePolicyContinue RepositorySubmoduleFailurePolicy = "Continue"
)

// RepositoryStorageSpec describes the persistent parent volume.
// +kubebuilder:validation:XValidation:rule="quantity(self.size).isGreaterThan(quantity('0'))",message="size must be greater than zero"
type RepositoryStorageSpec struct {
	// storageClassName is the StorageClass used to provision the parent volume.
	// +kubebuilder:validation:MinLength=1
	// +required
	StorageClassName string `json:"storageClassName"`

	// size is the requested capacity of the parent volume.
	// +required
	Size resource.Quantity `json:"size"`
}

// RepositorySpec defines the desired state of Repository.
type RepositorySpec struct {
	// remote identifies the Git remote synchronized into the Repository.
	// +required
	Remote RepositoryRemoteSpec `json:"remote"`

	// ref selects a full Git ref, or a full SHA-1 or SHA-256 commit. When
	// omitted, the remote's default branch is used.
	// +kubebuilder:validation:MaxLength=1024
	// +kubebuilder:validation:Pattern="^(refs/.+|[0-9A-Fa-f]{40}|[0-9A-Fa-f]{64})$"
	// +optional
	Ref string `json:"ref,omitempty"`

	// submodules configures optional Git submodule initialization. When omitted,
	// the Repository synchronizes only the parent checkout.
	// +optional
	Submodules *RepositorySubmodulesSpec `json:"submodules,omitempty"`

	// storage configures the persistent parent volume.
	// +required
	Storage RepositoryStorageSpec `json:"storage"`
}

// RepositoryStatus defines the observed state of Repository.
type RepositoryStatus struct {
	// observedGeneration is the latest Repository generation reflected by this
	// status. This is Kubernetes object bookkeeping, not a Repository data
	// generation.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// volumeClaimName is the name of the parent PersistentVolumeClaim.
	// +optional
	VolumeClaimName string `json:"volumeClaimName,omitempty"`

	// lastUpdatedAt is the completion time of the last successful Git
	// synchronization Job that updated the parent volume.
	// +optional
	LastUpdatedAt *metav1.Time `json:"lastUpdatedAt,omitempty"`

	// access mirrors the parent volume's reservations. It is written by the
	// Repository controller and is not a lock.
	// +optional
	Access *RepositoryAccessStatus `json:"access,omitempty"`

	// conditions represent the current state of the Repository resource.
	// Each condition has a unique type and reflects the status of a specific aspect of the resource.
	//
	// Standard condition types include:
	// - "Available": the resource is fully functional
	// - "Progressing": the resource is being created or updated
	// - "Degraded": the resource failed to reach or maintain its desired state
	//
	// The status of each condition is one of True, False, or Unknown.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=".status.conditions[?(@.type=='StorageReady')].status"
// +kubebuilder:printcolumn:name="Remote",type=string,JSONPath=".spec.remote.url"
// +kubebuilder:printcolumn:name="Ref",type=string,JSONPath=".spec.ref"
// +kubebuilder:printcolumn:name="Updated",type=date,JSONPath=".status.lastUpdatedAt"
// +kubebuilder:printcolumn:name="Volume",type=string,JSONPath=".status.volumeClaimName"
// +kubebuilder:printcolumn:name="Access",type=string,JSONPath=".status.access.mode"
// +kubebuilder:printcolumn:name="Blocked",type=string,JSONPath=".status.conditions[?(@.type=='DeletionBlocked')].reason",priority=1

// Repository is a Git remote mirrored into a persistent parent volume in its
// namespace. The controller clones the remote into that volume, and a
// RepositorySync synchronizes it again later. Worktrees clone from the parent
// volume, and Workspaces can mount a Repository read-only.
type Repository struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of Repository
	// +required
	Spec RepositorySpec `json:"spec"`

	// status defines the observed state of Repository
	// +optional
	Status RepositoryStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// RepositoryList contains a list of Repository
type RepositoryList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`

	Items []Repository `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Repository{}, &RepositoryList{})
		return nil
	})
}
