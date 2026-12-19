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
	"time"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/lifecycle"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/pkg/k8s/podresize"
)

const (
	DefaultWorkspaceServiceAccount = "rc-workspace"
	WorkspaceTopologyAnnotation    = "workspaces.rc.ayaka.io/topology"
	WorkspaceManagedByLabel        = "workspaces.rc.ayaka.io/workspace"
	WorkspaceImageAnnotation       = "workspaces.rc.ayaka.io/runtime-image"
	WorkspaceRevisionAnnotation    = "workspaces.rc.ayaka.io/source-revision"
	// workspaceEnvironmentAnnotation records, on a home, the Home
	// environment it was created from.
	workspaceEnvironmentAnnotation = "workspaces.rc.ayaka.io/source-environment"
	// ReasonHomeEnvironmentChanged reports a Home environment other than the
	// one the home was created from.
	ReasonHomeEnvironmentChanged = "HomeEnvironmentChanged"
	// WorkspaceWriteWorktreesAnnotation lists the Worktrees a runtime Pod
	// writes; Pods created before the hold set list legacy Lease names under
	// legacyWorkspaceWriteClaimsAnnotation instead.
	WorkspaceWriteWorktreesAnnotation = "workspaces.rc.ayaka.io/write-worktrees"
	WorkspaceRuntimePolicyAnnotation  = "workspaces.rc.ayaka.io/runtime-policy"
	WorkspaceRuntimePolicyVersion     = "platform-v3"
	RuntimeContainerName              = "rc-kube"
	PersistentVolumeClaimKind         = "PersistentVolumeClaim"
	ReasonStarting                    = "Starting"
	ReasonInitializationFailed        = "InitializationFailed"
	ReasonSuspended                   = "Suspended"
	AgentTypeCodex                    = "codex"
	verbCreate                        = "create"
	verbDelete                        = "delete"
	VerbGet                           = "get"
	verbList                          = "list"
	verbPatch                         = "patch"
	verbUpdate                        = "update"
	verbWatch                         = "watch"
)

// RuntimePlan describes platform, image, environment and storage selection.
// Suspension and WarmPool matching need no runtime Pod dependencies.
type RuntimePlan struct {
	Runtime rcplatform.Runtime
	// Image is the image of the current or next runtime Pod. It is
	// status.runtimeImage once that is recorded, so an image change does not
	// change the topology hash of a running Pod.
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
	Environments      []workspacesv1alpha1.WorkspaceEnvironment
	Prefixes          []PrefixEnvironment
	Revision          int64
	Storage           workspacesv1alpha1.PersistentStorageSpec
	SourceClaimName   string
	SourceEnvironment *workspacesv1alpha1.WorkspaceEnvironment
	HomeClaimName     string

	HomeVolume      homeVolumeInput
	HomeBlockVolume bool

	Outdated bool

	HomeHostPath      string
	podLevelResources bool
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
	ManagerConfig ReconciledManagerConfig
}

// PodDependencies contains the mounts, identity and commands for one runtime Pod.
type PodDependencies struct {
	// ActivationFile is the runtime activation file that rc-kube reads,
	// and empty for a Workspace without environments.
	ActivationFile        string
	VolumeMounts          []corev1.VolumeMount
	Volumes               []corev1.Volume
	StaticWorktreeMounts  []workspacesv1alpha1.WorkspaceMount
	ServiceAccount        string
	AutomountSAToken      bool
	WriteClaims           []WorkspaceWriteClaim
	Initializers          []WorkspaceInitializer
	BeforeStop            []lifecycle.Action
	Services              []processruntime.Service
	ServiceEnvironment    []corev1.EnvVar
	CredentialMounts      []corev1.VolumeMount
	CredentialEnvironment []corev1.EnvVar
	// NeedyImage is set when the runtime runs a needy executor.
	NeedyImage string
}

// RuntimePodInputs binds a completed plan to its Pod dependencies and sidecars.
// Pod creation and topology comparison consume the same snapshot.
type RuntimePodInputs struct {
	RuntimePlan
	PodDependencies

	DataPlane *rcplatform.WorkspaceDataPlanePodConfig
	Docker    *rcplatform.WorkspaceDockerPodConfig
}

