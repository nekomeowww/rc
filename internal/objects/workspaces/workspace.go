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
	stderrors "errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	credwire "github.com/nekomeowww/rc/internal/common/credentials"
	"github.com/nekomeowww/rc/internal/common/lifecycle"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/blockmount"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/dataplane"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
	"github.com/nekomeowww/rc/pkg/k8s/podresize"
)

const (
	DefaultWorkspaceServiceAccount = workspacesv1alpha1.DefaultWorkspaceServiceAccount
	// WorkspacePlanFingerprintAnnotation records the plan fingerprint of a
	// runtime Pod; see ComputePlanFingerprint.
	WorkspacePlanFingerprintAnnotation = workspacesv1alpha1.WorkspacePlanFingerprintAnnotation
	WorkspaceImageAnnotation           = workspacesv1alpha1.WorkspaceImageAnnotation
	WorkspaceRevisionAnnotation        = workspacesv1alpha1.WorkspaceRevisionAnnotation
	// workspaceEnvironmentAnnotation records, on a home, the Home
	// environment it was created from.
	workspaceEnvironmentAnnotation = workspacesv1alpha1.WorkspaceEnvironmentAnnotation
	// ReasonHomeEnvironmentChanged reports a Home environment other than the
	// one the home was created from.
	ReasonHomeEnvironmentChanged = "HomeEnvironmentChanged"
	// WorkspaceWriteWorktreesAnnotation lists the Worktrees a runtime Pod writes.
	WorkspaceWriteWorktreesAnnotation = metadata.AnnotationWorkspaceWriteWorktrees
	RuntimeContainerName              = podmanifest.RuntimeContainerName
	PersistentVolumeClaimKind         = "PersistentVolumeClaim"
	ReasonStarting                    = "Starting"
	ReasonInitializationFailed        = "InitializationFailed"
	ReasonSidecarFailed               = "SidecarFailed"
	ReasonSuspended                   = "Suspended"
)

