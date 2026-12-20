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
	stderrors "errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/samber/lo"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	resourcev1 "k8s.io/api/resource/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	rbacv1ac "k8s.io/client-go/applyconfigurations/rbac/v1"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/metrics"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	repositoryaccess "github.com/nekomeowww/rc/internal/repositoryaccess"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/internal/workspacemodel"
	"github.com/nekomeowww/rc/internal/worktrees"
	k8sconditions "github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	reasonWorktreeDeleting               = "WorktreeDeleting"
	workspaceAccessFieldOwner            = "rc-workspaces-controller"
	workspaceRootMountPath               = "/workspace"
	workspaceDependencyRequeue           = 2 * time.Second
	workspaceFinalizer                   = worktrees.WorkspaceCleanupFinalizer
	legacyWorkspaceWriteClaimsAnnotation = "workspaces.rc.ayaka.io/write-claims"
	repositoryRootMountPath              = "/repository"
	reasonTargetNotReady                 = "TargetNotReady"
	reasonNotReady                       = "NotReady"
	reasonUnmounting                     = "Unmounting"
	defaultCredentialName                = "default"
)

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
	GPUResources workspaceobj.GPUResourceNames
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
	Docker workspaceobj.DockerConfig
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
	runner := reconcilex.NewRunner(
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
		reconcilex.WithReconciler(r.reconcileWorkspace),
	)

	return runner.Reconcile(ctx, req)
}

