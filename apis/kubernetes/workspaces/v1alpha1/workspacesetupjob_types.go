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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

const (
	// BuildSecretOptInLabel must be set to "true" on every Secret referenced by
	// a WorkspaceSetupJob (PushSecretRef or BuildSecretRefs) to prevent
	// confused-deputy access to arbitrary namespace Secrets.
	BuildSecretOptInLabel = "rc.ayaka.io/build-secret"
	// BuildSecretOptInValue is the required value for BuildSecretOptInLabel.
	BuildSecretOptInValue = "true"

	// WorkspaceSetupJobConditionReady reports whether the WorkspaceSetupJob has
	// completed successfully or is actively progressing.
	WorkspaceSetupJobConditionReady = ConditionReady

	// DefaultSetupJobActiveDeadlineSeconds is the default 1h execution timeout
	// for a WorkspaceSetupJob build Job.
	DefaultSetupJobActiveDeadlineSeconds int64 = 3600
	// DefaultSetupJobTTLSecondsAfterFinished is the default 10m Job retention
	// period after completion so logs remain readable briefly.
	DefaultSetupJobTTLSecondsAfterFinished int32 = 600
	// MaxSetupJobSteps is the maximum number of step summaries surfaced in status.
	MaxSetupJobSteps = 20
)

// WorkspaceSetupJobPhase represents the lifecycle phase of a WorkspaceSetupJob.
// +kubebuilder:validation:Enum=Pending;Building;Succeeded;Failed;Cancelled
// +kubebuilder:validation:MaxLength=32
type WorkspaceSetupJobPhase string

const (
	// WorkspaceSetupJobPhasePending means the build has not yet started a Job.
	WorkspaceSetupJobPhasePending WorkspaceSetupJobPhase = "Pending"
	// WorkspaceSetupJobPhaseBuilding means the build Job is currently running.
	WorkspaceSetupJobPhaseBuilding WorkspaceSetupJobPhase = "Building"
	// WorkspaceSetupJobPhaseSucceeded means the build completed and published outputs.
	WorkspaceSetupJobPhaseSucceeded WorkspaceSetupJobPhase = "Succeeded"
	// WorkspaceSetupJobPhaseFailed means the build failed terminally.
	WorkspaceSetupJobPhaseFailed WorkspaceSetupJobPhase = "Failed"
	// WorkspaceSetupJobPhaseCancelled means the build was cancelled before completion.
	WorkspaceSetupJobPhaseCancelled WorkspaceSetupJobPhase = "Cancelled"
)

// IsTerminal reports whether the phase is a terminal state.
func (p WorkspaceSetupJobPhase) IsTerminal() bool {
	return p == WorkspaceSetupJobPhaseSucceeded ||
		p == WorkspaceSetupJobPhaseFailed ||
		p == WorkspaceSetupJobPhaseCancelled
}

// WorkspaceSetupJobTarget defines the target platform and compilation mode for
// an EnvSpec build.
type WorkspaceSetupJobTarget struct {
	// os is the target operating system. Defaults to linux.
	// +kubebuilder:validation:Enum=linux;windows;darwin
	// +kubebuilder:default=linux
	// +optional
	OS corev1.OSName `json:"os,omitempty"`

	// arch is the target CPU architecture. Defaults to amd64.
	// +kubebuilder:validation:Enum=amd64;arm64
	// +kubebuilder:validation:MaxLength=16
	// +kubebuilder:default=amd64
	// +optional
	Arch string `json:"arch,omitempty"`

	// flatten folds relocatable overlays into the baked Runner Image instead of
	// publishing separate WorkspaceSetup OCI artifacts.
	// Ignored by the in-place builder, which always publishes overlays as
	// separate images under output.setupRepository.
	// +optional
	Flatten bool `json:"flatten,omitempty"`

	// lockMode controls whether floating references may resolve to newer digests
	// ("floating") or must remain pinned ("frozen").
	// +kubebuilder:validation:Enum=floating;frozen
	// +kubebuilder:validation:MaxLength=16
	// +kubebuilder:default=floating
	// +optional
	LockMode string `json:"lockMode,omitempty"`
}