type ResolvedWorkspace struct {
	Runtime podspec.Runtime
	// Image is the image of the current or next runtime Pod. It is
	// status.runtimeImage once that is recorded, so an image change does not
	// change the plan fingerprint of a running Pod.
	Image string
	// DesiredImage is the image that a blank Workspace asks for now: its
	// spec.image or the controller's base image. A Workspace moves to it only
	// when it has no runtime Pod. It is empty for an Environment clone.
	DesiredImage string
	// Environment is the Home WorkspaceEnvironment the Workspace clones, and
	// empty for a blank Workspace.
	Environment string
	// materialization is how the home received the Home environment.
	materialization workspacesv1alpha1.EnvironmentMaterialization
	// Environments are the WorkspaceEnvironments of spec.environments, and
	// Prefixes the Prefix ones with their pins, in spec order.
	Environments []workspacesv1alpha1.WorkspaceEnvironment
	Prefixes     []PrefixEnvironment
	// activationFile is the runtime activation file that rc-kube reads,
	// and empty for a Workspace without environments.
	activationFile       string
	Revision             int64
	Storage              workspacesv1alpha1.PersistentStorageSpec
	SourceClaimName      string
	SourceEnvironment    *workspacesv1alpha1.WorkspaceEnvironment
	HomeClaimName        string
	HomeClaimUID         types.UID
	HomeClaimMissing     bool
	HomeClaimUnbound     bool
	HomeVolume           homeVolumeInput
	HomeBlockVolume      bool
	HomeReadWriteOncePod bool
	RestoreArchive       *archiveobj.RestorePlan
	StorageArchiveStatus *workspacesv1alpha1.WorkspaceStorageArchiveStatus
	VolumeMounts         []corev1.VolumeMount
	Volumes              []corev1.Volume
	BlockMounts          []blockmount.BlockMount
	// PinnedCloneNode is the node name required by a node-local
	// WaitForFirstConsumer clone source PVC (such as TopoLVM), merged into the
	// runtime Pod's required NodeAffinity to avoid cross-node split-brain
	// scheduling deadlocks. PinnedCloneNodeSource records the
	// WorkspaceEnvironment name that established PinnedCloneNode for conflict
	// diagnostics.
	PinnedCloneNode         string
	PinnedCloneNodeSource   string
	HotMounts               []HotWorktreeMount
	StaticWorktreeMounts    []workspacesv1alpha1.WorkspaceMount
	Outdated                bool
	ServiceAccount          string
	AutomountSAToken        bool
	WriteClaims             []WorkspaceWriteClaim
	WorktreeMounts          []*repositoriesv1alpha1.Worktree
	Initializers            []WorkspaceInitializer
	BeforeStop              []lifecycle.Action
	Services                []processwire.Service
	ServiceEnvironment      []corev1.EnvVar
	CredentialMounts        []corev1.VolumeMount
	CredentialEnvironment   []corev1.EnvVar
	CredentialStaging       *credwire.StagingManifest
	CredentialSources       []StagedSecretProjection
	CredentialSourcesVolume *corev1.Volume
	HomeHostPath            string
	podLevelResources       bool
	// LXCFSDir is the controller LXCFS directory for a Linux runtime, and
	// empty for other operating systems or when LXCFS is disabled.
	LXCFSDir string
	// RCKubeImage provides the rc-kube that a Linux runtime runs, and is
	// empty for other operating systems.
	RCKubeImage string
	// GPUResources names the extended resources that spec.gpu requests.
	GPUResources GPUResourceNames
	// RuntimeDef holds the Layer 1 RuntimeDefinition plan (capabilities,
	// merged placement, HostUsers, LXCFS, Docker flags).
	RuntimeDef *PlannedRuntimeDefinition
	// GPUPlan holds the Layer 1 GPU/DRA plan (extended resources or DRA claims).
	GPUPlan PlannedWorkspaceGPU
	// EnvToolsImage provides the overlay tools of replayed environments on
	// Linux, and is empty for other operating systems.
	EnvToolsImage string
	// NeedyImage is set when the runtime runs a needy executor.
	NeedyImage string
	// DataPlane configures the E2B envd Data Plane on the runtime Pod.
	DataPlane       *dataplane.Intent
	DataPlaneStatus *workspacesv1alpha1.WorkspaceDataPlaneStatus
	// Docker configures the DinD Native Sidecar when spec.docker.enabled is true.
	Docker                   *podspec.WorkspaceDockerPodConfig
	DockerClaimName          string
	HomeStorageCapacity      *resource.Quantity
	StorageResizing          *metav1.Condition
	StorageResizingEvaluated bool
	AllocatedResources       *corev1.ResourceRequirements
	ResourcesResizing        *metav1.Condition
	ResourcesResizingChecked bool
	ManagerConfig            ReconciledManagerConfig
	ObservedGeneration       int64
}

// StorageReadyCondition is the StorageReady condition shared by Workspace and
// WorkspaceEnvironment; callers stamp ObservedGeneration when writing it.
func StorageReadyCondition(status metav1.ConditionStatus, reason, message string) *metav1.Condition {
	return &metav1.Condition{Type: workspacesv1alpha1.ConditionStorageReady, Status: status, Reason: reason, Message: message}
}

type WorkspaceInitializer struct {
	Name   string
	Image  string
	Action lifecycle.Action
}

// WorkspaceWriteClaim names a Worktree that the runtime mounts writable.
type WorkspaceWriteClaim struct {
	Worktree string
}

// HotWorktreeMount is a Worktree mount that a running Linux Workspace Pod
// receives without a restart (ADR 0018).
type HotWorktreeMount struct {
	Name      string
	Worktree  string
	Path      string
	ClaimName string
	SubPath   string
	ReadOnly  bool
}

