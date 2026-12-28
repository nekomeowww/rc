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
	// WorkspaceEnvironmentConditionReady reports whether current can be cloned.
	WorkspaceEnvironmentConditionReady = ConditionReady
	// WorkspaceEnvironmentConditionDraftReady reports whether draft can run
	// Environment edit processes.
	WorkspaceEnvironmentConditionDraftReady = "DraftReady"
	// WorkspaceEnvironmentConditionStorageReady reports the current PVC.
	WorkspaceEnvironmentConditionStorageReady = ConditionStorageReady
	// WorkspaceEnvironmentConditionResourcesResizing reports whether an in-place
	// CPU or memory resize is in progress or blocked on the active editor Pod.
	WorkspaceEnvironmentConditionResourcesResizing = ConditionResourcesResizing
	// WorkspaceEnvironmentConditionStorageResizing reports whether persistent
	// volume expansion is in progress or blocked on the environment's PVC.
	WorkspaceEnvironmentConditionStorageResizing = ConditionStorageResizing
	// WorkspaceEnvironmentConditionBuilt reports whether the latest replay or
	// capture of spec.envSpec produced a revision. status.build has the details.
	WorkspaceEnvironmentConditionBuilt = "Built"
	// WorkspaceEnvironmentConditionSystemChangesNeedImage is a warning that
	// is True when the current revision's EnvSpec changes the system of a
	// Linux Home environment but no captured image carries those changes.
	// Workspaces cannot use system changes without an image, so they refuse
	// such a revision. Setting spec.distribution.image, so commits and
	// builds capture the system part, resolves it.
	WorkspaceEnvironmentConditionSystemChangesNeedImage = "SystemChangesNeedImage"
	// WorkspaceEnvironmentConditionRuntimeResolved reports whether the
	// Environment's OS and placement resolve to a runtime platform and it
	// has an image to run.
	WorkspaceEnvironmentConditionRuntimeResolved = "RuntimeResolved"
	// WorkspaceEnvironmentConditionRevisionReady reports whether the current
	// revision holds what the spec defines: for an Environment with
	// spec.envSpec, a revision built from it rather than the blank one.
	WorkspaceEnvironmentConditionRevisionReady = "RevisionReady"
	// WorkspaceEnvironmentConditionCommitted reports the latest spec.commit
	// request: True once the draft became a revision, False with the reason
	// while it waits or when it was rejected.
	WorkspaceEnvironmentConditionCommitted = "Committed"
)

// WorkspaceEnvironmentSpec defines the reusable image and home volume state.
type WorkspaceEnvironmentSpec struct {
	// executionRetention bounds terminal execution history independently of this
	// target's lifetime. Omission preserves existing history on upgrade.
	// +optional
	ExecutionRetention *ExecutionRetentionPolicy `json:"executionRetention,omitempty"`

	// os selects the image and persistent home's operating system.
	// +kubebuilder:validation:Enum=linux;windows
	// +kubebuilder:default=linux
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="Environment OS is immutable"
	// +optional
	OS corev1.OSName `json:"os,omitempty"`

	// nodeSelector and tolerations place editor Pods on compatible storage nodes.
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	// +optional
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`

	// resources configure CPU and memory for the environment's editor and build
	// Pods. Changes to cpu and memory on an active editor Pod are applied in
	// place via the pods/resize subresource when the Pod QoS class is preserved.
	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`

	// resizePolicy controls whether the environment's editor container must
	// restart when cpu or memory resources are resized in place. When omitted,
	// both cpu and memory default to NotRequired.
	// +listType=map
	// +listMapKey=resourceName
	// +optional
	ResizePolicy []corev1.ContainerResizePolicy `json:"resizePolicy,omitempty"`

	// image is the runner image that the editor and build Pods run and that
	// each new Workspace copies. Empty selects the controller's runner image
	// for the environment's OS, which status.currentImage records, so
	// Workspaces keep the image a revision was made with.
	// +optional
	Image string `json:"image,omitempty"`

	// storage configures current and draft home volumes.
	// +required
	Storage PersistentStorageSpec `json:"storage"`

	// editorIdleTimeout controls how long an idle editor Pod remains running.
	// Zero disables automatic suspension.
	// +optional
	EditorIdleTimeout *metav1.Duration `json:"editorIdleTimeout,omitempty"`

	// commit requests promotion of draft when incremented by rcctl env commit.
	// +kubebuilder:validation:Minimum=0
	// +optional
	Commit int64 `json:"commit,omitempty"`

	// scope selects where the environment keeps its writes. Home provides a
	// Workspace's image and home; Prefix keeps its writes under
	// /opt/rc/envs/<name> so a Workspace can mount it next to its home.
	// +kubebuilder:default=Home
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="Environment scope is immutable"
	// +optional
	Scope EnvironmentScope `json:"scope,omitempty"`

	// envSpec defines the environment by an EnvSpec alone. The controller
	// replays it into a new revision whenever its content changes. When
	// omitted, revisions come only from committed Drafts.
	// +optional
	EnvSpec *EnvironmentEnvSpecSource `json:"envSpec,omitempty"`

	// buildRequest retries the build of spec.envSpec when incremented, as
	// rcctl env build does for an EnvSpec whose last build failed: a failed
	// build of the same EnvSpec is replaced by a new one. A build that
	// succeeded is not repeated, and a changed EnvSpec is built without it.
	// +kubebuilder:validation:Minimum=0
	// +optional
	BuildRequest int64 `json:"buildRequest,omitempty"`

	// distribution configures caches of a revision beyond its PVC snapshot.
	// +optional
	Distribution *EnvironmentDistribution `json:"distribution,omitempty"`

	// buildSecretRefs are the secrets that EnvSpec steps may read while they
	// run. They are mounted as files during a build and never stored in a
	// revision.
	// +listType=map
	// +listMapKey=id
	// +kubebuilder:validation:MaxItems=32
	// +optional
	BuildSecretRefs []EnvironmentBuildSecretReference `json:"buildSecretRefs,omitempty"`

	// pathPrepend adds directories in front of PATH, after the derived
	// activation's own entries.
	// +listType=atomic
	// +optional
	PathPrepend []string `json:"pathPrepend,omitempty"`

	// shellHooks add inline scripts that shells source when the environment
	// is activated, after the derived activation.
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=32
	// +optional
	ShellHooks []EnvironmentShellHook `json:"shellHooks,omitempty"`
}

