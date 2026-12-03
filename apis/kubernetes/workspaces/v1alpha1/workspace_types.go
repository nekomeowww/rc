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
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// WorkspaceDesiredState controls whether a runtime Pod should exist.
// +kubebuilder:validation:Enum=Running;Suspended
type WorkspaceDesiredState string

// WorkspaceRetentionPolicy controls retention after process execution.
// +kubebuilder:validation:Enum=Retain;DeleteAfterProcessesExit
type WorkspaceRetentionPolicy string

const (
	WorkspaceDesiredStateRunning                     WorkspaceDesiredState    = "Running"
	WorkspaceDesiredStateSuspended                   WorkspaceDesiredState    = "Suspended"
	WorkspaceRetentionPolicyRetain                   WorkspaceRetentionPolicy = "Retain"
	WorkspaceRetentionPolicyDeleteAfterProcessesExit WorkspaceRetentionPolicy = "DeleteAfterProcessesExit"
	WorkspaceConditionDegraded                                                = "Degraded"
	WorkspaceConditionReady                                                   = ConditionReady
	WorkspaceConditionOutdated                                                = ConditionOutdated
	WorkspaceConditionStorageReady                                            = ConditionStorageReady
	// WorkspaceConditionDeletionBlocked is True only while the Workspace is
	// deleting and its cleanup finalizer waits; the reason names the first blocker.
	WorkspaceConditionDeletionBlocked = "DeletionBlocked"
)

// Ready and DeletionBlocked reasons published for a Workspace.
const (
	// WorkspaceReasonAdmissionRejected means the API server refused to create
	// a Pod or PersistentVolumeClaim the Workspace needs, for example because
	// of a ResourceQuota, a LimitRange, Pod Security admission, or an admission
	// webhook or policy. The message carries the API server's explanation. The
	// controller retries with a bounded backoff, so the Workspace starts once
	// the cause is resolved.
	WorkspaceReasonAdmissionRejected = "AdmissionRejected"
	// WorkspaceReasonRuntimeMissing means a Ready runtime Pod disappeared and the
	// controller is replacing it.
	WorkspaceReasonRuntimeMissing = "RuntimeMissing"
	// WorkspaceReasonRuntimeTerminal means the runtime Pod reached Succeeded or
	// Failed. The Degraded reason tells which (RuntimeCompleted or RuntimeFailed).
	WorkspaceReasonRuntimeTerminal = "RuntimeTerminal"
	// WorkspaceReasonWaitingForExecutions means deletion waits for this
	// Workspace's WorkspaceExecs to stop and be removed.
	WorkspaceReasonWaitingForExecutions = "WaitingForExecutions"
	// WorkspaceReasonWaitingForHotMounts means deletion waits for Worktree
	// hot-mount helper or cleanup Pods to finish.
	WorkspaceReasonWaitingForHotMounts = "WaitingForHotMounts"
	// WorkspaceReasonWaitingForPods means deletion waits for the runtime Pod.
	WorkspaceReasonWaitingForPods = "WaitingForPods"
	// WorkspaceReasonAccessTokenNotFound means the Data Plane Secret referenced
	// by spec.dataPlane.accessTokenSecretRef does not exist or lacks the key.
	WorkspaceReasonAccessTokenNotFound = "AccessTokenNotFound"
	// WorkspaceReasonInvalidAccessToken means the Data Plane access token is
	// shorter than the 32-byte minimum.
	WorkspaceReasonInvalidAccessToken = "InvalidAccessToken"
)

// Outdated reasons published for a blank Workspace.
const (
	// WorkspaceReasonImageChangePending means the runtime Pod uses an image
	// other than the desired image: spec.image, or the controller's base image
	// when spec.image is empty. The next runtime Pod uses the desired image.
	WorkspaceReasonImageChangePending = "ImageChangePending"
)

