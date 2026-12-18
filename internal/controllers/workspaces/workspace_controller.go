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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"k8s.io/utils/ptr"

	"github.com/samber/lo"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	resourcev1 "k8s.io/api/resource/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	rbacv1ac "k8s.io/client-go/applyconfigurations/rbac/v1"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/lifecycle"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/metrics"
	repositoryaccess "github.com/nekomeowww/rc/internal/repositoryaccess"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/internal/version"
	"github.com/nekomeowww/rc/internal/workspacemodel"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/configvalue"
	k8sconditions "github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/podresize"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	reasonWorktreeDeleting         = "WorktreeDeleting"
	defaultWorkspaceServiceAccount = "rc-workspace"
	workspaceAccessFieldOwner      = "rc-workspaces-controller"
	workspaceTopologyAnnotation    = "workspaces.rc.ayaka.io/topology"
	workspaceManagedByLabel        = "workspaces.rc.ayaka.io/workspace"
	workspaceRootMountPath         = "/workspace"
	workspaceDependencyRequeue     = 2 * time.Second
	workspaceFinalizer             = worktrees.WorkspaceCleanupFinalizer
	workspaceImageAnnotation       = "workspaces.rc.ayaka.io/runtime-image"
	workspaceRevisionAnnotation    = "workspaces.rc.ayaka.io/source-revision"
	// workspaceEnvironmentAnnotation records, on a home, the Home
	// environment it was created from.
	workspaceEnvironmentAnnotation = "workspaces.rc.ayaka.io/source-environment"
	// reasonHomeEnvironmentChanged reports a Home environment other than the
	// one the home was created from.
	reasonHomeEnvironmentChanged = "HomeEnvironmentChanged"
	// workspaceWriteWorktreesAnnotation lists the Worktrees a runtime Pod
	// writes; Pods created before the hold set list legacy Lease names under
	// legacyWorkspaceWriteClaimsAnnotation instead.
	workspaceWriteWorktreesAnnotation    = "workspaces.rc.ayaka.io/write-worktrees"
	legacyWorkspaceWriteClaimsAnnotation = "workspaces.rc.ayaka.io/write-claims"
	workspaceRuntimePolicyAnnotation     = "workspaces.rc.ayaka.io/runtime-policy"
	workspaceRuntimePolicyVersion        = "platform-v3"
	repositoryRootMountPath              = "/repository"
	runtimeContainerName                 = "rc-kube"
	persistentVolumeClaimKind            = "PersistentVolumeClaim"
	reasonTargetNotReady                 = "TargetNotReady"
	reasonStarting                       = "Starting"
	reasonNotReady                       = "NotReady"
	reasonInitializationFailed           = "InitializationFailed"
	reasonUnmounting                     = "Unmounting"
	reasonSuspended                      = "Suspended"
	agentTypeCodex                       = "codex"
	defaultCredentialName                = "default"
	verbCreate                           = "create"
	verbDelete                           = "delete"
	verbGet                              = "get"
	verbList                             = "list"
	verbPatch                            = "patch"
	verbUpdate                           = "update"
	verbWatch                            = "watch"
)

type resolvedWorkspace struct {
	runtime rcplatform.Runtime
	// image is the image of the current or next runtime Pod. It is
	// status.runtimeImage once that is recorded, so an image change does not
	// change the topology hash of a running Pod.
	image string
	// desiredImage is the image that a blank Workspace asks for now: its
	// spec.image or the controller's base image. A Workspace moves to it only
	// when it has no runtime Pod. It is empty for an Environment clone.
	desiredImage string
	// environment is the Home WorkspaceEnvironment the Workspace clones, and
	// empty for a blank Workspace.
	environment string
	// materialization is how the home received the Home environment.
	materialization workspacesv1alpha1.EnvironmentMaterialization
	// environments are the WorkspaceEnvironments of spec.environments, and
	// prefixes the Prefix ones with their pins, in spec order.
	environments []workspacesv1alpha1.WorkspaceEnvironment
	prefixes     []prefixEnvironment
	// activationFile is the runtime activation file that rc-kube reads,
	// and empty for a Workspace without environments.
	activationFile        string
	revision              int64
	storage               workspacesv1alpha1.PersistentStorageSpec
	sourceClaimName       string
	sourceEnvironment     *workspacesv1alpha1.WorkspaceEnvironment
	homeClaimName         string
	homeClaimMissing      bool
	homeClaimUnbound      bool
	homeVolume            homeVolumeInput
	homeBlockVolume       bool
	homeReadWriteOncePod  bool
	restoreArchive        *storagearchive.RestorePlan
	storageArchiveStatus  *workspacesv1alpha1.WorkspaceStorageArchiveStatus
	volumeMounts          []corev1.VolumeMount
	volumes               []corev1.Volume
	hotMounts             []hotWorktreeMount
	staticWorktreeMounts  []workspacesv1alpha1.WorkspaceMount
	outdated              bool
	managerConfigOutdated bool
	runtimeConfigHash     string
	rolloutDecisions      map[string]string
	serviceAccount        string
	automountSAToken      bool
	writeClaims           []workspaceWriteClaim
	worktreeMounts        []*repositoriesv1alpha1.Worktree
	initializers          []workspaceInitializer
	beforeStop            []lifecycle.Action
	services              []processruntime.Service
	serviceEnvironment    []corev1.EnvVar
	credentialMounts      []corev1.VolumeMount
	credentialEnvironment []corev1.EnvVar
	homeHostPath          string
	podLevelResources     bool
	// lxcfsDir is the controller LXCFS directory for a Linux runtime, and
	// empty for other operating systems or when LXCFS is disabled.
	lxcfsDir string
	// rcKubeImage provides the rc-kube that a Linux runtime runs, and is
	// empty for other operating systems.
	rcKubeImage string
	// gpuResources names the extended resources that spec.gpu requests.
	gpuResources GPUResourceNames
	// runtimeDef holds the Layer 1 RuntimeDefinition plan (capabilities,
	// merged placement, HostUsers, LXCFS, Docker flags).
	runtimeDef        plannedRuntimeDefinition
	runtimeDefPlanned bool
	// gpuPlan holds the Layer 1 GPU/DRA plan (extended resources or DRA claims).
	gpuPlan plannedWorkspaceGPU
	// envToolsImage provides the overlay tools of replayed environments on
	// Linux, and is empty for other operating systems.
	envToolsImage string
	// needyImage is set when the runtime runs a needy executor.
	needyImage string
	// dataPlane configures the E2B envd Data Plane on the runtime Pod.
	dataPlane       *rcplatform.WorkspaceDataPlanePodConfig
	dataPlaneStatus *workspacesv1alpha1.WorkspaceDataPlaneStatus
	// docker configures the DinD Native Sidecar when spec.docker.enabled is true.
	docker          *rcplatform.WorkspaceDockerPodConfig
	dockerClaimName string
	// storageReady is published as StorageReady once home storage has been
	// evaluated in this pass; nil leaves the previous condition unchanged.
	storageReady             *metav1.Condition
	homeStorageCapacity      *resource.Quantity
	storageResizing          *metav1.Condition
	storageResizingEvaluated bool
	allocatedResources       *corev1.ResourceRequirements
	resourcesResizing        *metav1.Condition
	resourcesResizingChecked bool
	mgrCfg                   reconciledManagerConfig
	mgrCfgPinned             bool
	observedGeneration       int64
}

func (resolved *resolvedWorkspace) setStorage(status metav1.ConditionStatus, reason, message string) {
	resolved.storageReady = storageReadyCondition(status, reason, message)
}

// storageReadyCondition is the StorageReady condition shared by Workspace and
// WorkspaceEnvironment; callers stamp ObservedGeneration when writing it.
func storageReadyCondition(status metav1.ConditionStatus, reason, message string) *metav1.Condition {
	return &metav1.Condition{Type: workspacesv1alpha1.ConditionStorageReady, Status: status, Reason: reason, Message: message}
}

type workspaceInitializer struct {
	name   string
	image  string
	action lifecycle.Action
}

// workspaceWriteClaim names a Worktree that the runtime mounts writable.
type workspaceWriteClaim struct {
	worktree string
}

type hotWorktreeMount struct {
	name      string
	worktree  string
	path      string
	claimName string
	subPath   string
	readOnly  bool
}

// WorkspaceReconciler reconciles persistent Workspace storage and runtime Pods.
type WorkspaceReconciler struct {
	client.Client

	// APIReader is required. It bypasses the informer cache; SetupWithManager
	// sets it from the manager.
	APIReader           client.Reader
	Scheme              *runtime.Scheme
	RunnerImage         string
	WindowsRunnerImage  string
	DarwinRunnerImage   string
	DarwinWorkspaceRoot string
	// LXCFSDir is the host directory where LXCFS serves its files. When set,
	// Linux runtime Pods bind-mount the LXCFS /proc and /sys views. Empty
	// disables LXCFS.
	LXCFSDir string
	// PodLevelResources places Linux Workspace CPU and memory requests/limits
	// on pod.Spec.Resources (KEP-2837) so runtime and DinD sidecar containers
	// share one elastic cgroup pool.
	PodLevelResources bool
	// RCKubeImage provides the rc-kube and tini that Linux runtime Pods run.
	// Empty selects the official image of the controller version.
	RCKubeImage string
	// EnvToolsImage provides the overlay tools that a Linux runtime uses to
	// replay a Prefix environment. Empty selects the official image of the
	// controller version.
	EnvToolsImage string
	// NeedyImage provides the needy that a needy executor Workspace runs.
	// Empty refuses spec.needy.
	NeedyImage string
	// GPUResources names the extended resources that spec.gpu requests.
	// SetupWithManager defaults it to DefaultGPUResourceNames.
	GPUResources GPUResourceNames
	// DataPlaneGatewaySPIFFEID is the SPIFFE ID of the Data Plane Gateway
	// authorized to connect to Workspace Data Plane Pods over csi.spiffe.io mTLS.
	DataPlaneGatewaySPIFFEID string
	// DataPlaneSPIFFESocketDir overrides the SPIFFE volume mount path inside
	// Workspace Pods (defaults to /spiffe-workload-api).
	DataPlaneSPIFFESocketDir string
	// DataPlanePodCertificateSigner, when non-empty, delivers SPIFFE credentials
	// via Kubernetes PodCertificateRequest and ClusterTrustBundle projected
	// volumes instead of the csi.spiffe.io CSI driver.
	DataPlanePodCertificateSigner string
	// Docker holds the cluster-level settings for Workspaces that enable
	// spec.docker. Empty disables Docker Workspaces.
	Docker DockerConfig
	// StorageArchive holds cluster-level defaults for S3 kopia archiving.
	StorageArchive storagearchive.Config
	// StorageArchiveClient mints scoped STS credentials and cleans up S3
	// prefixes on Workspace deletion.
	StorageArchiveClient storagearchive.Client
	// Metrics records OpenTelemetry Workspace lifecycle metrics when non-nil.
	Metrics *metrics.WorkspaceMetrics
	// Clock supplies the current time for status timestamps and transition
	// metrics; defaults to clock.RealClock{}.
	Clock clock.PassiveClock
	// Config supplies hot-reloaded cluster-level defaults when non-nil.
	Config *managerconfig.Store
	// RolloutMetrics records progressive rollout evaluations when non-nil.
	RolloutMetrics *managerconfig.RolloutMetrics
	// ConfigReloadEvents wakes the reconciler to re-evaluate Outdated when
	// hot-reloaded runtime defaults change.
	ConfigReloadEvents <-chan event.GenericEvent

	// admissionRetries backs off creates the API server rejected; see
	// admission_rejection.go. The zero value is ready to use.
	admissionRetries admissionRetries
	hotMountRetries  hotMountBackoff
	metricsTracker   workspaceMetricsTracker
}

// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces/finalizers,verbs=update
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaceenvironments;workspaceexecs,verbs=get;list;watch
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositories,verbs=get;list;watch
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=worktrees,verbs=get;list;watch;patch
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims;pods;serviceaccounts;configmaps;secrets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=pods/exec;pods/log;pods/portforward,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=pods/resize,verbs=update;patch
// +kubebuilder:rbac:groups="",resources=events,verbs=get;list;watch
// +kubebuilder:rbac:groups=storage.k8s.io,resources=storageclasses,verbs=get;list;watch
// +kubebuilder:rbac:groups=resource.k8s.io,resources=resourceclaimtemplates,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=roles;rolebindings,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=coordination.k8s.io,resources=leases,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaceexecs/status,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=configs.rc.ayaka.io,resources=runtimedefinitions,verbs=get;list;watch
// +kubebuilder:rbac:groups=resource.k8s.io,resources=resourceclaimtemplates,verbs=get;list;watch;create;update;patch;delete

func (r *WorkspaceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return r.newRunner().Reconcile(ctx, req)
}

