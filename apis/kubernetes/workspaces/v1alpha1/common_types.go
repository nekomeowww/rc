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
)

const (
	// ConditionReady reports whether a Workspace resource can serve new work.
	ConditionReady = "Ready"
	// ConditionOutdated reports whether a Workspace was cloned from an older
	// Environment revision or image value.
	ConditionOutdated = "Outdated"
	// ConditionStorageReady reports whether the target's persistent volume claim
	// exists, is owned by the target, and is bound.
	ConditionStorageReady = "StorageReady"
	// ConditionResourcesResizing reports whether an in-place CPU or memory
	// resize is in progress or blocked on the running runtime Pod.
	ConditionResourcesResizing = "ResourcesResizing"
	// ConditionStorageResizing reports whether persistent volume expansion is
	// in progress or blocked on the target's home PersistentVolumeClaim.
	ConditionStorageResizing = "StorageResizing"
)

// Condition reasons published by the workspaces controllers.
const (
	// ReasonVolumeClaimBound means StorageReady=True.
	ReasonVolumeClaimBound = "VolumeClaimBound"
	// ReasonWaitForFirstConsumerUnsupported means StorageReady=False because the
	// PVC's StorageClass, such as local-path, binds a volume only once a Pod
	// uses it. rc creates the runtime only after its home volume is bound, so
	// the Workspace needs a StorageClass with Immediate binding.
	ReasonWaitForFirstConsumerUnsupported = "WaitForFirstConsumerUnsupported"
	// ReasonVolumeClaimLost means a previously recorded PVC no longer exists. The
	// controller does not recreate it, because that would silently discard state.
	ReasonVolumeClaimLost = "VolumeClaimLost"
	// ReasonVolumeClaimConflict means the PVC is not controlled by this target
	// incarnation or is terminating.
	ReasonVolumeClaimConflict = "VolumeClaimConflict"
	// ReasonResizeInProgress means the kubelet is applying an in-place CPU or
	// memory resize to the running Pod.
	ReasonResizeInProgress = "ResizeInProgress"
	// ReasonResizeDeferred means the node cannot satisfy the requested in-place
	// resize right now and will retry when capacity frees up.
	ReasonResizeDeferred = "Deferred"
	// ReasonResizeInfeasible means the current node cannot satisfy the requested
	// in-place resize; recreating the Pod on a larger node is required.
	ReasonResizeInfeasible = "Infeasible"
	// ReasonResizeRejected means the API server rejected the pods/resize patch.
	ReasonResizeRejected = "ResizeRejected"
	// ReasonStorageResizing means the storage provisioner is expanding the PVC.
	ReasonStorageResizing = "Resizing"
	// ReasonStorageFileSystemResizePending means the underlying volume expanded
	// and awaits online filesystem expansion on the node.
	ReasonStorageFileSystemResizePending = "FileSystemResizePending"
	// ReasonStorageResizeUnsupported means the StorageClass or API server
	// rejected expanding the PVC.
	ReasonStorageResizeUnsupported = "ResizeUnsupported"
	// ReasonStorageShrinkUnsupported means the requested storage size is smaller
	// than the existing PVC's requested size.
	ReasonStorageShrinkUnsupported = "ShrinkUnsupported"
)

// LocalReference selects an rc resource in the same namespace.
type LocalReference struct {
	// name is the metadata.name of the referenced resource.
	// +kubebuilder:validation:MinLength=1
	// +required
	Name string `json:"name"`
}

// PersistentStorageSpec configures an rc-managed PersistentVolumeClaim.
type PersistentStorageSpec struct {
	// storageClassName is the StorageClass used to provision the volume. When
	// omitted, Kubernetes selects the cluster default StorageClass.
	// +optional
	StorageClassName string `json:"storageClassName,omitempty"`

	// size is the requested storage capacity. Increasing size expands the
	// underlying PersistentVolumeClaim online when the StorageClass supports
	// volume expansion; shrinking is not supported.
	// +kubebuilder:validation:XValidation:rule="quantity(self).isGreaterThan(quantity('0'))",message="size must be greater than zero"
	// +kubebuilder:validation:XValidation:rule="quantity(self).compareTo(quantity(oldSelf)) >= 0",message="storage size cannot be decreased"
	// +required
	Size resource.Quantity `json:"size"`

	// accessModes controls how the volume may be mounted. rc defaults to
	// ReadWriteOnce when this field is omitted.
	// +kubebuilder:validation:Items:Enum=ReadWriteOnce;ReadOnlyMany;ReadWriteMany;ReadWriteOncePod
	// +optional
	AccessModes []corev1.PersistentVolumeAccessMode `json:"accessModes,omitempty"`

	// volumeMode controls whether the volume is exposed as a filesystem or a
	// block device. Defaults to Filesystem when omitted. Block mode attaches
	// the raw block device (virtio-blk under Kata) and mounts ext4 inside the
	// runtime Pod, avoiding virtiofs small-file overhead.
	// +kubebuilder:validation:Enum=Filesystem;Block
	// +optional
	VolumeMode *corev1.PersistentVolumeMode `json:"volumeMode,omitempty"`

	// archive configures incremental S3 archiving (kopia) of the home volume
	// while the Workspace is suspended.
	// +optional
	Archive *StorageArchiveSpec `json:"archive,omitempty"`
}

// WorkspaceStorageArchiveState reports the archive lifecycle state of a
// Workspace home volume.
type WorkspaceStorageArchiveState string

const (
	WorkspaceStorageArchiveStateActive        WorkspaceStorageArchiveState = "Active"
	WorkspaceStorageArchiveStateWarmSuspended WorkspaceStorageArchiveState = "WarmSuspended"
	WorkspaceStorageArchiveStateArchiving     WorkspaceStorageArchiveState = "Archiving"
	WorkspaceStorageArchiveStateArchived      WorkspaceStorageArchiveState = "Archived"
	WorkspaceStorageArchiveStateRestoring     WorkspaceStorageArchiveState = "Restoring"
)