// WorkspaceStatusUpdate describes an individual status write. The zero value
// preserves existing bindings and Outdated. A nil observation means the pass
// stopped before it could make a decision about that field.
type WorkspaceStatusUpdate struct {
	Image               string
	HomeClaimName       string
	Environments        *[]workspacesv1alpha1.PinnedEnvironment
	DataPlane           *DataPlanePublication
	DockerClaimName     *string
	RuntimePod          RuntimePodBinding
	StorageArchive      *workspacesv1alpha1.WorkspaceStorageArchiveStatus
	StorageReady        *metav1.Condition
	HomeStorageCapacity *resource.Quantity
	StorageResize       *ResizeObservation
	RuntimeResize       *ResizeObservation
	Outdated            *metav1.Condition
}

// DataPlanePublication records a decision about the published Secret reference.
// Withdrawing a reference leaves the Secret and any running Pod intact.
type DataPlanePublication struct {
	Reference *workspacesv1alpha1.WorkspaceDataPlaneStatus
}

// WithdrawDataPlane requests removal of the published Secret reference.
func WithdrawDataPlane() *DataPlanePublication {
	return new(DataPlanePublication)
}

// PublishDataPlane selects the Secret reference for the next status write.
func PublishDataPlane(name string) *DataPlanePublication {
	return &DataPlanePublication{
		Reference: &workspacesv1alpha1.WorkspaceDataPlaneStatus{AccessTokenSecretName: name},
	}
}

// RuntimePodBinding describes how a write affects the recorded runtime Pod.
type RuntimePodBinding uint8

const (
	// KeepRuntimePod leaves the binding and resource observations unchanged.
	KeepRuntimePod RuntimePodBinding = iota
	// BindRuntimePodIfAbsent records the default name without overwriting an adopted Pod.
	BindRuntimePodIfAbsent
	// ClearRuntimePod clears the binding and its resource observations.
	ClearRuntimePod
)