// RestoreImageFromHome restores the original image and revision
// from the home PVC annotations when status has not recorded them yet,
// including a home cloned before status.environments existed.
func (resolved *ResolvedWorkspace) RestoreImageFromHome(
	workspace *workspacesv1alpha1.Workspace,
	home *corev1.PersistentVolumeClaim,
) {
	unpinned := resolved.Environment != "" && !lo.ContainsBy(workspace.Status.Environments, func(pinned workspacesv1alpha1.PinnedEnvironment) bool {
		return pinned.Name == resolved.Environment
	})
	if (workspace.Status.RuntimeImage != "" && !unpinned) || home.Annotations[WorkspaceImageAnnotation] == "" {
		return
	}

	resolved.Image = home.Annotations[WorkspaceImageAnnotation]

	revision, parseErr := strconv.ParseInt(home.Annotations[WorkspaceRevisionAnnotation], 10, 64)
	if parseErr == nil {
		resolved.Revision = revision
	}

	if resolved.Environment == "" {
		return
	}

	resolved.materialization = workspacesv1alpha1.EnvironmentMaterializationClone
	if home.Spec.DataSource == nil {
		resolved.materialization = workspacesv1alpha1.EnvironmentMaterializationImage
	}

	environment, _ := lo.Find(resolved.Environments, func(environment workspacesv1alpha1.WorkspaceEnvironment) bool {
		return environment.Name == resolved.Environment
	})
	current, _ := EnvironmentRevision(&environment, environment.Status.CurrentRevision)
	resolved.Outdated = resolved.Revision != current.Revision || resolved.Image != homeImage(&environment, current, resolved.Runtime.OS())
}

// isNativeSidecarContainer reports whether container is a Kubernetes Native
// Sidecar (KEP-753): an initContainer with RestartPolicy=Always.
func isNativeSidecarContainer(container corev1.Container) bool {
	return container.RestartPolicy != nil && *container.RestartPolicy == corev1.ContainerRestartPolicyAlways
}

// nativeSidecarInitNames returns the set of pod.Spec.InitContainers names
// declared as Kubernetes Native Sidecars (RestartPolicy=Always).
func nativeSidecarInitNames(pod *corev1.Pod) map[string]struct{} {
	var names map[string]struct{}

	for i := range pod.Spec.InitContainers {
		if !isNativeSidecarContainer(pod.Spec.InitContainers[i]) {
			continue
		}

		if names == nil {
			names = make(map[string]struct{}, len(pod.Spec.InitContainers))
		}

		names[pod.Spec.InitContainers[i].Name] = struct{}{}
	}

	return names
}

// failingContainerTermination returns the non-zero termination state of an
// initContainer that is not currently running or ready, or nil when the
// container is healthy, still starting normally, or exited cleanly.
func failingContainerTermination(status corev1.ContainerStatus) *corev1.ContainerStateTerminated {
	if status.Ready || status.State.Running != nil {
		return nil
	}

	terminated := status.State.Terminated
	if terminated == nil && status.State.Waiting != nil {
		terminated = status.LastTerminationState.Terminated
	}

	if terminated == nil || terminated.ExitCode == 0 {
		return nil
	}

	return terminated
}

// WorkspaceInitializationFailure reports when a one-shot initContainer of pod
// exited non-zero. Kubernetes Native Sidecars (initContainers with
// RestartPolicy=Always, such as docker or mount-*) are skipped; see
// WorkspaceSidecarFailure.
func WorkspaceInitializationFailure(pod *corev1.Pod) (string, string) {
	if pod == nil {
		return "", ""
	}

	sidecars := nativeSidecarInitNames(pod)

	for _, status := range pod.Status.InitContainerStatuses {
		if _, isSidecar := sidecars[status.Name]; isSidecar {
			continue
		}

		if terminated := failingContainerTermination(status); terminated != nil {
			return ReasonInitializationFailed, fmt.Sprintf("Workspace initializer %s exited with code %d", status.Name, terminated.ExitCode)
		}
	}

	return "", ""
}

// WorkspaceSidecarFailure reports when a Kubernetes Native Sidecar
// (initContainer with RestartPolicy=Always) of pod is not running or ready and
// has exited non-zero.
func WorkspaceSidecarFailure(pod *corev1.Pod) (string, string) {
	if pod == nil {
		return "", ""
	}

	sidecars := nativeSidecarInitNames(pod)
	if len(sidecars) == 0 {
		return "", ""
	}

	for _, status := range pod.Status.InitContainerStatuses {
		if _, isSidecar := sidecars[status.Name]; !isSidecar {
			continue
		}

		if terminated := failingContainerTermination(status); terminated != nil {
			message := fmt.Sprintf("Workspace sidecar %s exited with code %d", status.Name, terminated.ExitCode)
			if detail, ok := podmanifest.DescribeTermination(terminated.ExitCode, terminated.Message); ok && detail != "" {
				message += ": " + detail
			}

			return ReasonSidecarFailed, message
		}
	}

	return "", ""
}