// Reasons recorded in status.lifecycle.lastAutomaticSuspendReason.
const (
	// WorkspaceAutomaticSuspendIdle means idleTimeout passed without activity.
	WorkspaceAutomaticSuspendIdle = "Idle"
	// WorkspaceAutomaticSuspendMaxRunDuration means the run reached
	// maxRunDuration, whatever its activity.
	WorkspaceAutomaticSuspendMaxRunDuration = "MaxRunDuration"
)

// WorkspaceMount associates a stable path with a Worktree or Repository PVC.
// +kubebuilder:validation:XValidation:rule="has(self.worktreeRef) != has(self.repositoryRef)",message="exactly one of worktreeRef or repositoryRef must be set"
// +kubebuilder:validation:XValidation:rule="!has(self.repositoryRef) || self.readOnly",message="Repository mounts must be read-only"
type WorkspaceMount struct {
	// name identifies this mount and defaults its directory name.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +required
	Name string `json:"name"`

	// path is relative to /workspace.
	// +kubebuilder:validation:Pattern="^[^/].*$"
	// +required
	Path string `json:"path"`

	// worktreeRef selects a writable or read-only Worktree.
	// +optional
	WorktreeRef *LocalReference `json:"worktreeRef,omitempty"`

	// repositoryRef selects the synchronized Repository parent PVC.
	// +optional
	RepositoryRef *LocalReference `json:"repositoryRef,omitempty"`

	// readOnly mounts the source without write access.
	// +optional
	ReadOnly bool `json:"readOnly,omitempty"`
}

// WorkspaceLifecycleRunPolicy controls whether a WorkspaceLifecycleAction runs
// on every runtime Pod start or only once per action content hash.
// +kubebuilder:validation:Enum=Always;Once
type WorkspaceLifecycleRunPolicy string

const (
	// WorkspaceLifecycleRunPolicyAlways runs the action on every Pod start.
	WorkspaceLifecycleRunPolicyAlways WorkspaceLifecycleRunPolicy = "Always"
	// WorkspaceLifecycleRunPolicyOnce skips the action once its content-addressed
	// marker exists under the Workspace home directory.
	WorkspaceLifecycleRunPolicyOnce WorkspaceLifecycleRunPolicy = "Once"
)

// WorkspaceSecretReference selects a Secret in the same namespace for a
// lifecycle action step.
type WorkspaceSecretReference struct {
	// name is the metadata.name of the referenced Secret.
	// +kubebuilder:validation:MinLength=1
	// +required
	Name string `json:"name"`

	// mountPath overrides the default runtime-owned Secret mount path.
	// +optional
	MountPath string `json:"mountPath,omitempty"`
}

// WorkspaceConfigMapReference selects a ConfigMap in the same namespace for a
// lifecycle action step.
type WorkspaceConfigMapReference struct {
	// name is the metadata.name of the referenced ConfigMap.
	// +kubebuilder:validation:MinLength=1
	// +required
	Name string `json:"name"`

	// mountPath overrides the default runtime-owned ConfigMap mount path.
	// +optional
	MountPath string `json:"mountPath,omitempty"`
}