// WorkspaceSetupJobOutput configures target OCI repositories and registry
// push credentials for a WorkspaceSetupJob.
type WorkspaceSetupJobOutput struct {
	// envRepository is the destination OCI repository for the compiled
	// environment image (for example registry.example.com/envs/my-app).
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	// +required
	EnvRepository string `json:"envRepository"`

	// setupRepository is the OCI repository prefix that built pixi and proto
	// overlays are pushed under, as <setupRepository>/<overlay name>.
	// Defaults to <envRepository prefix>/setups, where the envRepository prefix
	// is the part before /envs/ (or envRepository without its last path
	// segment), for example registry.example.com/setups for
	// registry.example.com/envs/my-app.
	// +kubebuilder:validation:MaxLength=256
	// +optional
	SetupRepository string `json:"setupRepository,omitempty"`

	// cacheRepository is the optional destination OCI repository for BuildKit
	// registry cache import/export (mode=max).
	// Ignored by the in-place builder, which runs no BuildKit.
	// +kubebuilder:validation:MaxLength=256
	// +optional
	CacheRepository string `json:"cacheRepository,omitempty"`

	// pushSecretRef names a kubernetes.io/dockerconfigjson Secret in the same
	// namespace carrying the opt-in label rc.ayaka.io/build-secret=true.
	// +kubebuilder:validation:MaxLength=253
	// +optional
	PushSecretRef string `json:"pushSecretRef,omitempty"`

	// insecureRegistry permits plain HTTP registry access (for example local
	// cluster registries during development).
	// +optional
	InsecureRegistry bool `json:"insecureRegistry,omitempty"`

	// registryCABundleRef names a ConfigMap in the same namespace holding PEM
	// CA certificates the builder trusts, in addition to the system pool, for
	// registry TLS (for example a registry signed by a private CA). The build
	// stages that pull and push trust it; the node's container runtime, which
	// pulls the base image the setup runs in, needs the CA configured
	// separately.
	// +optional
	RegistryCABundleRef *WorkspaceSetupJobConfigMapKeyRef `json:"registryCABundleRef,omitempty"`
}

// WorkspaceSetupJobConfigMapKeyRef selects one key of a ConfigMap in the
// WorkspaceSetupJob's namespace.
type WorkspaceSetupJobConfigMapKeyRef struct {
	// name is the ConfigMap name.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +required
	Name string `json:"name"`

	// key is the ConfigMap key holding the PEM bundle.
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:default="ca.crt"
	// +optional
	Key string `json:"key,omitempty"`
}

// WorkspaceSetupJobSecretRef maps a single Secret key to a build secret ID.
// Only the container that runs the setup steps mounts the Secret; steps get
// the value as an environment variable, which is never written to the image.
type WorkspaceSetupJobSecretRef struct {
	// id is the build secret identifier referenced by EnvSpec bake env entries.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern="^[a-zA-Z0-9._-]+$"
	// +required
	ID string `json:"id"`

	// secretName names a Secret in the same namespace carrying the opt-in label
	// rc.ayaka.io/build-secret=true.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +required
	SecretName string `json:"secretName"`

	// key is the data key inside the referenced Secret.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +required
	Key string `json:"key"`
}

