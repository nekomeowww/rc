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
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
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
	WorkspaceConditionReady                                                   = ConditionReady
	WorkspaceConditionOutdated                                                = ConditionOutdated
	WorkspaceConditionStorageReady                                            = ConditionStorageReady
	WorkspaceConditionResourcesResizing                                       = ConditionResourcesResizing
	WorkspaceConditionStorageResizing                                         = ConditionStorageResizing
	// WorkspaceConditionRuntimeResolved reports whether the Workspace resolves
	// to one Workspace Plan: its platform, Environments, image, and exactly one
	// RuntimeDefinition (ADR 0016). A running Workspace Pod keeps running when
	// it becomes False, so it does not count toward Ready.
	WorkspaceConditionRuntimeResolved = "RuntimeResolved"
	// WorkspaceConditionDependenciesReady reports whether every object the
	// Workspace Plan mounts or reads exists and is ready: Worktrees,
	// Repositories, ConfigMaps, Secrets, credentials, and services.
	WorkspaceConditionDependenciesReady = "DependenciesReady"
	// WorkspaceConditionSuspended is True while desiredState is Suspended. Its
	// reason tells whether suspension has finished (Suspended) or is still
	// stopping the Workspace Pod or archiving the home volume.
	WorkspaceConditionSuspended = "Suspended"
	// WorkspaceConditionRuntimeReady reports whether the Workspace Pod runs and
	// is ready.
	WorkspaceConditionRuntimeReady = "RuntimeReady"
	// WorkspaceConditionMountsReady reports whether every Linux Worktree hot
	// mount runs in the Workspace Pod.
	WorkspaceConditionMountsReady = "MountsReady"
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
	// WorkspaceReasonUnschedulable means the scheduler cannot place the
	// runtime Pod on any node, for example because no node has enough of a
	// requested resource or advertises it at all. The message carries the
	// scheduler's explanation. The Pod stays Pending and starts once a node
	// fits it.
	WorkspaceReasonUnschedulable = "Unschedulable"
	// WorkspaceReasonRuntimeMissing means a Ready runtime Pod disappeared and the
	// controller is replacing it.
	WorkspaceReasonRuntimeMissing = "RuntimeMissing"
	// WorkspaceReasonRuntimeTerminal means the runtime Pod reached Succeeded or
	// Failed. The RuntimeReady message tells which, and why.
	WorkspaceReasonRuntimeTerminal = "RuntimeTerminal"
	// WorkspaceReasonWaitingForExecutions means deletion waits for this
	// Workspace's WorkspaceExecs to stop and be removed.
	WorkspaceReasonWaitingForExecutions = "WaitingForExecutions"
	// WorkspaceReasonWaitingForHotMounts means deletion waits for Worktree
	// hot-mount carrier Pods to stop.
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

// Outdated reasons published for a Workspace.
const (
	// WorkspaceReasonImageChangePending means the runtime Pod uses an image
	// other than the desired image: spec.image, or the controller's base image
	// when spec.image is empty. The next runtime Pod uses the desired image.
	WorkspaceReasonImageChangePending = "ImageChangePending"
	// WorkspaceReasonRuntimeDefinitionAdvanced means the Workspace Plan
	// fingerprint differs from the one the Workspace Pod was created from,
	// because the applied RuntimeDefinition or a Feature Gate changed. Under
	// updatePolicy ReplaceWhenIdle the controller replaces the Pod when no
	// process is active; under Pin it keeps the Pod.
	WorkspaceReasonRuntimeDefinitionAdvanced = "RuntimeDefinitionAdvanced"
	// WorkspaceReasonPlanChangePending means a spec change altered the
	// Workspace Plan in a way the running Workspace Pod cannot take in place,
	// such as a new priority class or non-resizable resources. The controller
	// keeps the Pod while processes are active and replaces it when the
	// Workspace is idle.
	WorkspaceReasonPlanChangePending = "PlanChangePending"
)

// Reasons recorded in status.lifecycle.lastAutomaticSuspendReason.
const (
	// WorkspaceAutomaticSuspendIdle means idleTimeout passed without activity.
	WorkspaceAutomaticSuspendIdle = "Idle"
	// WorkspaceAutomaticSuspendMaxRunDuration means the run reached
	// maxRunDuration, whatever its activity.
	WorkspaceAutomaticSuspendMaxRunDuration = "MaxRunDuration"
)