// SetupWithManager sets up the controller with the Manager.
func (r *WorkspaceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.APIReader = mgr.GetAPIReader()
	if r.RunnerImage == "" {
		return stderrors.New("workspace runner image must not be empty")
	}

	if r.DarwinWorkspaceRoot != "" && !path.IsAbs(r.DarwinWorkspaceRoot) {
		return stderrors.New("darwin Workspace root must be absolute")
	}

	if r.LXCFSDir != "" && !path.IsAbs(r.LXCFSDir) {
		return stderrors.New("LXCFS directory must be absolute")
	}

	if r.GPUResources == (GPUResourceNames{}) {
		r.GPUResources = DefaultGPUResourceNames()
	}

	err := r.GPUResources.Validate()
	if err != nil {
		return err
	}

	ctrlBuilder := ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.Workspace{}).
		Owns(&corev1.PersistentVolumeClaim{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.ConfigMap{}).
		Owns(&batchv1.Job{}).
		Watches(&workspacesv1alpha1.WorkspaceExec{}, handler.EnqueueRequestsFromMapFunc(workspaceForProcess)).
		Watches(&workspacesv1alpha1.WorkspaceEnvironment{}, handler.EnqueueRequestsFromMapFunc(r.workspacesForEnvironment)).
		Watches(&repositoriesv1alpha1.Worktree{}, handler.EnqueueRequestsFromMapFunc(r.workspacesForWorktree)).
		Watches(
			&configsv1alpha1.RuntimeDefinition{},
			runtimeDefinitionWatchHandler(r.workspacesForRuntimeDefinition),
			builder.WithPredicates(predicate.GenerationChangedPredicate{}),
		)
	if reconcilex.HasGVK(mgr, resourcev1.SchemeGroupVersion.WithKind("ResourceClaimTemplate")) {
		ctrlBuilder = ctrlBuilder.Owns(&resourcev1.ResourceClaimTemplate{})
	}
	if r.ConfigReloadEvents != nil {
		ctrlBuilder = ctrlBuilder.WatchesRawSource(source.Channel(r.ConfigReloadEvents, &handler.EnqueueRequestForObject{}))
	}

	return ctrlBuilder.
		Named("workspaces-workspace").
		Complete(r)
}

func (r *WorkspaceReconciler) newRunner() *reconcilex.Runner[*workspacesv1alpha1.Workspace] {
	return reconcilex.NewRunner(
		"workspaces-workspace",
		r.kube(),
		func() *workspacesv1alpha1.Workspace {
			return new(workspacesv1alpha1.Workspace)
		},
		reconcilex.WithFinalizer(workspaceFinalizer, r.finalizeWorkspace),
		reconcilex.WithRunnerOptimisticLock[*workspacesv1alpha1.Workspace](),
		reconcilex.WithClock[*workspacesv1alpha1.Workspace](reconcilerClock{
			get: func() clock.PassiveClock {
				return r.Clock
			},
		}),
		reconcilex.WithSteps(
			reconcilex.StepFunc("reconcile-workspace", r.reconcileWorkspace),
		),
	)
}