// WorkspaceSetupJobSpec defines an immutable request to compile an EnvSpec v1
// recipe into digest-pinned OCI artifacts. The setup runs in place, as root,
// inside the base image under a sandboxing RuntimeClass, and the captured
// filesystem changes are pushed as one layer on top of the base image.
type WorkspaceSetupJobSpec struct {
	// envSpecJSON is the canonical EnvSpec v1 JSON document to compile.
	// Specs can carry inline overlay files, so the controller delivers this
	// document to the build Pod as a file mounted from a ConfigMap rather than
	// as an environment variable.
	// +kubebuilder:validation:MinLength=2
	// +kubebuilder:validation:MaxLength=262144
	// +required
	EnvSpecJSON string `json:"envSpecJSON"`

	// target configures target OS, architecture, flatten mode, and lock mode.
	// +optional
	Target WorkspaceSetupJobTarget `json:"target,omitempty"`

	// output configures target OCI repositories and registry push credentials.
	// +required
	Output WorkspaceSetupJobOutput `json:"output"`

	// buildSecretRefs binds namespace Secrets (each labeled
	// rc.ayaka.io/build-secret=true) to build secret IDs.
	// +kubebuilder:validation:MaxItems=32
	// +optional
	BuildSecretRefs []WorkspaceSetupJobSecretRef `json:"buildSecretRefs,omitempty"`

	// noCache builds even when the registry already holds the artifact of this
	// build key.
	// +optional
	NoCache bool `json:"noCache,omitempty"`

	// activeDeadlineSeconds limits build Job execution time in seconds.
	// Defaults to 3600 (1 hour).
	// +kubebuilder:validation:Minimum=60
	// +kubebuilder:validation:Maximum=86400
	// +optional
	ActiveDeadlineSeconds *int64 `json:"activeDeadlineSeconds,omitempty"`

	// ttlSecondsAfterFinished retains the completed batch/v1 Job for log
	// inspection before Kubernetes cleans it up. Defaults to 600 (10 minutes).
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=86400
	// +optional
	TTLSecondsAfterFinished *int32 `json:"ttlSecondsAfterFinished,omitempty"`

	// publishSetups automatically creates or updates WorkspaceSetup CR revisions
	// in this namespace for each resolved overlay when the build succeeds.
	// +optional
	PublishSetups bool `json:"publishSetups,omitempty"`

	// cacheScope keeps this build's artifact tags apart from builds in other
	// scopes, so one scope never reuses another's artifact. Builds share
	// artifacts only within one scope. Defaults to the namespace.
	// +kubebuilder:validation:MaxLength=253
	// +optional
	CacheScope string `json:"cacheScope,omitempty"`
}

// EffectiveOS returns target.os, defaulting to linux.
func (s WorkspaceSetupJobSpec) EffectiveOS() corev1.OSName {
	if s.Target.OS == "" {
		return corev1.Linux
	}

	return s.Target.OS
}

// EffectiveArch returns target.arch, defaulting to amd64.
func (s WorkspaceSetupJobSpec) EffectiveArch() string {
	if s.Target.Arch == "" {
		return "amd64"
	}

	return s.Target.Arch
}

// EffectiveLockMode returns target.lockMode, defaulting to floating.
func (s WorkspaceSetupJobSpec) EffectiveLockMode() string {
	if s.Target.LockMode == "" {
		return "floating"
	}

	return s.Target.LockMode
}

// EffectiveActiveDeadlineSeconds returns activeDeadlineSeconds or the default 3600s.
func (s WorkspaceSetupJobSpec) EffectiveActiveDeadlineSeconds() int64 {
	if s.ActiveDeadlineSeconds == nil {
		return DefaultSetupJobActiveDeadlineSeconds
	}

	return *s.ActiveDeadlineSeconds
}

// EffectiveTTLSecondsAfterFinished returns ttlSecondsAfterFinished or the default 600s.
func (s WorkspaceSetupJobSpec) EffectiveTTLSecondsAfterFinished() int32 {
	if s.TTLSecondsAfterFinished == nil {
		return DefaultSetupJobTTLSecondsAfterFinished
	}

	return *s.TTLSecondsAfterFinished
}