// EnvironmentEnvSpecSource locates the EnvSpec that defines an environment.
type EnvironmentEnvSpecSource struct {
	// configMapRef selects the ConfigMap key holding the EnvSpec as YAML or
	// JSON.
	// +required
	ConfigMapRef corev1.ConfigMapKeySelector `json:"configMapRef"`
}

// EnvironmentDistribution configures where revisions are published.
type EnvironmentDistribution struct {
	// image publishes each revision's captured filesystem changes as an OCI
	// image. Capture runs only on Linux.
	// +optional
	Image *EnvironmentImageDistribution `json:"image,omitempty"`
}

// EnvironmentImageDistribution configures the OCI repository that receives
// captured revisions.
type EnvironmentImageDistribution struct {
	// repository is the image repository without a tag or digest, such as
	// registry.example.com/envs/py.
	// +kubebuilder:validation:MinLength=1
	// +required
	Repository string `json:"repository"`

	// pushSecretRef names a kubernetes.io/dockerconfigjson Secret with push
	// access to repository.
	// +optional
	PushSecretRef *LocalReference `json:"pushSecretRef,omitempty"`

	// caBundleRef selects a ConfigMap key holding PEM certificates that the
	// registry's TLS certificate chains to.
	// +optional
	CABundleRef *corev1.ConfigMapKeySelector `json:"caBundleRef,omitempty"`
}

// EnvironmentBuildSecretReference exposes one Secret key to EnvSpec steps.
type EnvironmentBuildSecretReference struct {
	// id is the identifier that EnvSpec steps use to read the secret.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9][A-Za-z0-9_.-]*$`
	// +required
	ID string `json:"id"`

	// secretName is the Secret in the environment's namespace.
	// +kubebuilder:validation:MinLength=1
	// +required
	SecretName string `json:"secretName"`

	// key is the Secret data key holding the value.
	// +kubebuilder:validation:MinLength=1
	// +required
	Key string `json:"key"`
}

// EnvironmentShellHook is a script that shells source on activation.
//
// TODO: hooks can only be inline. A ConfigMap source is deferred until a hook
// outgrows the object size limit or needs sharing between environments.
type EnvironmentShellHook struct {
	// name identifies the hook in status.activation.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +required
	Name string `json:"name"`

	// script is the POSIX shell source of the hook.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=16384
	// +required
	Script string `json:"script"`
}