// NamedList renders a stable, bounded list of object names for a message.
func NamedList(names []string) string {
	const shown = 5

	sorted := slices.Sorted(slices.Values(names))
	if len(sorted) <= shown {
		return strings.Join(sorted, ", ")
	}

	return fmt.Sprintf("%s and %d more", strings.Join(sorted[:shown], ", "), len(sorted)-shown)
}

func resolveLifecycleAction(action workspacesv1alpha1.WorkspaceLifecycleAction) (*lifecycle.Action, error) {
	hasCommand := len(action.Command) > 0

	hasScript := action.Script != ""

	if hasCommand == hasScript {
		return nil, stderrors.New("exactly one of command or script must be set")
	}

	if hasCommand && action.Command[0] == "" {
		return nil, stderrors.New("command executable must not be empty")
	}

	return &lifecycle.Action{
		Command:          append([]string(nil), action.Command...),
		Script:           action.Script,
		WorkingDirectory: action.WorkingDirectory,
	}, nil
}

func BuildRuntimePod(workspace *workspacesv1alpha1.Workspace, resolved *ResolvedWorkspace) (*corev1.Pod, error) {
	platform := resolved.Runtime
	if platform.OS() == "" {
		var err error

		platform, err = podspec.Resolve(podspec.Target{OS: workspace.Spec.OS, Placement: podspec.Placement{
			NodeSelector:     workspace.Spec.NodeSelector,
			Tolerations:      resolved.ManagerConfig.ResolveTolerations(workspace.Spec.Tolerations),
			Affinity:         workspace.Spec.Affinity,
			RuntimeClassName: workspace.Spec.RuntimeClassName,
		}})
		if err != nil {
			return nil, err
		}
	}

	fingerprint, err := ComputePlanFingerprint(workspace, resolved)
	if err != nil {
		return nil, err
	}

	writeWorktrees := lo.Map(resolved.WriteClaims, func(claim WorkspaceWriteClaim, _ int) string {
		return claim.Worktree
	})

	writeClaims, err := json.Marshal(writeWorktrees)
	if err != nil {
		return nil, fmt.Errorf("marshal Workspace write Worktrees: %w", err)
	}

	initializers := lo.Map(resolved.Initializers, func(initializer WorkspaceInitializer, _ int) podspec.Initializer {
		return podspec.Initializer{
			Name:   initializer.Name,
			Image:  initializer.Image,
			Action: initializer.Action,
		}
	})

	podLabels := map[string]string{archiveobj.WorkspaceManagedByLabel: workspace.Name}
	if resolved.DataPlane != nil {
		podLabels[metadata.LabelWorkspaceDataPlane] = "true"
	}

	podAnnotations := map[string]string{
		WorkspacePlanFingerprintAnnotation: fingerprint,
		WorkspaceWriteWorktreesAnnotation:  string(writeClaims),
	}

	resolved.ManagerConfig.AnnotateRollouts(podAnnotations)

	devicesSecretName := ""
	if platform.SupportsDevicesMount() {
		devicesSecretName = deviceobj.WorkspaceDevicesSecretName(workspace.Name)
	}

	credentialsConfigMapName := ""
	if resolved.CredentialStaging != nil {
		credentialsConfigMapName = CredentialsConfigMapName(workspace)
	}

	pod, err := platform.WorkspacePod(podspec.WorkspacePodIntent{
		Metadata: metav1.ObjectMeta{
			Name:        workspace.Name,
			Namespace:   workspace.Namespace,
			Labels:      podLabels,
			Annotations: podAnnotations,
		}, Image: resolved.Image, ImagePullPolicy: workspace.Spec.ImagePullPolicy,
		ImagePullSecrets: workspace.Spec.ImagePullSecrets,
		HomeClaim:        resolved.HomeClaimName, HomeHostPath: resolved.HomeHostPath,
		HotMountBus:     resolved.HotMountsEnabled(),
		TranscriptScope: "workspace/" + string(workspace.UID),
		ServiceAccount:  resolved.ServiceAccount, AutomountToken: resolved.AutomountSAToken,
		Resources:               resolved.GPUPlan.Resources,
		PodLevelResources:       resolved.podLevelResources,
		HostUsers:               lo.FromPtr(resolved.RuntimeDef).HostUsers,
		PodResourceClaims:       resolved.GPUPlan.PodClaims,
		ContainerResourceClaims: resolved.GPUPlan.ContainerClaims,
		ResizePolicy:            workspace.Spec.ResizePolicy,
		AdditionalVolumes:       resolved.Volumes, AdditionalMounts: resolved.VolumeMounts,
		AdditionalEnv: resolved.CredentialEnvironment,
		Initializers:  initializers, BeforeStop: resolved.BeforeStop,
		PriorityClassName: workspace.Spec.PriorityClassName,
		Services:          resolved.Services, ServiceEnvironment: resolved.ServiceEnvironment,
		LXCFSDir:           resolved.LXCFSDir,
		RCKubeImage:        resolved.RCKubeImage,
		NeedyImage:         resolved.NeedyImage,
		Features:           resolved.RuntimeDef.EnabledFeatures(),
		RuntimeFingerprint: resolved.RuntimeDef.RuntimeFingerprint(),
		DataPlane:          resolved.DataPlane,
		Docker:             resolved.Docker,
		GPUClaim:           resolved.GPUPlan.DesiredTemplate != nil,
		// The home of a Workspace that received its Home environment as an
		// image starts empty, not as a clone.
		SeedHome:                 resolved.materialization == workspacesv1alpha1.EnvironmentMaterializationImage,
		HomeBlockVolume:          resolved.HomeBlockVolume,
		AdditionalBlockMounts:    resolved.BlockMounts,
		ActivationFile:           resolved.activationFile,
		DevicesSecretName:        devicesSecretName,
		CredentialsSourcesVolume: resolved.CredentialSourcesVolume,
		CredentialsConfigMapName: credentialsConfigMapName,
	})
	if err != nil {
		return nil, err
	}

	if resolved.PinnedCloneNode != "" {
		pod.Spec.Affinity = k8sutils.PinAffinityToNode(pod.Spec.Affinity, resolved.PinnedCloneNode)
	}

	ApplyWorkspacePodMetadata(pod, workspace.Spec.PodMetadata)

	return pod, nil
}