// StorageArchiveSpec configures kopia archiving of a suspended home volume to
// an object-storage backend.
type StorageArchiveSpec struct {
	// enabled turns on warm-suspend hold and kopia archiving for the home volume.
	// +optional
	Enabled bool `json:"enabled,omitempty"`

	// afterSuspended is how long a suspended Workspace keeps its local PVC warm
	// before archiving and deleting the local PVC. Defaults to 1h when omitted;
	// zero archives immediately on suspend.
	// +optional
	AfterSuspended *metav1.Duration `json:"afterSuspended,omitempty"`

	// prefix overrides the object-store key prefix for this Workspace's kopia
	// repository. When omitted, defaults to "<cluster>/<namespace>/<workspace>".
	// +optional
	Prefix string `json:"prefix,omitempty"`

	// s3 configures an AWS S3 or S3-compatible (such as Garage, MinIO, or R2)
	// archive target. When omitted, cluster-level controller defaults apply.
	// +optional
	S3 *S3ArchiveTarget `json:"s3,omitempty"`

	// volumeSnapshot configures CSI VolumeSnapshot archiving (for example AWS
	// EBS incremental snapshots with lazy-loading restores) instead of
	// streaming home volume contents to S3.
	// +optional
	VolumeSnapshot *VolumeSnapshotArchiveTarget `json:"volumeSnapshot,omitempty"`

	// image optionally overrides the kopia container image used by the
	// restore-home initContainer and archive-push Job. When omitted, the
	// controller's RC_ARCHIVE_KOPIA_IMAGE default applies.
	// +optional
	Image string `json:"image,omitempty"`

	// imagePullPolicy controls when kubelet pulls the kopia archive/restore
	// image. When omitted, Kubernetes applies its default pull policy.
	// +kubebuilder:validation:Enum=Always;Never;IfNotPresent
	// +optional
	ImagePullPolicy corev1.PullPolicy `json:"imagePullPolicy,omitempty"`

	// imagePullSecrets lists additional Secrets in the same namespace used to
	// pull the archive/restore image. These are merged with any
	// Workspace.spec.imagePullSecrets.
	// +optional
	ImagePullSecrets []corev1.LocalObjectReference `json:"imagePullSecrets,omitempty"`

	// env supplies additional or overriding environment variables for the kopia
	// restore-home initContainer and archive-push Job container (for example
	// GOMEMLIMIT, GOGC, or KOPIA_* tuning variables). Entries with the same
	// name override controller-generated defaults.
	// +listType=map
	// +listMapKey=name
	// +optional
	Env []corev1.EnvVar `json:"env,omitempty"`

	// resources optionally overrides the compute requests and limits of the
	// kopia restore-home initContainer and archive-push Job container. Omitted
	// keys fall back to the controller's RC_ARCHIVE_KOPIA_* defaults.
	// +optional
	Resources *corev1.ResourceRequirements `json:"resources,omitempty"`

	// restoreParallel optionally overrides the kopia snapshot restore
	// concurrency (--parallel) for this Workspace. When omitted, the
	// controller's RC_ARCHIVE_RESTORE_PARALLEL default applies.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=64
	// +optional
	RestoreParallel *int32 `json:"restoreParallel,omitempty"`
}

// S3ArchiveTarget configures an S3 or S3-compatible archive bucket.
type S3ArchiveTarget struct {
	// bucket overrides the controller default S3 bucket.
	// +optional
	Bucket string `json:"bucket,omitempty"`

	// region overrides the controller default AWS region for the archive bucket.
	// +optional
	Region string `json:"region,omitempty"`
}

// VolumeSnapshotArchiveTarget configures CSI VolumeSnapshot archiving of a
// suspended Workspace home volume.
type VolumeSnapshotArchiveTarget struct {
	// snapshotClassName overrides the controller default VolumeSnapshotClass.
	// When omitted, the cluster default VolumeSnapshotClass is used.
	// +optional
	SnapshotClassName string `json:"snapshotClassName,omitempty"`

	// keepLatest overrides how many ready VolumeSnapshots are retained per
	// Workspace after each archive completes. Defaults to 2 when omitted.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=10
	// +optional
	KeepLatest *int32 `json:"keepLatest,omitempty"`

	// restoreStorageClassName optionally overrides storageClassName only when
	// provisioning a Home PVC from a VolumeSnapshot DataSource. This lets
	// brand-new volumes use a standard StorageClass (such as gp3-wffc) while
	// snapshot restores use a pre-warmed StorageClass (such as EBS PRVI
	// volumeInitializationRate, which EC2 rejects on non-snapshot volumes).
	// +optional
	RestoreStorageClassName string `json:"restoreStorageClassName,omitempty"`

	// fallbackStorageClassName optionally names a StorageClass to fall back to
	// when restoring a PVC from a VolumeSnapshot fails provisioning (for
	// example when EBS PRVI volumeInitializationRate hits account concurrency
	// limits).
	// +optional
	FallbackStorageClassName string `json:"fallbackStorageClassName,omitempty"`
}

func (storage *PersistentStorageSpec) AccessModesOrDefault() []corev1.PersistentVolumeAccessMode {
	if len(storage.AccessModes) == 0 {
		return []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}
	}

	return append([]corev1.PersistentVolumeAccessMode(nil), storage.AccessModes...)
}

func (storage *PersistentStorageSpec) VolumeModeOrDefault() corev1.PersistentVolumeMode {
	if storage.VolumeMode == nil {
		return corev1.PersistentVolumeFilesystem
	}

	return *storage.VolumeMode
}