// WorkspaceGPU requests GPUs by count, device memory, and compute share. The
// controller's --gpu-resource, --gpu-memory-resource, and --gpu-cores-resource
// flags name the extended resources each field becomes; they default to the
// names HAMi registers: nvidia.com/gpu, nvidia.com/gpumem, and
// nvidia.com/gpucores.
type WorkspaceGPU struct {
	// count is the number of GPUs.
	// +kubebuilder:validation:Minimum=1
	// +optional
	Count int32 `json:"count,omitempty"`

	// memory is the device memory of each GPU. The controller requests it in
	// whole MiB, rounded up, which is the unit HAMi's memory resource uses.
	// +kubebuilder:validation:XValidation:rule="quantity(self).isGreaterThan(quantity('0'))",message="memory must be greater than zero"
	// +optional
	Memory *resource.Quantity `json:"memory,omitempty"`

	// cores is the percentage of each GPU's compute (0-100). In DRA mode, 0
	// requests best-effort SM sharing (emitting cores: "0"), while omitting
	// cores leaves the capacity request unset.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	// +optional
	Cores *int32 `json:"cores,omitempty"`

	// deviceClassName overrides managerConfig.gpu.dra.deviceClassName when
	// gpu.mode is "DRA". Ignored in "Extended" mode.
	// +kubebuilder:validation:MaxLength=253
	// +optional
	DeviceClassName string `json:"deviceClassName,omitempty"`
}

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

// WorkspaceLifecycleAction runs one exact argv or shell script inside the
// Workspace runtime image.
// +kubebuilder:validation:XValidation:rule="has(self.command) != has(self.script)",message="exactly one of command or script must be set"
type WorkspaceLifecycleAction struct {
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
}