// WorkspaceLifecycleAction runs one exact argv or shell script inside the
// Workspace runtime image or an optional step-specific image.
// +kubebuilder:validation:XValidation:rule="has(self.command) != has(self.script)",message="exactly one of command or script must be set"
type WorkspaceLifecycleAction struct {
	// name identifies this lifecycle step in logs and content-addressed markers.
	// +kubebuilder:validation:MaxLength=63
	// +optional
	Name string `json:"name,omitempty"`

	// runPolicy controls whether an initialize action runs on every runtime
	// Pod start (Always, the default) or only once per content hash (Once).
	// +kubebuilder:default=Always
	// +optional
	RunPolicy WorkspaceLifecycleRunPolicy `json:"runPolicy,omitempty"`

	// command is executed as an exact argv without shell interpretation.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:MinLength=1
	// +optional
	Command []string `json:"command,omitempty"`

	// script is executed by /bin/sh -ceu.
	// +kubebuilder:validation:MinLength=1
	// +optional
	Script string `json:"script,omitempty"`

	// workingDirectory defaults to /workspace.
	// +optional
	WorkingDirectory string `json:"workingDirectory,omitempty"`

	// timeout bounds execution of this action. Defaults to 10m.
	// +kubebuilder:default="10m"
	// +kubebuilder:validation:XValidation:rule="duration(self) > duration('0s')",message="timeout must be positive"
	// +optional
	Timeout *metav1.Duration `json:"timeout,omitempty"`

	// image overrides the Workspace runtime image for this initialize step.
	// +optional
	Image string `json:"image,omitempty"`

	// env supplies step-scoped environment variables mounted exclusively on
	// this step's init container. Values may be literals or come from a Secret
	// or ConfigMap key.
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:XValidation:rule="self.all(variable, !has(variable.valueFrom) || has(variable.valueFrom.secretKeyRef) || has(variable.valueFrom.configMapKeyRef))",message="lifecycle action env valueFrom supports only secretKeyRef and configMapKeyRef"
	// +optional
	Env []corev1.EnvVar `json:"env,omitempty"`

	// secretRefs are projected exclusively into this step's init container.
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=16
	// +optional
	SecretRefs []WorkspaceSecretReference `json:"secretRefs,omitempty"`

	// configMapRefs are projected exclusively into this step's init container.
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=16
	// +optional
	ConfigMapRefs []WorkspaceConfigMapReference `json:"configMapRefs,omitempty"`

	// resources sets CPU and memory requests and limits for this step's init container.
	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`
}

// WorkspaceLifecycle configures ordered runtime startup and shutdown actions.
// Initialize actions must succeed before the runtime becomes Ready. BeforeStop
// actions are best-effort Kubernetes pre-stop hooks.
type WorkspaceLifecycle struct {
	// initialize runs in order before the rc-kube supervisor starts. Actions run
	// again whenever Kubernetes creates a replacement runtime Pod.
	// +kubebuilder:validation:MaxItems=32
	// +optional
	Initialize []WorkspaceLifecycleAction `json:"initialize,omitempty"`

	// beforeStop runs in order before a normally terminated runtime container.
	// Kubernetes continues termination if an action fails or the grace period
	// expires.
	// +kubebuilder:validation:MaxItems=16
	// +optional
	BeforeStop []WorkspaceLifecycleAction `json:"beforeStop,omitempty"`
}

// ReservedPodMetadataDomain is the DNS domain of the labels and annotations
// that rc sets on its own Pods. Keys in this domain or any of its subdomains,
// such as workspaces.rc.ayaka.io/workspace, are reserved for rc.
const ReservedPodMetadataDomain = "rc.ayaka.io"

// IsReservedPodMetadataKey reports whether a label or annotation key uses a
// prefix that rc reserves for itself.
func IsReservedPodMetadataKey(key string) bool {
	prefix, _, found := strings.Cut(key, "/")
	if !found {
		return false
	}

	return prefix == ReservedPodMetadataDomain || strings.HasSuffix(prefix, "."+ReservedPodMetadataDomain)
}

// WorkspacePodMetadata adds labels and annotations to the Workspace runtime
// Pod. Keys whose prefix is rc.ayaka.io or one of its subdomains (for example
// workspaces.rc.ayaka.io/) are reserved for rc and rejected; every label and
// annotation that rc sets on the runtime Pod uses such a key. Changing only
// these maps updates the running Pod in place without restarting it.
type WorkspacePodMetadata struct {
	// labels are added to the runtime Pod, for example for NetworkPolicy
	// selectors or cost attribution.
	// +kubebuilder:validation:XValidation:rule="self.all(k, !k.startsWith('rc.ayaka.io/') && !k.contains('.rc.ayaka.io/'))",message="label keys with an rc.ayaka.io prefix are reserved for rc"
	// +optional
	Labels map[string]string `json:"labels,omitempty"`

	// annotations are added to the runtime Pod, for example
	// karpenter.sh/do-not-disrupt: "true".
	// +kubebuilder:validation:XValidation:rule="self.all(k, !k.startsWith('rc.ayaka.io/') && !k.contains('.rc.ayaka.io/'))",message="annotation keys with an rc.ayaka.io prefix are reserved for rc"
	// +optional
	Annotations map[string]string `json:"annotations,omitempty"`
}

// WorkspaceService is one resident process that the runtime supervisor starts
// whenever the runtime starts and restarts whenever it exits. It is not a
// WorkspaceExec: it never counts as activity and never blocks suspension or
// deletion. A service reports its own work with `rc-kube process touch`.
type WorkspaceService struct {
	// name identifies the service in process history and logs.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern="^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"
	// +required
	Name string `json:"name"`

	// command is executed as an exact argv without shell interpretation.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:MinLength=1
	// +required
	Command []string `json:"command"`

	// workingDirectory defaults to the Workspace defaultWorkingDirectory, then
	// to /workspace.
	// +optional
	WorkingDirectory string `json:"workingDirectory,omitempty"`

	// env overrides the Workspace env for this service. Values may come from a
	// Secret or ConfigMap key; they are read when the runtime starts.
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:XValidation:rule="self.all(variable, !has(variable.valueFrom) || has(variable.valueFrom.secretKeyRef) || has(variable.valueFrom.configMapKeyRef))",message="service env valueFrom supports only secretKeyRef and configMapKeyRef"
	// +optional
	Env []corev1.EnvVar `json:"env,omitempty"`
}

// WorkspaceSetupRef attaches one WorkspaceSetup read-only capability bundle to
// a Workspace in declared precedence order.
type WorkspaceSetupRef struct {
	// name is the metadata.name of the WorkspaceSetup in the same namespace.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +required
	Name string `json:"name"`

	// revision optionally pins the expected WorkspaceSetup spec.revision.
	// +kubebuilder:validation:Minimum=1
	// +optional
	Revision *int64 `json:"revision,omitempty"`

	// mountPath optionally overrides the Setup's default read-only mount path.
	// +kubebuilder:validation:MaxLength=256
	// +kubebuilder:validation:Pattern="^/[a-zA-Z0-9._/-]+$"
	// +kubebuilder:validation:XValidation:rule="!self.contains('..')",message="mountPath must not contain '..'"
	// +optional
	MountPath string `json:"mountPath,omitempty"`

	// allowEnvOverride allows this Setup's activation.env entries to override
	// conflicting values declared by earlier Setups in spec.setups.
	// +optional
	AllowEnvOverride bool `json:"allowEnvOverride,omitempty"`
}

// ResolvedWorkspaceSetup records one pinned WorkspaceSetup revision attached
// to a Workspace runtime.
type ResolvedWorkspaceSetup struct {
	// name is the metadata.name of the resolved WorkspaceSetup.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +required
	Name string `json:"name"`

	// revision is the resolved WorkspaceSetup revision number.
	// +kubebuilder:validation:Minimum=1
	// +required
	Revision int64 `json:"revision"`

	// image is the immutable OCI digest reference mounted via ImageVolume.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=512
	// +required
	Image string `json:"image"`

	// mountPath is the read-only container mount path used for this Setup.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	// +required
	MountPath string `json:"mountPath"`

	// subPath is the optional relative directory inside the Setup OCI image.
	// +kubebuilder:validation:MaxLength=256
	// +optional
	SubPath string `json:"subPath,omitempty"`
}

// WorkspaceSpec defines a development machine with an explicit lifetime.
// +kubebuilder:validation:XValidation:rule="!has(self.services) || size(self.services) == 0 || !has(self.os) || self.os != 'darwin'",message="Darwin Workspaces do not support services"
// +kubebuilder:validation:XValidation:rule="!has(self.needy) || !has(self.os) || self.os == 'linux'",message="needy is supported only on Linux Workspaces"
type WorkspaceSpec struct {
	// executionRetention bounds terminal execution history independently of this
	// target's lifetime. Omission preserves existing history on upgrade.
	// +optional
	ExecutionRetention *ExecutionRetentionPolicy `json:"executionRetention,omitempty"`

	// os selects the runtime operating system. It must match the image and
	// any source Environment; changing it would invalidate persistent home state.
	// Darwin runtimes currently target macOS-vz-kubelet virtual-machine Pods.
	// +kubebuilder:validation:Enum=linux;windows;darwin
	// +kubebuilder:default=linux
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="Workspace OS is immutable"
	// +optional
	OS corev1.OSName `json:"os,omitempty"`

	// desiredState controls runtime compute while retaining persistent state.
	// +kubebuilder:default=Running
	// +optional
	DesiredState WorkspaceDesiredState `json:"desiredState,omitempty"`

	// environmentRef selects the Environment current revision cloned at creation.
	// +optional
	EnvironmentRef *LocalReference `json:"environmentRef,omitempty"`

	// setups attaches ordered, read-only WorkspaceSetup capability bundles
	// mounted via Kubernetes ImageVolume. Earlier entries have higher PATH
	// precedence; conflicting env keys fail closed unless a later entry sets
	// allowEnvOverride.
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:XValidation:rule="self.all(s, self.filter(x, x.name == s.name).size() == 1)",message="setup names must be unique"
	// +optional
	Setups []WorkspaceSetupRef `json:"setups,omitempty"`

	// image is used only for a blank Workspace without environmentRef. When
	// omitted, the controller's base Workspace image is used. A change applies
	// when the next runtime Pod starts; it never replaces a running Pod.
	// +optional
	Image string `json:"image,omitempty"`

	// storage is required for a blank Workspace and ignored when cloning an
	// Environment, whose storage shape is retained.
	// +optional
	Storage *PersistentStorageSpec `json:"storage,omitempty"`

	// mounts exposes Worktrees and explicit read-only Repositories.
	// +listType=map
	// +listMapKey=name
	// +optional
	Mounts []WorkspaceMount `json:"mounts,omitempty"`

	// configMapRefs are projected into the Workspace runtime.
	// +listType=map
	// +listMapKey=name
	// +optional
	ConfigMapRefs []LocalReference `json:"configMapRefs,omitempty"`

	// secretRefs are projected into the Workspace runtime.
	// +listType=map
	// +listMapKey=name
	// +optional
	SecretRefs []LocalReference `json:"secretRefs,omitempty"`

	// agentCredentialRefs are ordered. The first compatible entry is default.
	// +optional
	AgentCredentialRefs []LocalReference `json:"agentCredentialRefs,omitempty"`

	// credentialRefs are generic named credentials available to commands.
	// +optional
	CredentialRefs []LocalReference `json:"credentialRefs,omitempty"`

	// env supplies Workspace-level process defaults.
	// +listType=map
	// +listMapKey=name
	// +optional
	Env []corev1.EnvVar `json:"env,omitempty"`

	// defaultWorkingDirectory is used when a process does not set --cwd.
	// +optional
	DefaultWorkingDirectory string `json:"defaultWorkingDirectory,omitempty"`

	// lifecycle configures commands and scripts around each runtime Pod.
	// +optional
	Lifecycle *WorkspaceLifecycle `json:"lifecycle,omitempty"`

	// services are resident processes kept running in the runtime, such as an
	// agent that serves tool calls. Each one receives the Workspace env, like a
	// WorkspaceExec, plus RC_KUBE_SOCKET. A change replaces the runtime Pod once
	// no execution is active. Linux and Windows runtimes only.
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=16
	// +optional
	Services []WorkspaceService `json:"services,omitempty"`

	// serviceAccountName overrides the namespace rc-workspace ServiceAccount.
	// +optional
	ServiceAccountName string `json:"serviceAccountName,omitempty"`

	// automountServiceAccountToken disables Kubernetes access when false.
	// +optional
	AutomountServiceAccountToken *bool `json:"automountServiceAccountToken,omitempty"`

	// resources are shared by all processes in the runtime Pod.
	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`

	// nodeSelector constrains runtime placement.
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`

	// tolerations configure runtime placement.
	// +optional
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`

	// affinity configures runtime placement.
	// +optional
	Affinity *corev1.Affinity `json:"affinity,omitempty"`

	// runtimeClassName selects a RuntimeClass for the runtime Pod.
	// +optional
	RuntimeClassName *string `json:"runtimeClassName,omitempty"`

	// podMetadata adds labels and annotations to the runtime Pod only. Keys
	// with an rc.ayaka.io prefix, or a prefix in one of its subdomains, are
	// reserved for rc. A change is applied to the running Pod in place.
	// +optional
	PodMetadata *WorkspacePodMetadata `json:"podMetadata,omitempty"`

	// priorityClassName selects a PriorityClass for the runtime Pod. Pod
	// priority is immutable, so a change replaces an idle runtime Pod like any
	// other runtime change and waits while executions are active.
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern="^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$"
	// +optional
	PriorityClassName string `json:"priorityClassName,omitempty"`

	// idleTimeout suspends compute after inactivity. Zero or omitted disables it.
	// Creation, Ready, resume, execution completion, and work reported to the
	// runtime supervisor (rc-kube process touch) advance activity.
	// Pending and running executions block suspension; attach alone is not activity.
	// +kubebuilder:validation:XValidation:rule="duration(self) >= duration('0s')",message="idleTimeout must not be negative"
	// +optional
	IdleTimeout *metav1.Duration `json:"idleTimeout,omitempty"`

	// maxRunDuration suspends compute this long after the runtime last
	// started, whatever its activity: running executions are stopped first.
	// It bounds stuck or runaway work that idle suspension never sees. Zero or
	// omitted disables it. Each resume starts a new run.
	// +kubebuilder:validation:XValidation:rule="duration(self) >= duration('0s')",message="maxRunDuration must not be negative"
	// +optional
	MaxRunDuration *metav1.Duration `json:"maxRunDuration,omitempty"`

	// deleteAfterSuspended deletes the Workspace and owned storage after
	// confirmed suspension. Zero or omitted keeps storage indefinitely. This
	// interval is the recovery grace period; no automatic snapshot is taken.
	// +kubebuilder:validation:XValidation:rule="duration(self) >= duration('0s')",message="deleteAfterSuspended must not be negative"
	// +optional
	DeleteAfterSuspended *metav1.Duration `json:"deleteAfterSuspended,omitempty"`

	// retentionPolicy controls whether the Workspace is retained after all of its
	// processes exit. It defaults to Retain.
	// +kubebuilder:default=Retain
	// +optional
	RetentionPolicy WorkspaceRetentionPolicy `json:"retentionPolicy,omitempty"`

	// needy connects the Workspace to the namespace's needy daemon.
	// +optional
	Needy *WorkspaceNeedy `json:"needy,omitempty"`

	// dataPlane enables the E2B envd-compatible Workspace Data Plane on this Workspace.
	// +optional
	DataPlane *WorkspaceDataPlaneSpec `json:"dataPlane,omitempty"`
}