// WorkspaceSetupJobResolvedOverlay records a single compiled read-only overlay
// artifact emitted by the build.
type WorkspaceSetupJobResolvedOverlay struct {
	// name is the overlay name.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +required
	Name string `json:"name"`

	// image is the digest-pinned OCI image reference for the overlay.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=512
	// +required
	Image string `json:"image"`

	// mountPath is the canonical read-only mount path of the overlay.
	// +kubebuilder:validation:MaxLength=256
	// +optional
	MountPath string `json:"mountPath,omitempty"`

	// subPath is the optional relative directory inside the overlay image.
	// +kubebuilder:validation:MaxLength=256
	// +optional
	SubPath string `json:"subPath,omitempty"`

	// default marks whether the overlay is enabled by default.
	// +optional
	Default bool `json:"default,omitempty"`

	// activation carries the resolved runtime activation metadata for this overlay.
	// +optional
	Activation *WorkspaceSetupActivation `json:"activation,omitempty"`
}

// WorkspaceSetupJobResolvedEnv records the digest-pinned OCI outputs produced by
// a succeeded WorkspaceSetupJob.
type WorkspaceSetupJobResolvedEnv struct {
	// image is the digest-pinned OCI image reference of the compiled environment.
	// +kubebuilder:validation:MaxLength=512
	// +optional
	Image string `json:"image,omitempty"`

	// flattened reports whether overlays were folded into image.
	// +optional
	Flattened bool `json:"flattened,omitempty"`

	// overlays lists compiled read-only overlays when flattened is false.
	// +kubebuilder:validation:MaxItems=32
	// +optional
	Overlays []WorkspaceSetupJobResolvedOverlay `json:"overlays,omitempty"`
}

// WorkspaceSetupJobStep records observable status for a single build step.
type WorkspaceSetupJobStep struct {
	// name is the build step name.
	// +kubebuilder:validation:MaxLength=256
	// +required
	Name string `json:"name"`

	// status is the step outcome (started, cached, completed, failed).
	// +kubebuilder:validation:MaxLength=32
	// +required
	Status string `json:"status"`

	// cached reports whether the step was satisfied from cache.
	// +optional
	Cached bool `json:"cached,omitempty"`

	// durationMs is the step execution duration in milliseconds.
	// +optional
	DurationMs int64 `json:"durationMs,omitempty"`

	// error holds a bounded error message when status is failed.
	// +kubebuilder:validation:MaxLength=512
	// +optional
	Error string `json:"error,omitempty"`
}

// WorkspaceSetupJobFailedStep captures diagnostic context for the failing step.
type WorkspaceSetupJobFailedStep struct {
	// name is the failing build step name.
	// +kubebuilder:validation:MaxLength=256
	// +required
	Name string `json:"name"`

	// error is the bounded error summary for the failing step.
	// +kubebuilder:validation:MaxLength=512
	// +optional
	Error string `json:"error,omitempty"`

	// logTail is the bounded tail of logs emitted by the failing step.
	// +kubebuilder:validation:MaxLength=2048
	// +optional
	LogTail string `json:"logTail,omitempty"`
}

// WorkspaceSetupJobCacheStats summarizes cache hits observed during the build.
type WorkspaceSetupJobCacheStats struct {
	// registryHeadHit reports whether the build short-circuited via registry HEAD.
	// +optional
	RegistryHeadHit bool `json:"registryHeadHit,omitempty"`

	// cachedSteps is the number of build steps satisfied from cache.
	// +optional
	CachedSteps int `json:"cachedSteps,omitempty"`

	// totalSteps is the total number of build steps executed or cached.
	// +optional
	TotalSteps int `json:"totalSteps,omitempty"`
}