// WorkspaceLifecycle configures ordered runtime startup and shutdown actions.
// Initialize actions must succeed before the runtime becomes Ready. BeforeStop
// actions are best-effort Kubernetes pre-stop hooks.
type WorkspaceLifecycle struct {
	// initialize runs in order before the rc-kube supervisor starts. Actions run
	// again whenever Kubernetes creates a replacement runtime Pod.
	// +optional
	Initialize []WorkspaceLifecycleAction `json:"initialize,omitempty"`

	// beforeStop runs in order before a normally terminated runtime container.
	// Kubernetes continues termination if an action fails or the grace period
	// expires.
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

// WorkspaceSpec defines a development machine with an explicit lifetime.
// +kubebuilder:validation:XValidation:rule="!has(self.services) || size(self.services) == 0 || !has(self.os) || self.os != 'darwin'",message="Darwin Workspaces do not support services"
// +kubebuilder:validation:XValidation:rule="!has(self.needy) || !has(self.os) || self.os == 'linux'",message="needy is supported only on Linux Workspaces"
// +kubebuilder:validation:XValidation:rule="!has(self.docker) || !has(self.os) || self.os == 'linux'",message="docker is supported only on Linux Workspaces"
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

	// environments lists the WorkspaceEnvironments the Workspace uses: at most
	// one Home environment, which provides the image and home, and any number
	// of Prefix environments. Each entry is pinned to the environment's
	// current revision when the Workspace first materializes it. Adding or
	// removing an entry takes effect at the next runtime Pod start.
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:XValidation:rule="self.filter(e, has(e.default) && e.default).size() <= 1",message="at most one environment can be the default"
	// +optional
	Environments []WorkspaceEnvironmentReference `json:"environments,omitempty"`

	// image is used only for a blank Workspace without a Home environment. When
	// omitted, the controller's base Workspace image is used. A change applies
	// when the next runtime Pod starts; it never replaces a running Pod.
	// +optional
	Image string `json:"image,omitempty"`

	// imagePullPolicy controls when kubelet pulls the Workspace runtime image.
	// When omitted, Kubernetes applies its default pull policy based on the tag.
	// +kubebuilder:validation:Enum=Always;Never;IfNotPresent
	// +optional
	ImagePullPolicy corev1.PullPolicy `json:"imagePullPolicy,omitempty"`

	// imagePullSecrets lists Secrets in the same namespace used to pull private
	// images for the Workspace runtime Pod and its archive helper Pods/Jobs.
	// +optional
	ImagePullSecrets []corev1.LocalObjectReference `json:"imagePullSecrets,omitempty"`

	// storage is required for a blank Workspace unless the manager selects a
	// default home StorageClass. With a default class, omitting storage requests
	// a 20Gi home. When cloning a Home
	// environment, storage may be omitted to inherit the environment's storage
	// shape, or set with a size at least as large as the environment's size.
	// Increasing size after creation expands the home PersistentVolumeClaim
	// online when the StorageClass supports volume expansion.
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

	// resources are shared by all processes in the runtime Pod. Changes to cpu
	// and memory that preserve the Pod QoS class are applied in place via the
	// pods/resize subresource without recreating the Pod.
	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`

	// resizePolicy controls whether the runtime container must restart when cpu
	// or memory resources are resized in place. When omitted, both cpu and
	// memory default to NotRequired. Changing resizePolicy itself takes effect
	// when the runtime Pod is next recreated.
	// +listType=map
	// +listMapKey=resourceName
	// +optional
	ResizePolicy []corev1.ContainerResizePolicy `json:"resizePolicy,omitempty"`

	// gpu requests GPUs without naming a device plugin's resources. In
	// "Extended" mode the controller adds each field to requests/limits; in
	// "DRA" mode it provisions a Workspace-owned ResourceClaimTemplate.
	// +optional
	GPU *WorkspaceGPU `json:"gpu,omitempty"`

	// resourceClaims attaches arbitrary Kubernetes DRA PodResourceClaims to
	// the Workspace Pod (rc-kube, and docker sidecar when Docker is enabled).
	// Workspaces with resourceClaims always bypass WorkspaceWarmPool.
	// +listType=map
	// +listMapKey=name
	// +optional
	ResourceClaims []corev1.PodResourceClaim `json:"resourceClaims,omitempty"`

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

	// docker enables an isolated per-Workspace Docker daemon (DinD sidecar
	// running inside a VM-isolated RuntimeClass). Linux Workspaces only.
	// +optional
	Docker *WorkspaceDockerSpec `json:"docker,omitempty"`

	// warmPoolRef claims a pre-warmed Linux runtime Pod and Home PVC from the
	// named WorkspaceWarmPool in the same namespace when starting a new
	// Workspace, falling back to cold start when the pool is empty.
	// +optional
	WarmPoolRef *LocalReference `json:"warmPoolRef,omitempty"`
}

// WorkspaceDockerSpec configures the per-Workspace Docker daemon.
// +kubebuilder:validation:XValidation:rule="!(has(self.volume) && has(self.tmpfs))",message="volume and tmpfs are mutually exclusive"
type WorkspaceDockerSpec struct {
	// NOTICE: omit `omitempty` so Go clients and controllers serializing
	// &WorkspaceDockerSpec{Enabled: false} emit `"enabled":false` on the wire
	// instead of `{}` (which Kubernetes CRD defaulting would turn into `enabled: true`).

	// enabled turns on the in-Pod Docker daemon and exports DOCKER_HOST.
	// +kubebuilder:default=true
	// +optional
	Enabled bool `json:"enabled"`

	// volume configures persistent /var/lib/docker storage. When set, the
	// controller provisions a Workspace-owned PersistentVolumeClaim retained
	// across runtime suspension and restarts. Mutually exclusive with tmpfs.
	// When both volume and tmpfs are omitted, ephemeral storage is used (an
	// ephemeral PVC when a Docker StorageClass is configured, or guest tmpfs
	// otherwise).
	// +optional
	Volume *PersistentStorageSpec `json:"volume,omitempty"`

	// tmpfs stores /var/lib/docker in guest memory (emptyDir with medium Memory)
	// instead of provisioning a PersistentVolumeClaim, even when the cluster
	// configures docker.storageClass. Data is discarded when the runtime Pod
	// stops, and usage counts against the Pod memory limit. Mutually exclusive
	// with volume.
	// +optional
	Tmpfs *WorkspaceDockerTmpfsSpec `json:"tmpfs,omitempty"`
}

// WorkspaceDockerTmpfsSpec configures memory-backed ephemeral /var/lib/docker storage.
type WorkspaceDockerTmpfsSpec struct {
	// sizeLimit caps the /var/lib/docker tmpfs mount. When omitted, the
	// manager's docker.defaultStorage size is used.
	// +kubebuilder:validation:XValidation:rule="quantity(self).isGreaterThan(quantity('0'))",message="sizeLimit must be greater than zero"
	// +optional
	SizeLimit *resource.Quantity `json:"sizeLimit,omitempty"`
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
func (spec *WorkspaceSpec) EffectiveRetentionPolicy() WorkspaceRetentionPolicy {
	if spec.RetentionPolicy == "" {
		return WorkspaceRetentionPolicyRetain
	}

	return spec.RetentionPolicy
}

// IsTemporary reports whether the Workspace has an invocation-scoped lifetime.
func (spec *WorkspaceSpec) IsTemporary() bool {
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

// WorkspaceEnvironmentReference selects a WorkspaceEnvironment for a
// Workspace.
type WorkspaceEnvironmentReference struct {
	// name is the WorkspaceEnvironment in the Workspace's namespace.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +required
	Name string `json:"name"`

	// default activates this environment in new shells and in processes
	// started without a shell. The Home environment is always active.
	// +optional
	Default bool `json:"default,omitempty"`
}

// PinnedEnvironment is the revision of a WorkspaceEnvironment that a
// Workspace uses.
type PinnedEnvironment struct {
	// name is the WorkspaceEnvironment's name.
	// +kubebuilder:validation:MinLength=1
	// +required
	Name string `json:"name"`

	// revision is the pinned environment revision. A later revision of the
	// environment does not change it.
	// +optional
	Revision int64 `json:"revision,omitempty"`

	// image is the revision's image the Workspace uses: its runner image for
	// a Home environment, or the captured image it mounts.
	// +optional
	Image string `json:"image,omitempty"`

	// volumeClaimName is the PVC that provides the environment's content to
	// the Workspace, such as the cloned home.
	// +optional
	VolumeClaimName string `json:"volumeClaimName,omitempty"`

	// materialization is how the Workspace received the revision.
	// +optional
	Materialization EnvironmentMaterialization `json:"materialization,omitempty"`
}

// WorkspaceStorageArchiveStatus reports the S3 kopia archive state of a
// Workspace home volume.
type WorkspaceStorageArchiveStatus struct {
	// state is the current archive lifecycle state.
	// +optional
	State WorkspaceStorageArchiveState `json:"state,omitempty"`

	// sourceVolumeMode records the Home PVC mode of a CSI snapshot.
	// +optional
	// +kubebuilder:validation:Enum=Block;Filesystem
	SourceVolumeMode corev1.PersistentVolumeMode `json:"sourceVolumeMode,omitempty"`

	// snapshotID identifies the latest verified archive.
	// +optional
	SnapshotID string `json:"snapshotID,omitempty"`

	// archivedAt is when the latest verified S3 archive completed.
	// +optional
	ArchivedAt *metav1.Time `json:"archivedAt,omitempty"`

	// lastError records the latest archive or restore failure message.
	// +optional
	LastError string `json:"lastError,omitempty"`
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

	// environments records the pinned revision of each materialized entry of
	// spec.environments and how the Workspace received it.
	// +listType=map
	// +listMapKey=name
	// +optional
	Environments []PinnedEnvironment `json:"environments,omitempty"`

	// runtimeImage is the exact image string of the current or last runtime
	// Pod. A blank Workspace records a new value when a runtime Pod starts on a
	// changed spec.image or base image. An Environment clone keeps the image
	// captured at creation.
	// +optional
	RuntimeImage string `json:"runtimeImage,omitempty"`

	// homeVolumeClaimName contains mutable Workspace home state and transcripts.
	// It is empty for Darwin Workspaces, which use node-local host storage.
	// +optional
	HomeVolumeClaimName string `json:"homeVolumeClaimName,omitempty"`

	// homeStorageCapacity is the actual storage capacity reported by the bound
	// home PersistentVolumeClaim.
	// +optional
	HomeStorageCapacity *resource.Quantity `json:"homeStorageCapacity,omitempty"`

	// dockerVolumeClaimName is the Workspace-owned PersistentVolumeClaim
	// holding /var/lib/docker when spec.docker.volume is set.
	// +optional
	DockerVolumeClaimName string `json:"dockerVolumeClaimName,omitempty"`

	// podName is the active Workspace Pod when desiredState is Running.
	// +optional
	PodName string `json:"podName,omitempty"`

	// runtime is the Resolved Runtime the Workspace Pod was created from: the
	// applied RuntimeDefinition, the Workspace Plan fingerprint, the enabled
	// Features, and the RuntimeDefinitions that were skipped.
	// +optional
	Runtime *runtimedef.ResolvedRuntime `json:"runtime,omitempty"`

	// allocatedResources are the CPU, memory, and extended resources currently
	// allocated to the active runtime container by the kubelet.
	// +optional
	AllocatedResources *corev1.ResourceRequirements `json:"allocatedResources,omitempty"`

	// dataPlane publishes the Secret names backing the Workspace Data Plane.
	// +optional
	DataPlane *WorkspaceDataPlaneStatus `json:"dataPlane,omitempty"`

	// storageArchive publishes the S3 kopia archive state of the home volume.
	// +optional
	StorageArchive *WorkspaceStorageArchiveStatus `json:"storageArchive,omitempty"`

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
// +kubebuilder:printcolumn:name="Pod",type=string,JSONPath=".status.podName"
// +kubebuilder:printcolumn:name="Active",type=integer,JSONPath=".status.lifecycle.activeExecutions"
// +kubebuilder:printcolumn:name="Suspend-At",type=date,JSONPath=".status.lifecycle.idleSuspendAt",priority=1
// +kubebuilder:printcolumn:name="Delete-At",type=date,JSONPath=".status.lifecycle.deleteAt",priority=1
// +kubebuilder:printcolumn:name="Blocked",type=string,JSONPath=".status.conditions[?(@.type=='DeletionBlocked')].reason",priority=1

// Workspace is a persistent development machine: a home volume, mounted
// Worktrees and Repositories, credentials, and a runtime Pod in which rc-kube
// runs processes, services, and agents. Setting spec.desiredState to Suspended
// stops the runtime Pod and keeps its storage; Running starts it again.
// Commands reach it through rcctl, WorkspaceExecs, and the optional Data Plane.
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

	Items []Workspace `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Workspace{}, &WorkspaceList{})
		return nil
	})
}