// WorkspaceDataPlaneSpec configures the E2B envd-compatible Workspace Data Plane.
type WorkspaceDataPlaneSpec struct {
	// enabled turns on the in-Pod envd listener and Data Plane Gateway routing.
	// +kubebuilder:default=true
	// +optional
	Enabled bool `json:"enabled,omitempty"`

	// accessTokenSecretRef references an existing Secret key holding an access
	// token of at least 32 bytes. When omitted, the controller generates one
	// into a Workspace-owned Secret and records its name in status.dataPlane.
	// +optional
	AccessTokenSecretRef *corev1.SecretKeySelector `json:"accessTokenSecretRef,omitempty"`

	// ssh configures optional SSH access through the Data Plane Gateway.
	// +optional
	SSH *WorkspaceDataPlaneSSHSpec `json:"ssh,omitempty"`
}

// WorkspaceDataPlaneSSHSpec configures the in-Pod mTLS SSH listener and
// Gateway SSH authentication for a Workspace.
type WorkspaceDataPlaneSSHSpec struct {
	// enabled turns on the in-Pod mTLS SSH listener and Gateway SSH routing.
	// +kubebuilder:default=true
	// +optional
	Enabled bool `json:"enabled,omitempty"`

	// authorizedKeys lists OpenSSH public keys (for example ssh-ed25519 ...)
	// allowed to authenticate to this Workspace over SSH.
	// +kubebuilder:validation:MaxItems=64
	// +optional
	AuthorizedKeys []string `json:"authorizedKeys,omitempty"`

	// authorizedKeysSecretRefs references Secret keys containing
	// newline-separated OpenSSH authorized_keys entries.
	// +optional
	AuthorizedKeysSecretRefs []corev1.SecretKeySelector `json:"authorizedKeysSecretRefs,omitempty"`
}