func (r *WorkspaceReconciler) reconcileWorkspace(
	ctx context.Context,
	scope *reconcilex.Scope[*workspacesv1alpha1.Workspace],
) error {
	workspace := scope.Object()
	observedGeneration := scope.Generation()
	mgrCfg := r.resolveManagerConfig(ctx, workspace)

	// Release claims before dependency checks. A missing dependency must not keep
	// a reservation after the runtime Pod is gone. The API reader verifies absence.
	err := r.releaseClaims(ctx, workspace, mgrCfg.runnerImage)
	if err != nil {
		return err
	}

	err = r.reconcileRuntimeRecovery(ctx, workspace, observedGeneration, mgrCfg.runnerImage)
	if err != nil {
		return err
	}

	resolved, homeClaimName, home, err := r.planWorkspaceRuntime(ctx, workspace, observedGeneration, mgrCfg)
	if err != nil {
		return err
	}

	err = r.reconcileHomeStorage(ctx, workspace, resolved, homeClaimName, home)
	if err != nil {
		return err
	}

	active, err := r.reconcileDependenciesAndSuspend(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	err = r.reconcileRuntimePrerequisites(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	pod := new(corev1.Pod)

	err = r.APIReader.Get(ctx, workspaceRuntimePodKey(workspace), pod)
	if err != nil {
		if errors.IsNotFound(err) {
			return r.reconcileRuntimePodCreate(ctx, workspace, resolved)
		}

		return fmt.Errorf("get Workspace runtime Pod: %w", err)
	}

	return r.reconcileRuntimePodRunning(ctx, workspace, resolved, pod, active)
}

func (r *WorkspaceReconciler) planWorkspaceRuntime(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	observedGeneration int64,
	mgrCfg reconciledManagerConfig,
) (*resolvedWorkspace, string, *corev1.PersistentVolumeClaim, error) {
	key := client.ObjectKeyFromObject(workspace)

	resolved, err := r.resolveWorkspaceBase(ctx, workspace, mgrCfg)
	if rej, ok := asPlanRejection(err); ok {
		return nil, "", nil, r.publishPlanRejection(ctx, key, observedGeneration, nil, rej)
	}

	if err != nil {
		return nil, "", nil, err
	}

	resolved.observedGeneration = observedGeneration
	resolved.mgrCfg = mgrCfg
	resolved.mgrCfgPinned = true
	resolved.runtimeConfigHash = mgrCfg.runtimeConfigHash
	resolved.rolloutDecisions = mgrCfg.rolloutDecisions
	resolved.homeVolume.Requested = requestedHomeMode(workspace.Spec.Storage, mgrCfg)
	if resolved.environment != "" && !resolved.homeVolume.Requested.IsExplicit() {
		resolved.homeVolume.Requested = configvalue.FromPtr(resolved.storage.VolumeMode, configvalue.SourceExplicit).Or(resolved.homeVolume.Requested)
	}

	var (
		homeClaimName string
		home          *corev1.PersistentVolumeClaim
	)

	if resolved.runtime.OS() != rcplatform.Darwin {
		var resolveErr error

		homeClaimName, home, resolveErr = volumeclaim.Resolve(ctx, r.APIReader, workspace, volumeclaim.WorkspaceHome, 0, workspace.Status.HomeVolumeClaimName)
		if resolveErr != nil {
			if volumeclaim.IsConflict(resolveErr) {
				resolved.setStorage(metav1.ConditionFalse, workspacesv1alpha1.ReasonVolumeClaimConflict, resolveErr.Error())
				return nil, "", nil, r.setNotReadyAndDone(ctx, key, resolved, workspacesv1alpha1.ReasonVolumeClaimConflict, resolveErr.Error())
			}

			return nil, "", nil, fmt.Errorf("get Workspace home PersistentVolumeClaim: %w", resolveErr)
		}

		if home != nil {
			resolved.homeVolume.Existing = configvalue.Of(ptr.Deref(home.Spec.VolumeMode, corev1.PersistentVolumeFilesystem), configvalue.SourceObserved)
		}
	}

	// Only a new clone needs its source. A recorded missing Home must
	// reach the lost-volume or archived-volume handling below.
	if home == nil && resolved.sourceClaimName != "" && needsHomeProvisioning(workspace) {
		mode, err := cloneSourceMode(ctx, r.APIReader, resolved.sourceEnvironment, resolved.sourceClaimName)
		if rej, ok := asPlanRejection(err); ok {
			return nil, "", nil, r.publishPlanRejection(ctx, key, observedGeneration, resolved, rej)
		}
		if err != nil {
			return nil, "", nil, err
		}

		resolved.homeVolume.CloneFrom = mode
	}

	// Plan RuntimeClass capabilities and placement before claiming a WarmPool
	// Pod or creating the home PVC so incompatible requests fail fast with no
	// side effects. Existing home PVCs validate against their actual volumeMode
	// rather than hot-reloaded defaults for newly created homes.
	runtimeDefs, err := listRuntimeDefinitions(ctx, r.Client)
	if err != nil {
		return nil, "", nil, err
	}

	rtPlan, rej := planRuntimeDefinition(workspaceRuntimeDefinitionInput(workspace, resolved, mgrCfg.docker, runtimeDefs), mgrCfg)
	if rej != nil {
		return nil, "", nil, r.publishPlanRejection(ctx, key, observedGeneration, resolved, rej)
	}

	resolved.storage.VolumeMode = new(rtPlan.HomeVolume.Effective)
	if resolved.storage.StorageClassName == "" {
		resolved.storage.StorageClassName = mgrCfg.defaultHomeStorageClass
	}

	resolved.runtimeDef = *rtPlan
	resolved.runtimeDefPlanned = true

	if !rtPlan.UseLXCFS {
		resolved.lxcfsDir = ""
	}

	if resolved.runtime.OS() == corev1.Linux {
		mergedRuntime, resolveErr := rcplatform.Resolve(rcplatform.Target{
			OS:        resolved.runtime.OS(),
			Placement: rtPlan.Placement,
		})
		if resolveErr != nil {
			return nil, "", nil, fmt.Errorf("resolve runtime placement: %w", resolveErr)
		}

		resolved.runtime = mergedRuntime
	}

	gpuPlan, gpuRej := planWorkspaceGPU(workspace, mgrCfg)
	if gpuRej != nil {
		return nil, "", nil, r.publishPlanRejection(ctx, key, observedGeneration, resolved, gpuRej)
	}

	resolved.gpuPlan = gpuPlan

	err = r.moveToDesiredImage(ctx, workspace, resolved)
	if err != nil {
		return nil, "", nil, err
	}

	claimed, claimErr := r.tryClaimWarmPoolPod(ctx, workspace, resolved)
	if claimErr != nil {
		return nil, "", nil, claimErr
	}

	if claimed {
		return nil, "", nil, reconcilex.NextLoop()
	}

	return resolved, homeClaimName, home, nil
}

func homeRecoverableFromArchive(workspace *workspacesv1alpha1.Workspace) bool {
	return storagearchive.IsArchived(workspace) || (storagearchive.IsRestoring(workspace) && workspace.Status.StorageArchive.SnapshotID != "")
}

func needsHomeProvisioning(workspace *workspacesv1alpha1.Workspace) bool {
	if homeRecoverableFromArchive(workspace) {
		return workspace.Spec.DesiredState != workspacesv1alpha1.WorkspaceDesiredStateSuspended
	}

	return workspace.Status.HomeVolumeClaimName == ""
}

func (r *WorkspaceReconciler) reconcileHomeStorage(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	homeClaimName string,
	home *corev1.PersistentVolumeClaim,
) error {
	if resolved.runtime.OS() == rcplatform.Darwin {
		return nil
	}

	key := client.ObjectKeyFromObject(workspace)
	resolved.homeClaimName = homeClaimName

	if home == nil {
		if needsHomeProvisioning(workspace) {
			return r.createHomeStorageClaim(ctx, workspace, resolved)
		}
		if homeRecoverableFromArchive(workspace) {
			// Home PVC was intentionally deleted after verified S3 archiving,
			// or an incomplete restore PVC disappeared while a durable S3
			// snapshot is still available to revert to Archived.
			resolved.homeClaimMissing = true
			resolved.setStorage(metav1.ConditionTrue, "Archived", "Workspace home volume is archived in S3")

			return nil
		}

		// A recorded home is durable creation evidence. Recreating it would
		// silently replace home state and transcripts with an empty or newer clone.
		message := fmt.Sprintf("Workspace home PVC %s is missing; restore it or recreate the Workspace", homeClaimName)
		resolved.setStorage(metav1.ConditionFalse, workspacesv1alpha1.ReasonVolumeClaimLost, message)

		return r.setNotReadyAndDone(ctx, key, resolved, workspacesv1alpha1.ReasonVolumeClaimLost, message)
	}

	resolved.homeClaimUnbound = home.Status.Phase != corev1.ClaimBound
	resolved.homeBlockVolume = resolved.runtimeDef.HomeVolume.Effective == corev1.PersistentVolumeBlock
	resolved.homeReadWriteOncePod = slices.Contains(home.Spec.AccessModes, corev1.ReadWriteOncePod)

	// A home holds the Home environment it was created from, so another
	// Home environment cannot take it over.
	if rej, ok := asPlanRejection(planHomeEnvironmentMatch(home, resolved)); ok {
		return r.publishPlanRejection(ctx, key, resolved.observedGeneration, nil, rej)
	}

	hydrateHomeCreationEvidence(workspace, resolved, home)

	if home.Status.Phase != corev1.ClaimBound {
		return r.reconcileUnboundHomeStorage(ctx, workspace, resolved, home)
	}

	resolved.setStorage(metav1.ConditionTrue, workspacesv1alpha1.ReasonVolumeClaimBound, fmt.Sprintf("Workspace home PVC %s is bound", home.Name))

	capacity, resizeCond, resizeErr := reconcilePersistentVolumeClaimSize(ctx, r.Client, home, resolved.storage.Size)
	if resizeErr != nil {
		return resizeErr
	}

	resolved.homeStorageCapacity = capacity
	resolved.storageResizing = resizeCond
	resolved.storageResizingEvaluated = true

	return nil
}

func (r *WorkspaceReconciler) createHomeStorageClaim(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) error {
	log := logf.FromContext(ctx)
	key := client.ObjectKeyFromObject(workspace)

	retryKey := admissionRetryKey(workspace, admissionObjectHome)
	if retryAfter, pending := r.admissionRetries.pending(retryKey); pending {
		return reconcilex.RequeueAfter(retryAfter)
	}

	resolved.setStorage(metav1.ConditionFalse, "Provisioning", "Workspace home volume is provisioning")

	home := workspaceHomeVolumeClaim(workspace, resolved)

	err := controllerutil.SetControllerReference(workspace, home, r.Scheme)
	if err != nil {
		return fmt.Errorf("set Workspace owner on home PersistentVolumeClaim: %w", err)
	}

	err = r.Create(ctx, home)
	if err != nil {
		if !admissionRejected(err) {
			return fmt.Errorf("create Workspace home PersistentVolumeClaim: %w", err)
		}

		message := admissionRejectionMessage("Workspace home PersistentVolumeClaim", err)
		log.Info("API server rejected Workspace home PersistentVolumeClaim", "name", home.Name, "message", err.Error())
		resolved.setStorage(metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, message)
		// A recorded home name is creation evidence; a missing recorded
		// home is reported as lost. Record it only once the PVC exists.
		resolved.homeClaimName = ""

		return r.setNotReadyAndRequeue(ctx, key, resolved, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, message, r.admissionRetries.record(retryKey))
	}

	r.admissionRetries.clear(retryKey)
	log.Info("Created Workspace home PersistentVolumeClaim", "name", home.Name)

	err = r.reportHomeProvisioning(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	return reconcilex.Done()
}

func (r *WorkspaceReconciler) reconcileUnboundHomeStorage(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	home *corev1.PersistentVolumeClaim,
) error {
	key := client.ObjectKeyFromObject(workspace)

	failureReason, failureMessage, failureErr := persistentVolumeClaimFailure(ctx, r.Client, home)
	if failureErr != nil {
		return failureErr
	}

	if failureReason != "" {
		resolved.setStorage(metav1.ConditionFalse, failureReason, failureMessage)
		return r.setNotReadyAndDone(ctx, key, resolved, failureReason, failureMessage)
	}

	waitForConsumer, err := bindsOnFirstConsumer(ctx, r.Client, home)
	if err != nil {
		return err
	}

	if waitForConsumer {
		// WaitForFirstConsumer StorageClasses (such as TopoLVM or local-path)
		// bind only once a Pod mounts the claim; proceed so the runtime Pod
		// can be created and trigger binding.
		resolved.setStorage(metav1.ConditionFalse, "WaitingForFirstConsumer", fmt.Sprintf("Workspace home PVC %s is waiting for a consumer Pod to bind", home.Name))
		return nil
	}

	resolved.setStorage(metav1.ConditionFalse, "Provisioning", "Workspace home volume is provisioning")

	err = r.reportHomeProvisioning(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	return reconcilex.Done()
}

// hydrateHomeCreationEvidence recovers image and revision creation evidence
// from the home PVC annotations when status has not recorded them yet,
// including a home cloned before status.environments existed.
func hydrateHomeCreationEvidence(
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	home *corev1.PersistentVolumeClaim,
) {
	unpinned := resolved.environment != "" && !lo.ContainsBy(workspace.Status.Environments, func(pinned workspacesv1alpha1.PinnedEnvironment) bool {
		return pinned.Name == resolved.environment
	})
	if (workspace.Status.RuntimeImage != "" && !unpinned) || home.Annotations[workspaceImageAnnotation] == "" {
		return
	}

	resolved.image = home.Annotations[workspaceImageAnnotation]

	revision, parseErr := strconv.ParseInt(home.Annotations[workspaceRevisionAnnotation], 10, 64)
	if parseErr == nil {
		resolved.revision = revision
	}

	if resolved.environment == "" {
		return
	}

	resolved.materialization = workspacesv1alpha1.EnvironmentMaterializationClone
	if home.Spec.DataSource == nil {
		resolved.materialization = workspacesv1alpha1.EnvironmentMaterializationImage
	}

	environment, _ := lo.Find(resolved.environments, func(environment workspacesv1alpha1.WorkspaceEnvironment) bool {
		return environment.Name == resolved.environment
	})
	current, _ := environmentRevision(&environment, environment.Status.CurrentRevision)
	resolved.outdated = resolved.revision != current.Revision || resolved.image != homeImage(&environment, current, resolved.runtime.OS())
}

func (r *WorkspaceReconciler) reconcileDependenciesAndSuspend(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) (bool, error) {
	key := client.ObjectKeyFromObject(workspace)

	resolved, err := r.resolveWorkspaceDependencies(ctx, workspace, resolved)
	if rej, ok := asPlanRejection(err); ok {
		// Closing storage admission must not prevent its current consumer from stopping.
		if rej.Reason == reasonWorktreeDeleting && workspace.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended {
			active, _, _, procErr := workspaceProcessState(ctx, r.Client, workspace)
			if procErr != nil {
				return false, procErr
			}

			result, suspendErr := r.suspendWorkspace(ctx, workspace, resolved, active)

			return false, controlErrorFromResult(result, suspendErr)
		}

		return false, r.publishPlanRejection(ctx, key, resolved.observedGeneration, resolved, rej)
	}

	if err != nil {
		return false, err
	}

	// The cache is enough here: execution admission and pod-loss handling fence
	// a process created after this snapshot.
	active, _, _, err := workspaceProcessState(ctx, r.Client, workspace)
	if err != nil {
		return false, err
	}

	if planDesiredState(workspace.Spec) == workspacesv1alpha1.WorkspaceDesiredStateSuspended {
		result, suspendErr := r.suspendWorkspace(ctx, workspace, resolved, active)
		return false, controlErrorFromResult(result, suspendErr)
	}

	return active, nil
}

func (r *WorkspaceReconciler) reconcileRuntimePrerequisites(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) error {
	key := client.ObjectKeyFromObject(workspace)

	// The CRD rejects reserved keys; this also covers an older CRD and the label
	// and annotation syntax the CRD does not check.
	if reason, message := validateWorkspacePodMetadata(workspace.Spec.PodMetadata); reason != "" {
		return r.setNotReadyAndDone(ctx, key, resolved, reason, message)
	}

	if resolved.automountSAToken && resolved.serviceAccount == defaultWorkspaceServiceAccount {
		err := ensureWorkspaceAccess(ctx, r.Client, workspace.Namespace)
		if err != nil {
			return err
		}
	}

	dpPodCfg, dpStatus, dpReason, dpMessage, err := r.reconcileDataPlane(ctx, workspace, resolved.mgrCfg)
	if err != nil {
		return err
	}

	if dpReason != "" {
		return r.setNotReadyAndRequeue(ctx, key, resolved, dpReason, dpMessage, workspaceDependencyRequeue)
	}

	resolved.dataPlane = dpPodCfg
	resolved.dataPlaneStatus = dpStatus

	dockerReason, dockerMessage, err := r.reconcileWorkspaceDocker(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	if dockerReason != "" {
		if dockerReason == reasonDockerVolumeProvisioning {
			return r.setNotReadyAndRequeue(ctx, key, resolved, dockerReason, dockerMessage, workspaceDependencyRequeue)
		}

		return r.setNotReadyAndDone(ctx, key, resolved, dockerReason, dockerMessage)
	}

	draRej, err := r.reconcileWorkspaceDRA(ctx, workspace, resolved.gpuPlan)
	if err != nil {
		return err
	}

	if draRej != nil {
		return r.publishPlanRejection(ctx, key, resolved.observedGeneration, resolved, draRej)
	}

	return nil
}

func (r *WorkspaceReconciler) reconcileRuntimePodCreate(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) error {
	log := logf.FromContext(ctx)
	key := client.ObjectKeyFromObject(workspace)

	// A runtime that was Ready vanished without the controller deleting it.
	// Publish the loss once; the next pass creates the replacement.
	if meta.IsStatusConditionTrue(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady) && workspace.Status.RuntimePodName != "" {
		message := fmt.Sprintf("Workspace runtime Pod %s is missing; creating a replacement", workspace.Status.RuntimePodName)
		return r.setNotReadyAndRequeue(ctx, key, resolved, workspacesv1alpha1.WorkspaceReasonRuntimeMissing, message, workspaceDependencyRequeue)
	}

	removed, err := r.removeHotMounts(ctx, workspace, resolved.mgrCfg.runnerImage)
	if err != nil {
		return err
	}

	if !removed {
		return r.setNotReadyAndRequeue(ctx, key, resolved, "Unmounting", "Previous Workspace Worktree mounts are stopping", workspaceDependencyRequeue)
	}

	// The Pod can disappear after the initial cleanup check. Release its old
	// claims before acquiring the current mounts for a replacement Pod.
	err = r.releaseClaims(ctx, workspace, resolved.mgrCfg.runnerImage)
	if err != nil {
		return err
	}

	// The API server refused the last create for this generation. Wait out
	// the backoff before taking holders again; Ready already explains why.
	retryKey := admissionRetryKey(workspace, admissionObjectRuntimePod)
	if retryAfter, pending := r.admissionRetries.pending(retryKey); pending {
		return reconcilex.RequeueAfter(retryAfter)
	}

	// The environments' volumes and the activation are in place before
	// the runtime Pod that mounts them.
	reason, message, err := r.materializeEnvironments(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	if reason != "" {
		return r.setNotReadyAndRequeue(ctx, key, resolved, reason, message, workspaceDependencyRequeue)
	}

	err = r.reconcileArchiveWakeAndRestore(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	err = r.admitWorkspaceMountClaims(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	pod, err := workspaceRuntimePod(workspace, resolved)
	if err != nil {
		return err
	}

	storagearchive.InjectRestoreInitContainer(pod, resolved.restoreArchive)

	err = controllerutil.SetControllerReference(workspace, pod, r.Scheme)
	if err != nil {
		return fmt.Errorf("set Workspace owner on runtime Pod: %w", err)
	}

	err = r.Create(ctx, pod)
	if err != nil {
		if !admissionRejected(err) {
			return fmt.Errorf("create Workspace runtime Pod: %w", err)
		}

		message := admissionRejectionMessage("Workspace runtime Pod", err)
		log.Info("API server rejected Workspace runtime Pod", "name", pod.Name, "message", err.Error())
		// Nothing was created from the holders admitted above. Release them
		// so a rejected Workspace does not block other writers or Repository
		// updates while it waits for the cause to clear.
		releaseErr := r.releaseClaims(ctx, workspace, resolved.mgrCfg.runnerImage)
		if releaseErr != nil {
			return releaseErr
		}

		return r.setNotReadyAndRequeue(ctx, key, resolved, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, message, r.admissionRetries.record(retryKey))
	}

	r.admissionRetries.clear(retryKey)
	log.Info("Created Workspace runtime Pod", "name", pod.Name)

	return r.setNotReadyAndDone(ctx, key, resolved, reasonStarting, "Workspace runtime Pod is starting")
}

func (r *WorkspaceReconciler) reconcileArchiveWakeAndRestore(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) error {
	key := client.ObjectKeyFromObject(workspace)

	removedHold, err := r.deleteArchiveHoldPod(ctx, workspace)
	if err != nil {
		return err
	}

	if !removedHold && (!resolved.homeBlockVolume || resolved.homeReadWriteOncePod) {
		return r.setNotReadyAndRequeue(ctx, key, resolved, reasonProvisioning, "Stopping warm-suspend hold Pod before wake", workspaceDependencyRequeue)
	}

	if storagearchive.Enabled(workspace) {
		removedJob, err := r.deleteArchivePushJob(ctx, workspace)
		if err != nil {
			return err
		}

		if !removedJob {
			return r.setNotReadyAndRequeue(ctx, key, resolved, reasonProvisioning, "Cancelling in-flight archive Job before wake", workspaceDependencyRequeue)
		}
	}

	result, handled, err := r.reconcileArchiveRestoreJob(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	if handled {
		return controlErrorFromResult(result, nil)
	}

	return r.prepareArchiveRestore(ctx, workspace, resolved)
}

func (r *WorkspaceReconciler) admitWorkspaceMountClaims(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) error {
	key := client.ObjectKeyFromObject(workspace)

	reason, message, err := r.admitWorktreeMounts(ctx, workspace, resolved.worktreeMounts, worktreeModes(resolved))
	if err != nil {
		return err
	}

	if reason != "" {
		// A writer conflict must not keep partial holders that block others;
		// nothing was created from them.
		if reason == reasonWorktreeInUse {
			releaseErr := r.releaseWorktreeMounts(ctx, workspace, nil)
			if releaseErr != nil {
				return releaseErr
			}
		}

		return r.setNotReadyAndRequeue(ctx, key, resolved, reason, message, workspaceDependencyRequeue)
	}

	gate := repositoryaccess.Gate{Client: r.Client, Reader: r.APIReader}
	holder := repositoryaccess.Holder(repositoryaccess.KindWorkspace, workspace, repositoryaccess.Mount)

	for _, mount := range workspace.Spec.Mounts {
		if mount.RepositoryRef == nil {
			continue
		}

		repository := new(repositoriesv1alpha1.Repository)

		err := r.Get(ctx, client.ObjectKey{Namespace: workspace.Namespace, Name: mount.RepositoryRef.Name}, repository)
		if err != nil {
			return fmt.Errorf("get: %w", err)
		}

		admission, err := gate.Acquire(ctx, repository, holder, true)
		if err != nil {
			return err
		}

		if admission != repositoryaccess.Admitted {
			releaseErr := r.releaseWorktreeMounts(ctx, workspace, nil)
			if releaseErr != nil {
				return releaseErr
			}

			releaseErr = r.releaseRepositoryMounts(ctx, workspace)
			if releaseErr != nil {
				return releaseErr
			}

			return r.setNotReadyAndRequeue(ctx, key, resolved, "RepositoryNotReady", "Repository is busy or not ready for mounting", workspaceDependencyRequeue)
		}
	}

	return nil
}

func (r *WorkspaceReconciler) reconcileRuntimePodRunning(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	pod *corev1.Pod,
	active bool,
) error {
	key := client.ObjectKeyFromObject(workspace)

	if !metav1.IsControlledBy(pod, workspace) {
		return r.setNotReadyAndDone(ctx, key, resolved, "RuntimePodConflict", "A Pod with the Workspace runtime name exists but is not owned by this Workspace")
	}

	// The Pod may have terminated since the early recovery observation. Re-enter
	// recovery on the next turn rather than running readiness/mount logic on it.
	if k8sconditions.IsPodTerminal(pod) {
		return reconcilex.NextLoop()
	}

	expectedTopology, err := workspaceTopologyHash(workspace, resolved)
	if err != nil {
		return err
	}

	err = r.stampAdoptedWarmPodTopology(ctx, pod, expectedTopology)
	if err != nil {
		return err
	}

	if !pod.DeletionTimestamp.IsZero() {
		return r.setNotReadyAndRequeue(ctx, key, resolved, "Stopping", "Workspace runtime Pod is stopping", workspaceDependencyRequeue)
	}

	err = r.reconcileRunningWriteClaims(ctx, workspace, resolved, pod, expectedTopology)
	if err != nil {
		return err
	}

	// Labels and annotations are mutable, so they reach the running Pod even
	// while a topology change waits for active executions.
	err = r.reconcileRuntimePodMetadata(ctx, workspace, pod)
	if err != nil {
		return err
	}

	desiredResources := resolved.gpuPlan.Resources

	result, replaced, err := r.reconcileRuntimePodReplacement(ctx, key, workspace, resolved, pod, expectedTopology, desiredResources, active)
	if err != nil {
		return err
	}

	if replaced {
		return controlErrorFromResult(result, nil)
	}

	reason, message, err := r.reconcileEnvironmentConfigMap(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	if reason != "" {
		return r.setNotReadyAndRequeue(ctx, key, resolved, reason, message, workspaceDependencyRequeue)
	}

	allocated, resizeCond, err := reconcileRuntimePodResources(ctx, r.Client, pod, desiredResources)
	if err != nil {
		return err
	}

	resolved.allocatedResources = allocated
	resolved.resourcesResizing = resizeCond
	resolved.resourcesResizingChecked = true
	resolved.managerConfigOutdated = podRuntimeConfigOutdated(pod, resolved.mgrCfg.runtimeConfigHash)

	requeueAfter, err := r.ensureArchiveRestoreCredsFresh(ctx, workspace, resolved, pod)
	if err != nil {
		return err
	}

	err = r.reconcileRunningPodReadiness(ctx, workspace, resolved, pod, requeueAfter)
	if err != nil {
		return err
	}

	err = r.reconcileRunningArchiveActive(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	err = r.reconcileRunningHotMounts(ctx, workspace, resolved, pod, active)
	if err != nil {
		return err
	}

	return r.setWorkspaceStatus(ctx, key, resolved, metav1.ConditionTrue, "WorkspaceReady", "Workspace runtime is ready")
}

func (r *WorkspaceReconciler) stampAdoptedWarmPodTopology(
	ctx context.Context,
	pod *corev1.Pod,
	expectedTopology string,
) error {
	if pod.Annotations[warmPoolAdoptedTopologyPendingAnnotation] != warmPoolTopologyPendingValue {
		return nil
	}

	before := pod.DeepCopy()
	if pod.Annotations == nil {
		pod.Annotations = map[string]string{}
	}

	pod.Annotations[workspaceTopologyAnnotation] = expectedTopology
	delete(pod.Annotations, warmPoolAdoptedTopologyPendingAnnotation)

	err := r.Patch(ctx, pod, client.MergeFrom(before))
	if err != nil {
		return fmt.Errorf("stamp adopted warm Pod topology: %w", err)
	}

	return nil
}

func (r *WorkspaceReconciler) reconcileRunningWriteClaims(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	pod *corev1.Pod,
	expectedTopology string,
) error {
	key := client.ObjectKeyFromObject(workspace)

	currentClaims := resolved.writeClaims
	if pod.Annotations[workspaceTopologyAnnotation] != expectedTopology {
		var err error

		currentClaims, err = r.workspacePodWriteClaims(ctx, pod)
		if err != nil {
			return err
		}
	}

	lost, claimReason, claimMessage, err := r.verifyWriteClaims(ctx, workspace, pod, currentClaims)
	if err != nil {
		return err
	}

	if !lost {
		if claimReason != "" {
			// A newly requested writable mount conflicts; the runtime keeps running
			// and the mount starts once the other writer releases the Worktree.
			return r.setNotReadyAndRequeue(ctx, key, resolved, claimReason, claimMessage, workspaceDependencyRequeue)
		}

		return nil
	}

	// A Worktree this runtime already writes is held by someone else: stop
	// writing before anything else. This cannot happen through admission.
	if resolved.runtime.OS() == corev1.Linux {
		removed, err := r.removeHotMounts(ctx, workspace, resolved.mgrCfg.runnerImage)
		if err != nil {
			return err
		}

		if !removed {
			return r.setNotReadyAndRequeue(ctx, key, resolved, claimReason, claimMessage, workspaceDependencyRequeue)
		}
	}

	if pod.DeletionTimestamp == nil {
		err := r.Delete(ctx, pod)
		if err != nil && !errors.IsNotFound(err) {
			return fmt.Errorf("stop Workspace runtime after losing its Worktree writer: %w", err)
		}
	}

	return r.setNotReadyAndRequeue(ctx, key, resolved, claimReason, claimMessage, workspaceDependencyRequeue)
}

func (r *WorkspaceReconciler) reconcileRunningPodReadiness(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	pod *corev1.Pod,
	requeueAfter time.Duration,
) error {
	key := client.ObjectKeyFromObject(workspace)

	if failureReason, failureMessage := workspaceInitializationFailure(pod); failureReason != "" {
		return r.setNotReadyWithOptionalRequeue(ctx, key, resolved, failureReason, failureMessage, requeueAfter)
	}

	if schedulerMessage, unschedulable := k8sconditions.PodUnschedulable(pod); unschedulable {
		message := "Workspace runtime Pod cannot be scheduled: " + schedulerMessage
		return r.setNotReadyWithOptionalRequeue(ctx, key, resolved, workspacesv1alpha1.WorkspaceReasonUnschedulable, message, requeueAfter)
	}

	if k8sconditions.IsPodReady(pod) {
		return nil
	}

	// A Pod waits for its volumes without an error of its own, so report
	// an environment volume that will not bind instead of Starting.
	reason, message, pending, err := r.checkEnvironmentClaims(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	delay := requeueAfter
	if pending && (delay == 0 || workspaceDependencyRequeue < delay) {
		delay = workspaceDependencyRequeue
	}

	if reason != "" {
		return r.setNotReadyWithOptionalRequeue(ctx, key, resolved, reason, message, delay)
	}

	// Distinguish a readiness probe flap on an already-running Pod from a
	// fresh Pod startup so metrics and callers do not misclassify transient
	// unhealthiness as a new cold start.
	previousReady := meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
	if previousReady != nil && (previousReady.Status == metav1.ConditionTrue || previousReady.Reason == reasonNotReady) {
		return r.setNotReadyWithOptionalRequeue(ctx, key, resolved, reasonNotReady, "Workspace runtime Pod is not ready", delay)
	}

	return r.setNotReadyWithOptionalRequeue(ctx, key, resolved, reasonStarting, "Workspace runtime Pod is starting", delay)
}

func (r *WorkspaceReconciler) reconcileRunningArchiveActive(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) error {
	if !storagearchive.Enabled(workspace) {
		return nil
	}

	if storagearchive.IsRestoring(workspace) ||
		(workspace.Status.StorageArchive != nil && workspace.Status.StorageArchive.State == workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving) {
		err := r.deleteArchiveCredsSecret(ctx, workspace)
		if err != nil {
			return err
		}
	}

	resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State: workspacesv1alpha1.WorkspaceStorageArchiveStateActive,
	}
	if workspace.Status.StorageArchive != nil {
		resolved.storageArchiveStatus.SnapshotID = workspace.Status.StorageArchive.SnapshotID
		resolved.storageArchiveStatus.ArchivedAt = workspace.Status.StorageArchive.ArchivedAt
	}

	return nil
}

func (r *WorkspaceReconciler) reconcileRunningHotMounts(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	pod *corev1.Pod,
	active bool,
) error {
	if resolved.runtime.OS() != corev1.Linux {
		return nil
	}

	key := client.ObjectKeyFromObject(workspace)

	reason, message, err := r.admitWorktreeMounts(ctx, workspace, resolved.worktreeMounts, worktreeModes(resolved))
	if err != nil {
		return err
	}

	if reason != "" {
		return r.setNotReadyAndRequeue(ctx, key, resolved, reason, message, workspaceDependencyRequeue)
	}

	hotMountRetryKey := admissionRetryKey(workspace, admissionObjectHotMount)
	if retryAfter, pending := r.admissionRetries.pending(hotMountRetryKey); pending {
		return reconcilex.RequeueAfter(retryAfter)
	}

	hotMount, err := r.reconcileHotMounts(ctx, workspace, pod, resolved.hotMounts, active, resolved.mgrCfg.runnerImage)
	if err != nil {
		return err
	}

	if !hotMount.ready {
		requeue := r.hotMountRequeueAfter(hotMountRetryKey, hotMount)
		return r.setNotReadyAndRequeue(ctx, key, resolved, hotMount.reason, hotMount.message, requeue)
	}

	r.admissionRetries.clear(hotMountRetryKey)

	return r.releaseOldWorktreeMounts(ctx, workspace, pod, worktreeModes(resolved))
}

func (r *WorkspaceReconciler) setNotReadyAndDone(
	ctx context.Context,
	key types.NamespacedName,
	resolved *resolvedWorkspace,
	reason string,
	message string,
) error {
	err := r.setWorkspaceStatus(ctx, key, resolved, metav1.ConditionFalse, reason, message)
	if err != nil {
		return err
	}

	return reconcilex.Done()
}

func (r *WorkspaceReconciler) setNotReadyAndRequeue(
	ctx context.Context,
	key types.NamespacedName,
	resolved *resolvedWorkspace,
	reason string,
	message string,
	after time.Duration,
) error {
	err := r.setWorkspaceStatus(ctx, key, resolved, metav1.ConditionFalse, reason, message)
	if err != nil {
		return err
	}

	return reconcilex.RequeueAfter(after)
}

func (r *WorkspaceReconciler) setNotReadyWithOptionalRequeue(
	ctx context.Context,
	key types.NamespacedName,
	resolved *resolvedWorkspace,
	reason string,
	message string,
	after time.Duration,
) error {
	err := r.setWorkspaceStatus(ctx, key, resolved, metav1.ConditionFalse, reason, message)
	if err != nil {
		return err
	}

	if after > 0 {
		return reconcilex.RequeueAfter(after)
	}

	return reconcilex.Done()
}

func controlErrorFromResult(result ctrl.Result, err error) error {
	if err != nil {
		return err
	}

	if result.RequeueAfter > 0 {
		return reconcilex.RequeueAfter(result.RequeueAfter)
	}

	return reconcilex.Done()
}

func (r *WorkspaceReconciler) workspacesForRuntimeDefinition(ctx context.Context, defs ...*configsv1alpha1.RuntimeDefinition) []reconcile.Request {
	var list workspacesv1alpha1.WorkspaceList

	err := r.List(ctx, &list)
	if err != nil {
		logf.FromContext(ctx).Error(err, "Failed to list Workspaces for RuntimeDefinition watch")
		return nil
	}

	return lo.FilterMap(list.Items, func(ws workspacesv1alpha1.Workspace, _ int) (reconcile.Request, bool) {
		if !runtimeDefinitionMatchesAnyNamespace(ws.Namespace, defs...) {
			return reconcile.Request{}, false
		}

		return reconcile.Request{
			NamespacedName: client.ObjectKeyFromObject(&ws),
		}, true
	})
}

// reportHomeProvisioning reports that the home volume is provisioning and
// creates the environment volumes meanwhile: the status records the pins
// first, so the volumes follow the recorded pins, and they provision in
// parallel with the home instead of after it.
func (r *WorkspaceReconciler) reportHomeProvisioning(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace) error {
	err := r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, "Provisioning", "Workspace home volume is provisioning")
	if err != nil {
		return err
	}

	return r.createEnvironmentClaims(ctx, workspace, resolved)
}

func workspaceInitializationFailure(pod *corev1.Pod) (string, string) {
	for _, status := range pod.Status.InitContainerStatuses {
		terminated := status.State.Terminated
		if terminated == nil && status.State.Waiting != nil {
			terminated = status.LastTerminationState.Terminated
		}

		if terminated != nil && terminated.ExitCode != 0 {
			return reasonInitializationFailed, fmt.Sprintf("Workspace initializer %s exited with code %d", status.Name, terminated.ExitCode)
		}
	}

	return "", ""
}

func (r *WorkspaceReconciler) kube() *reconcilex.Kube {
	return reconcilex.NewKube(
		r.Client,
		reconcilex.WithLiveReader(r.APIReader),
		reconcilex.WithScheme(r.Scheme),
	)
}

func (r *WorkspaceReconciler) finalizeWorkspace(
	ctx context.Context,
	scope *reconcilex.Scope[*workspacesv1alpha1.Workspace],
) error {
	workspace := scope.Object()
	kube := scope.Kube()
	mgrCfg := r.resolveManagerConfig(ctx, workspace)

	processes, err := workspacemodel.NewExecStore(kube).ListCachedManyInWorkspace(ctx, workspace)
	if err != nil {
		return fmt.Errorf("list processes while finalizing Workspace: %w", err)
	}

	var waiting []string

	for index := range processes {
		process := &processes[index]
		waiting = append(waiting, process.Name)

		if process.Status.Phase.Terminal() {
			err := r.Delete(ctx, process)
			if err != nil && !errors.IsNotFound(err) {
				return fmt.Errorf("delete terminal process while finalizing Workspace: %w", err)
			}
		} else if process.Spec.DesiredState != workspacesv1alpha1.WorkspaceExecDesiredStateStopped {
			process.Spec.DesiredState = workspacesv1alpha1.WorkspaceExecDesiredStateStopped

			err := r.Update(ctx, process)
			if err != nil {
				return fmt.Errorf("stop process while finalizing Workspace: %w", err)
			}
		}
	}

	if len(waiting) > 0 {
		message := "Waiting for WorkspaceExecs to stop and be removed: " + namedList(waiting)
		setDeletionBlockedCondition(workspace, workspacesv1alpha1.WorkspaceReasonWaitingForExecutions, message)

		return reconcilex.RequeueAfter(workspaceDependencyRequeue)
	}

	removed, err := r.removeHotMounts(ctx, workspace, mgrCfg.runnerImage)
	if err != nil {
		return err
	}

	if !removed {
		setDeletionBlockedCondition(workspace, workspacesv1alpha1.WorkspaceReasonWaitingForHotMounts, "Waiting for Worktree hot-mount helper Pods to stop")
		return reconcilex.RequeueAfter(workspaceDependencyRequeue)
	}

	pod, err := workspacemodel.NewRuntimePodStore(kube).GetOneOf(ctx, workspace)
	if err != nil {
		if !errors.IsNotFound(err) {
			return fmt.Errorf("get runtime Pod while finalizing Workspace: %w", err)
		}
	} else if metav1.IsControlledBy(pod, workspace) {
		err := r.Delete(ctx, pod)
		if err != nil && !errors.IsNotFound(err) {
			return fmt.Errorf("delete runtime Pod while finalizing Workspace: %w", err)
		}

		setDeletionBlockedCondition(workspace, workspacesv1alpha1.WorkspaceReasonWaitingForPods, fmt.Sprintf("Waiting for runtime Pod %s to terminate", pod.Name))

		return reconcilex.RequeueAfter(workspaceDependencyRequeue)
	}

	gone, err := r.hotMountsGone(ctx, workspace)
	if err != nil {
		return err
	}

	if !gone {
		setDeletionBlockedCondition(workspace, workspacesv1alpha1.WorkspaceReasonWaitingForHotMounts, "Waiting for Worktree hot-mount cleanup Pods to finish")
		return reconcilex.RequeueAfter(workspaceDependencyRequeue)
	}

	err = r.releaseClaims(ctx, workspace, mgrCfg.runnerImage)
	if err != nil {
		return err
	}

	archiveDone, err := r.cleanupWorkspaceArchive(ctx, workspace, mgrCfg.storageArchive)
	if err != nil {
		return err
	}

	if !archiveDone {
		setDeletionBlockedCondition(workspace, workspacesv1alpha1.WorkspaceReasonWaitingForPods, "Waiting for Workspace archive Pods and Jobs to finish")
		return reconcilex.RequeueAfter(workspaceDependencyRequeue)
	}

	// Another finalizer may keep the object after ours is gone; do not leave a
	// stale blocker behind. Runner flushes this change before removing the finalizer.
	setDeletionBlockedCondition(workspace, "", "")
	r.metricsTracker.delete(scope.Key())

	return nil
}

// setDeletionBlockedCondition updates the DeletionBlocked condition on workspace
// in place so Runner's deferred Scope.Flush patches it only on change.
func setDeletionBlockedCondition(workspace *workspacesv1alpha1.Workspace, reason, message string) {
	if reason == "" {
		meta.RemoveStatusCondition(&workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDeletionBlocked)
		return
	}

	meta.SetStatusCondition(&workspace.Status.Conditions, metav1.Condition{
		Type:               workspacesv1alpha1.WorkspaceConditionDeletionBlocked,
		Status:             metav1.ConditionTrue,
		ObservedGeneration: workspace.Generation,
		Reason:             reason,
		Message:            message,
	})
}

// namedList renders a stable, bounded list of object names for a message.
func namedList(names []string) string {
	const shown = 5

	sorted := slices.Sorted(slices.Values(names))
	if len(sorted) <= shown {
		return strings.Join(sorted, ", ")
	}

	return fmt.Sprintf("%s and %d more", strings.Join(sorted[:shown], ", "), len(sorted)-shown)
}

// releaseClaims keeps reservations while a runtime Pod exists. Once it and all
// hot-mount helpers are absent, the Workspace releases parent mounts and every
// Worktree holder. Helper cleanup is checked before relinquishing a writer.
func (r *WorkspaceReconciler) releaseClaims(ctx context.Context, workspace *workspacesv1alpha1.Workspace, runnerImage string) error {
	err := r.APIReader.Get(ctx, workspaceRuntimePodKey(workspace), new(corev1.Pod))
	if err != nil {
		if !errors.IsNotFound(err) {
			return fmt.Errorf("get: %w", err)
		}
	} else {
		return nil
	}

	// removeHotMounts verifies helper and cleanup Pod absence through the API
	// reader; cached absence must not release another writer into an old mount.
	removed, err := r.removeHotMounts(ctx, workspace, runnerImage)
	if err != nil || !removed {
		return err
	}

	err = r.releaseWorktreeMounts(ctx, workspace, nil)
	if err != nil {
		return err
	}

	return r.releaseRepositoryMounts(ctx, workspace)
}

// releaseRepositoryMounts drops this Workspace's mount reservations from every
// Repository in its namespace, including Repositories no longer in its spec.
// Call only after the runtime and hot-mount helpers are gone.
func (r *WorkspaceReconciler) releaseRepositoryMounts(ctx context.Context, workspace *workspacesv1alpha1.Workspace) error {
	repositories := new(repositoriesv1alpha1.RepositoryList)

	err := r.APIReader.List(ctx, repositories, client.InNamespace(workspace.Namespace))
	if err != nil {
		return fmt.Errorf("list Repositories to release Workspace mounts: %w", err)
	}

	gate := repositoryaccess.Gate{Client: r.Client, Reader: r.APIReader}

	key := repositoryaccess.Holder(repositoryaccess.KindWorkspace, workspace, repositoryaccess.Mount).Key()

	for index := range repositories.Items {
		err := gate.Release(ctx, &repositories.Items[index], key)
		if err != nil {
			return err
		}
	}

	return nil
}

func (r *WorkspaceReconciler) clock() clock.PassiveClock {
	return reconcilex.ClockOrReal(r.Clock)
}

func controllerPolicyFromManagerConfig(cfg reconciledManagerConfig) workspaceControllerPolicy {
	return workspaceControllerPolicy{
		RunnerImage:             cfg.desiredImage,
		DarwinWorkspaceRoot:     cfg.darwinWorkspaceRoot,
		LXCFSDir:                cfg.lxcfsDir,
		PodLevelResources:       cfg.podLevelResources,
		RCKubeImage:             cfg.rcKubeImage,
		EnvToolsImage:           cfg.envToolsImage,
		DefaultRuntimeClassName: cfg.defaultRuntimeClassName,
		GPUResources:            cfg.gpuResources,
	}
}

func (r *WorkspaceReconciler) publishPlanRejection(
	ctx context.Context,
	key types.NamespacedName,
	observedGeneration int64,
	resolved *resolvedWorkspace,
	rej *planRejection,
) error {
	err := r.setWorkspaceStatusAtGeneration(ctx, key, observedGeneration, resolved, metav1.ConditionFalse, rej.Reason, rej.Message)
	if err != nil {
		return err
	}

	if rej.Retryable {
		return reconcilex.RequeueAfter(workspaceDependencyRequeue)
	}

	return reconcilex.Done()
}

func (r *WorkspaceReconciler) resolveWorkspaceBase(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	mgrCfg reconciledManagerConfig,
) (*resolvedWorkspace, error) {
	policy := controllerPolicyFromManagerConfig(mgrCfg)

	resolved, err := planWorkspacePlatform(workspace, policy)
	if err != nil {
		return resolved, err
	}

	if resolved.runtime.OS() == rcplatform.Darwin {
		return resolved, nil
	}

	environments, err := r.fetchEnvironments(ctx, workspace)
	if err != nil {
		if errors.IsNotFound(err) {
			return resolved, retryableRejection("EnvironmentNotFound", "Referenced WorkspaceEnvironment does not exist")
		}

		return nil, fmt.Errorf("get WorkspaceEnvironment: %w", err)
	}

	if reason, message := validateEnvironments(workspace, resolved.runtime.OS(), environments); reason != "" {
		return resolved, permanentRejection(reason, message)
	}

	resolved.environments = environments
	if home, ok := lo.Find(environments, func(environment workspacesv1alpha1.WorkspaceEnvironment) bool {
		return environment.Spec.Scope != workspacesv1alpha1.EnvironmentScopePrefix
	}); ok {
		if reason, message := resolveHomeEnvironment(workspace, resolved, &home); reason != "" {
			return resolved, retryableRejection(reason, message)
		}

		reason, message, err := r.checkSystemReplay(ctx, workspace, resolved, &home)
		if err != nil {
			return nil, err
		}

		if reason != "" {
			return resolved, permanentRejection(reason, message)
		}
	} else {
		err := r.resolveWithoutEnvironment(ctx, workspace, resolved, policy)
		if err != nil {
			return resolved, err
		}
	}

	if resolved.image == "" {
		return resolved, permanentRejection(reasonImageRequired, "Workspace runtime image is empty")
	}

	reason, message, err := r.resolvePrefixEnvironments(ctx, workspace, resolved, environments)
	if err != nil {
		return nil, err
	}

	if reason != "" {
		if reason == reasonEnvironmentNotReady {
			return resolved, retryableRejection(reason, message)
		}

		return resolved, permanentRejection(reason, message)
	}

	return resolved, nil
}

//nolint:gocyclo // Each mount and projection has a distinct failure state reported to the Workspace.
func (r *WorkspaceReconciler) resolveWorkspaceDependencies(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace) (*resolvedWorkspace, error) {
	err := resolved.mountEnvironments(workspace)
	if err != nil {
		return nil, err
	}

	err = planMountConstraints(workspace.Spec.Mounts, resolved.runtime.OS(), resolved.lxcfsDir)
	if err != nil {
		return resolved, err
	}

	initializerNames := make(map[string]struct{})
	worktreeRootMountIndexes := make(map[string]int)
	hotWorktreeNames := make(map[string]struct{})

	runnerImage := r.effectiveManagerConfig(ctx, workspace, resolved).runnerImage

	for _, mount := range workspace.Spec.Mounts {
		volume, volumeMount, claim, initializer, err := r.resolveWorkspaceMount(ctx, workspace.Namespace, mount, resolved.runtime, runnerImage)
		if err != nil {
			return resolved, err
		}

		if mount.WorktreeRef != nil {
			captured := new(repositoriesv1alpha1.Worktree)

			err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: workspace.Namespace, Name: mount.WorktreeRef.Name}, captured)
			if err != nil {
				return nil, fmt.Errorf("get: %w", err)
			}

			if captured.Status.VolumeClaimName != volume.PersistentVolumeClaim.ClaimName || worktrees.MountsClosed(captured) {
				return resolved, permanentRejection(reasonWorktreeDeleting, "Worktree changed while resolving the mount")
			}

			resolved.worktreeMounts = append(resolved.worktreeMounts, captured)
		}

		if resolved.runtime.OS() == corev1.Linux && mount.WorktreeRef != nil {
			if _, duplicate := hotWorktreeNames[mount.WorktreeRef.Name]; duplicate {
				return resolved, permanentRejection("DuplicateHotMount", "A hot-mount Workspace can mount each Worktree only once")
			}

			hotWorktreeNames[mount.WorktreeRef.Name] = struct{}{}

			worktree := new(repositoriesv1alpha1.Worktree)

			err := r.Get(ctx, types.NamespacedName{Name: mount.WorktreeRef.Name, Namespace: workspace.Namespace}, worktree)
			if err != nil {
				return nil, fmt.Errorf("get Worktree mount mode: %w", err)
			}

			if worktrees.Deferred(worktree) {
				resolved.staticWorktreeMounts = append(resolved.staticWorktreeMounts, mount)
			} else {
				resolved.hotMounts = append(resolved.hotMounts, hotWorktreeMount{
					name:      mount.Name,
					worktree:  mount.WorktreeRef.Name,
					path:      path.Clean(mount.Path),
					claimName: volume.PersistentVolumeClaim.ClaimName,
					subPath:   volumeMount.SubPath,
					readOnly:  mount.ReadOnly,
				})
				if claim != nil {
					resolved.writeClaims = append(resolved.writeClaims, *claim)
				}

				continue
			}
		}

		resolved.volumes = append(resolved.volumes, volume)

		resolved.volumeMounts = append(resolved.volumeMounts, volumeMount)

		if mount.WorktreeRef != nil && volumeMount.SubPath != "" {
			rootMountPath := resolved.runtime.MountPath(worktrees.VolumeRootMountPath(mount.WorktreeRef.Name))
			if index, exists := worktreeRootMountIndexes[rootMountPath]; exists {
				// Native Git metadata is shared by every visible mount of the same
				// Worktree, so its hidden root must be writable when any mount is writable.
				if resolved.volumeMounts[index].ReadOnly && !volumeMount.ReadOnly {
					resolved.volumeMounts[index].Name = volumeMount.Name
					resolved.volumeMounts[index].ReadOnly = false
				}
			} else {
				resolved.volumeMounts = append(resolved.volumeMounts, corev1.VolumeMount{
					Name:      volumeMount.Name,
					MountPath: rootMountPath,
					ReadOnly:  volumeMount.ReadOnly,
				})
				worktreeRootMountIndexes[rootMountPath] = len(resolved.volumeMounts) - 1
			}
		}

		if claim != nil {
			resolved.writeClaims = append(resolved.writeClaims, *claim)
		}

		if initializer != nil {
			if resolved.runtime.OS() == corev1.Windows {
				// Windows initializers execute inside the main runtime image.
				initializer.image = resolved.image
			}

			if _, exists := initializerNames[initializer.name]; !exists {
				resolved.initializers = append(resolved.initializers, *initializer)
				initializerNames[initializer.name] = struct{}{}
			}
		}
	}

	for index, reference := range workspace.Spec.ConfigMapRefs {
		configMap := new(corev1.ConfigMap)

		err := r.Get(ctx, types.NamespacedName{Name: reference.Name, Namespace: workspace.Namespace}, configMap)
		if err != nil {
			if errors.IsNotFound(err) {
				return resolved, retryableRejection("ConfigMapNotFound", fmt.Sprintf("Referenced ConfigMap %s does not exist", reference.Name))
			}

			return nil, fmt.Errorf("get Workspace ConfigMap: %w", err)
		}

		volumeName := fmt.Sprintf("config-%d", index)
		resolved.volumes = append(resolved.volumes, corev1.Volume{Name: volumeName, ConfigMap: &corev1.ConfigMapVolumeSource{Name: reference.Name}})
		resolved.volumeMounts = append(resolved.volumeMounts, corev1.VolumeMount{Name: volumeName, MountPath: resolved.runtime.ConfigMapMountPath(reference.Name), ReadOnly: true})
	}

	for index, reference := range workspace.Spec.SecretRefs {
		secret := new(corev1.Secret)

		err := r.Get(ctx, types.NamespacedName{Name: reference.Name, Namespace: workspace.Namespace}, secret)
		if err != nil {
			if errors.IsNotFound(err) {
				return resolved, retryableRejection("SecretNotFound", fmt.Sprintf("Referenced Secret %s does not exist", reference.Name))
			}

			return nil, fmt.Errorf("get Workspace Secret: %w", err)
		}

		volumeName := fmt.Sprintf("secret-%d", index)
		resolved.volumes = append(resolved.volumes, corev1.Volume{Name: volumeName, Secret: &corev1.SecretVolumeSource{SecretName: reference.Name}})
		resolved.volumeMounts = append(resolved.volumeMounts, corev1.VolumeMount{Name: volumeName, MountPath: resolved.runtime.SecretMountPath(reference.Name), ReadOnly: true})
	}

	err = r.resolveWorkspaceCredentials(ctx, workspace, resolved)
	if err != nil {
		return resolved, err
	}

	initializers, beforeStop, err := planWorkspaceLifecycle(workspace.Spec.Lifecycle, resolved.image)
	if err != nil {
		return nil, err
	}

	resolved.initializers = append(resolved.initializers, initializers...)
	resolved.beforeStop = append(resolved.beforeStop, beforeStop...)

	err = r.resolveWorkspaceServices(ctx, workspace, resolved)
	if err != nil {
		return resolved, err
	}

	resolved.serviceAccount, resolved.automountSAToken = planWorkspaceServiceAccount(workspace, resolved.runtime.OS())

	return resolved, nil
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

func (r *WorkspaceReconciler) resolveWorkspaceMount(
	ctx context.Context,
	namespace string,
	mount workspacesv1alpha1.WorkspaceMount,
	platform rcplatform.Runtime,
	runnerImage string,
) (corev1.Volume, corev1.VolumeMount, *workspaceWriteClaim, *workspaceInitializer, error) {
	cleanPath, err := planWorkspaceMountPath(mount)
	if err != nil {
		return corev1.Volume{}, corev1.VolumeMount{}, nil, nil, err
	}

	volume := corev1.Volume{Name: mount.Name}

	volumeMount := corev1.VolumeMount{Name: mount.Name, MountPath: platform.MountPath(path.Join(workspaceRootMountPath, cleanPath)), ReadOnly: mount.ReadOnly}

	if mount.WorktreeRef != nil { //nolint:nestif // legacy multi-step branch
		worktree := new(repositoriesv1alpha1.Worktree)

		key := types.NamespacedName{Name: mount.WorktreeRef.Name, Namespace: namespace}

		err := r.Get(ctx, key, worktree)
		if err != nil {
			if errors.IsNotFound(err) {
				return volume, volumeMount, nil, nil, retryableRejection("WorktreeNotFound", fmt.Sprintf("Mounted Worktree %s does not exist", mount.WorktreeRef.Name))
			}

			return volume, volumeMount, nil, nil, fmt.Errorf("get mounted Worktree: %w", err)
		}

		if worktrees.MountsClosed(worktree) {
			return volume, volumeMount, nil, nil, permanentRejection(reasonWorktreeDeleting, fmt.Sprintf("Mounted Worktree %s is being deleted or has lost its storage", worktree.Name))
		}

		ready := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
		worktreeReady := ready != nil && ready.Status == metav1.ConditionTrue
		deferred := worktrees.Deferred(worktree)

		volumeReady := meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionVolumeReady)

		if (!worktreeReady && (!deferred || !volumeReady)) || worktree.Status.VolumeClaimName == "" {
			return volume, volumeMount, nil, nil, retryableRejection("WorktreeNotReady", fmt.Sprintf("Mounted Worktree %s is not ready", worktree.Name))
		}

		volume.PersistentVolumeClaim = &corev1.PersistentVolumeClaimVolumeSource{ClaimName: worktree.Status.VolumeClaimName, ReadOnly: mount.ReadOnly}

		cleanWorktreePath := path.Clean(worktree.Status.WorktreePath)
		if cleanWorktreePath != repositoryRootMountPath {
			volumeMount.SubPath = strings.TrimPrefix(cleanWorktreePath, repositoryRootMountPath+"/")
		}

		var initializer *workspaceInitializer

		if deferred && !worktreeReady {
			if mount.ReadOnly {
				return volume, volumeMount, nil, nil, retryableRejection("WorktreeNotReady", "Deferred Worktree initialization requires a writable mount")
			}

			initializer = &workspaceInitializer{
				name:   worktrees.ContainerName(worktree.Namespace, worktree.Name, worktree.UID),
				image:  runnerImage,
				action: worktrees.Action(worktree.Spec.Branch, volumeMount.MountPath),
			}
			if platform.OS() == corev1.Windows {
				initializer.action = worktrees.WindowsAction(worktree.Spec.Branch, volumeMount.MountPath)
			}
		}

		if !mount.ReadOnly {
			claim := &workspaceWriteClaim{worktree: worktree.Name}
			return volume, volumeMount, claim, initializer, nil
		}

		return volume, volumeMount, nil, initializer, nil
	}

	if mount.RepositoryRef != nil {
		repository := new(repositoriesv1alpha1.Repository)

		key := types.NamespacedName{Name: mount.RepositoryRef.Name, Namespace: namespace}

		err := r.Get(ctx, key, repository)
		if err != nil {
			if errors.IsNotFound(err) {
				return volume, volumeMount, nil, nil, retryableRejection("RepositoryNotFound", fmt.Sprintf("Mounted Repository %s does not exist", mount.RepositoryRef.Name))
			}

			return volume, volumeMount, nil, nil, fmt.Errorf("get mounted Repository: %w", err)
		}

		ready := meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
		if ready == nil || ready.Status != metav1.ConditionTrue || repository.Status.VolumeClaimName == "" {
			return volume, volumeMount, nil, nil, retryableRejection("RepositoryNotReady", fmt.Sprintf("Mounted Repository %s is not ready", repository.Name))
		}

		volume.PersistentVolumeClaim = &corev1.PersistentVolumeClaimVolumeSource{ClaimName: repository.Status.VolumeClaimName, ReadOnly: true}
		volumeMount.ReadOnly = true

		return volume, volumeMount, nil, nil, nil
	}

	return volume, volumeMount, nil, nil, permanentRejection("InvalidMount", fmt.Sprintf("Mount %s has no source", mount.Name))
}

func workspaceHomeVolumeClaim(workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace) *corev1.PersistentVolumeClaim {
	volumeMode := resolved.storage.VolumeModeOrDefault()

	claim := &corev1.PersistentVolumeClaim{
		Name:      resolved.homeClaimName,
		Namespace: workspace.Namespace,
		Labels:    map[string]string{workspaceManagedByLabel: workspace.Name},
		Annotations: map[string]string{
			workspaceImageAnnotation:    resolved.image,
			workspaceRevisionAnnotation: strconv.FormatInt(resolved.revision, 10),
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      resolved.storage.AccessModesOrDefault(),
			StorageClassName: storageClassNamePointer(resolved.storage.StorageClassName),
			VolumeMode:       &volumeMode,
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resolved.storage.Size},
			},
		},
	}
	if resolved.sourceClaimName != "" {
		claim.Spec.DataSource = &corev1.TypedLocalObjectReference{Kind: persistentVolumeClaimKind, Name: resolved.sourceClaimName}
	}

	if resolved.environment != "" {
		claim.Annotations[workspaceEnvironmentAnnotation] = resolved.environment
	}

	return claim
}

func workspaceRuntimePod(workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace) (*corev1.Pod, error) {
	platform := resolved.runtime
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

	topology, err := workspaceTopologyHash(workspace, resolved)
	if err != nil {
		return nil, err
	}

	writeWorktrees := make([]string, 0, len(resolved.writeClaims))
	for _, claim := range resolved.writeClaims {
		writeWorktrees = append(writeWorktrees, claim.worktree)
	}

	writeClaims, err := json.Marshal(writeWorktrees)
	if err != nil {
		return nil, fmt.Errorf("marshal Workspace write Worktrees: %w", err)
	}

	initializers := make([]rcplatform.Initializer, 0, len(resolved.initializers))
	for _, initializer := range resolved.initializers {
		initializers = append(initializers, rcplatform.Initializer{Name: initializer.name, Image: initializer.image, Action: initializer.action})
	}

	hotMountRoot := ""
	if platform.OS() == corev1.Linux {
		hotMountRoot = hotMountHostRoot(workspace)
	}

	podLabels := map[string]string{workspaceManagedByLabel: workspace.Name}
	if resolved.dataPlane != nil {
		podLabels["workspaces.rc.ayaka.io/data-plane"] = "true"
	}

	podAnnotations := map[string]string{
		workspaceTopologyAnnotation:       topology,
		workspaceWriteWorktreesAnnotation: string(writeClaims),
		workspaceRuntimePolicyAnnotation:  workspaceRuntimePolicyVersion,
	}
	if resolved.runtimeConfigHash != "" {
		podAnnotations[workspaceRuntimeConfigHashAnnotation] = resolved.runtimeConfigHash
	}

	if encoded := marshalRolloutDecisions(resolved.rolloutDecisions); encoded != "" {
		podAnnotations[workspaceRolloutsAnnotation] = encoded
	}

	pod, err := platform.WorkspacePod(rcplatform.WorkspacePodIntent{
		Metadata: metav1.ObjectMeta{
			Name:        workspace.Name,
			Namespace:   workspace.Namespace,
			Labels:      podLabels,
			Annotations: podAnnotations,
		}, Image: resolved.image, ImagePullPolicy: workspace.Spec.ImagePullPolicy,
		ImagePullSecrets: workspace.Spec.ImagePullSecrets,
		HomeClaim:        resolved.homeClaimName, HomeHostPath: resolved.homeHostPath,
		HotMountRoot:    hotMountRoot,
		TranscriptScope: "workspace/" + string(workspace.UID),
		ServiceAccount:  resolved.serviceAccount, AutomountToken: resolved.automountSAToken,
		Resources:               resolved.gpuPlan.Resources,
		PodLevelResources:       resolved.podLevelResources,
		HostUsers:               resolved.runtimeDef.HostUsers,
		PodResourceClaims:       resolved.gpuPlan.PodClaims,
		ContainerResourceClaims: resolved.gpuPlan.ContainerClaims,
		ResizePolicy:            workspace.Spec.ResizePolicy,
		AdditionalVolumes:       resolved.volumes, AdditionalMounts: resolved.volumeMounts,
		AdditionalEnv: resolved.credentialEnvironment,
		Initializers:  initializers, BeforeStop: resolved.beforeStop,
		PriorityClassName: workspace.Spec.PriorityClassName,
		Services:          resolved.services, ServiceEnvironment: resolved.serviceEnvironment,
		LXCFSDir:    resolved.lxcfsDir,
		RCKubeImage: resolved.rcKubeImage,
		NeedyImage:  resolved.needyImage,
		DataPlane:   resolved.dataPlane,
		Docker:      resolved.docker,
		// The home of a Workspace that received its Home environment as an
		// image starts empty, not as a clone.
		SeedHome:        resolved.materialization == workspacesv1alpha1.EnvironmentMaterializationImage,
		HomeBlockVolume: resolved.homeBlockVolume,
		ActivationFile:  resolved.activationFile,
	})
	if err != nil {
		return nil, err
	}

	applyWorkspacePodMetadata(pod, workspace.Spec.PodMetadata)

	return pod, nil
}

//nolint:tagliatelle // topology hash preserves existing Go field names
func workspaceTopologyHash(workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace) (string, error) {
	mounts := workspace.Spec.Mounts
	if resolved.runtime.OS() == corev1.Linux {
		mounts = make([]workspacesv1alpha1.WorkspaceMount, 0, len(workspace.Spec.Mounts))

		for _, mount := range workspace.Spec.Mounts {
			if mount.WorktreeRef == nil {
				mounts = append(mounts, mount)
			}
		}

		mounts = append(mounts, resolved.staticWorktreeMounts...)
	}

	byName := lo.SliceToMap(resolved.environments, func(environment workspacesv1alpha1.WorkspaceEnvironment) (string, workspacesv1alpha1.WorkspaceEnvironment) {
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
	if resolved.gpuPlan.DesiredTemplate == nil {
		resources = workspaceResources(workspace.Spec, resolved.gpuResources)
	}

	// Exclude Lazy from topology hashing: toggling docker.lazy (including via
	// progressive rollouts) is tracked via RuntimeConfigHash / Outdated=True
	// and must apply only on the next start without replacing running Pods.
	var dockerTopology *rcplatform.WorkspaceDockerPodConfig

	if resolved.docker != nil {
		cp := *resolved.docker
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
		RuntimePolicy: workspaceRuntimePolicyVersion, OS: resolved.runtime.OS(),
		Image: resolved.image, ImagePullPolicy: workspace.Spec.ImagePullPolicy,
		ImagePullSecrets: workspace.Spec.ImagePullSecrets,
		Mounts:           mounts, ConfigMapRefs: workspace.Spec.ConfigMapRefs,
		SecretRefs: workspace.Spec.SecretRefs, AgentCredentials: workspace.Spec.AgentCredentialRefs,
		Credentials: workspace.Spec.CredentialRefs, ServiceAccount: resolved.serviceAccount, HomeHostPath: resolved.homeHostPath,
		AutomountSAToken: resolved.automountSAToken, Resources: podresize.NonResizableResources(resources),
		ResourceQoSClass: resourceQoSClass(resources), ResizePolicy: workspace.Spec.ResizePolicy,
		NodeSelector: workspace.Spec.NodeSelector, Tolerations: workspace.Spec.Tolerations,
		Affinity: workspace.Spec.Affinity, RuntimeClassName: workspace.Spec.RuntimeClassName, Lifecycle: workspace.Spec.Lifecycle,
		PriorityClassName: workspace.Spec.PriorityClassName,
		Services:          resolved.services, ServiceEnvironment: resolved.serviceEnvironment,
		LXCFSDir:          resolved.lxcfsDir,
		PodLevelResources: resolved.podLevelResources,
		HostUsers:         resolved.runtimeDef.HostUsers,
		PodClaimsHash:     resolved.gpuPlan.ClaimsHash,
		DataPlane:         resolved.dataPlane,
		Docker:            dockerTopology,
		Environments:      activeEnvironments,
		PrefixEnvironments: lo.Map(resolved.prefixes, func(prefix prefixEnvironment, _ int) workspacesv1alpha1.PinnedEnvironment {
			return prefix.pinned
		}),
		CredentialMounts:      resolved.credentialMounts,
		CredentialEnvironment: resolved.credentialEnvironment,
	}
	if resolved.runtime.OS() == corev1.Linux {
		topology.RCKube = rcplatform.RCKubeDirectory
	}

	data, err := json.Marshal(topology) //nolint:musttag // topology hash preserves existing Go field names
	if err != nil {
		return "", fmt.Errorf("marshal Workspace topology: %w", err)
	}

	sum := sha256.Sum256(data)

	return hex.EncodeToString(sum[:]), nil
}

func runtimePlatformCondition(err error) (string, string) {
	switch {
	case stderrors.Is(err, rcplatform.ErrUnsupportedOS):
		return "UnsupportedOS", "Workspace OS must be linux, windows, or darwin"
	case stderrors.Is(err, rcplatform.ErrPlacementConflict):
		return "OSPlacementConflict", "Node selector operating system conflicts with the runtime OS"
	default:
		return "InvalidRuntimePlatform", err.Error()
	}
}

func workspaceProcessState(ctx context.Context, kubeClient client.Reader, workspace *workspacesv1alpha1.Workspace) (bool, bool, *metav1.Time, error) {
	processes, err := listWorkspaceProcesses(ctx, kubeClient, workspace)
	return processes.active > 0, processes.any, processes.lastCompletion, err
}

// workspaceProcesses summarizes the WorkspaceExecs that target one Workspace.
type workspaceProcesses struct {
	// active counts nonterminal executions.
	active int32
	// any is true when an execution exists or has ever completed.
	any bool
	// lastCompletion is the latest completion, including collected history.
	lastCompletion *metav1.Time
}

func listWorkspaceProcesses(ctx context.Context, kubeClient client.Reader, workspace *workspacesv1alpha1.Workspace) (workspaceProcesses, error) {
	// The target index is a cache index and a CRD selectable field, so both the
	// cache and an uncached reader avoid transferring the whole namespace.
	processes, err := workspacemodel.NewExecStore(reconcilex.NewKube(nil, reconcilex.WithLiveReader(kubeClient))).ListManyInWorkspace(ctx, workspace)
	if err != nil {
		return workspaceProcesses{}, fmt.Errorf("list Workspace processes: %w", err)
	}

	summary := workspaceProcesses{any: workspace.Status.LastExecutionCompletedAt != nil, lastCompletion: workspace.Status.LastExecutionCompletedAt.DeepCopy()}

	for index := range processes {
		process := &processes[index]
		summary.any = true
		if !process.Status.Phase.Terminal() {
			summary.active++
		}

		if process.Status.CompletedAt != nil && (summary.lastCompletion == nil || process.Status.CompletedAt.After(summary.lastCompletion.Time)) {
			summary.lastCompletion = process.Status.CompletedAt.DeepCopy()
		}
	}

	return summary, nil
}

func workspaceAccessRoleRules() []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{
		// Nested rcctl creation preflights PVC ownership without changing storage.
		{
			APIGroups: []string{""},
			Resources: []string{"persistentvolumeclaims"},
			Verbs:     []string{verbGet},
		},
		{
			APIGroups: []string{"workspaces.rc.ayaka.io"},
			Resources: []string{"workspaceenvironments", "workspaces", "workspaceexecs", "workspaceexecs/status"},
			Verbs:     []string{verbGet, verbList, verbWatch, verbCreate, verbUpdate, verbPatch, verbDelete},
		},
		{
			APIGroups: []string{"repositories.rc.ayaka.io"},
			Resources: []string{"repositories", "repositoryexecs", "repositorysyncs", "worktrees"},
			Verbs:     []string{verbGet, verbList, verbWatch, verbCreate, verbUpdate, verbPatch, verbDelete},
		},
		{
			APIGroups: []string{"configs.rc.ayaka.io"},
			Resources: []string{"credentials", "agentcredentials"},
			Verbs:     []string{verbGet, verbList},
		},
		{
			APIGroups: []string{""},
			Resources: []string{"secrets"},
			Verbs:     []string{verbCreate},
		},
		{
			APIGroups: []string{""},
			Resources: []string{"configmaps", "pods", "pods/log", "pods/exec", "pods/portforward"},
			Verbs:     []string{verbGet, verbList, verbWatch, verbCreate, verbUpdate, verbPatch, verbDelete},
		},
	}
}

func ensureWorkspaceAccess(ctx context.Context, kubeClient client.Client, namespace string) error {
	applyOpts := []client.ApplyOption{
		client.FieldOwner(workspaceAccessFieldOwner),
		client.ForceOwnership,
	}
	key := client.ObjectKey{Namespace: namespace, Name: defaultWorkspaceServiceAccount}

	existingSA := new(corev1.ServiceAccount)

	err := kubeClient.Get(ctx, key, existingSA)
	if err != nil {
		if !errors.IsNotFound(err) {
			return fmt.Errorf("get Workspace ServiceAccount: %w", err)
		}

		serviceAccount := corev1ac.ServiceAccount(defaultWorkspaceServiceAccount, namespace)

		err = kubeClient.Apply(ctx, serviceAccount, applyOpts...)
		if err != nil {
			return fmt.Errorf("ensure Workspace ServiceAccount: %w", err)
		}
	}

	desiredRules := workspaceAccessRoleRules()
	existingRole := new(rbacv1.Role)

	err = kubeClient.Get(ctx, key, existingRole)

	applyRole := false
	if err != nil {
		if !errors.IsNotFound(err) {
			return fmt.Errorf("get Workspace Role: %w", err)
		}

		applyRole = true
	} else if !apiequality.Semantic.DeepEqual(existingRole.Rules, desiredRules) {
		applyRole = true
	}

	if applyRole {
		ruleConfigs := make([]*rbacv1ac.PolicyRuleApplyConfiguration, 0, len(desiredRules))
		for _, rule := range desiredRules {
			ruleConfigs = append(ruleConfigs, rbacv1ac.PolicyRule().
				WithAPIGroups(rule.APIGroups...).
				WithResources(rule.Resources...).
				WithVerbs(rule.Verbs...))
		}

		role := rbacv1ac.Role(defaultWorkspaceServiceAccount, namespace).WithRules(ruleConfigs...)

		err = kubeClient.Apply(ctx, role, applyOpts...)
		if err != nil {
			return fmt.Errorf("ensure Workspace Role: %w", err)
		}
	}

	desiredRoleRef := rbacv1.RoleRef{
		APIGroup: rbacv1.GroupName,
		Kind:     "Role",
		Name:     defaultWorkspaceServiceAccount,
	}
	desiredSubjects := []rbacv1.Subject{
		{
			Kind:      "ServiceAccount",
			Name:      defaultWorkspaceServiceAccount,
			Namespace: namespace,
		},
	}

	existingRB := new(rbacv1.RoleBinding)

	err = kubeClient.Get(ctx, key, existingRB)

	applyRB := false
	if err != nil {
		if !errors.IsNotFound(err) {
			return fmt.Errorf("get Workspace RoleBinding: %w", err)
		}

		applyRB = true
	} else if existingRB.RoleRef != desiredRoleRef || !apiequality.Semantic.DeepEqual(existingRB.Subjects, desiredSubjects) {
		applyRB = true
	}

	if !applyRB {
		return nil
	}

	roleBinding := rbacv1ac.RoleBinding(defaultWorkspaceServiceAccount, namespace).
		WithRoleRef(
			rbacv1ac.RoleRef().
				WithAPIGroup(desiredRoleRef.APIGroup).
				WithKind(desiredRoleRef.Kind).
				WithName(desiredRoleRef.Name),
		).
		WithSubjects(
			rbacv1ac.Subject().
				WithKind(desiredSubjects[0].Kind).
				WithName(desiredSubjects[0].Name).
				WithNamespace(desiredSubjects[0].Namespace),
		)

	err = kubeClient.Apply(ctx, roleBinding, applyOpts...)
	if err == nil {
		return nil
	}

	if errors.IsInvalid(err) {
		// RoleBinding.roleRef is immutable; recreate if an existing binding points elsewhere.
		existing := &rbacv1.RoleBinding{
			Name:      defaultWorkspaceServiceAccount,
			Namespace: namespace,
		}

		delErr := kubeClient.Delete(ctx, existing)
		if delErr != nil && !errors.IsNotFound(delErr) {
			return fmt.Errorf("delete drifted Workspace RoleBinding: %w", delErr)
		}

		err = kubeClient.Apply(ctx, roleBinding, applyOpts...)
	}

	if err != nil {
		return fmt.Errorf("ensure Workspace RoleBinding: %w", err)
	}

	return nil
}

func storageClassNamePointer(name string) *string {
	if name == "" {
		return nil
	}

	return &name
}

func (r *WorkspaceReconciler) setWorkspaceStatus(
	ctx context.Context,
	key types.NamespacedName,
	resolved *resolvedWorkspace,
	readyStatus metav1.ConditionStatus,
	reason string,
	message string,
) error {
	var generation int64
	if resolved != nil {
		generation = resolved.observedGeneration
	}

	return r.setWorkspaceStatusAtGeneration(ctx, key, generation, resolved, readyStatus, reason, message)
}

func (r *WorkspaceReconciler) setWorkspaceStatusAtGeneration(
	ctx context.Context,
	key types.NamespacedName,
	observedGeneration int64,
	resolved *resolvedWorkspace,
	readyStatus metav1.ConditionStatus,
	reason string,
	message string,
) error {
	current := new(workspacesv1alpha1.Workspace)

	err := r.Get(ctx, key, current)
	if err != nil {
		return fmt.Errorf("re-fetch Workspace before status update: %w", err)
	}

	before := captureWorkspaceStatusSnapshot(current)
	now := r.clock().Now()
	// Ready=False transition times are shared by Stopping and Suspended. Track
	// confirmed suspension separately; reset on resume or a new spec generation.
	previousReady := meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
	updateWorkspaceLifecycleTimestamps(current, previousReady, readyStatus, reason, now)

	generation := observedGeneration
	if generation <= 0 {
		generation = current.Generation
	}

	current.Status.ObservedGeneration = generation
	if resolved != nil {
		current.Status.DataPlane = resolved.dataPlaneStatus
		applyDockerStatus(current, resolved)
		applyStorageArchiveStatus(current, resolved)
	}

	if current.Spec.OS == rcplatform.Darwin {
		current.Status.HomeVolumeClaimName = ""
		current.Status.HomeStorageCapacity = nil
	} else if resolved != nil && resolved.homeClaimName != "" {
		current.Status.HomeVolumeClaimName = resolved.homeClaimName
		if resolved.homeStorageCapacity != nil {
			current.Status.HomeStorageCapacity = resolved.homeStorageCapacity
		}
	}

	if resolved != nil {
		if current.Status.RuntimeImage == "" {
			current.Status.RuntimeImage = resolved.image
		}

		current.Status.Environments = resolved.pinEnvironments(current)

		switch {
		case reason == reasonSuspended || reason == workspacesv1alpha1.WorkspaceReasonRuntimeMissing || reason == "Replacing":
			current.Status.RuntimePodName = ""
			current.Status.AllocatedResources = nil
			meta.RemoveStatusCondition(&current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionResourcesResizing)
		case readyStatus == metav1.ConditionTrue || slices.Contains([]string{
			reasonStarting,
			reasonNotReady,
			workspacesv1alpha1.WorkspaceReasonUnschedulable,
		}, reason):
			if current.Status.RuntimePodName == "" {
				current.Status.RuntimePodName = current.Name
			}
		}

		applyWorkspaceResizeStatus(current, resolved, generation)

		outdatedStatus := metav1.ConditionFalse
		outdatedReason := "Current"

		outdatedMessage := "Workspace matches its source Environment revision"
		if resolved.environment == "" {
			outdatedMessage = "Workspace uses its desired image"
		}

		switch {
		case resolved.outdated:
			outdatedStatus = metav1.ConditionTrue
			outdatedReason = "EnvironmentAdvanced"
			outdatedMessage = "Workspace uses an older Environment revision or image"
		case resolved.imageChangePending():
			outdatedStatus = metav1.ConditionTrue
			outdatedReason = workspacesv1alpha1.WorkspaceReasonImageChangePending
			outdatedMessage = fmt.Sprintf("Workspace moves to image %s at its next start", resolved.desiredImage)
		case resolved.managerConfigOutdated:
			outdatedStatus = metav1.ConditionTrue
			outdatedReason = reasonManagerConfigChanged
			outdatedMessage = "Manager runtime defaults changed; updated settings apply at the next start"
		}

		meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
			Type: workspacesv1alpha1.WorkspaceConditionOutdated, Status: outdatedStatus,
			ObservedGeneration: generation, Reason: outdatedReason, Message: outdatedMessage,
		})
	}

	if readyStatus == metav1.ConditionTrue || reason == reasonSuspended {
		meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
			Type: workspacesv1alpha1.WorkspaceConditionDegraded, Status: metav1.ConditionFalse,
			ObservedGeneration: generation, Reason: reason, Message: message,
		})
	}

	if resolved != nil && resolved.storageReady != nil {
		storage := *resolved.storageReady
		storage.ObservedGeneration = generation
		meta.SetStatusCondition(&current.Status.Conditions, storage)
	}

	meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
		Type: workspacesv1alpha1.WorkspaceConditionReady, Status: readyStatus,
		ObservedGeneration: generation, Reason: reason, Message: message,
	})

	err = r.Status().Update(ctx, current)
	if err != nil {
		return fmt.Errorf("update Workspace status: %w", err)
	}

	r.recordWorkspaceTransition(ctx, key, before, current, readyStatus, reason, generation, r.clock().Now())

	return nil
}

func updateWorkspaceLifecycleTimestamps(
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

	if reason == reasonSuspended {
		wasAlreadySuspended := current.Status.SuspendedAt != nil &&
			previousReady != nil &&
			(previousReady.Reason == reasonSuspended || isSuspendedArchiveReason(previousReady.Reason)) &&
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

func applyWorkspaceResizeStatus(current *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace, generation int64) {
	if resolved.resourcesResizingChecked {
		current.Status.AllocatedResources = resolved.allocatedResources
		setOrRemoveWorkspaceCondition(&current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionResourcesResizing, resolved.resourcesResizing, generation)
	}

	if resolved.storageResizingEvaluated {
		setOrRemoveWorkspaceCondition(&current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionStorageResizing, resolved.storageResizing, generation)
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

func workspaceForProcess(_ context.Context, object client.Object) []reconcile.Request {
	process, ok := object.(*workspacesv1alpha1.WorkspaceExec)
	if !ok || process.Spec.TargetRef.Kind != workspacesv1alpha1.WorkspaceExecTargetWorkspace {
		return nil
	}

	return []reconcile.Request{{Name: process.Spec.TargetRef.Name, Namespace: process.Namespace}}
}

// resolveWithoutEnvironment resolves a Workspace without a Home environment:
// a blank Workspace, or one cloned through the removed spec.environmentRef.
func (r *WorkspaceReconciler) resolveWithoutEnvironment(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace, policy workspaceControllerPolicy) error {
	home, revision, err := r.fetchLegacyClonedHome(ctx, workspace)
	if err != nil {
		return err
	}

	if home != nil {
		// NOTICE: a Workspace cloned through the removed spec.environmentRef
		// keeps its home and the image captured at creation. The home does
		// not record the Environment's name, so the clone stays unpinned.
		// Remove this path once no Workspace created before
		// spec.environments, whose home lacks workspaceEnvironmentAnnotation,
		// remains.
		resolved.revision = revision
		if resolved.image == "" {
			resolved.image = home.Annotations[workspaceImageAnnotation]
		}

		return nil
	}

	return planBlankWorkspace(workspace, resolved, policy)
}

// fetchLegacyClonedHome returns the Workspace's recorded home and the
// Environment revision it was cloned from, or nil when the Workspace has no
// recorded home or the home did not come from an Environment.
func (r *WorkspaceReconciler) fetchLegacyClonedHome(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (*corev1.PersistentVolumeClaim, int64, error) {
	if workspace.Status.HomeVolumeClaimName == "" {
		return nil, 0, nil
	}

	home := new(corev1.PersistentVolumeClaim)

	key := types.NamespacedName{Name: workspace.Status.HomeVolumeClaimName, Namespace: workspace.Namespace}

	err := r.APIReader.Get(ctx, key, home)
	if err != nil {
		if errors.IsNotFound(err) {
			return nil, 0, nil
		}

		return nil, 0, fmt.Errorf("get Workspace home PersistentVolumeClaim: %w", err)
	}

	revision, err := strconv.ParseInt(home.Annotations[workspaceRevisionAnnotation], 10, 64)
	if err != nil || revision == 0 || !metav1.IsControlledBy(home, workspace) {
		return nil, 0, nil //nolint:nilerr // unowned or unannotated home PVC is treated as absent
	}

	return home, revision, nil
}

func (r *WorkspaceReconciler) workspacesForEnvironment(ctx context.Context, object client.Object) []reconcile.Request {
	workspaces := new(workspacesv1alpha1.WorkspaceList)

	err := r.List(ctx, workspaces, client.InNamespace(object.GetNamespace()))
	if err != nil {
		return nil
	}

	requests := make([]reconcile.Request, 0)

	for _, workspace := range workspaces.Items {
		if lo.ContainsBy(workspace.Spec.Environments, func(entry workspacesv1alpha1.WorkspaceEnvironmentReference) bool {
			return entry.Name == object.GetName()
		}) {
			requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&workspace)})
		}
	}

	return requests
}

func (r *WorkspaceReconciler) workspacesForWorktree(ctx context.Context, object client.Object) []reconcile.Request {
	workspaces := new(workspacesv1alpha1.WorkspaceList)

	err := r.List(ctx, workspaces, client.InNamespace(object.GetNamespace()))
	if err != nil {
		return nil
	}

	requests := make([]reconcile.Request, 0)

	for _, workspace := range workspaces.Items {
		for _, mount := range workspace.Spec.Mounts {
			if mount.WorktreeRef != nil && mount.WorktreeRef.Name == object.GetName() {
				requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&workspace)})
				break
			}
		}
	}

	return requests
}

// rcKubeImageOrDefault returns the configured rc-kube image, or the official
// image of the controller version when none is configured.
func rcKubeImageOrDefault(image string) string {
	if image != "" {
		return image
	}

	return version.DefaultRCKubeImage()
}