// SetupWithManager sets up the controller with the Manager.
func (r *WorkspaceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.APIReader = mgr.GetAPIReader()

	err := r.prepareManagerConfig()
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

func (r *WorkspaceReconciler) prepareManagerConfig() error {
	// The store validates the complete configuration at startup and on reload.
	if r.Config.Current() != nil {
		return nil
	}

	if r.RunnerImage == "" {
		return stderrors.New("workspace runner image must not be empty")
	}

	if r.DarwinWorkspaceRoot != "" && !path.IsAbs(r.DarwinWorkspaceRoot) {
		return stderrors.New("darwin Workspace root must be absolute")
	}

	if r.LXCFSDir != "" && !path.IsAbs(r.LXCFSDir) {
		return stderrors.New("LXCFS directory must be absolute")
	}

	if r.GPUResources == (workspaceobj.GPUResourceNames{}) {
		r.GPUResources = workspaceobj.DefaultGPUResourceNames()
	}

	return r.GPUResources.Validate()
}

type workspaceContext = reconcilex.Context[*workspacesv1alpha1.Workspace]

func (r *WorkspaceReconciler) reconcileWorkspace(ctx *workspaceContext) error {
	workspace := ctx.Object()
	cfg := r.resolveManagerConfig(ctx, workspace)

	// Release claims before dependency checks. A missing dependency must not keep
	// a reservation after the runtime Pod is gone. The API reader verifies absence.
	_, err := r.releaseClaims(ctx, workspace, cfg.HotMountImage)
	if err != nil {
		return err
	}

	err = r.recoverRuntime(ctx, cfg.HotMountImage)
	if err != nil {
		return err
	}

	resolved, err := r.resolveWorkspaceBase(ctx, workspace, cfg)
	if rej, ok := workspaceobj.AsPlanRejection(err); ok {
		return r.publishPlanRejection(ctx, ctx.Key(), ctx.Generation(), nil, rej)
	}
	if err != nil {
		return err
	}

	resolved.ObservedGeneration = ctx.Generation()

	home, err := r.observeHome(ctx, workspace, resolved)
	if err != nil {
		if volumeclaim.IsConflict(err) {
			resolved.SetStorage(metav1.ConditionFalse, workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error())
			return r.setNotReady(ctx, ctx.Key(), resolved, workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error(), reconcilex.Stop())
		}

		return fmt.Errorf("get Workspace home PersistentVolumeClaim: %w", err)
	}

	// Plan RuntimeClass capabilities and placement before claiming a WarmPool
	// Pod or creating the home PVC so incompatible requests fail fast with no
	// side effects. Existing home PVCs validate against their actual volumeMode
	// rather than hot-reloaded defaults for newly created homes.
	err = r.resolveRuntime(ctx, workspace, resolved, home)
	if rej, ok := workspaceobj.AsPlanRejection(err); ok {
		return r.publishPlanRejection(ctx, ctx.Key(), ctx.Generation(), resolved, rej)
	}
	if err != nil {
		return err
	}

	err = r.moveToDesiredImage(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	claimed, err := r.tryClaimWarmPoolPod(ctx, workspace, resolved)
	if err != nil {
		return err
	}
	if claimed {
		return reconcilex.NextLoop()
	}

	err = r.reconcileHome(ctx, workspace, resolved, home)
	if err != nil {
		return err
	}

	suspend := workspaceobj.PlanDesiredState(workspace.Spec) == workspacesv1alpha1.WorkspaceDesiredStateSuspended
	resolved, err = r.resolveWorkspaceDependencies(ctx, workspace, resolved)
	if rej, ok := workspaceobj.AsPlanRejection(err); ok {
		// Closing storage admission must not prevent its current consumer from stopping.
		if !suspend || rej.Reason != reasonWorktreeDeleting {
			return r.publishPlanRejection(ctx, ctx.Key(), ctx.Generation(), resolved, rej)
		}
	} else if err != nil {
		return err
	}

	// The cache is enough here: execution admission and pod-loss handling fence
	// a process created after this snapshot.
	active, _, _, err := workspaceProcessState(ctx, r.Client, workspace)
	if err != nil {
		return err
	}
	if suspend {
		return r.suspendWorkspace(ctx, workspace, resolved, active)
	}

	return r.reconcileRunning(ctx, resolved, active)
}

func (r *WorkspaceReconciler) resolveRuntime(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace, home workspaceHome) error {
	// Only a new clone needs its source. A recorded missing Home must
	// reach the lost-volume or archived-volume handling below.
	if home.claim == nil && resolved.SourceClaimName != "" && workspaceobj.NeedsHomeProvisioning(workspace) {
		mode, err := cloneSourceMode(ctx, r.APIReader, resolved.SourceEnvironment, resolved.SourceClaimName)
		if err != nil {
			return err
		}

		resolved.HomeVolume.CloneFrom = mode
	}

	runtimeDefs, err := listRuntimeDefinitions(ctx, r.Client)
	if err != nil {
		return err
	}

	return resolved.ResolveRuntime(workspace, home.claim, runtimeDefs)
}

func (r *WorkspaceReconciler) reconcileRunning(ctx *workspaceContext, resolved *workspaceobj.ResolvedWorkspace, active bool) error {
	workspace := ctx.Object()
	key := ctx.Key()

	// The CRD rejects reserved keys; this also covers an older CRD and the label
	// and annotation syntax the CRD does not check.
	if reason, message := workspaceobj.ValidateWorkspacePodMetadata(workspace.Spec.PodMetadata); reason != "" {
		return r.setNotReady(ctx, key, resolved, reason, message, reconcilex.Stop())
	}

	if resolved.AutomountSAToken && resolved.ServiceAccount == workspaceobj.DefaultWorkspaceServiceAccount {
		err := ensureWorkspaceAccess(ctx, r.Client, workspace.Namespace)
		if err != nil {
			return err
		}
	}

	plane, err := r.reconcileDataPlane(ctx, workspace, resolved.ManagerConfig)
	if rej, ok := workspaceobj.AsPlanRejection(err); ok {
		return r.publishPlanRejection(ctx, key, resolved.ObservedGeneration, resolved, rej)
	}
	if err != nil {
		return err
	}

	resolved.DataPlane = plane.pod
	resolved.DataPlaneStatus = plane.status

	dockerReason, dockerMessage, err := r.reconcileWorkspaceDocker(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	if dockerReason != "" {
		if dockerReason == reasonDockerVolumeProvisioning {
			return r.setNotReady(ctx, key, resolved, dockerReason, dockerMessage, reconcilex.RequeueAfter(workspaceDependencyRequeue))
		}

		return r.setNotReady(ctx, key, resolved, dockerReason, dockerMessage, reconcilex.Stop())
	}

	draRej, err := r.reconcileWorkspaceDRA(ctx, workspace, resolved.GPUPlan)
	if err != nil {
		return err
	}

	if draRej != nil {
		return r.publishPlanRejection(ctx, key, resolved.ObservedGeneration, resolved, draRej)
	}

	pod, err := ctx.GetOne[*corev1.Pod](workspacemodel.RuntimePodKeyOf(workspace))
	if err != nil {
		if errors.IsNotFound(err) {
			return r.reconcileRuntimePodCreate(ctx, workspace, resolved)
		}

		return fmt.Errorf("get Workspace runtime Pod: %w", err)
	}

	return r.reconcileRuntimePodRunning(ctx, workspace, resolved, pod, active)
}

func (r *WorkspaceReconciler) reconcileArchiveWakeAndRestore(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace) error {
	key := client.ObjectKeyFromObject(workspace)

	removedHold, err := r.deleteArchiveHoldPod(ctx, workspace)
	if err != nil {
		return err
	}

	if !removedHold && (!resolved.HomeBlockVolume || resolved.HomeReadWriteOncePod) {
		return r.setNotReady(ctx, key, resolved, reasonProvisioning, "Stopping warm-suspend hold Pod before wake", reconcilex.RequeueAfter(workspaceDependencyRequeue))
	}

	if storagearchive.Enabled(workspace) {
		removedJob, err := r.deleteArchivePushJob(ctx, workspace)
		if err != nil {
			return err
		}

		if !removedJob {
			return r.setNotReady(ctx, key, resolved, reasonProvisioning, "Cancelling in-flight archive Job before wake", reconcilex.RequeueAfter(workspaceDependencyRequeue))
		}
	}

	err = r.reconcileArchiveRestoreJob(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	return r.prepareArchiveRestore(ctx, workspace, resolved)
}

func (r *WorkspaceReconciler) admitWorkspaceMountClaims(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace) error {
	key := client.ObjectKeyFromObject(workspace)

	reason, message, err := r.admitWorktreeMounts(ctx, workspace, resolved.WorktreeMounts, workspaceobj.WorktreeModes(resolved))
	if err != nil {
		return err
	}

	if reason != "" {
		// A writer conflict must not keep partial holders that block others;
		// nothing was created from them.
		if reason == workspaceobj.ReasonWorktreeInUse {
			releaseErr := r.releaseWorktreeMounts(ctx, workspace, nil)
			if releaseErr != nil {
				return releaseErr
			}
		}

		return r.setNotReady(ctx, key, resolved, reason, message, reconcilex.RequeueAfter(workspaceDependencyRequeue))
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

			return r.setNotReady(ctx, key, resolved, "RepositoryNotReady", "Repository is busy or not ready for mounting", reconcilex.RequeueAfter(workspaceDependencyRequeue))
		}
	}

	return nil
}

func (r *WorkspaceReconciler) reconcileRuntimePodRunning(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
	pod *corev1.Pod,
	active bool,
) error {
	key := client.ObjectKeyFromObject(workspace)

	if !metav1.IsControlledBy(pod, workspace) {
		return r.setNotReady(ctx, key, resolved, "RuntimePodConflict", "A Pod with the Workspace runtime name exists but is not owned by this Workspace", reconcilex.Stop())
	}

	// The Pod may have terminated since the early recovery observation. Re-enter
	// recovery on the next turn rather than running readiness/mount logic on it.
	if k8sconditions.IsPodTerminal(pod) {
		return reconcilex.NextLoop()
	}

	expectedTopology, err := workspaceobj.ComputeTopologyHash(workspace, resolved)
	if err != nil {
		return err
	}

	err = r.stampAdoptedWarmPodTopology(ctx, pod, expectedTopology)
	if err != nil {
		return err
	}

	if !pod.DeletionTimestamp.IsZero() {
		return r.setNotReady(ctx, key, resolved, "Stopping", "Workspace runtime Pod is stopping", reconcilex.RequeueAfter(workspaceDependencyRequeue))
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

	desiredResources := resolved.GPUPlan.Resources

	err = r.reconcileRuntimePodReplacement(ctx, key, workspace, resolved, pod, expectedTopology, desiredResources, active)
	if err != nil {
		return err
	}

	reason, message, err := r.reconcileEnvironmentConfigMap(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	if reason != "" {
		return r.setNotReady(ctx, key, resolved, reason, message, reconcilex.RequeueAfter(workspaceDependencyRequeue))
	}

	allocated, resizeCond, err := reconcileRuntimePodResources(ctx, r.Client, pod, desiredResources)
	if err != nil {
		return err
	}

	resolved.AllocatedResources = allocated
	resolved.ResourcesResizing = resizeCond
	resolved.ResourcesResizingChecked = true
	resolved.ManagerConfigOutdated = workspaceobj.PodRuntimeConfigOutdated(pod, resolved.ManagerConfig.RuntimeConfigHash)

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

func (r *WorkspaceReconciler) stampAdoptedWarmPodTopology(ctx context.Context, pod *corev1.Pod, expectedTopology string) error {
	if pod.Annotations[warmPoolAdoptedTopologyPendingAnnotation] != warmPoolTopologyPendingValue {
		return nil
	}

	before := pod.DeepCopy()
	if pod.Annotations == nil {
		pod.Annotations = map[string]string{}
	}

	pod.Annotations[workspaceobj.WorkspaceTopologyAnnotation] = expectedTopology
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
	resolved *workspaceobj.ResolvedWorkspace,
	pod *corev1.Pod,
	expectedTopology string,
) error {
	key := client.ObjectKeyFromObject(workspace)

	currentClaims := resolved.WriteClaims
	if pod.Annotations[workspaceobj.WorkspaceTopologyAnnotation] != expectedTopology {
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
			return r.setNotReady(ctx, key, resolved, claimReason, claimMessage, reconcilex.RequeueAfter(workspaceDependencyRequeue))
		}

		return nil
	}

	// A Worktree this runtime already writes is held by someone else: stop
	// writing before anything else. This cannot happen through admission.
	if resolved.Runtime.OS() == corev1.Linux {
		removed, err := r.removeHotMounts(ctx, workspace, resolved.ManagerConfig.HotMountImage)
		if err != nil {
			return err
		}

		if !removed {
			return r.setNotReady(ctx, key, resolved, claimReason, claimMessage, reconcilex.RequeueAfter(workspaceDependencyRequeue))
		}
	}

	if pod.DeletionTimestamp == nil {
		err := workspacemodel.NewRuntimePodStore(r.kube()).DeleteOneWithUID(ctx, pod)
		if err != nil {
			return fmt.Errorf("stop Workspace runtime after losing its Worktree writer: %w", err)
		}
	}

	return r.setNotReady(ctx, key, resolved, claimReason, claimMessage, reconcilex.RequeueAfter(workspaceDependencyRequeue))
}

func (r *WorkspaceReconciler) reconcileRunningPodReadiness(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
	pod *corev1.Pod,
	requeueAfter time.Duration,
) error {
	key := client.ObjectKeyFromObject(workspace)

	next := reconcilex.Stop()
	if requeueAfter > 0 {
		next = reconcilex.RequeueAfter(requeueAfter)
	}

	if failureReason, failureMessage := workspaceobj.WorkspaceInitializationFailure(pod); failureReason != "" {
		return r.setNotReady(ctx, key, resolved, failureReason, failureMessage, next)
	}

	if schedulerMessage, unschedulable := k8sconditions.PodUnschedulable(pod); unschedulable {
		message := "Workspace runtime Pod cannot be scheduled: " + schedulerMessage
		return r.setNotReady(ctx, key, resolved, workspacesv1alpha1.WorkspaceReasonUnschedulable, message, next)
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

	if pending && (requeueAfter == 0 || workspaceDependencyRequeue < requeueAfter) {
		next = reconcilex.RequeueAfter(workspaceDependencyRequeue)
	}

	if reason != "" {
		return r.setNotReady(ctx, key, resolved, reason, message, next)
	}

	// Distinguish a readiness probe flap on an already-running Pod from a
	// fresh Pod startup so metrics and callers do not misclassify transient
	// unhealthiness as a new cold start.
	previousReady := meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
	if previousReady != nil && (previousReady.Status == metav1.ConditionTrue || previousReady.Reason == reasonNotReady) {
		return r.setNotReady(ctx, key, resolved, reasonNotReady, "Workspace runtime Pod is not ready", next)
	}

	return r.setNotReady(ctx, key, resolved, workspaceobj.ReasonStarting, "Workspace runtime Pod is starting", next)
}

func (r *WorkspaceReconciler) reconcileRunningArchiveActive(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace) error {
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

	resolved.StorageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State: workspacesv1alpha1.WorkspaceStorageArchiveStateActive,
	}
	if workspace.Status.StorageArchive != nil {
		resolved.StorageArchiveStatus.SnapshotID = workspace.Status.StorageArchive.SnapshotID
		resolved.StorageArchiveStatus.ArchivedAt = workspace.Status.StorageArchive.ArchivedAt
	}

	return nil
}

func (r *WorkspaceReconciler) reconcileRunningHotMounts(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
	pod *corev1.Pod,
	active bool,
) error {
	if resolved.Runtime.OS() != corev1.Linux {
		return nil
	}

	key := client.ObjectKeyFromObject(workspace)

	reason, message, err := r.admitWorktreeMounts(ctx, workspace, resolved.WorktreeMounts, workspaceobj.WorktreeModes(resolved))
	if err != nil {
		return err
	}

	if reason != "" {
		return r.setNotReady(ctx, key, resolved, reason, message, reconcilex.RequeueAfter(workspaceDependencyRequeue))
	}

	hotMountRetryKey := admissionRetryKey(workspace, admissionObjectHotMount)
	if retryAfter, pending := r.admissionRetries.pending(hotMountRetryKey); pending {
		return reconcilex.RequeueAfter(retryAfter)
	}

	hotMount, err := r.reconcileHotMounts(ctx, workspace, pod, resolved.HotMounts, active, resolved.ManagerConfig.HotMountImage)
	if err != nil {
		return err
	}

	if !hotMount.ready {
		requeue := r.hotMountRequeueAfter(hotMountRetryKey, hotMount)
		return r.setNotReady(ctx, key, resolved, hotMount.reason, hotMount.message, reconcilex.RequeueAfter(requeue))
	}

	r.admissionRetries.clear(hotMountRetryKey)

	return r.releaseOldWorktreeMounts(ctx, workspace, pod, workspaceobj.WorktreeModes(resolved))
}

func (r *WorkspaceReconciler) setNotReadyWithRuntimePod(
	ctx context.Context,
	key types.NamespacedName,
	resolved *workspaceobj.ResolvedWorkspace,
	reason string,
	message string,
	runtimePodName string,
	next error,
) error {
	var generation int64
	if resolved != nil {
		generation = resolved.ObservedGeneration
	}

	err := r.setWorkspaceStatusAtGenerationWithPod(ctx, key, generation, resolved, metav1.ConditionFalse, reason, message, &runtimePodName)
	if err != nil {
		return err
	}

	return next
}

func (r *WorkspaceReconciler) setNotReady(
	ctx context.Context,
	key types.NamespacedName,
	resolved *workspaceobj.ResolvedWorkspace,
	reason string,
	message string,
	next error,
) error {
	err := r.setWorkspaceStatus(ctx, key, resolved, metav1.ConditionFalse, reason, message)
	if err != nil {
		return err
	}

	return next
}

func (r *WorkspaceReconciler) workspacesForRuntimeDefinition(ctx context.Context, defs ...*configsv1alpha1.RuntimeDefinition) []reconcile.Request {
	var list workspacesv1alpha1.WorkspaceList

	err := r.List(ctx, &list)
	if err != nil {
		logf.FromContext(ctx).Error(err, "Failed to list Workspaces for RuntimeDefinition watch")
		return nil
	}

	return lo.FilterMap(list.Items, func(ws workspacesv1alpha1.Workspace, _ int) (reconcile.Request, bool) {
		if !workspaceobj.RuntimeDefinitionMatchesAnyNamespace(ws.Namespace, defs...) {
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
func (r *WorkspaceReconciler) reportHomeProvisioning(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace) error {
	err := r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, "Provisioning", "Workspace home volume is provisioning")
	if err != nil {
		return err
	}

	return r.createEnvironmentClaims(ctx, workspace, resolved)
}

func (r *WorkspaceReconciler) kube() *reconcilex.Kube {
	return reconcilex.NewKube(
		r.Client,
		reconcilex.WithLiveReader(r.APIReader),
		reconcilex.WithScheme(r.Scheme),
	)
}

func (r *WorkspaceReconciler) finalizeWorkspace(ctx context.Context, scope *reconcilex.Scope[*workspacesv1alpha1.Workspace]) error {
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
		message := "Waiting for WorkspaceExecs to stop and be removed: " + workspaceobj.NamedList(waiting)
		setDeletionBlockedCondition(workspace, workspacesv1alpha1.WorkspaceReasonWaitingForExecutions, message)

		return reconcilex.RequeueAfter(workspaceDependencyRequeue)
	}

	removed, err := r.removeHotMounts(ctx, workspace, mgrCfg.HotMountImage)
	if err != nil {
		return err
	}

	if !removed {
		setDeletionBlockedCondition(workspace, workspacesv1alpha1.WorkspaceReasonWaitingForHotMounts, "Waiting for Worktree hot-mount helper Pods to stop")
		return reconcilex.RequeueAfter(workspaceDependencyRequeue)
	}

	podStore := workspacemodel.NewRuntimePodStore(kube)
	pod, err := podStore.GetOneOf(ctx, workspace)
	if err != nil {
		if !errors.IsNotFound(err) {
			return fmt.Errorf("get runtime Pod while finalizing Workspace: %w", err)
		}
	} else if metav1.IsControlledBy(pod, workspace) {
		err := podStore.DeleteOneWithUID(ctx, pod)
		if err != nil {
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

	released, err := r.releaseClaims(ctx, workspace, mgrCfg.HotMountImage)
	if err != nil {
		return err
	}

	if !released {
		setDeletionBlockedCondition(workspace, workspacesv1alpha1.WorkspaceReasonWaitingForHotMounts, "Waiting for Worktree hot-mount cleanup Pods to finish")
		return reconcilex.RequeueAfter(workspaceDependencyRequeue)
	}

	archiveDone, err := r.cleanupWorkspaceArchive(ctx, workspace, mgrCfg.StorageArchive)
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

// releaseClaims keeps reservations while a runtime Pod exists. Once it and all
// hot-mount helpers and cleanup Pods are absent, the Workspace releases parent
// mounts and every Worktree holder. It returns false when the runtime Pod is
// absent but hot-mount teardown is still in progress.
func (r *WorkspaceReconciler) releaseClaims(ctx context.Context, workspace *workspacesv1alpha1.Workspace, runnerImage string) (bool, error) {
	err := r.APIReader.Get(ctx, workspacemodel.RuntimePodKeyOf(workspace), new(corev1.Pod))
	if err != nil {
		if !errors.IsNotFound(err) {
			return false, fmt.Errorf("get: %w", err)
		}
	} else {
		return true, nil
	}

	// removeHotMounts verifies helper and cleanup Pod absence through the API
	// reader; cached absence must not release another writer into an old mount.
	removed, err := r.removeHotMounts(ctx, workspace, runnerImage)
	if err != nil {
		return false, err
	}

	if !removed {
		return false, nil
	}

	err = r.releaseWorktreeMounts(ctx, workspace, nil)
	if err != nil {
		return false, err
	}

	err = r.releaseRepositoryMounts(ctx, workspace)
	if err != nil {
		return false, err
	}

	return true, nil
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

func (r *WorkspaceReconciler) publishPlanRejection(
	ctx context.Context,
	key types.NamespacedName,
	observedGeneration int64,
	resolved *workspaceobj.ResolvedWorkspace,
	rej *workspaceobj.PlanRejection,
) error {
	err := r.setWorkspaceStatusAtGeneration(ctx, key, observedGeneration, resolved, metav1.ConditionFalse, rej.Reason, rej.Message)
	if err != nil {
		return err
	}

	if rej.Retryable {
		return reconcilex.RequeueAfter(workspaceDependencyRequeue)
	}

	return reconcilex.Stop()
}

func (r *WorkspaceReconciler) resolveWorkspaceBase(ctx context.Context, workspace *workspacesv1alpha1.Workspace, mgrCfg workspaceobj.ReconciledManagerConfig) (*workspaceobj.ResolvedWorkspace, error) {
	resolved, err := workspaceobj.PlanPlatform(workspace, mgrCfg)
	if err != nil {
		return resolved, err
	}

	if resolved.Runtime.OS() == rcplatform.Darwin {
		return resolved, nil
	}

	environments, err := r.fetchEnvironments(ctx, workspace)
	if err != nil {
		if errors.IsNotFound(err) {
			return resolved, workspaceobj.RetryableRejection("EnvironmentNotFound", "Referenced WorkspaceEnvironment does not exist")
		}

		return nil, fmt.Errorf("get WorkspaceEnvironment: %w", err)
	}

	if reason, message := workspaceobj.ValidateEnvironments(workspace, resolved.Runtime.OS(), environments); reason != "" {
		return resolved, workspaceobj.PermanentRejection(reason, message)
	}

	resolved.Environments = environments
	if home, ok := lo.Find(environments, func(environment workspacesv1alpha1.WorkspaceEnvironment) bool {
		return environment.Spec.Scope != workspacesv1alpha1.EnvironmentScopePrefix
	}); ok {
		if reason, message := workspaceobj.ResolveHomeEnvironment(workspace, resolved, &home); reason != "" {
			return resolved, workspaceobj.RetryableRejection(reason, message)
		}

		reason, message, err := r.checkSystemReplay(ctx, workspace, resolved, &home)
		if err != nil {
			return nil, err
		}

		if reason != "" {
			return resolved, workspaceobj.PermanentRejection(reason, message)
		}
	} else {
		err := r.resolveWithoutEnvironment(ctx, workspace, resolved)
		if err != nil {
			return resolved, err
		}
	}

	if resolved.Image == "" {
		return resolved, workspaceobj.PermanentRejection(workspaceobj.ReasonImageRequired, "Workspace runtime image is empty")
	}

	reason, message, err := r.resolvePrefixEnvironments(ctx, workspace, resolved, environments)
	if err != nil {
		return nil, err
	}

	if reason != "" {
		if reason == workspaceobj.ReasonEnvironmentNotReady {
			return resolved, workspaceobj.RetryableRejection(reason, message)
		}

		return resolved, workspaceobj.PermanentRejection(reason, message)
	}

	return resolved, nil
}

//nolint:gocyclo // Each mount and projection has a distinct failure state reported to the Workspace.
func (r *WorkspaceReconciler) resolveWorkspaceDependencies(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace) (*workspaceobj.ResolvedWorkspace, error) {
	err := resolved.MountEnvironments(workspace)
	if err != nil {
		return nil, err
	}

	err = workspaceobj.PlanMountConstraints(workspace.Spec.Mounts, resolved.Runtime.OS(), resolved.LXCFSDir)
	if err != nil {
		return resolved, err
	}

	initializerNames := make(map[string]struct{})
	worktreeRootMountIndexes := make(map[string]int)
	hotWorktreeNames := make(map[string]struct{})

	runnerImage := r.effectiveManagerConfig(ctx, workspace, resolved).HotMountImage

	for _, mount := range workspace.Spec.Mounts {
		volume, volumeMount, claim, initializer, err := r.resolveWorkspaceMount(ctx, workspace.Namespace, mount, resolved.Runtime, runnerImage)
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
				return resolved, workspaceobj.PermanentRejection(reasonWorktreeDeleting, "Worktree changed while resolving the mount")
			}

			resolved.WorktreeMounts = append(resolved.WorktreeMounts, captured)
		}

		if resolved.Runtime.OS() == corev1.Linux && mount.WorktreeRef != nil {
			if _, duplicate := hotWorktreeNames[mount.WorktreeRef.Name]; duplicate {
				return resolved, workspaceobj.PermanentRejection("DuplicateHotMount", "A hot-mount Workspace can mount each Worktree only once")
			}

			hotWorktreeNames[mount.WorktreeRef.Name] = struct{}{}

			worktree := new(repositoriesv1alpha1.Worktree)

			err := r.Get(ctx, types.NamespacedName{Name: mount.WorktreeRef.Name, Namespace: workspace.Namespace}, worktree)
			if err != nil {
				return nil, fmt.Errorf("get Worktree mount mode: %w", err)
			}

			if worktrees.Deferred(worktree) {
				resolved.StaticWorktreeMounts = append(resolved.StaticWorktreeMounts, mount)
			} else {
				resolved.HotMounts = append(resolved.HotMounts, workspaceobj.HotWorktreeMount{
					Name:      mount.Name,
					Worktree:  mount.WorktreeRef.Name,
					Path:      path.Clean(mount.Path),
					ClaimName: volume.PersistentVolumeClaim.ClaimName,
					SubPath:   volumeMount.SubPath,
					ReadOnly:  mount.ReadOnly,
				})
				if claim != nil {
					resolved.WriteClaims = append(resolved.WriteClaims, *claim)
				}

				continue
			}
		}

		resolved.Volumes = append(resolved.Volumes, volume)

		resolved.VolumeMounts = append(resolved.VolumeMounts, volumeMount)

		if mount.WorktreeRef != nil && volumeMount.SubPath != "" {
			rootMountPath := resolved.Runtime.MountPath(worktrees.VolumeRootMountPath(mount.WorktreeRef.Name))
			if index, exists := worktreeRootMountIndexes[rootMountPath]; exists {
				// Native Git metadata is shared by every visible mount of the same
				// Worktree, so its hidden root must be writable when any mount is writable.
				if resolved.VolumeMounts[index].ReadOnly && !volumeMount.ReadOnly {
					resolved.VolumeMounts[index].Name = volumeMount.Name
					resolved.VolumeMounts[index].ReadOnly = false
				}
			} else {
				resolved.VolumeMounts = append(resolved.VolumeMounts, corev1.VolumeMount{
					Name:      volumeMount.Name,
					MountPath: rootMountPath,
					ReadOnly:  volumeMount.ReadOnly,
				})
				worktreeRootMountIndexes[rootMountPath] = len(resolved.VolumeMounts) - 1
			}
		}

		if claim != nil {
			resolved.WriteClaims = append(resolved.WriteClaims, *claim)
		}

		if initializer != nil {
			if resolved.Runtime.OS() == corev1.Windows {
				// Windows initializers execute inside the main runtime image.
				initializer.Image = resolved.Image
			}

			if _, exists := initializerNames[initializer.Name]; !exists {
				resolved.Initializers = append(resolved.Initializers, *initializer)
				initializerNames[initializer.Name] = struct{}{}
			}
		}
	}

	for index, reference := range workspace.Spec.ConfigMapRefs {
		configMap := new(corev1.ConfigMap)

		err := r.Get(ctx, types.NamespacedName{Name: reference.Name, Namespace: workspace.Namespace}, configMap)
		if err != nil {
			if errors.IsNotFound(err) {
				return resolved, workspaceobj.RetryableRejection("ConfigMapNotFound", fmt.Sprintf("Referenced ConfigMap %s does not exist", reference.Name))
			}

			return nil, fmt.Errorf("get Workspace ConfigMap: %w", err)
		}

		volumeName := fmt.Sprintf("config-%d", index)
		resolved.Volumes = append(resolved.Volumes, corev1.Volume{Name: volumeName, ConfigMap: &corev1.ConfigMapVolumeSource{Name: reference.Name}})
		resolved.VolumeMounts = append(resolved.VolumeMounts, corev1.VolumeMount{Name: volumeName, MountPath: resolved.Runtime.ConfigMapMountPath(reference.Name), ReadOnly: true})
	}

	for index, reference := range workspace.Spec.SecretRefs {
		secret := new(corev1.Secret)

		err := r.Get(ctx, types.NamespacedName{Name: reference.Name, Namespace: workspace.Namespace}, secret)
		if err != nil {
			if errors.IsNotFound(err) {
				return resolved, workspaceobj.RetryableRejection("SecretNotFound", fmt.Sprintf("Referenced Secret %s does not exist", reference.Name))
			}

			return nil, fmt.Errorf("get Workspace Secret: %w", err)
		}

		volumeName := fmt.Sprintf("secret-%d", index)
		resolved.Volumes = append(resolved.Volumes, corev1.Volume{Name: volumeName, Secret: &corev1.SecretVolumeSource{SecretName: reference.Name}})
		resolved.VolumeMounts = append(resolved.VolumeMounts, corev1.VolumeMount{Name: volumeName, MountPath: resolved.Runtime.SecretMountPath(reference.Name), ReadOnly: true})
	}

	credentials, err := r.resolveWorkspaceCredentials(ctx, workspace, resolved.Runtime)
	if err != nil {
		return resolved, err
	}

	resolved.ApplyCredentials(credentials)

	initializers, beforeStop, err := workspaceobj.PlanLifecycle(workspace.Spec.Lifecycle, resolved.Image)
	if err != nil {
		return nil, err
	}

	resolved.Initializers = append(resolved.Initializers, initializers...)
	resolved.BeforeStop = append(resolved.BeforeStop, beforeStop...)

	err = r.resolveWorkspaceServices(ctx, workspace, resolved)
	if err != nil {
		return resolved, err
	}

	resolved.ServiceAccount, resolved.AutomountSAToken = workspaceobj.PlanServiceAccount(workspace, resolved.Runtime.OS())

	return resolved, nil
}

func (r *WorkspaceReconciler) resolveWorkspaceMount(
	ctx context.Context,
	namespace string,
	mount workspacesv1alpha1.WorkspaceMount,
	platform rcplatform.Runtime,
	runnerImage string,
) (corev1.Volume, corev1.VolumeMount, *workspaceobj.WorkspaceWriteClaim, *workspaceobj.WorkspaceInitializer, error) {
	cleanPath, err := workspaceobj.PlanMountPath(mount)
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
				return volume, volumeMount, nil, nil, workspaceobj.RetryableRejection("WorktreeNotFound", fmt.Sprintf("Mounted Worktree %s does not exist", mount.WorktreeRef.Name))
			}

			return volume, volumeMount, nil, nil, fmt.Errorf("get mounted Worktree: %w", err)
		}

		if worktrees.MountsClosed(worktree) {
			return volume, volumeMount, nil, nil, workspaceobj.PermanentRejection(reasonWorktreeDeleting, fmt.Sprintf("Mounted Worktree %s is being deleted or has lost its storage", worktree.Name))
		}

		ready := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
		worktreeReady := ready != nil && ready.Status == metav1.ConditionTrue
		deferred := worktrees.Deferred(worktree)

		volumeReady := meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionVolumeReady)

		if (!worktreeReady && (!deferred || !volumeReady)) || worktree.Status.VolumeClaimName == "" {
			return volume, volumeMount, nil, nil, workspaceobj.RetryableRejection("WorktreeNotReady", fmt.Sprintf("Mounted Worktree %s is not ready", worktree.Name))
		}

		volume.PersistentVolumeClaim = &corev1.PersistentVolumeClaimVolumeSource{ClaimName: worktree.Status.VolumeClaimName, ReadOnly: mount.ReadOnly}

		cleanWorktreePath := path.Clean(worktree.Status.WorktreePath)
		if cleanWorktreePath != repositoryRootMountPath {
			volumeMount.SubPath = strings.TrimPrefix(cleanWorktreePath, repositoryRootMountPath+"/")
		}

		var initializer *workspaceobj.WorkspaceInitializer

		if deferred && !worktreeReady {
			if mount.ReadOnly {
				return volume, volumeMount, nil, nil, workspaceobj.RetryableRejection("WorktreeNotReady", "Deferred Worktree initialization requires a writable mount")
			}

			initializer = &workspaceobj.WorkspaceInitializer{
				Name:   worktrees.ContainerName(worktree.Namespace, worktree.Name, worktree.UID),
				Image:  runnerImage,
				Action: worktrees.Action(worktree.Spec.Branch, volumeMount.MountPath),
			}
			if platform.OS() == corev1.Windows {
				initializer.Action = worktrees.WindowsAction(worktree.Spec.Branch, volumeMount.MountPath)
			}
		}

		if !mount.ReadOnly {
			claim := &workspaceobj.WorkspaceWriteClaim{Worktree: worktree.Name}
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
				return volume, volumeMount, nil, nil, workspaceobj.RetryableRejection("RepositoryNotFound", fmt.Sprintf("Mounted Repository %s does not exist", mount.RepositoryRef.Name))
			}

			return volume, volumeMount, nil, nil, fmt.Errorf("get mounted Repository: %w", err)
		}

		ready := meta.FindStatusCondition(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
		if ready == nil || ready.Status != metav1.ConditionTrue || repository.Status.VolumeClaimName == "" {
			return volume, volumeMount, nil, nil, workspaceobj.RetryableRejection("RepositoryNotReady", fmt.Sprintf("Mounted Repository %s is not ready", repository.Name))
		}

		volume.PersistentVolumeClaim = &corev1.PersistentVolumeClaimVolumeSource{ClaimName: repository.Status.VolumeClaimName, ReadOnly: true}
		volumeMount.ReadOnly = true

		return volume, volumeMount, nil, nil, nil
	}

	return volume, volumeMount, nil, nil, workspaceobj.PermanentRejection("InvalidMount", fmt.Sprintf("Mount %s has no source", mount.Name))
}

func workspaceProcessState(ctx context.Context, kubeClient client.Reader, workspace *workspacesv1alpha1.Workspace) (bool, bool, *metav1.Time, error) {
	processes, err := listWorkspaceProcesses(ctx, kubeClient, workspace)
	return processes.Active > 0, processes.Any, processes.LastCompletion, err
}

func listWorkspaceProcesses(ctx context.Context, kubeClient client.Reader, workspace *workspacesv1alpha1.Workspace) (workspaceobj.WorkspaceProcesses, error) {
	// The target index is a cache index and a CRD selectable field, so both the
	// cache and an uncached reader avoid transferring the whole namespace.
	processes, err := workspacemodel.NewExecStore(reconcilex.NewKube(nil, reconcilex.WithLiveReader(kubeClient))).ListManyInWorkspace(ctx, workspace)
	if err != nil {
		return workspaceobj.WorkspaceProcesses{}, fmt.Errorf("list Workspace processes: %w", err)
	}

	summary := workspaceobj.WorkspaceProcesses{Any: workspace.Status.LastExecutionCompletedAt != nil, LastCompletion: workspace.Status.LastExecutionCompletedAt.DeepCopy()}

	for index := range processes {
		process := &processes[index]
		summary.Any = true
		if !process.Status.Phase.Terminal() {
			summary.Active++
		}

		if process.Status.CompletedAt != nil && (summary.LastCompletion == nil || process.Status.CompletedAt.After(summary.LastCompletion.Time)) {
			summary.LastCompletion = process.Status.CompletedAt.DeepCopy()
		}
	}

	return summary, nil
}

func ensureWorkspaceAccess(ctx context.Context, kubeClient client.Client, namespace string) error {
	applyOpts := []client.ApplyOption{
		client.FieldOwner(workspaceAccessFieldOwner),
		client.ForceOwnership,
	}
	key := client.ObjectKey{Namespace: namespace, Name: workspaceobj.DefaultWorkspaceServiceAccount}

	existingSA := new(corev1.ServiceAccount)

	err := kubeClient.Get(ctx, key, existingSA)
	if err != nil {
		if !errors.IsNotFound(err) {
			return fmt.Errorf("get Workspace ServiceAccount: %w", err)
		}

		serviceAccount := corev1ac.ServiceAccount(workspaceobj.DefaultWorkspaceServiceAccount, namespace)

		err = kubeClient.Apply(ctx, serviceAccount, applyOpts...)
		if err != nil {
			return fmt.Errorf("ensure Workspace ServiceAccount: %w", err)
		}
	}

	desiredRules := workspaceobj.AccessRoleRules()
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

		role := rbacv1ac.Role(workspaceobj.DefaultWorkspaceServiceAccount, namespace).WithRules(ruleConfigs...)

		err = kubeClient.Apply(ctx, role, applyOpts...)
		if err != nil {
			return fmt.Errorf("ensure Workspace Role: %w", err)
		}
	}

	desiredRoleRef := rbacv1.RoleRef{
		APIGroup: rbacv1.GroupName,
		Kind:     "Role",
		Name:     workspaceobj.DefaultWorkspaceServiceAccount,
	}
	desiredSubjects := []rbacv1.Subject{
		{
			Kind:      "ServiceAccount",
			Name:      workspaceobj.DefaultWorkspaceServiceAccount,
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

	roleBinding := rbacv1ac.RoleBinding(workspaceobj.DefaultWorkspaceServiceAccount, namespace).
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
			Name:      workspaceobj.DefaultWorkspaceServiceAccount,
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

func (r *WorkspaceReconciler) setWorkspaceStatus(
	ctx context.Context,
	key types.NamespacedName,
	resolved *workspaceobj.ResolvedWorkspace,
	readyStatus metav1.ConditionStatus,
	reason string,
	message string,
) error {
	var generation int64
	if resolved != nil {
		generation = resolved.ObservedGeneration
	}

	return r.setWorkspaceStatusAtGeneration(ctx, key, generation, resolved, readyStatus, reason, message)
}

func (r *WorkspaceReconciler) setWorkspaceStatusAtGeneration(
	ctx context.Context,
	key types.NamespacedName,
	observedGeneration int64,
	resolved *workspaceobj.ResolvedWorkspace,
	readyStatus metav1.ConditionStatus,
	reason string,
	message string,
) error {
	return r.setWorkspaceStatusAtGenerationWithPod(ctx, key, observedGeneration, resolved, readyStatus, reason, message, nil)
}

func (r *WorkspaceReconciler) setWorkspaceStatusAtGenerationWithPod(
	ctx context.Context,
	key types.NamespacedName,
	observedGeneration int64,
	resolved *workspaceobj.ResolvedWorkspace,
	readyStatus metav1.ConditionStatus,
	reason string,
	message string,
	runtimePodName *string,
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
	workspaceobj.UpdateWorkspaceLifecycleTimestamps(current, previousReady, readyStatus, reason, now)

	generation := observedGeneration
	if generation <= 0 {
		generation = current.Generation
	}

	current.Status.ObservedGeneration = generation
	if resolved != nil {
		current.Status.DataPlane = resolved.DataPlaneStatus
		workspaceobj.ApplyDockerStatus(current, resolved)
		workspaceobj.ApplyStorageArchiveStatus(current, resolved)
	}

	if current.Spec.OS == rcplatform.Darwin {
		current.Status.HomeVolumeClaimName = ""
		current.Status.HomeStorageCapacity = nil
	} else if resolved != nil && resolved.HomeClaimName != "" {
		current.Status.HomeVolumeClaimName = resolved.HomeClaimName
		if resolved.HomeStorageCapacity != nil {
			current.Status.HomeStorageCapacity = resolved.HomeStorageCapacity
		}
	}

	if resolved != nil {
		if current.Status.RuntimeImage == "" {
			current.Status.RuntimeImage = resolved.Image
		}

		current.Status.Environments = resolved.PinEnvironments(current)

		switch {
		case runtimePodName != nil:
			current.Status.RuntimePodName = *runtimePodName
			if *runtimePodName == "" {
				current.Status.AllocatedResources = nil
				meta.RemoveStatusCondition(&current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionResourcesResizing)
			}
		case reason == workspaceobj.ReasonSuspended || reason == workspacesv1alpha1.WorkspaceReasonRuntimeMissing:
			current.Status.RuntimePodName = ""
			current.Status.AllocatedResources = nil
			meta.RemoveStatusCondition(&current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionResourcesResizing)
		case reason == "Replacing":
			current.Status.AllocatedResources = nil
			meta.RemoveStatusCondition(&current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionResourcesResizing)
		case readyStatus == metav1.ConditionTrue || slices.Contains([]string{
			workspaceobj.ReasonStarting,
			reasonNotReady,
			workspacesv1alpha1.WorkspaceReasonUnschedulable,
		}, reason):
			if current.Status.RuntimePodName == "" {
				current.Status.RuntimePodName = current.Name
			}
		}

		workspaceobj.ApplyWorkspaceResizeStatus(current, resolved, generation)

		outdatedStatus := metav1.ConditionFalse
		outdatedReason := "Current"

		outdatedMessage := "Workspace matches its source Environment revision"
		if resolved.Environment == "" {
			outdatedMessage = "Workspace uses its desired image"
		}

		switch {
		case resolved.Outdated:
			outdatedStatus = metav1.ConditionTrue
			outdatedReason = "EnvironmentAdvanced"
			outdatedMessage = "Workspace uses an older Environment revision or image"
		case resolved.ImageChangePending():
			outdatedStatus = metav1.ConditionTrue
			outdatedReason = workspacesv1alpha1.WorkspaceReasonImageChangePending
			outdatedMessage = fmt.Sprintf("Workspace moves to image %s at its next start", resolved.DesiredImage)
		case resolved.ManagerConfigOutdated:
			outdatedStatus = metav1.ConditionTrue
			outdatedReason = reasonManagerConfigChanged
			outdatedMessage = "Manager runtime defaults changed; updated settings apply at the next start"
		}

		meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
			Type: workspacesv1alpha1.WorkspaceConditionOutdated, Status: outdatedStatus,
			ObservedGeneration: generation, Reason: outdatedReason, Message: outdatedMessage,
		})
	}

	if readyStatus == metav1.ConditionTrue || reason == workspaceobj.ReasonSuspended {
		meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
			Type: workspacesv1alpha1.WorkspaceConditionDegraded, Status: metav1.ConditionFalse,
			ObservedGeneration: generation, Reason: reason, Message: message,
		})
	}

	if resolved != nil && resolved.StorageReady != nil {
		storage := *resolved.StorageReady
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

func workspaceForProcess(_ context.Context, object client.Object) []reconcile.Request {
	process, ok := object.(*workspacesv1alpha1.WorkspaceExec)
	if !ok || process.Spec.TargetRef.Kind != workspacesv1alpha1.WorkspaceExecTargetWorkspace {
		return nil
	}

	return []reconcile.Request{{Name: process.Spec.TargetRef.Name, Namespace: process.Namespace}}
}

// resolveWithoutEnvironment resolves a Workspace without a Home environment:
// a blank Workspace, or one cloned through the removed spec.environmentRef.
func (r *WorkspaceReconciler) resolveWithoutEnvironment(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace) error {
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
		resolved.Revision = revision
		if resolved.Image == "" {
			resolved.Image = home.Annotations[workspaceobj.WorkspaceImageAnnotation]
		}

		return nil
	}

	return workspaceobj.PlanBlankWorkspace(workspace, resolved)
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

	revision, err := strconv.ParseInt(home.Annotations[workspaceobj.WorkspaceRevisionAnnotation], 10, 64)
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