// WorkspaceDataPlaneStatus publishes generated Data Plane Secret names.
type WorkspaceDataPlaneStatus struct {
	// accessTokenSecretName is the Secret holding the Workspace Data Plane access token.
	// +optional
	AccessTokenSecretName string `json:"accessTokenSecretName,omitempty"`

	// serverCertSecretName is the Secret holding the Workspace Data Plane mTLS server certificate.
	// +optional
	ServerCertSecretName string `json:"serverCertSecretName,omitempty"`
}

// WorkspaceNeedy configures the Workspace's part in needy runs.
// +kubebuilder:validation:XValidation:rule="has(self.executor)",message="needy must set executor"
type WorkspaceNeedy struct {
	// executor runs a needy executor runner as a resident service, so an Actor
	// can route commands to this Workspace. rc generates the runner's
	// credential, registers it with the namespace's needy daemon, and installs
	// needy into the runtime. An Actor mounts the Workspace's files through
	// /usr/lib/openssh/sftp-server, which rc's runner images include; a
	// custom image needs it too.
	// +optional
	Executor *WorkspaceNeedyExecutor `json:"executor,omitempty"`
}

// WorkspaceNeedyExecutor configures the executor runner.
type WorkspaceNeedyExecutor struct {
	// labels are added to the runner, next to rc.ayaka.io/workspace.
	// +kubebuilder:validation:MaxProperties=16
	// +optional
	Labels map[string]string `json:"labels,omitempty"`
}