// CredentialsConfigMapName names the ConfigMap holding the non-secret
// credentials staging manifest for workspace.
func CredentialsConfigMapName(workspace *workspacesv1alpha1.Workspace) string {
	return k8sutils.FormatDNS1123WithSuffix(workspace.Name, "-credentials")
}

// ComputePlanFingerprint returns the fingerprint of the Workspace inputs of
// the Workspace Plan: the spec fields that shape the runtime Pod and what
// they resolve to. BuildRuntimePod records it on the Pod. A running Pod whose
// record differs is replaced when no process is active; a Pod without the
// record adopts the current fingerprint (ADR 0016). The Resolved Runtime part
// of the plan has its own fingerprint in status.runtime and its update
// policy. Image is the image the Pod runs: ADR 0011 moves it only when a new
// Pod is created, so an image change never changes the fingerprint.
//
// NOTICE: the fingerprint covers the plan, not the rendered Pod. A change in
// how rc renders a Pod reaches running Pods only through
// runtimedefinition.RendererVersion. A new field must be omitted when empty,
// or every running Pod gets a new fingerprint and is replaced.
//
//nolint:tagliatelle // the fingerprint keeps its Go field names
func ComputePlanFingerprint(workspace *workspacesv1alpha1.Workspace, resolved *ResolvedWorkspace) (string, error) {
	mounts := workspace.Spec.Mounts
	if resolved.Runtime.OS() == corev1.Linux {
		mounts = append(
			lo.Filter(workspace.Spec.Mounts, func(mount workspacesv1alpha1.WorkspaceMount, _ int) bool {
				return mount.WorktreeRef == nil
			}),
			resolved.StaticWorktreeMounts...,
		)
	}

	byName := lo.SliceToMap(resolved.Environments, func(environment workspacesv1alpha1.WorkspaceEnvironment) (string, workspacesv1alpha1.WorkspaceEnvironment) {
		return environment.Name, environment
	})
	activeEnvironments := lo.Filter(workspace.Spec.Environments, func(entry workspacesv1alpha1.WorkspaceEnvironmentReference, _ int) bool {
		env, ok := byName[entry.Name]
		if !ok {
			return true
		}

		return env.Spec.Scope == workspacesv1alpha1.EnvironmentScopePrefix || len(env.Status.Revisions) > 0
	})

	resources := workspace.Spec.Resources
	if resolved.GPUPlan.DesiredTemplate == nil {
		resources = ResolveResources(workspace.Spec, resolved.GPUResources)
	}

	// DevicesSecretName is intentionally omitted because it is derived
	// immutably from workspace.Name; omitting it avoids replacing existing
	// running Pods on upgrade. WorkspaceReconciler replaces an older or
	// warm-adopted Pod once idle when a Device attaches to it.
	inputs := struct {
		RendererVersion int
		OS              corev1.OSName
		Image           string
		// ImagePullPolicy and ImagePullSecrets are omitted when empty so
		// existing runtime Pods keep their fingerprint and are not replaced.
		ImagePullPolicy  corev1.PullPolicy             `json:",omitempty"`
		ImagePullSecrets []corev1.LocalObjectReference `json:",omitempty"`
		Mounts           []workspacesv1alpha1.WorkspaceMount
		ConfigMapRefs    []workspacesv1alpha1.LocalReference
		SecretRefs       []workspacesv1alpha1.LocalReference
		AgentCredentials []workspacesv1alpha1.LocalReference
		Credentials      []workspacesv1alpha1.LocalReference
		ServiceAccount   string
		// AutomountSAToken also selects whether rc-kube hides the
		// KUBERNETES_* variables. That flag and enableServiceLinks have no
		// field of their own, so adding them did not replace existing Pods.
		AutomountSAToken bool
		// Resources holds only non-resizable resources (such as GPUs); cpu and
		// memory changes within the same QoS class are applied in place via
		// pods/resize without replacing the runtime Pod.
		Resources        corev1.ResourceRequirements
		ResourceQoSClass corev1.PodQOSClass             `json:",omitempty"`
		ResizePolicy     []corev1.ContainerResizePolicy `json:",omitempty"`
		NodeSelector     map[string]string
		Tolerations      []corev1.Toleration
		Affinity         *corev1.Affinity
		RuntimeClassName *string
		Lifecycle        *workspacesv1alpha1.WorkspaceLifecycle
		HomeHostPath     string
		// PriorityClassName is omitted when empty so that adding the field
		// keeps the fingerprint of existing runtime Pods and does not replace them.
		PriorityClassName string `json:",omitempty"`
		// Omitted when empty, so Workspaces without services keep their fingerprint.
		Services           []processwire.Service `json:",omitempty"`
		ServiceEnvironment []corev1.EnvVar       `json:",omitempty"`
		// LXCFSDir is omitted when empty, so a controller without LXCFS keeps
		// the fingerprint of existing runtime Pods and does not replace them.
		LXCFSDir string `json:",omitempty"`
		// PodLevelResources is omitted when false, keeping existing Pod fingerprints unchanged.
		PodLevelResources bool `json:",omitempty"`
		// HostUsers and PodClaimsHash are omitted when unset, keeping existing Pod fingerprints unchanged.
		HostUsers     *bool  `json:",omitempty"`
		PodClaimsHash string `json:",omitempty"`
		// DataPlane is omitted when disabled, keeping existing Pod fingerprints unchanged.
		DataPlane *dataplane.Intent `json:",omitempty"`
		// Docker is omitted when disabled, keeping existing Pod fingerprints
		// unchanged. It includes Lazy: the Pod Manifest carries it, so a
		// docker.lazy change (including through a progressive rollout)
		// follows the update policy (decision R1 of the Pod Modules design).
		Docker *podspec.WorkspaceDockerPodConfig `json:",omitempty"`
		// Environments and PrefixEnvironments are omitted when empty, so
		// Workspaces without environments keep their fingerprint.
		Environments       []workspacesv1alpha1.WorkspaceEnvironmentReference `json:",omitempty"`
		PrefixEnvironments []workspacesv1alpha1.PinnedEnvironment             `json:",omitempty"`
		// CredentialMounts and CredentialEnvironment are omitted when empty,
		// so Workspaces without projected credentials keep their fingerprint.
		CredentialMounts      []corev1.VolumeMount      `json:",omitempty"`
		CredentialEnvironment []corev1.EnvVar           `json:",omitempty"`
		CredentialStaging     *credwire.StagingManifest `json:",omitempty"`
		CredentialSources     []StagedSecretProjection  `json:",omitempty"`
	}{
		RendererVersion: runtimedefinition.RendererVersion, OS: resolved.Runtime.OS(),
		Image: resolved.Image, ImagePullPolicy: workspace.Spec.ImagePullPolicy,
		ImagePullSecrets: workspace.Spec.ImagePullSecrets,
		Mounts:           mounts, ConfigMapRefs: workspace.Spec.ConfigMapRefs,
		SecretRefs: workspace.Spec.SecretRefs, AgentCredentials: workspace.Spec.AgentCredentialRefs,
		Credentials: workspace.Spec.CredentialRefs, ServiceAccount: resolved.ServiceAccount, HomeHostPath: resolved.HomeHostPath,
		AutomountSAToken: resolved.AutomountSAToken, Resources: podresize.NonResizableResources(resources),
		ResourceQoSClass: resourceQoSClass(resources), ResizePolicy: workspace.Spec.ResizePolicy,
		NodeSelector:      workspace.Spec.NodeSelector,
		Tolerations:       resolved.ManagerConfig.ResolveTolerations(workspace.Spec.Tolerations),
		Affinity:          workspace.Spec.Affinity,
		RuntimeClassName:  workspace.Spec.RuntimeClassName,
		Lifecycle:         workspace.Spec.Lifecycle,
		PriorityClassName: workspace.Spec.PriorityClassName,
		Services:          resolved.Services, ServiceEnvironment: resolved.ServiceEnvironment,
		LXCFSDir:          resolved.LXCFSDir,
		PodLevelResources: resolved.podLevelResources,
		HostUsers:         lo.FromPtr(resolved.RuntimeDef).HostUsers,
		PodClaimsHash:     resolved.GPUPlan.ClaimsHash,
		DataPlane:         resolved.DataPlane,
		Docker:            resolved.Docker,
		Environments:      activeEnvironments,
		PrefixEnvironments: lo.Map(resolved.Prefixes, func(prefix PrefixEnvironment, _ int) workspacesv1alpha1.PinnedEnvironment {
			return prefix.Pinned
		}),
		CredentialMounts:      resolved.CredentialMounts,
		CredentialEnvironment: resolved.CredentialEnvironment,
		CredentialStaging:     resolved.CredentialStaging,
		CredentialSources:     resolved.CredentialSources,
	}
	data, err := json.Marshal(inputs) //nolint:musttag // the fingerprint keeps its Go field names
	if err != nil {
		return "", fmt.Errorf("marshal Workspace plan inputs: %w", err)
	}

	sum := sha256.Sum256(data)

	return hex.EncodeToString(sum[:]), nil
}

func RuntimePlatformCondition(err error) (string, string) {
	if err == nil {
		return "", ""
	}

	switch {
	case stderrors.Is(err, podspec.ErrUnsupportedOS):
		return "UnsupportedOS", "Workspace OS must be linux, windows, or darwin"
	case stderrors.Is(err, podspec.ErrPlacementConflict):
		return "OSPlacementConflict", "Node selector operating system conflicts with the runtime OS"
	default:
		return "InvalidRuntimePlatform", err.Error()
	}
}

// WorkspaceProcesses summarizes the WorkspaceExecs that target one Workspace.
type WorkspaceProcesses struct {
	// Active counts non-terminal executions.
	Active int32
	// Any is true when an execution exists or has ever completed.
	Any bool
	// LastCompletion is the latest completion, including collected history.
	LastCompletion *metav1.Time
}

func StorageClassNamePointer(name string) *string {
	if name == "" {
		return nil
	}

	return &name
}

// ImageChangePending reports whether the runtime uses an image other than the
// desired image of a blank Workspace.
func (resolved *ResolvedWorkspace) ImageChangePending() bool {
	return resolved.DesiredImage != "" && resolved.DesiredImage != resolved.Image
}