// WorkspaceSetupJobStatus defines the observed state of WorkspaceSetupJob.
type WorkspaceSetupJobStatus struct {
	// observedGeneration is the latest generation reflected by status.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// phase is the current lifecycle phase of the build.
	// +optional
	Phase WorkspaceSetupJobPhase `json:"phase,omitempty"`

	// reason is a machine-readable reason code for the current phase.
	// +kubebuilder:validation:MaxLength=128
	// +optional
	Reason string `json:"reason,omitempty"`

	// message is a human-readable diagnostic summary for the current phase.
	// +kubebuilder:validation:MaxLength=1024
	// +optional
	Message string `json:"message,omitempty"`

	// buildKey is the deterministic build key derived from the canonical EnvSpec.
	// +kubebuilder:validation:MaxLength=128
	// +optional
	BuildKey string `json:"buildKey,omitempty"`

	// contentHash is the deterministic content hash derived from the canonical EnvSpec.
	// +kubebuilder:validation:MaxLength=128
	// +optional
	ContentHash string `json:"contentHash,omitempty"`

	// jobName is the deterministic batch/v1 Job name owned by this build.
	// +kubebuilder:validation:MaxLength=253
	// +optional
	JobName string `json:"jobName,omitempty"`

	// buildKitInstance identified the Tier-1 buildkitd Pod/endpoint used for this build.
	// Deprecated: ignored and no longer written; the in-place builder runs no buildkitd.
	// +kubebuilder:validation:MaxLength=253
	// +optional
	BuildKitInstance string `json:"buildKitInstance,omitempty"`

	// resolvedEnv holds the digest-pinned OCI image and overlays on success.
	// +optional
	ResolvedEnv *WorkspaceSetupJobResolvedEnv `json:"resolvedEnv,omitempty"`

	// steps holds up to 20 bounded step summaries decoded from /dev/termination-log.
	// +kubebuilder:validation:MaxItems=20
	// +optional
	Steps []WorkspaceSetupJobStep `json:"steps,omitempty"`

	// omittedSteps counts additional steps truncated to stay within status and
	// 4 KiB termination-log bounds.
	// +optional
	OmittedSteps int `json:"omittedSteps,omitempty"`

	// failedStep records diagnostic context for the failing step when phase is Failed.
	// +optional
	FailedStep *WorkspaceSetupJobFailedStep `json:"failedStep,omitempty"`

	// cacheStats summarizes cache hits observed during the build.
	// +optional
	CacheStats WorkspaceSetupJobCacheStats `json:"cacheStats,omitempty"`

	// phaseDurations records phase timings in milliseconds.
	// +kubebuilder:validation:MaxProperties=32
	// +optional
	PhaseDurations map[string]int64 `json:"phaseDurations,omitempty"`

	// startTime records when the build transitioned to Building.
	// +optional
	StartTime *metav1.Time `json:"startTime,omitempty"`

	// completionTime records when the build reached a terminal phase.
	// +optional
	CompletionTime *metav1.Time `json:"completionTime,omitempty"`

	// slotReleasedAt records when the concurrency slot was released early
	// because the underlying build Pod remained Unschedulable.
	// +optional
	SlotReleasedAt *metav1.Time `json:"slotReleasedAt,omitempty"`

	// conditions represent the current state of the WorkspaceSetupJob resource.
	// +listType=map
	// +listMapKey=type
	// +kubebuilder:validation:MaxItems=16
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=setupjob
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=".status.phase"
// +kubebuilder:printcolumn:name="Reason",type=string,JSONPath=".status.reason"
// +kubebuilder:printcolumn:name="BuildKey",type=string,JSONPath=".status.buildKey",priority=1
// +kubebuilder:printcolumn:name="Image",type=string,JSONPath=".status.resolvedEnv.image",priority=1
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=".metadata.creationTimestamp"

// WorkspaceSetupJob is the Schema for the workspacesetupjobs API.
type WorkspaceSetupJob struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata.
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the immutable build request for WorkspaceSetupJob.
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="WorkspaceSetupJob spec is immutable"
	// +required
	Spec WorkspaceSetupJobSpec `json:"spec"`

	// status defines the observed state of WorkspaceSetupJob.
	// +optional
	Status WorkspaceSetupJobStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// WorkspaceSetupJobList contains a list of WorkspaceSetupJob.
type WorkspaceSetupJobList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []WorkspaceSetupJob `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &WorkspaceSetupJob{}, &WorkspaceSetupJobList{})
		return nil
	})
}