// EffectiveRetentionPolicy returns the API default for an omitted policy.
func (spec WorkspaceSpec) EffectiveRetentionPolicy() WorkspaceRetentionPolicy {
	if spec.RetentionPolicy == "" {
		return WorkspaceRetentionPolicyRetain
	}

	return spec.RetentionPolicy
}

// IsTemporary reports whether the Workspace has an invocation-scoped lifetime.
func (spec WorkspaceSpec) IsTemporary() bool {
	return spec.EffectiveRetentionPolicy() == WorkspaceRetentionPolicyDeleteAfterProcessesExit
}

// WorkspaceLifecycleStatus publishes the deadlines that the retention
// controller acts on. Each deadline is empty when no automatic action is
// scheduled, for example while executions are active.
type WorkspaceLifecycleStatus struct {
	// idleSuspendAt is when an idle Workspace will be suspended.
	// +optional
	IdleSuspendAt *metav1.Time `json:"idleSuspendAt,omitempty"`

	// deleteAt is when the Workspace will be deleted: after a temporary
	// Workspace's processes exit, or after the suspended recovery window.
	// +optional
	DeleteAt *metav1.Time `json:"deleteAt,omitempty"`

	// maxRunSuspendAt is when the current run reaches maxRunDuration. Unlike
	// idleSuspendAt, active executions do not postpone it.
	// +optional
	MaxRunSuspendAt *metav1.Time `json:"maxRunSuspendAt,omitempty"`

	// lastAutomaticSuspendReason records why the retention controller last
	// suspended the Workspace: Idle or MaxRunDuration.
	// +optional
	LastAutomaticSuspendReason string `json:"lastAutomaticSuspendReason,omitempty"`

	// activeExecutions counts nonterminal WorkspaceExecs for this Workspace.
	// +optional
	ActiveExecutions int32 `json:"activeExecutions"`
}