// ResizeObservation carries a completed comparison with the live resource.
type ResizeObservation struct {
	Allocated *corev1.ResourceRequirements
	Condition *metav1.Condition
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

type HotWorktreeMount struct {
	Name      string
	Worktree  string
	Path      string
	ClaimName string
	SubPath   string
	ReadOnly  bool
}

func HomeRecoverableFromArchive(workspace *workspacesv1alpha1.Workspace) bool {
	return storagearchive.IsArchived(workspace) || (storagearchive.IsRestoring(workspace) && workspace.Status.StorageArchive.SnapshotID != "")
}

func NeedsHomeProvisioning(workspace *workspacesv1alpha1.Workspace) bool {
	if HomeRecoverableFromArchive(workspace) {
		return workspace.Spec.DesiredState != workspacesv1alpha1.WorkspaceDesiredStateSuspended
	}

	return workspace.Status.HomeVolumeClaimName == ""
}

// RecoverHomeImage returns a new plan with the original image and revision
// from the home PVC annotations when status has not recorded them yet,
// including a home cloned before status.environments existed.
func (base *RuntimePlan) RecoverHomeImage(
	workspace *workspacesv1alpha1.Workspace,
	home *corev1.PersistentVolumeClaim,
) *RuntimePlan {
	resolved := *base

	unpinned := resolved.Environment != "" && !lo.ContainsBy(workspace.Status.Environments, func(pinned workspacesv1alpha1.PinnedEnvironment) bool {
		return pinned.Name == resolved.Environment
	})
	if (workspace.Status.RuntimeImage != "" && !unpinned) || home.Annotations[WorkspaceImageAnnotation] == "" {
		return &resolved
	}

	resolved.Image = home.Annotations[WorkspaceImageAnnotation]

	revision, parseErr := strconv.ParseInt(home.Annotations[WorkspaceRevisionAnnotation], 10, 64)
	if parseErr == nil {
		resolved.Revision = revision
	}

	if resolved.Environment == "" {
		return &resolved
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

	return &resolved
}

func WorkspaceInitializationFailure(pod *corev1.Pod) (string, string) {
	for _, status := range pod.Status.InitContainerStatuses {
		terminated := status.State.Terminated
		if terminated == nil && status.State.Waiting != nil {
			terminated = status.LastTerminationState.Terminated
		}

		if terminated != nil && terminated.ExitCode != 0 {
			return ReasonInitializationFailed, fmt.Sprintf("Workspace initializer %s exited with code %d", status.Name, terminated.ExitCode)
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

func resolveLifecycleAction(action workspacesv1alpha1.WorkspaceLifecycleAction) (lifecycle.Action, error) {
	hasCommand := len(action.Command) > 0

	hasScript := action.Script != ""

	if hasCommand == hasScript {
		return lifecycle.Action{}, stderrors.New("exactly one of command or script must be set")
	}

	if hasCommand && action.Command[0] == "" {
		return lifecycle.Action{}, stderrors.New("command executable must not be empty")
	}

	return lifecycle.Action{
		Command:          append([]string(nil), action.Command...),
		Script:           action.Script,
		WorkingDirectory: action.WorkingDirectory,
	}, nil
}

func BuildHomeVolumeClaim(workspace *workspacesv1alpha1.Workspace, resolved *RuntimePlan) *corev1.PersistentVolumeClaim {
	volumeMode := resolved.Storage.VolumeModeOrDefault()

	claim := &corev1.PersistentVolumeClaim{
		Name:      resolved.HomeClaimName,
		Namespace: workspace.Namespace,
		Labels:    map[string]string{WorkspaceManagedByLabel: workspace.Name},
		Annotations: map[string]string{
			WorkspaceImageAnnotation:    resolved.Image,
			WorkspaceRevisionAnnotation: strconv.FormatInt(resolved.Revision, 10),
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      resolved.Storage.AccessModesOrDefault(),
			StorageClassName: StorageClassNamePointer(resolved.Storage.StorageClassName),
			VolumeMode:       &volumeMode,
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resolved.Storage.Size},
			},
		},
	}
	if resolved.SourceClaimName != "" {
		claim.Spec.DataSource = &corev1.TypedLocalObjectReference{Kind: PersistentVolumeClaimKind, Name: resolved.SourceClaimName}
	}

	if resolved.Environment != "" {
		claim.Annotations[workspaceEnvironmentAnnotation] = resolved.Environment
	}

	return claim
}

func BuildRuntimePod(workspace *workspacesv1alpha1.Workspace, resolved *RuntimePodInputs) (*corev1.Pod, error) {
	platform := resolved.Runtime
	if platform.OS() == "" {
		var err error

		platform, err = rcplatform.Resolve(rcplatform.Target{OS: workspace.Spec.OS, Placement: rcplatform.Placement{
			NodeSelector: workspace.Spec.NodeSelector, Tolerations: workspace.Spec.Tolerations,
			Affinity: workspace.Spec.Affinity, RuntimeClassName: workspace.Spec.RuntimeClassName,
		}})
		if err != nil {
			return nil, err
		}
	}

	topology, err := ComputeTopologyHash(workspace, resolved)
	if err != nil {
		return nil, err
	}

	writeWorktrees := make([]string, 0, len(resolved.WriteClaims))
	for _, claim := range resolved.WriteClaims {
		writeWorktrees = append(writeWorktrees, claim.Worktree)
	}

	writeClaims, err := json.Marshal(writeWorktrees)
	if err != nil {
		return nil, fmt.Errorf("marshal Workspace write Worktrees: %w", err)
	}

	initializers := make([]rcplatform.Initializer, 0, len(resolved.Initializers))
	for _, initializer := range resolved.Initializers {
		initializers = append(initializers, rcplatform.Initializer{Name: initializer.Name, Image: initializer.Image, Action: initializer.Action})
	}

	hotMountRoot := ""
	if platform.OS() == corev1.Linux {
		hotMountRoot = hotMountHostRoot(workspace)
	}

	podLabels := map[string]string{WorkspaceManagedByLabel: workspace.Name}
	if resolved.DataPlane != nil {
		podLabels["workspaces.rc.ayaka.io/data-plane"] = "true"
	}

	podAnnotations := map[string]string{
		WorkspaceTopologyAnnotation:       topology,
		WorkspaceWriteWorktreesAnnotation: string(writeClaims),
		WorkspaceRuntimePolicyAnnotation:  WorkspaceRuntimePolicyVersion,
	}
	if resolved.ManagerConfig.RuntimeConfigHash != "" {
		podAnnotations[workspaceRuntimeConfigHashAnnotation] = resolved.ManagerConfig.RuntimeConfigHash
	}

	resolved.ManagerConfig.AnnotateRollouts(podAnnotations)

	pod, err := platform.WorkspacePod(rcplatform.WorkspacePodIntent{
		Metadata: metav1.ObjectMeta{
			Name:        workspace.Name,
			Namespace:   workspace.Namespace,
			Labels:      podLabels,
			Annotations: podAnnotations,
		}, Image: resolved.Image, ImagePullPolicy: workspace.Spec.ImagePullPolicy,
		ImagePullSecrets: workspace.Spec.ImagePullSecrets,
		HomeClaim:        resolved.HomeClaimName, HomeHostPath: resolved.HomeHostPath,
		HotMountRoot:    hotMountRoot,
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
		LXCFSDir:    resolved.LXCFSDir,
		RCKubeImage: resolved.RCKubeImage,
		NeedyImage:  resolved.NeedyImage,
		DataPlane:   resolved.DataPlane,
		Docker:      resolved.Docker,
		// The home of a Workspace that received its Home environment as an
		// image starts empty, not as a clone.
		SeedHome:        resolved.materialization == workspacesv1alpha1.EnvironmentMaterializationImage,
		HomeBlockVolume: resolved.HomeBlockVolume,
		ActivationFile:  resolved.ActivationFile,
	})
	if err != nil {
		return nil, err
	}

	ApplyWorkspacePodMetadata(pod, workspace.Spec.PodMetadata)

	return pod, nil
}

//nolint:tagliatelle // topology hash preserves existing Go field names
func ComputeTopologyHash(workspace *workspacesv1alpha1.Workspace, resolved *RuntimePodInputs) (string, error) {
	mounts := workspace.Spec.Mounts
	if resolved.Runtime.OS() == corev1.Linux {
		mounts = make([]workspacesv1alpha1.WorkspaceMount, 0, len(workspace.Spec.Mounts))

		for _, mount := range workspace.Spec.Mounts {
			if mount.WorktreeRef == nil {
				mounts = append(mounts, mount)
			}
		}

		mounts = append(mounts, resolved.StaticWorktreeMounts...)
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

	// Exclude Lazy from topology hashing: toggling docker.lazy (including via
	// progressive rollouts) is tracked via RuntimeConfigHash / Outdated=True
	// and must apply only on the next start without replacing running Pods.
	var dockerTopology *rcplatform.WorkspaceDockerPodConfig

	if resolved.Docker != nil {
		cp := *resolved.Docker
		cp.Lazy = false
		dockerTopology = &cp
	}

	topology := struct {
		RuntimePolicy string
		OS            corev1.OSName
		Image         string
		// ImagePullPolicy and ImagePullSecrets are omitted when empty so
		// existing runtime Pods keep their hash and are not replaced.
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
		// keeps the hash of existing runtime Pods and does not replace them.
		PriorityClassName string `json:",omitempty"`
		// Omitted when empty, so Workspaces without services keep their hash.
		Services           []processruntime.Service `json:",omitempty"`
		ServiceEnvironment []corev1.EnvVar          `json:",omitempty"`
		// LXCFSDir is omitted when empty, so a controller without LXCFS keeps
		// the hash of existing runtime Pods and does not replace them.
		LXCFSDir string `json:",omitempty"`
		// PodLevelResources is omitted when false, keeping existing Pod hashes unchanged.
		PodLevelResources bool `json:",omitempty"`
		// HostUsers and PodClaimsHash are omitted when unset, keeping existing Pod hashes unchanged.
		HostUsers     *bool  `json:",omitempty"`
		PodClaimsHash string `json:",omitempty"`
		// RCKube is where a Linux runtime runs rc-kube from. It is not the
		// rc-kube image: a controller upgrade does not replace running Pods.
		// Adding the field replaced each idle Linux runtime once, so Pods
		// that run the rc-kube of their image move to the injected one.
		RCKube string `json:",omitempty"`
		// DataPlane is omitted when disabled, keeping existing Pod hashes unchanged.
		DataPlane *rcplatform.WorkspaceDataPlanePodConfig `json:",omitempty"`
		// Docker is omitted when disabled, keeping existing Pod hashes unchanged.
		Docker *rcplatform.WorkspaceDockerPodConfig `json:",omitempty"`
		// Environments and PrefixEnvironments are omitted when empty, so
		// Workspaces without environments keep their hash.
		Environments       []workspacesv1alpha1.WorkspaceEnvironmentReference `json:",omitempty"`
		PrefixEnvironments []workspacesv1alpha1.PinnedEnvironment             `json:",omitempty"`
		// CredentialMounts and CredentialEnvironment are omitted when empty,
		// so Workspaces without projected credentials keep their hash.
		CredentialMounts      []corev1.VolumeMount `json:",omitempty"`
		CredentialEnvironment []corev1.EnvVar      `json:",omitempty"`
	}{
		RuntimePolicy: WorkspaceRuntimePolicyVersion, OS: resolved.Runtime.OS(),
		Image: resolved.Image, ImagePullPolicy: workspace.Spec.ImagePullPolicy,
		ImagePullSecrets: workspace.Spec.ImagePullSecrets,
		Mounts:           mounts, ConfigMapRefs: workspace.Spec.ConfigMapRefs,
		SecretRefs: workspace.Spec.SecretRefs, AgentCredentials: workspace.Spec.AgentCredentialRefs,
		Credentials: workspace.Spec.CredentialRefs, ServiceAccount: resolved.ServiceAccount, HomeHostPath: resolved.HomeHostPath,
		AutomountSAToken: resolved.AutomountSAToken, Resources: podresize.NonResizableResources(resources),
		ResourceQoSClass: resourceQoSClass(resources), ResizePolicy: workspace.Spec.ResizePolicy,
		NodeSelector: workspace.Spec.NodeSelector, Tolerations: workspace.Spec.Tolerations,
		Affinity: workspace.Spec.Affinity, RuntimeClassName: workspace.Spec.RuntimeClassName, Lifecycle: workspace.Spec.Lifecycle,
		PriorityClassName: workspace.Spec.PriorityClassName,
		Services:          resolved.Services, ServiceEnvironment: resolved.ServiceEnvironment,
		LXCFSDir:          resolved.LXCFSDir,
		PodLevelResources: resolved.podLevelResources,
		HostUsers:         lo.FromPtr(resolved.RuntimeDef).HostUsers,
		PodClaimsHash:     resolved.GPUPlan.ClaimsHash,
		DataPlane:         resolved.DataPlane,
		Docker:            dockerTopology,
		Environments:      activeEnvironments,
		PrefixEnvironments: lo.Map(resolved.Prefixes, func(prefix PrefixEnvironment, _ int) workspacesv1alpha1.PinnedEnvironment {
			return prefix.Pinned
		}),
		CredentialMounts:      resolved.CredentialMounts,
		CredentialEnvironment: resolved.CredentialEnvironment,
	}
	if resolved.Runtime.OS() == corev1.Linux {
		topology.RCKube = rcplatform.RCKubeDirectory
	}

	data, err := json.Marshal(topology) //nolint:musttag // topology hash preserves existing Go field names
	if err != nil {
		return "", fmt.Errorf("marshal Workspace topology: %w", err)
	}

	sum := sha256.Sum256(data)

	return hex.EncodeToString(sum[:]), nil
}

func RuntimePlatformCondition(err error) (string, string) {
	switch {
	case stderrors.Is(err, rcplatform.ErrUnsupportedOS):
		return "UnsupportedOS", "Workspace OS must be linux, windows, or darwin"
	case stderrors.Is(err, rcplatform.ErrPlacementConflict):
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

func AccessRoleRules() []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{
		// Nested rcctl creation pre-flights PVC ownership without changing storage.
		{
			APIGroups: []string{""},
			Resources: []string{"persistentvolumeclaims"},
			Verbs:     []string{VerbGet},
		},
		{
			APIGroups: []string{"workspaces.rc.ayaka.io"},
			Resources: []string{"workspaceenvironments", "workspaces", "workspaceexecs", "workspaceexecs/status"},
			Verbs:     []string{VerbGet, verbList, verbWatch, verbCreate, verbUpdate, verbPatch, verbDelete},
		},
		{
			APIGroups: []string{"repositories.rc.ayaka.io"},
			Resources: []string{"repositories", "repositoryexecs", "repositorysyncs", "worktrees"},
			Verbs:     []string{VerbGet, verbList, verbWatch, verbCreate, verbUpdate, verbPatch, verbDelete},
		},
		{
			APIGroups: []string{"configs.rc.ayaka.io"},
			Resources: []string{"credentials", "agentcredentials"},
			Verbs:     []string{VerbGet, verbList},
		},
		{
			APIGroups: []string{""},
			Resources: []string{"secrets"},
			Verbs:     []string{verbCreate},
		},
		{
			APIGroups: []string{""},
			Resources: []string{"configmaps", "pods", "pods/log", "pods/exec", "pods/portforward"},
			Verbs:     []string{VerbGet, verbList, verbWatch, verbCreate, verbUpdate, verbPatch, verbDelete},
		},
	}
}

func StorageClassNamePointer(name string) *string {
	if name == "" {
		return nil
	}

	return &name
}

func UpdateWorkspaceLifecycleTimestamps(
	current *workspacesv1alpha1.Workspace,
	previousReady *metav1.Condition,
	readyStatus metav1.ConditionStatus,
	reason string,
	now time.Time,
) {
	if readyStatus == metav1.ConditionTrue && (previousReady == nil || previousReady.Status != metav1.ConditionTrue) {
		stamp := metav1.NewTime(now)
		current.Status.LastActivityTime = &stamp
	}

	if reason == ReasonSuspended {
		wasAlreadySuspended := current.Status.SuspendedAt != nil &&
			previousReady != nil &&
			(previousReady.Reason == ReasonSuspended || IsSuspendedArchiveReason(previousReady.Reason)) &&
			current.Status.ObservedGeneration == current.Generation
		if !wasAlreadySuspended {
			stamp := metav1.NewTime(now)
			current.Status.SuspendedAt = &stamp
		}

		return
	}

	if current.Spec.DesiredState != workspacesv1alpha1.WorkspaceDesiredStateSuspended {
		if current.Status.SuspendedAt != nil {
			stamp := metav1.NewTime(now)
			current.Status.LastActivityTime = &stamp
		}

		current.Status.SuspendedAt = nil
	}
}

// WithRuntimePod returns a publication with the binding decision for this exit.
func (update WorkspaceStatusUpdate) WithRuntimePod(binding RuntimePodBinding) WorkspaceStatusUpdate {
	update.RuntimePod = binding
	return update
}

// ProjectStatus combines observed fields with a fresh Workspace status without
// modifying the live object. Unobserved conditions keep their own generation.
func (update WorkspaceStatusUpdate) ProjectStatus(ws *workspacesv1alpha1.Workspace, ready metav1.Condition, now time.Time) workspacesv1alpha1.WorkspaceStatus {
	current := *ws
	current.Status = *ws.Status.DeepCopy()
	generation := ready.ObservedGeneration
	// Ready=False transition times are shared by Stopping and Suspended. Track
	// confirmed suspension separately; reset on resume or a new spec generation.
	previousReady := meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
	UpdateWorkspaceLifecycleTimestamps(&current, previousReady, ready.Status, ready.Reason, now)

	current.Status.ObservedGeneration = generation
	if update.DataPlane != nil {
		current.Status.DataPlane = update.DataPlane.Reference
	}
	if update.DockerClaimName != nil {
		ApplyDockerStatus(&current, *update.DockerClaimName)
	}
	if update.StorageArchive != nil {
		current.Status.StorageArchive = update.StorageArchive.DeepCopy()
	}

	if current.Spec.OS == rcplatform.Darwin {
		current.Status.HomeVolumeClaimName = ""
		current.Status.HomeStorageCapacity = nil
	} else if update.HomeClaimName != "" {
		current.Status.HomeVolumeClaimName = update.HomeClaimName
		if update.HomeStorageCapacity != nil {
			current.Status.HomeStorageCapacity = update.HomeStorageCapacity
		}
	}

	if current.Status.RuntimeImage == "" {
		current.Status.RuntimeImage = update.Image
	}
	if update.Environments != nil {
		current.Status.Environments = *update.Environments
	}

	switch update.RuntimePod {
	case ClearRuntimePod:
		current.Status.RuntimePodName = ""
		current.Status.AllocatedResources = nil
		meta.RemoveStatusCondition(&current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionResourcesResizing)
	case BindRuntimePodIfAbsent:
		if current.Status.RuntimePodName == "" {
			current.Status.RuntimePodName = current.Name
		}
	case KeepRuntimePod:
	}

	update.ApplyResize(&current, generation)
	if update.Outdated != nil {
		outdated := update.Outdated.DeepCopy()
		outdated.ObservedGeneration = generation
		meta.SetStatusCondition(&current.Status.Conditions, *outdated)
	}

	if ready.Status == metav1.ConditionTrue || ready.Reason == ReasonSuspended {
		meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
			Type:               workspacesv1alpha1.WorkspaceConditionDegraded,
			Status:             metav1.ConditionFalse,
			ObservedGeneration: generation,
			Reason:             ready.Reason,
			Message:            ready.Message,
		})
	}

	if update.StorageReady != nil {
		storage := *update.StorageReady
		storage.ObservedGeneration = generation
		meta.SetStatusCondition(&current.Status.Conditions, storage)
	}

	meta.SetStatusCondition(&current.Status.Conditions, ready)

	return current.Status
}

// ApplyResize publishes only completed resize observations.
func (update WorkspaceStatusUpdate) ApplyResize(current *workspacesv1alpha1.Workspace, generation int64) {
	if observation := update.RuntimeResize; observation != nil {
		current.Status.AllocatedResources = observation.Allocated
		setOrRemoveWorkspaceCondition(&current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionResourcesResizing, observation.Condition, generation)
	}
	if observation := update.StorageResize; observation != nil {
		setOrRemoveWorkspaceCondition(&current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionStorageResizing, observation.Condition, generation)
	}
}

func setOrRemoveWorkspaceCondition(conditions *[]metav1.Condition, conditionType string, condition *metav1.Condition, generation int64) {
	if condition == nil {
		meta.RemoveStatusCondition(conditions, conditionType)
		return
	}

	updated := *condition
	updated.ObservedGeneration = generation
	meta.SetStatusCondition(conditions, updated)
}

// ImageChangePending reports whether the runtime uses an image other than the
// desired image of a blank Workspace.
func (resolved *RuntimePlan) ImageChangePending() bool {
	return resolved.DesiredImage != "" && resolved.DesiredImage != resolved.Image
}

// ImageDriftCondition reports drift that can be established before observing
// the runtime Pod. A nil result leaves any previous observation intact.
func (resolved *RuntimePlan) ImageDriftCondition() *metav1.Condition {
	if resolved == nil {
		return nil
	}

	condition := &metav1.Condition{
		Type:   workspacesv1alpha1.WorkspaceConditionOutdated,
		Status: metav1.ConditionTrue,
	}
	switch {
	case resolved.Outdated:
		condition.Reason = "EnvironmentAdvanced"
		condition.Message = "Workspace uses an older Environment revision or image"
	case resolved.ImageChangePending():
		condition.Reason = workspacesv1alpha1.WorkspaceReasonImageChangePending
		condition.Message = fmt.Sprintf("Workspace moves to image %s at its next start", resolved.DesiredImage)
	default:
		return nil
	}

	return condition
}

// RuntimeDriftCondition includes the manager comparison for a running Pod.
// A Workspace without a runtime only needs the image comparison.
func (resolved *RuntimePlan) RuntimeDriftCondition(managerChanged bool) *metav1.Condition {
	if resolved == nil {
		return nil
	}
	if image := resolved.ImageDriftCondition(); image != nil {
		return image
	}

	condition := &metav1.Condition{
		Type:    workspacesv1alpha1.WorkspaceConditionOutdated,
		Status:  metav1.ConditionFalse,
		Reason:  "Current",
		Message: "Workspace matches its source Environment revision",
	}
	if managerChanged {
		condition.Status = metav1.ConditionTrue
		condition.Reason = "ManagerConfigChanged"
		condition.Message = "Manager runtime defaults changed; updated settings apply at the next start"
	} else if resolved.Environment == "" {
		condition.Message = "Workspace uses its desired image"
	}

	return condition
}

// BoundHomeStatus records the verified Home pins and capacity. Runtime access
// stays withdrawn until the running branch verifies its credentials.
func (plan *RuntimePlan) BoundHomeStatus(ws *workspacesv1alpha1.Workspace, capacity *resource.Quantity, resize *metav1.Condition) WorkspaceStatusUpdate {
	return WorkspaceStatusUpdate{
		Image:               plan.Image,
		Environments:        new(plan.PinEnvironments(ws)),
		DataPlane:           WithdrawDataPlane(),
		DockerClaimName:     new(""),
		Outdated:            plan.ImageDriftCondition(),
		HomeClaimName:       plan.HomeClaimName,
		HomeStorageCapacity: capacity,
		StorageResize:       &ResizeObservation{Condition: resize},
		StorageReady:        StorageReadyCondition(metav1.ConditionTrue, workspacesv1alpha1.ReasonVolumeClaimBound, fmt.Sprintf("Workspace home PVC %s is bound", plan.HomeClaimName)),
	}
}