// WorkspaceEnvironmentStatus defines the observed state of WorkspaceEnvironment.
type WorkspaceEnvironmentStatus struct {
	// lastExecutionCompletedAt preserves the idle clock after execution history
	// is collected. It only moves forward.
	// +optional
	LastExecutionCompletedAt *metav1.Time `json:"lastExecutionCompletedAt,omitempty"`

	// lastHistoryPruneTime is when the controller last applied
	// spec.executionRetention to the running editor's process history. An
	// editor created after it is pruned at once.
	// +optional
	LastHistoryPruneTime *metav1.Time `json:"lastHistoryPruneTime,omitempty"`

	// observedGeneration is the latest generation reflected by status.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// currentRevision is the committed content revision cloned by new Workspaces.
	// +optional
	CurrentRevision int64 `json:"currentRevision,omitempty"`

	// currentImage is the exact image string associated with currentRevision.
	// +optional
	CurrentImage string `json:"currentImage,omitempty"`

	// currentVolumeClaimName is the PVC cloned by new Workspaces.
	// +optional
	CurrentVolumeClaimName string `json:"currentVolumeClaimName,omitempty"`

	// storageCapacity is the actual storage capacity reported by the bound
	// current PersistentVolumeClaim.
	// +optional
	StorageCapacity *resource.Quantity `json:"storageCapacity,omitempty"`

	// draftVolumeClaimName is the mutable draft PVC, when one exists.
	// +optional
	DraftVolumeClaimName string `json:"draftVolumeClaimName,omitempty"`

	// editorPodName is the active Environment editor Pod, when one exists.
	// +optional
	EditorPodName string `json:"editorPodName,omitempty"`

	// allocatedResources are the CPU, memory, and extended resources currently
	// allocated to the active editor container by the kubelet.
	// +optional
	AllocatedResources *corev1.ResourceRequirements `json:"allocatedResources,omitempty"`

	// committedRequest is the latest spec.commit value successfully promoted.
	// +optional
	CommittedRequest int64 `json:"committedRequest,omitempty"`

	// revisions lists the newest revisions, newest first. Older revisions
	// that no Workspace pins are collected.
	// +listType=map
	// +listMapKey=revision
	// +kubebuilder:validation:MaxItems=64
	// +optional
	Revisions []EnvironmentRevision `json:"revisions,omitempty"`

	// activation is how shells activate currentRevision: what was derived
	// when its toolchains were materialized, followed by spec.pathPrepend
	// and spec.shellHooks. It repeats the current entry of revisions for
	// convenience; a consumer pinned to a revision must read that revision's
	// activation instead.
	// +optional
	Activation *EnvironmentActivation `json:"activation,omitempty"`

	// build reports the latest replay or capture of spec.envSpec.
	// +optional
	Build *EnvironmentBuildStatus `json:"build,omitempty"`

	// conditions represent the current state of the WorkspaceEnvironment resource.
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

// EnvironmentRevision is one committed state of a WorkspaceEnvironment: its
// EnvSpec plus the caches derived from it.
type EnvironmentRevision struct {
	// revision is the controller-assigned revision number.
	// +kubebuilder:validation:Minimum=1
	// +required
	Revision int64 `json:"revision"`

	// envSpecRef names the owned ConfigMap that stores this revision's
	// EnvSpec.
	// +optional
	EnvSpecRef *LocalReference `json:"envSpecRef,omitempty"`

	// envSpecDigest is the digest of the stored EnvSpec. A replay whose
	// EnvSpec has the current revision's digest is skipped.
	// +optional
	EnvSpecDigest string `json:"envSpecDigest,omitempty"`

	// volumeClaimName is the PVC snapshot that Workspaces clone.
	// +optional
	VolumeClaimName string `json:"volumeClaimName,omitempty"`

	// image is the captured image by digest, when capture ran.
	// +optional
	Image string `json:"image,omitempty"`

	// activation is how shells activate this revision. A Workspace pinned to
	// the revision activates it with this value, not status.activation.
	// +optional
	Activation *EnvironmentActivation `json:"activation,omitempty"`
}

// EnvironmentActivation is how shells activate an environment revision.
type EnvironmentActivation struct {
	// env lists the variables set on activation.
	// +listType=map
	// +listMapKey=name
	// +optional
	Env []EnvironmentVariable `json:"env,omitempty"`

	// pathPrepend lists the directories put in front of PATH, in order.
	// +listType=atomic
	// +optional
	PathPrepend []string `json:"pathPrepend,omitempty"`

	// shellHooks lists the scripts sourced on activation, in order.
	// +listType=atomic
	// +optional
	ShellHooks []EnvironmentActivationShellHook `json:"shellHooks,omitempty"`
}

// EnvironmentVariable is one variable set on activation.
type EnvironmentVariable struct {
	// name is the variable name.
	// +kubebuilder:validation:MinLength=1
	// +required
	Name string `json:"name"`

	// value is the variable value.
	// +optional
	Value string `json:"value,omitempty"`
}

// EnvironmentActivationShellHook is a hook that a derived toolchain wrote
// into the environment, or one of spec.shellHooks.
// +kubebuilder:validation:XValidation:rule="has(self.path) != has(self.name)",message="exactly one of path and name must be set"
// +kubebuilder:validation:XValidation:rule="!has(self.script) || has(self.name)",message="script is only set with name"
type EnvironmentActivationShellHook struct {
	// path is a script inside the environment, such as one that a
	// detected toolchain's activation generated.
	// +optional
	Path string `json:"path,omitempty"`

	// name selects an entry of spec.shellHooks.
	// +optional
	Name string `json:"name,omitempty"`

	// script is the body of the spec.shellHooks entry that name selected
	// when the revision was recorded, so a Workspace pinned to the revision
	// does not read the environment's current spec.
	// +kubebuilder:validation:MaxLength=16384
	// +optional
	Script string `json:"script,omitempty"`
}

// EnvironmentBuildStatus reports one replay or capture of an EnvSpec.
type EnvironmentBuildStatus struct {
	// phase is the build's lifecycle phase.
	// +optional
	Phase EnvironmentBuildPhase `json:"phase,omitempty"`

	// podName is the Pod that runs the build.
	// +optional
	PodName string `json:"podName,omitempty"`

	// buildKey identifies the EnvSpec content and inputs being built.
	// +optional
	BuildKey string `json:"buildKey,omitempty"`

	// envSpecDigest is the sha256 of the EnvSpec this build builds, as in
	// a revision's envSpecDigest, so a client that wrote spec.envSpec can
	// tell its build from an earlier one.
	// +optional
	EnvSpecDigest string `json:"envSpecDigest,omitempty"`

	// steps summarizes the build's steps in order. Long builds keep only the
	// latest steps.
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=20
	// +optional
	Steps []EnvironmentBuildStep `json:"steps,omitempty"`

	// failedStep names the step that failed the build.
	// +optional
	FailedStep string `json:"failedStep,omitempty"`

	// request is the spec.buildRequest this build answers.
	// +kubebuilder:validation:Minimum=0
	// +optional
	Request int64 `json:"request,omitempty"`

	// attempt counts the attempts at this build of the EnvSpec and request,
	// from 1: the controller retries a failure that looks transient, such as
	// a broken download, a bounded number of times.
	// +kubebuilder:validation:Minimum=0
	// +optional
	Attempt int32 `json:"attempt,omitempty"`
}

// EnvironmentBuildStep is the outcome of one EnvSpec step.
type EnvironmentBuildStep struct {
	// name is the step name.
	// +kubebuilder:validation:MinLength=1
	// +required
	Name string `json:"name"`

	// status is the step's outcome.
	// +required
	Status EnvironmentBuildStepStatus `json:"status"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=env
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="Scope",type=string,JSONPath=".spec.scope"
// +kubebuilder:printcolumn:name="Revision",type=integer,JSONPath=".status.currentRevision"
// +kubebuilder:printcolumn:name="Image",type=string,JSONPath=".status.currentImage"
// +kubebuilder:printcolumn:name="Current PVC",type=string,JSONPath=".status.currentVolumeClaimName"

// WorkspaceEnvironment is a reusable environment, defined by an EnvSpec, that
// Workspaces list in spec.environments. A Home environment provides the image
// and home of a Workspace; a Prefix environment adds tools under a prefix. A
// change to the EnvSpec builds a new revision, and incrementing spec.commit
// promotes the draft edited in the editor Pod.
type WorkspaceEnvironment struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of WorkspaceEnvironment
	// +required
	Spec WorkspaceEnvironmentSpec `json:"spec"`

	// status defines the observed state of WorkspaceEnvironment
	// +optional
	Status WorkspaceEnvironmentStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// WorkspaceEnvironmentList contains a list of WorkspaceEnvironment
type WorkspaceEnvironmentList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`

	Items []WorkspaceEnvironment `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &WorkspaceEnvironment{}, &WorkspaceEnvironmentList{})
		return nil
	})
}

// EditorImage is the image that edits of the Environment run: spec.image,
// or without one the image of its current revision, which the controller
// resolved from its runner image.
func (environment *WorkspaceEnvironment) EditorImage() string {
	if environment.Spec.Image != "" {
		return environment.Spec.Image
	}

	return environment.Status.CurrentImage
}