// WorkspaceStatus defines the observed state of Workspace.
type WorkspaceStatus struct {
	// lifecycle publishes the automatic suspension and deletion deadlines.
	// +optional
	Lifecycle *WorkspaceLifecycleStatus `json:"lifecycle,omitempty"`

	// lastExecutionCompletedAt preserves the idle clock after execution history
	// is collected. It only moves forward.
	// +optional
	LastExecutionCompletedAt *metav1.Time `json:"lastExecutionCompletedAt,omitempty"`

	// observedGeneration is the latest generation reflected by status.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// executionAdmissionClosed fences new command starts during automatic
	// deletion. Only the controllers manage this field. It survives restarts and
	// is reopened when deletion is cancelled; it never expires on a wall clock.
	// +optional
	ExecutionAdmissionClosed bool `json:"executionAdmissionClosed,omitempty"`

	// lastActivityTime persists the latest observed creation, Ready, resume, or
	// execution completion time so deleting execution history cannot shorten idle.
	// +optional
	LastActivityTime *metav1.Time `json:"lastActivityTime,omitempty"`

	// runningSince is when the current run started: the first Ready after
	// creation or resume. It is cleared once suspension is confirmed, and a
	// runtime Pod restart does not reset it.
	// +optional
	RunningSince *metav1.Time `json:"runningSince,omitempty"`

	// suspendedAt starts the storage grace period after the runtime is confirmed
	// absent. It is cleared on resume and survives controller restarts. Workspaces
	// suspended before this field existed receive a fresh full grace period.
	// +optional
	SuspendedAt *metav1.Time `json:"suspendedAt,omitempty"`

	// sourceEnvironmentRevision records the cloned Environment revision.
	// +optional
	SourceEnvironmentRevision int64 `json:"sourceEnvironmentRevision,omitempty"`

	// runtimeImage is the exact image string of the current or last runtime
	// Pod. A blank Workspace records a new value when a runtime Pod starts on a
	// changed spec.image or base image. An Environment clone keeps the image
	// captured at creation.
	// +optional
	RuntimeImage string `json:"runtimeImage,omitempty"`

	// resolvedSetups records the ordered, pinned WorkspaceSetup revisions
	// composed into the Workspace runtime topology.
	// +kubebuilder:validation:MaxItems=32
	// +optional
	ResolvedSetups []ResolvedWorkspaceSetup `json:"resolvedSetups,omitempty"`

	// homeVolumeClaimName contains mutable Workspace home state and transcripts.
	// It is empty for Darwin Workspaces, which use node-local host storage.
	// +optional
	HomeVolumeClaimName string `json:"homeVolumeClaimName,omitempty"`

	// runtimePodName is the active runtime Pod when desiredState is Running.
	// +optional
	RuntimePodName string `json:"runtimePodName,omitempty"`

	// dataPlane publishes the Secret names backing the Workspace Data Plane.
	// +optional
	DataPlane *WorkspaceDataPlaneStatus `json:"dataPlane,omitempty"`

	// conditions represent the current state of the Workspace resource.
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
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=".spec.desiredState"
// +kubebuilder:printcolumn:name="Image",type=string,JSONPath=".status.runtimeImage"
// +kubebuilder:printcolumn:name="Pod",type=string,JSONPath=".status.runtimePodName"
// +kubebuilder:printcolumn:name="Active",type=integer,JSONPath=".status.lifecycle.activeExecutions"
// +kubebuilder:printcolumn:name="Suspend-At",type=date,JSONPath=".status.lifecycle.idleSuspendAt",priority=1
// +kubebuilder:printcolumn:name="Delete-At",type=date,JSONPath=".status.lifecycle.deleteAt",priority=1
// +kubebuilder:printcolumn:name="Blocked",type=string,JSONPath=".status.conditions[?(@.type=='DeletionBlocked')].reason",priority=1

// Workspace is the Schema for the workspaces API
type Workspace struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of Workspace
	// +required
	Spec WorkspaceSpec `json:"spec"`

	// status defines the observed state of Workspace
	// +optional
	Status WorkspaceStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// WorkspaceList contains a list of Workspace
type WorkspaceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Workspace `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Workspace{}, &WorkspaceList{})
		return nil
	})
}
