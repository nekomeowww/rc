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
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/samber/lo"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/clock"
	"k8s.io/utils/ptr"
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
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/metrics"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	repositoryaccess "github.com/nekomeowww/rc/internal/repositoryaccess"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/internal/workspacemodel"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/cfval"
	k8sconditions "github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	reasonWorktreeDeleting               = workspacemodel.ReasonWorktreeDeleting
	workspaceDependencyRequeue           = 2 * time.Second
	workspaceFinalizer                   = worktrees.WorkspaceCleanupFinalizer
	legacyWorkspaceWriteClaimsAnnotation = "workspaces.rc.ayaka.io/write-claims"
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

	// The live configuration store validates startup and every reload.
	if r.Config.Current() == nil {
		defaults := managerconfig.RuntimeConfig{
			RunnerImage:         r.RunnerImage,
			DarwinWorkspaceRoot: r.DarwinWorkspaceRoot,
			LXCFSDir:            r.LXCFSDir,
		}
		err := defaults.ValidateWorkspaceDefaults()
		if err != nil {
			return err
		}
		if r.GPUResources == (workspaceobj.GPUResourceNames{}) {
			r.GPUResources = workspaceobj.DefaultGPUResourceNames()
		}

		err = r.GPUResources.Validate()
		if err != nil {
			return err
		}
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

type workspaceContext = reconcilex.Context[*workspacesv1alpha1.Workspace]

//nolint:gocyclo,nestif // Keep the ordering of admission, image checkpoints and storage writes visible at the decision site.
func (r *WorkspaceReconciler) reconcileWorkspace(ctx *workspaceContext) error {
	workspace := ctx.Object()
	cfg := r.resolveManagerConfig(ctx, workspace)

	// Release claims before dependency checks. A missing dependency must not keep
	// a reservation after the runtime Pod is gone. The API reader verifies absence.
	_, err := workspacemodel.NewRuntimePodStore(ctx.Kube()).GetOneOf(ctx, workspace)
	if err != nil && !errors.IsNotFound(err) {
		return fmt.Errorf("get Workspace runtime Pod before releasing mounts: %w", err)
	}
	if errors.IsNotFound(err) {
		removed, err := r.removeHotMounts(ctx, workspace, cfg.HotMountImage)
		if err != nil {
			return err
		}
		// The running branch must publish RuntimeMissing once. Overwriting Ready
		// here would erase the evidence that a previously healthy Pod vanished.
		reportLoss := workspace.Spec.DesiredState != workspacesv1alpha1.WorkspaceDesiredStateSuspended &&
			workspace.Status.RuntimePodName != "" &&
			meta.IsStatusConditionTrue(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		if removed {
			err = r.releaseWorktreeMounts(ctx, workspace, nil)
			if err != nil {
				return err
			}

			err = r.releaseRepositoryMounts(ctx, workspace)
			if err != nil {
				return err
			}
		} else if !reportLoss {
			err = r.setWorkspaceStatusAtGeneration(ctx, ctx.Key(), ctx.Generation(), nil, metav1.ConditionFalse, reasonUnmounting, "Previous Workspace Worktree mounts are stopping")
			if err != nil {
				return err
			}

			return reconcilex.RequeueAfter(workspaceDependencyRequeue)
		}
	}

	// Losing a Worktree or Environment must not hide a terminal runtime
	// or block its cleanup.
	if workspace.Spec.DesiredState != workspacesv1alpha1.WorkspaceDesiredStateSuspended {
		kube := ctx.Kube()
		podStore := workspacemodel.NewRuntimePodStore(kube)
		pod, err := podStore.GetOneOf(ctx, workspace)
		if err != nil && !errors.IsNotFound(err) {
			return fmt.Errorf("get: %w", err)
		}
		if err == nil && metav1.IsControlledBy(pod, workspace) && k8sconditions.IsPodTerminal(pod) {
			bound, err := workspacemodel.NewExecStore(kube).HasActiveOnPod(ctx, workspace, pod)
			if err != nil {
				return fmt.Errorf("list: %w", err)
			}

			plan := workspaceobj.PlanTerminalRuntime(pod, bound)

			err = r.persistTerminalRuntimePlan(ctx, workspace, ctx.Generation(), plan)
			if err != nil {
				return err
			}

			if !plan.Replace {
				return reconcilex.RequeueAfter(workspaceDependencyRequeue)
			}
			// Do not release write reservations until the old runtime AND every helper
			// have disappeared. Failed helpers require their existing node cleanup Pods.
			removed, err := r.removeHotMounts(ctx, workspace, cfg.HotMountImage)
			if err != nil {
				return err
			}

			if !removed {
				plan.Message += "; waiting for old Worktree mounts to unmount"

				err = r.persistTerminalRuntimePlan(ctx, workspace, ctx.Generation(), plan)
				if err != nil {
					return err
				}

				return reconcilex.RequeueAfter(workspaceDependencyRequeue)
			}

			if pod.DeletionTimestamp.IsZero() {
				err = podStore.DeleteOneWithUID(ctx, pod)
				if err != nil {
					return fmt.Errorf("delete terminal Workspace runtime Pod: %w", err)
				}
			}

			return reconcilex.RequeueAfter(workspaceDependencyRequeue)
		}
	}

	environments := workspacemodel.EnvironmentQuery{Reader: r.Client, LiveReader: r.APIReader}
	resolved, err := environments.ResolveRuntimeInputs(ctx, workspace, cfg)
	if rej, ok := workspaceobj.AsPlanRejection(err); ok {
		// A later Prefix rejection cannot invalidate a completed Home comparison.
		// Publish only the conditions, leaving the last committed pins intact.
		ready := metav1.Condition{
			Type:               workspacesv1alpha1.WorkspaceConditionReady,
			ObservedGeneration: ctx.Generation(),
			Status:             metav1.ConditionFalse,
			Reason:             rej.Reason,
			Message:            rej.Message,
		}
		err = r.writeWorkspaceStatus(ctx, ctx.Key(), nil, ready, resolved.ImageDriftCondition())
		if err != nil {
			return err
		}
		if rej.Retryable {
			return reconcilex.RequeueAfter(workspaceDependencyRequeue)
		}

		return reconcilex.Stop()
	}
	if err != nil {
		return err
	}

	update := workspaceobj.WorkspaceStatusUpdate{
		Generation:   ctx.Generation(),
		Image:        resolved.Image,
		Environments: resolved.PinEnvironments(workspace),
		Outdated:     resolved.ImageDriftCondition(),
	}

	// A candidate name alone does not prove that a Home was ever created.
	var (
		home     *corev1.PersistentVolumeClaim
		homeName string
	)
	if resolved.Runtime.OS() != rcplatform.Darwin {
		homeName, home, err = volumeclaim.Resolve(ctx, r.APIReader, workspace, volumeclaim.WorkspaceHome, 0, workspace.Status.HomeVolumeClaimName)
		if volumeclaim.IsConflict(err) {
			update.StorageReady = workspaceobj.StorageReadyCondition(metav1.ConditionFalse, workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error())
			return r.setNotReady(ctx, ctx.Key(), update, workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error(), reconcilex.Stop())
		}
		if err != nil {
			return fmt.Errorf("get Workspace home PersistentVolumeClaim: %w", err)
		}
	}

	// Only a new clone needs its source. A recorded missing Home must
	// reach the lost-volume or archived-volume handling below.
	if home == nil && resolved.SourceClaimName != "" && workspaceobj.NeedsHomeProvisioning(workspace) {
		sourceClaim, err := workspacemodel.GetCloneSource(ctx, r.APIReader, resolved.SourceEnvironment, resolved.SourceClaimName)
		if rej, ok := workspaceobj.AsPlanRejection(err); ok {
			statusErr := r.setWorkspaceStatusAtGeneration(ctx, ctx.Key(), ctx.Generation(), &update, metav1.ConditionFalse, rej.Reason, rej.Message)
			if statusErr != nil {
				return statusErr
			}
			if rej.Retryable {
				return reconcilex.RequeueAfter(workspaceDependencyRequeue)
			}

			return reconcilex.Stop()
		}
		if err != nil {
			return err
		}

		resolved.HomeVolume.CloneFrom = cfval.Inherited(ptr.Deref(sourceClaim.Spec.VolumeMode, corev1.PersistentVolumeFilesystem))
	}

	// Plan RuntimeClass capabilities and placement before claiming a WarmPool
	// Pod or creating the home PVC so incompatible requests fail fast with no
	// side effects. Existing home PVCs validate against their actual volumeMode
	// rather than hot-reloaded defaults for newly created homes.
	runtimeDefs, err := listRuntimeDefinitions(ctx, r.Client)
	if err != nil {
		return err
	}

	err = resolved.ResolveRuntime(workspace, home, runtimeDefs)
	if rej, ok := workspaceobj.AsPlanRejection(err); ok {
		statusErr := r.setWorkspaceStatusAtGeneration(ctx, ctx.Key(), ctx.Generation(), &update, metav1.ConditionFalse, rej.Reason, rej.Message)
		if statusErr != nil {
			return statusErr
		}
		if rej.Retryable {
			return reconcilex.RequeueAfter(workspaceDependencyRequeue)
		}

		return reconcilex.Stop()
	}
	if err != nil {
		return err
	}

	suspend := workspaceobj.PlanDesiredState(workspace.Spec) == workspacesv1alpha1.WorkspaceDesiredStateSuspended
	// ADR 0011: keep the running Pod's image until it stops. An empty
	// pin is filled by the first status publication.
	if !suspend && workspace.Status.RuntimeImage != "" && resolved.ImageChangePending() {
		_, err := workspacemodel.NewRuntimePodStore(ctx.Kube()).GetOneOf(ctx, workspace)
		if errors.IsNotFound(err) {
			// Commit the image before adoption or creation so the next pass
			// computes the same topology hash even after an interruption.
			err := r.recordRuntimeImage(ctx, ctx.Key(), resolved.DesiredImage)
			if err != nil {
				return err
			}

			resolved.Image = resolved.DesiredImage
			update.Image = resolved.Image
			update.Outdated = nil
		} else if err != nil {
			return fmt.Errorf("get Workspace runtime Pod before an image change: %w", err)
		}
	}

	poolName := workspaceobj.WorkspaceWarmPoolName(workspace, cfg.DefaultWarmPool())
	if workspace.Status.RuntimePodName == "" && workspace.Status.HomeVolumeClaimName == "" {
		warmPoolStore := workspacemodel.NewWarmPoolStore(ctx.Kube())

		// Idempotency: if a previous attempt already adopted a warm Pod for this
		// Workspace before Status().Update succeeded, finish binding that Pod
		// rather than claiming a second one.
		candidate, err := warmPoolStore.GetClaimedOneOf(ctx, workspace)
		if err != nil {
			return err
		}

		var selectedHome *corev1.PersistentVolumeClaim
		if candidate == nil && resolved.RuntimeDef != nil && workspaceobj.WorkspaceEligibleForWarmPool(workspace, resolved, poolName) {
			candidates, err := warmPoolStore.ListMatchingPods(ctx, workspace, poolName, warmPoolTemplateHashAnnotation, resolved)
			if err != nil {
				return err
			}

			for i := range candidates {
				idle := &candidates[i]
				home, dockerUID, err := warmPoolStore.FindWarmVolumes(ctx, idle, poolName, resolved)
				if err != nil {
					return err
				}
				if home == nil {
					continue
				}

				idle.OwnerReferences = nil

				err = controllerutil.SetControllerReference(workspace, idle, r.Scheme)
				if err != nil {
					return fmt.Errorf("set Workspace owner on warm Pod %s: %w", idle.Name, err)
				}

				if idle.Labels == nil {
					idle.Labels = map[string]string{}
				}

				idle.Labels[workspaceobj.WorkspaceManagedByLabel] = workspace.Name
				idle.Labels[workspaceobj.WarmPoolStateLabel] = warmPoolStateClaimed

				if idle.Annotations == nil {
					idle.Annotations = map[string]string{}
				}

				idle.Annotations[warmPoolAdoptedTopologyPendingAnnotation] = warmPoolTopologyPendingValue

				idle.Annotations[warmPodUIDAnnotation] = string(idle.UID)
				idle.Annotations[warmHomeUIDAnnotation] = string(home.UID)
				if dockerUID != "" {
					idle.Annotations[warmDockerUIDAnnotation] = string(dockerUID)
				}

				err = r.Update(ctx, idle)
				if err != nil {
					if errors.IsConflict(err) || errors.IsNotFound(err) {
						continue
					}

					return fmt.Errorf("adopt warm Pod %s: %w", idle.Name, err)
				}

				candidate = idle
				selectedHome = home

				break
			}
		}
		if candidate != nil {
			if uid, recorded := candidate.Annotations[warmPodUIDAnnotation]; recorded && uid != string(candidate.UID) {
				return fmt.Errorf("adopted Pod %s changed identity", candidate.Name)
			}

			homePVCName := workspaceobj.PodHomeClaimName(candidate)
			if homePVCName == "" {
				return fmt.Errorf("adopted warm Pod %s has no home PVC", candidate.Name)
			}

			dockerPVCName := workspaceobj.PodDockerClaimName(candidate)

			// The initial transfer uses the checked Home's resource version.
			// Recovery reads both claims live using identities recorded on the Pod.
			volumes := []workspacemodel.WarmVolumeRef{
				{Name: homePVCName, UIDAnnotation: warmHomeUIDAnnotation, Observed: selectedHome},
				{Name: dockerPVCName, UIDAnnotation: warmDockerUIDAnnotation},
			}
			for _, volume := range volumes {
				if volume.Name == "" {
					continue
				}

				pvc, err := warmPoolStore.GetAdoptedVolume(ctx, workspace, candidate, volume)
				if err != nil {
					return err
				}
				if metav1.IsControlledBy(pvc, workspace) {
					continue
				}

				pvc.OwnerReferences = nil

				err = controllerutil.SetControllerReference(workspace, pvc, r.Scheme)
				if err != nil {
					return fmt.Errorf("set Workspace owner on warm PVC %s: %w", pvc.Name, err)
				}

				if pvc.Labels == nil {
					pvc.Labels = map[string]string{}
				}

				pvc.Labels[workspaceobj.WorkspaceManagedByLabel] = workspace.Name
				pvc.Labels[workspaceobj.WarmPoolStateLabel] = warmPoolStateClaimed
				if pvc.Name == dockerPVCName {
					pvc.Labels[workspaceobj.WorkspaceVolumeRoleLabel] = workspaceobj.WorkspaceVolumeRoleEphemeralDocker
				}

				err = r.Update(ctx, pvc)
				if err != nil {
					return fmt.Errorf("transfer ownership of warm PVC %s: %w", pvc.Name, err)
				}
			}

			current := new(workspacesv1alpha1.Workspace)

			err = r.APIReader.Get(ctx, client.ObjectKeyFromObject(workspace), current)
			if err != nil {
				return fmt.Errorf("re-fetch Workspace after warm Pod claim: %w", err)
			}

			if current.UID != workspace.UID {
				return fmt.Errorf("workspace %s changed identity during adoption", workspace.Name)
			}

			current.Status.RuntimePodName = candidate.Name
			current.Status.HomeVolumeClaimName = homePVCName

			if current.Status.RuntimeImage == "" && len(candidate.Spec.Containers) > 0 {
				current.Status.RuntimeImage = candidate.Spec.Containers[0].Image
			}

			err = r.Status().Update(ctx, current)
			if err != nil {
				return fmt.Errorf("record claimed warm Pod on Workspace status: %w", err)
			}

			logf.FromContext(ctx).Info("Claimed warm pool Pod for Workspace",
				"workspace", workspace.Name,
				"pool", candidate.Labels[workspaceobj.WarmPoolNameLabel],
				"pod", candidate.Name,
				"homePVC", homePVCName)

			return reconcilex.NextLoop()
		}
	}

	if resolved.Runtime.OS() != rcplatform.Darwin {
		resolved.HomeClaimName = homeName
		update.HomeClaimName = homeName
		update.Environments = resolved.PinEnvironments(workspace)
		key := ctx.Key()

		waitForHome := false
		switch {
		case home == nil && workspaceobj.NeedsHomeProvisioning(workspace):
			retryKey := admissionRetryKey(workspace, admissionObjectHome)
			if retryAfter, pending := r.admissionRetries.pending(retryKey); pending {
				return reconcilex.RequeueAfter(retryAfter)
			}

			update.StorageReady = workspaceobj.StorageReadyCondition(metav1.ConditionFalse, reasonProvisioning, "Workspace home volume is provisioning")

			home = workspaceobj.BuildHomeVolumeClaim(workspace, resolved)
			err := controllerutil.SetControllerReference(workspace, home, r.Scheme)
			if err != nil {
				return fmt.Errorf("create Workspace home PersistentVolumeClaim: set Workspace owner on home PersistentVolumeClaim: %w", err)
			}

			err = r.Create(ctx, home)
			if err != nil {
				if !admissionRejected(err) {
					return fmt.Errorf("create Workspace home PersistentVolumeClaim: %w", err)
				}

				message := admissionRejectionMessage("Workspace home PersistentVolumeClaim", err)
				logf.FromContext(ctx).Info("API server rejected Workspace home PersistentVolumeClaim", "name", resolved.HomeClaimName, "message", err.Error())

				update.StorageReady = workspaceobj.StorageReadyCondition(metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, message)
				// A recorded home name is creation evidence; a missing recorded
				// home is reported as lost. Record it only once the PVC exists.
				update.HomeClaimName = ""
				resolved.HomeClaimName = ""
				update.Environments = resolved.PinEnvironments(workspace)

				return r.setNotReady(ctx, key, update, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, message, reconcilex.RequeueAfter(r.admissionRetries.record(retryKey)))
			}

			r.admissionRetries.clear(retryKey)
			logf.FromContext(ctx).Info("Created Workspace home PersistentVolumeClaim", "name", home.Name)

			waitForHome = true
		case home == nil:
			if workspaceobj.HomeRecoverableFromArchive(workspace) {
				// Home PVC was intentionally deleted after verified S3 archiving,
				// or an incomplete restore PVC disappeared while a durable S3
				// snapshot is still available to revert to Archived.
				update.StorageReady = workspaceobj.StorageReadyCondition(metav1.ConditionTrue, "Archived", "Workspace home volume is archived in S3")

				break
			}

			// A recorded home is durable creation evidence. Recreating it would
			// silently replace home state and transcripts with an empty or newer clone.
			message := fmt.Sprintf("Workspace home PVC %s is missing; restore it or recreate the Workspace", resolved.HomeClaimName)
			update.StorageReady = workspaceobj.StorageReadyCondition(metav1.ConditionFalse, workspacesv1alpha1.ReasonVolumeClaimLost, message)

			return r.setNotReady(ctx, key, update, workspacesv1alpha1.ReasonVolumeClaimLost, message, reconcilex.Stop())
		default:
			resolved.HomeBlockVolume = resolved.RuntimeDef.HomeVolume.Effective == corev1.PersistentVolumeBlock

			// A home holds the Home environment it was created from, so another
			// Home environment cannot take it over.
			if rej, ok := workspaceobj.AsPlanRejection(workspaceobj.PlanHomeEnvironmentMatch(home, resolved)); ok {
				statusErr := r.setWorkspaceStatusAtGeneration(ctx, key, ctx.Generation(), nil, metav1.ConditionFalse, rej.Reason, rej.Message)
				if statusErr != nil {
					return statusErr
				}
				if rej.Retryable {
					return reconcilex.RequeueAfter(workspaceDependencyRequeue)
				}

				return reconcilex.Stop()
			}

			resolved.RestoreImageFromHome(workspace, home)
			update.Image = resolved.Image
			update.Environments = resolved.PinEnvironments(workspace)
			update.Outdated = resolved.ImageDriftCondition()

			if home.Status.Phase == corev1.ClaimBound {
				update.StorageReady = workspaceobj.StorageReadyCondition(metav1.ConditionTrue, workspacesv1alpha1.ReasonVolumeClaimBound, fmt.Sprintf("Workspace home PVC %s is bound", home.Name))

				capacity, resizeCond, resizeErr := reconcilePersistentVolumeClaimSize(ctx, r.Client, home, resolved.Storage.Size)
				if resizeErr != nil {
					return resizeErr
				}

				update.HomeStorageCapacity = capacity
				update.StorageResize = &workspaceobj.ResizeObservation{Condition: resizeCond}

				break
			}

			failureReason, failureMessage, failureErr := persistentVolumeClaimFailure(ctx, r.Client, home)
			if failureErr != nil {
				return failureErr
			}

			if failureReason != "" {
				update.StorageReady = workspaceobj.StorageReadyCondition(metav1.ConditionFalse, failureReason, failureMessage)
				return r.setNotReady(ctx, key, update, failureReason, failureMessage, reconcilex.Stop())
			}

			waitForConsumer, err := bindsOnFirstConsumer(ctx, r.Client, home)
			if err != nil {
				return err
			}

			if waitForConsumer {
				// WaitForFirstConsumer StorageClasses (such as TopoLVM or local-path)
				// bind only once a Pod mounts the claim; proceed so the runtime Pod
				// can be created and trigger binding.
				update.StorageReady = workspaceobj.StorageReadyCondition(metav1.ConditionFalse, "WaitingForFirstConsumer", fmt.Sprintf("Workspace home PVC %s is waiting for a consumer Pod to bind", home.Name))
				break
			}

			update.StorageReady = workspaceobj.StorageReadyCondition(metav1.ConditionFalse, reasonProvisioning, "Workspace home volume is provisioning")
			waitForHome = true
		}

		if waitForHome {
			// Record the pins before creating their volumes, so they can provision
			// in parallel with Home and retries follow the same revisions.
			err := r.setWorkspaceStatus(ctx, key, &update, metav1.ConditionFalse, reasonProvisioning, "Workspace home volume is provisioning")
			if err != nil {
				return err
			}

			// Provision Prefix volumes in parallel with Home only after recording their pins.
			for _, prefix := range resolved.Prefixes {
				switch prefix.Pinned.Materialization {
				case workspacesv1alpha1.EnvironmentMaterializationClone, workspacesv1alpha1.EnvironmentMaterializationReplay:
					err := r.createEnvironmentClaim(ctx, workspace, prefix)
					if err != nil {
						return err
					}
				case workspacesv1alpha1.EnvironmentMaterializationImage:
				}
			}

			return reconcilex.Stop()
		}
	}

	var deps workspaceobj.PodDependencies

	err = deps.MountEnvironments(resolved, workspace)
	if err != nil {
		return err
	}

	err = workspaceobj.PlanMountConstraints(workspace.Spec.Mounts, resolved.Runtime.OS(), resolved.LXCFSDir)
	if rej, ok := workspaceobj.AsPlanRejection(err); ok {
		statusErr := r.setWorkspaceStatusAtGeneration(ctx, ctx.Key(), ctx.Generation(), &update, metav1.ConditionFalse, rej.Reason, rej.Message)
		if statusErr != nil {
			return statusErr
		}
		if rej.Retryable {
			return reconcilex.RequeueAfter(workspaceDependencyRequeue)
		}

		return reconcilex.Stop()
	}
	if err != nil {
		return err
	}

	mounts := workspacemodel.MountQuery{
		Reader:      r.Client,
		LiveReader:  r.APIReader,
		Image:       resolved.Image,
		Namespace:   workspace.Namespace,
		Runtime:     resolved.Runtime,
		RunnerImage: cfg.HotMountImage,
	}

	// Suspension may proceed with the mounts observed before admission closed.
	projected, err := mounts.ResolvePodMounts(ctx, &workspace.Spec)

	if rej, ok := workspaceobj.AsPlanRejection(err); ok {
		// A closing Worktree refuses new mounts. Stopping its consumer uses only
		// live Pod identity and existing reservations, never a partial Pod spec.
		if suspend && rej.Reason == reasonWorktreeDeleting {
			processes, err := listWorkspaceProcesses(ctx, r.Client, workspace)
			if err != nil {
				return err
			}

			return r.suspendWorkspace(ctx, workspace, *resolved, home, update, processes.Active > 0)
		}
		// Withdraw the published reference on dependency rejection. The
		// existing Secret and runtime remain owned by this Workspace.
		update.DataPlane = nil
		err = r.setWorkspaceStatusAtGeneration(ctx, ctx.Key(), ctx.Generation(), &update, metav1.ConditionFalse, rej.Reason, rej.Message)
		if err != nil {
			return err
		}
		if rej.Retryable {
			return reconcilex.RequeueAfter(workspaceDependencyRequeue)
		}

		return reconcilex.Stop()
	}
	if err != nil {
		return err
	}

	credentials, err := workspacemodel.ResolvePodCredentials(ctx, r.Client, workspace, resolved.Runtime)
	if rej, ok := workspaceobj.AsPlanRejection(err); ok {
		statusErr := r.setWorkspaceStatusAtGeneration(ctx, ctx.Key(), ctx.Generation(), &update, metav1.ConditionFalse, rej.Reason, rej.Message)
		if statusErr != nil {
			return statusErr
		}
		if rej.Retryable {
			return reconcilex.RequeueAfter(workspaceDependencyRequeue)
		}

		return reconcilex.Stop()
	}
	if err != nil {
		return err
	}

	initializers, beforeStop, err := workspaceobj.PlanLifecycle(workspace.Spec.Lifecycle, resolved.Image)
	if rej, ok := workspaceobj.AsPlanRejection(err); ok {
		statusErr := r.setWorkspaceStatusAtGeneration(ctx, ctx.Key(), ctx.Generation(), nil, metav1.ConditionFalse, rej.Reason, rej.Message)
		if statusErr != nil {
			return statusErr
		}
		if rej.Retryable {
			return reconcilex.RequeueAfter(workspaceDependencyRequeue)
		}

		return reconcilex.Stop()
	}
	if err != nil {
		return err
	}
	if workspace.Spec.Needy != nil && workspace.Spec.Needy.Executor != nil {
		if cfg.Effective.Needy.Image == "" {
			return r.setNotReady(ctx, ctx.Key(), update, "NeedyNotConfigured", "The manager has no needy image (--needy-image)", reconcilex.Stop())
		}

		deps.NeedyImage = cfg.Effective.Needy.Image
	}

	services, environment, reason, message := workspaceobj.CompileWorkspaceServices(workspace)
	if reason != "" {
		return r.setNotReady(ctx, ctx.Key(), update, reason, message, reconcilex.Stop())
	}

	err = workspacemodel.CheckServiceReferences(ctx, r.Client, workspace.Namespace, environment)
	if rej, ok := workspaceobj.AsPlanRejection(err); ok {
		statusErr := r.setWorkspaceStatusAtGeneration(ctx, ctx.Key(), ctx.Generation(), &update, metav1.ConditionFalse, rej.Reason, rej.Message)
		if statusErr != nil {
			return statusErr
		}
		if rej.Retryable {
			return reconcilex.RequeueAfter(workspaceDependencyRequeue)
		}

		return reconcilex.Stop()
	}
	if err != nil {
		return err
	}

	deps.Volumes = append(deps.Volumes, projected.Volumes...)
	deps.VolumeMounts = append(deps.VolumeMounts, projected.VolumeMounts...)
	deps.Initializers = append(deps.Initializers, projected.Initializers...)

	deps.StaticWorktreeMounts = projected.StaticWorktreeMounts

	deps.WriteClaims = projected.WriteClaims

	deps.ApplyCredentials(credentials)
	deps.Initializers = append(deps.Initializers, initializers...)
	deps.BeforeStop = append(deps.BeforeStop, beforeStop...)
	deps.Services = services
	deps.ServiceEnvironment = environment
	deps.ServiceAccount, deps.AutomountSAToken = workspaceobj.PlanServiceAccount(workspace, resolved.Runtime.OS())

	// The cache is enough here: execution admission and pod-loss handling fence
	// a process created after this snapshot.
	processes, err := listWorkspaceProcesses(ctx, r.Client, workspace)
	if err != nil {
		return err
	}
	if suspend {
		return r.suspendWorkspace(ctx, workspace, *resolved, home, update, processes.Active > 0)
	}

	return r.reconcileRunning(ctx, *resolved, deps, home, projected, update, processes.Active > 0)
}

//nolint:gocyclo,nestif // Keep writer loss, replacement and readiness decisions next to their effects.
func (r *WorkspaceReconciler) reconcileRunning(ctx *workspaceContext, inputs workspaceobj.RuntimePlan, deps workspaceobj.PodDependencies, home *corev1.PersistentVolumeClaim, projected workspacemodel.PodMounts, update workspaceobj.WorkspaceStatusUpdate, active bool) error {
	resolved := &inputs
	workspace := ctx.Object()
	key := ctx.Key()

	// The CRD rejects reserved keys; this also covers an older CRD and the label
	// and annotation syntax the CRD does not check.
	if reason, message := workspaceobj.ValidateWorkspacePodMetadata(workspace.Spec.PodMetadata); reason != "" {
		return r.setNotReady(ctx, key, update, reason, message, reconcilex.Stop())
	}

	if deps.AutomountSAToken && deps.ServiceAccount == workspaceobj.DefaultWorkspaceServiceAccount {
		access := workspacemodel.WorkspaceAccessStore{Client: r.Client}
		err := access.ApplyServiceAccount(ctx, workspace.Namespace)
		if err != nil {
			return err
		}

		err = access.ApplyRole(ctx, workspace.Namespace)
		if err != nil {
			return err
		}

		err = access.ApplyRoleBinding(ctx, workspace.Namespace)
		if errors.IsInvalid(err) {
			// RoleBinding.roleRef is immutable. Recreate a binding that points elsewhere.
			err = access.DeleteRoleBinding(ctx, workspace.Namespace)
			if err != nil {
				return err
			}

			err = access.CreateRoleBinding(ctx, workspace.Namespace)
		}
		if err != nil {
			return err
		}
	}

	var dataPlane *rcplatform.WorkspaceDataPlanePodConfig
	if spec := workspace.Spec.DataPlane; spec != nil && spec.Enabled {
		podConfig, err := validateDataPlaneConfig(resolved.ManagerConfig.Effective.DataPlane, spec)
		if err != nil {
			return err
		}

		tokenName := workspaceobj.DataPlaneTokenSecretName(workspace.Name)
		if ref := spec.AccessTokenSecretRef; ref != nil {
			tokenName = ref.Name
		}

		token := new(corev1.Secret)
		err = r.Get(ctx, client.ObjectKey{Namespace: workspace.Namespace, Name: tokenName}, token)
		if err != nil && !errors.IsNotFound(err) {
			return fmt.Errorf("get: %w", err)
		}
		if ref := spec.AccessTokenSecretRef; ref != nil {
			rej := checkDataPlaneToken(token, ref, errors.IsNotFound(err))
			if rej != nil {
				statusErr := r.setWorkspaceStatusAtGeneration(ctx, key, ctx.Generation(), &update, metav1.ConditionFalse, rej.Reason, rej.Message)
				if statusErr != nil {
					return statusErr
				}
				if rej.Retryable {
					return reconcilex.RequeueAfter(workspaceDependencyRequeue)
				}

				return reconcilex.Stop()
			}
		} else if errors.IsNotFound(err) {
			token.Name = tokenName
			token.Namespace = workspace.Namespace
			token.Type = corev1.SecretTypeOpaque
			err = r.issueDataPlaneToken(ctx, workspace, token)
			if err != nil {
				return err
			}
		} else if !validDataPlaneToken(token) {
			err = r.issueDataPlaneToken(ctx, workspace, token)
			if err != nil {
				return err
			}
		}

		dataPlane = podConfig
		update.DataPlane = &workspacesv1alpha1.WorkspaceDataPlaneStatus{AccessTokenSecretName: tokenName}
	}

	dockerPod, dockerClaim, dockerRej := resolved.ManagerConfig.PlanDocker(workspace, resolved.Runtime.OS(), resolved.RuntimeDef)
	if dockerRej != nil {
		return r.setNotReady(ctx, key, update, dockerRej.Reason, dockerRej.Message, reconcilex.Stop())
	}

	if dockerClaim != nil {
		persistent := workspace.Spec.Docker != nil && workspace.Spec.Docker.Volume != nil
		if !persistent {
			dockerPod.DataClaimName, dockerPod.BlockVolume = r.adoptedWarmDockerClaimName(ctx, workspace)
		}
		if dockerPod.DataClaimName == "" {
			// WORKAROUND: pre-create ephemeral Docker storage before scheduling.
			// Root cause: the generic ephemeral volume controller creates a PVC
			// after Pod creation, causing avoidable scheduler retries on wake.
			// Reference: Workspace Docker PVC lifecycle in docker_test.go.
			// Remove when: generic ephemeral claims can bind without scheduling backoff.
			// Keep the PVC through warm suspension until archival completes.
			claim := new(corev1.PersistentVolumeClaim)
			err := ctx.Kube().GetLive(ctx, client.ObjectKeyFromObject(dockerClaim), claim)
			created := errors.IsNotFound(err)
			if created {
				err := controllerutil.SetControllerReference(workspace, dockerClaim, r.Scheme)
				if err != nil {
					return fmt.Errorf("set Workspace owner on Docker PVC: %w", err)
				}

				err = r.Create(ctx, dockerClaim)
				if err != nil {
					return fmt.Errorf("create Workspace Docker PVC %s: %w", dockerClaim.Name, err)
				}

				logf.FromContext(ctx).Info("Created Workspace Docker PVC", "name", dockerClaim.Name)
				claim = dockerClaim
				if persistent {
					return r.setNotReady(ctx, key, update, reasonDockerVolumeProvisioning, fmt.Sprintf("Workspace Docker PVC %s is provisioning", claim.Name), reconcilex.RequeueAfter(workspaceDependencyRequeue))
				}
			} else if err != nil {
				return fmt.Errorf("get Workspace Docker PVC %s: %w", dockerClaim.Name, err)
			}
			if !metav1.IsControlledBy(claim, workspace) {
				return r.setNotReady(ctx, key, update, reasonDockerVolumeConflict, fmt.Sprintf("PersistentVolumeClaim %s exists but is not owned by this Workspace", claim.Name), reconcilex.Stop())
			}
			if !persistent && !claim.DeletionTimestamp.IsZero() {
				return r.setNotReady(ctx, key, update, reasonDockerVolumeProvisioning, fmt.Sprintf("Previous ephemeral Docker PVC %s is terminating", claim.Name), reconcilex.RequeueAfter(workspaceDependencyRequeue))
			}
			if claim.Status.Phase != corev1.ClaimBound {
				if !created {
					reason, message, err := persistentVolumeClaimFailure(ctx, r.Client, claim)
					if err != nil {
						return err
					}
					if reason != "" {
						return r.setNotReady(ctx, key, update, reason, message, reconcilex.Stop())
					}
				}
				// WaitForFirstConsumer needs the runtime Pod to trigger binding.
				waitForConsumer, err := bindsOnFirstConsumer(ctx, r.Client, claim)
				if err != nil {
					return err
				}
				if !waitForConsumer {
					message := fmt.Sprintf("Ephemeral Docker PVC %s is waiting to bind", claim.Name)
					if persistent {
						message = fmt.Sprintf("Workspace Docker PVC %s is provisioning", claim.Name)
					} else if created {
						message = fmt.Sprintf("Ephemeral Docker PVC %s is provisioning", claim.Name)
					}

					return r.setNotReady(ctx, key, update, reasonDockerVolumeProvisioning, message, reconcilex.RequeueAfter(workspaceDependencyRequeue))
				}
			} else if persistent {
				_, _, err := reconcilePersistentVolumeClaimSize(ctx, r.Client, claim, dockerClaim.Spec.Resources.Requests[corev1.ResourceStorage])
				if err != nil {
					return err
				}
			}

			dockerPod.DataClaimName = claim.Name
			if persistent {
				update.DockerClaimName = claim.Name
			} else {
				// A reused PVC retains its immutable mode even after defaults change.
				dockerPod.BlockVolume = workspaceobj.ClaimIsBlockVolume(claim)
			}
		}
	}

	podInputs := &workspaceobj.RuntimePodInputs{
		RuntimePlan:     inputs,
		PodDependencies: deps,
		Docker:          dockerPod,
		DataPlane:       dataPlane,
	}

	activeTemplateName := ""
	if desired := resolved.GPUPlan.DesiredTemplate; desired != nil {
		draRej, err := r.ensureResourceClaimTemplate(ctx, workspace, desired)
		if err != nil {
			return err
		}
		if draRej != nil {
			statusErr := r.setWorkspaceStatusAtGeneration(ctx, key, ctx.Generation(), &update, metav1.ConditionFalse, draRej.Reason, draRej.Message)
			if statusErr != nil {
				return statusErr
			}
			if draRej.Retryable {
				return reconcilex.RequeueAfter(workspaceDependencyRequeue)
			}

			return reconcilex.Stop()
		}

		activeTemplateName = desired.Name
	}

	// Immutable GPU templates outlive a change of mode or device count.
	// An empty status field cannot prove the old Pod has stopped using them.
	absent, err := r.runtimePodAbsent(ctx, workspace)
	if err != nil {
		return err
	}
	if absent {
		templates, err := r.workspaceClaimTemplates(ctx, workspace)
		if err != nil {
			return err
		}

		for i := range templates {
			item := &templates[i]
			if item.Name == activeTemplateName || !metav1.IsControlledBy(item, workspace) {
				continue
			}

			err = r.Delete(ctx, item, client.Preconditions{UID: &item.UID})
			if err != nil && !errors.IsNotFound(err) {
				return fmt.Errorf("delete stale ResourceClaimTemplate %s: %w", item.Name, err)
			}
		}
	}

	pod, err := ctx.GetOne[*corev1.Pod](workspacemodel.RuntimePodKeyOf(workspace))
	if err != nil && !errors.IsNotFound(err) {
		return fmt.Errorf("get Workspace runtime Pod: %w", err)
	}
	if errors.IsNotFound(err) {
		// No running Pod remains to compare with manager defaults.
		update.Outdated = resolved.RuntimeDriftCondition(false)
		// A runtime that was Ready vanished without the controller deleting it.
		// Publish the loss once; the next pass creates the replacement.
		if meta.IsStatusConditionTrue(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady) && workspace.Status.RuntimePodName != "" {
			message := fmt.Sprintf("Workspace runtime Pod %s is missing; creating a replacement", workspace.Status.RuntimePodName)
			return r.setNotReady(ctx, key, update, workspacesv1alpha1.WorkspaceReasonRuntimeMissing, message, reconcilex.RequeueAfter(workspaceDependencyRequeue))
		}

		// The Pod can disappear after the initial cleanup check. Release its old
		// claims before acquiring the current mounts for a replacement Pod.
		_, err = workspacemodel.NewRuntimePodStore(ctx.Kube()).GetOneOf(ctx, workspace)
		if err == nil {
			return reconcilex.NextLoop()
		}
		if !errors.IsNotFound(err) {
			return fmt.Errorf("verify runtime Pod absence before replacement: %w", err)
		}

		removed, err := r.removeHotMounts(ctx, workspace, resolved.ManagerConfig.HotMountImage)
		if err != nil {
			return err
		}

		if !removed {
			return r.setNotReady(ctx, key, update, reasonUnmounting, "Previous Workspace Worktree mounts are stopping", reconcilex.RequeueAfter(workspaceDependencyRequeue))
		}

		err = r.releaseWorktreeMounts(ctx, workspace, nil)
		if err != nil {
			return err
		}

		err = r.releaseRepositoryMounts(ctx, workspace)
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
		for _, prefix := range resolved.Prefixes {
			switch prefix.Pinned.Materialization {
			case workspacesv1alpha1.EnvironmentMaterializationClone, workspacesv1alpha1.EnvironmentMaterializationReplay:
				err := r.createEnvironmentClaim(ctx, workspace, prefix)
				if err != nil {
					return err
				}
			case workspacesv1alpha1.EnvironmentMaterializationImage:
			}
		}

		reason, message, err := r.reconcileEnvironmentConfigMap(ctx, workspace, resolved)
		if err != nil {
			return err
		}

		if reason != "" {
			return r.setNotReady(ctx, key, update, reason, message, reconcilex.RequeueAfter(workspaceDependencyRequeue))
		}

		var restore *storagearchive.RestorePlan

		removedHold, err := r.deleteArchiveHoldPod(ctx, workspace)
		if err != nil {
			return err
		}

		if !removedHold && (!resolved.HomeBlockVolume || (home != nil && slices.Contains(home.Spec.AccessModes, corev1.ReadWriteOncePod))) {
			return r.setNotReady(ctx, key, update, reasonProvisioning, "Stopping warm-suspend hold Pod before wake", reconcilex.RequeueAfter(workspaceDependencyRequeue))
		}

		if storagearchive.Enabled(workspace) {
			removedJob, err := r.deleteArchivePushJob(ctx, workspace)
			if err != nil {
				return err
			}

			if !removedJob {
				err := r.deleteArchiveCredsSecret(ctx, workspace)
				if err != nil {
					return err
				}

				return r.setNotReady(ctx, key, update, reasonProvisioning, "Cancelling in-flight archive Job before wake", reconcilex.RequeueAfter(workspaceDependencyRequeue))
			}
		}

		switch {
		case resolved.Runtime.OS() != corev1.Linux || workspace.Status.StorageArchive == nil:
		// No archive lifecycle to resume.
		case !storagearchive.Enabled(workspace) || (!storagearchive.IsArchived(workspace) && !storagearchive.IsRestoring(workspace)):
			removed, err := r.deleteArchiveRestoreJob(ctx, workspace)
			if err != nil {
				return err
			}
			if removed {
				break
			}
			if storagearchive.Enabled(workspace) {
				return reconcilex.RequeueAfter(workspaceDependencyRequeue)
			}

			err = r.deleteArchiveCredsSecret(ctx, workspace)
			if err != nil {
				return err
			}

			return r.setNotReady(ctx, key, update, reasonProvisioning, "Cancelling in-flight archive restore Job before wake", reconcilex.RequeueAfter(workspaceDependencyRequeue))
		default:
			mgrCfg := resolved.ManagerConfig
			archiveCfg := mgrCfg.StorageArchive

			// A lost create response can leave an owned Job while status still says
			// Archived. Observe it live before choosing a Job or restore-home init.
			job := new(batchv1.Job)
			jobKey := client.ObjectKey{Namespace: workspace.Namespace, Name: storagearchive.RestoreJobName(workspace)}
			err = r.APIReader.Get(ctx, jobKey, job)
			if err != nil && !errors.IsNotFound(err) {
				return fmt.Errorf("get Workspace archive restore Job: %w", err)
			}
			if err == nil {
				err = checkArchiveOwner(workspace, job)
				if err != nil {
					return err
				}
				if storagearchive.JobSucceeded(job) {
					// Commit Active before deleting the evidence of successful restoration.
					update.StorageArchive = archiveStatus(workspace, workspacesv1alpha1.WorkspaceStorageArchiveStateActive, "")
					err := r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), &update, metav1.ConditionFalse, reasonProvisioning, "Workspace home volume restored; cleaning up restore Job")
					if err != nil {
						return err
					}

					removed, err := r.deleteObservedArchiveObject(ctx, workspace, job, "archive restore Job")
					if err != nil {
						return err
					}

					err = r.deleteArchiveCredsSecret(ctx, workspace)
					if err != nil {
						return err
					}

					logf.FromContext(ctx).Info("Completed Workspace S3 archive restore Job", "job", storagearchive.RestoreJobName(workspace))

					if !removed {
						return reconcilex.RequeueAfter(workspaceDependencyRequeue)
					}

					break
				}
				if storagearchive.JobFailed(job) {
					failureDetail := r.readArchiveRestoreJobFailureReason(ctx, job)
					_, err = r.deleteObservedArchiveObject(ctx, workspace, job, "archive restore Job")
					if err != nil {
						return err
					}

					update.StorageArchive = archiveStatus(workspace, workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring, failureDetail)

					return r.setNotReady(ctx, key, update, "RestoreFailed", failureDetail, reconcilex.RequeueAfter(30*time.Second))
				}

				requeue := workspaceDependencyRequeue
				credsRequeue, err := r.refreshArchiveRestoreCredsSecret(ctx, workspace, archiveCfg)
				if err != nil {
					return err
				}
				if credsRequeue > 0 && credsRequeue < requeue {
					requeue = credsRequeue
				}

				update.StorageArchive = archiveStatus(workspace, workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring, "")

				return r.setNotReady(ctx, key, update, "Restoring", "Restoring Workspace home volume from S3", reconcilex.RequeueAfter(requeue))
			}

			target := archiveCfg.ResolveTarget(workspace)
			err := storagearchive.ValidateTarget(target)
			if err != nil {
				return err
			}

			useBlockRestore := storagearchive.UseExt4BlockRestore(target.SnapshotID, resolved.HomeBlockVolume)
			useJob := archiveCfg.UseRestoreJob() || useBlockRestore
			if !useJob && storagearchive.IsExt4BlockSnapshot(target.SnapshotID) && !resolved.HomeBlockVolume {
				return stderrors.New("cannot restore ext4-block archive snapshot onto a Filesystem home PVC")
			}

			var repoPass string
			if !useBlockRestore || strings.TrimSpace(archiveCfg.RepoPasswordSecret) != "" {
				repoPass, err = archiveCfg.DeriveRepoPassword(workspace)
				if err != nil {
					return err
				}
			}

			_, err = r.ensureArchiveCredsSecret(ctx, workspace, target, repoPass, archiveCfg)
			if err != nil {
				return err
			}
			if useJob {
				job := storagearchive.BuildRestoreJob(workspace, resolved.HomeClaimName, resolved.HomeBlockVolume, resolved.RCKubeImage, archiveCfg, target, mgrCfg.ArchivePlacement(workspace, resolved))

				err = controllerutil.SetControllerReference(workspace, job, r.Scheme)
				if err != nil {
					return fmt.Errorf("set Workspace owner on archive restore Job: %w", err)
				}

				err = r.Create(ctx, job)
				if err != nil {
					return fmt.Errorf("create Workspace archive restore Job: %w", err)
				}

				logf.FromContext(ctx).Info("Created Workspace S3 archive restore Job", "job", job.Name)

				update.StorageArchive = archiveStatus(workspace, workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring, "")

				return r.setNotReady(ctx, key, update, "Restoring", "Restoring Workspace home volume from S3", reconcilex.RequeueAfter(workspaceDependencyRequeue))
			}

			restore = &storagearchive.RestorePlan{
				Target:          target,
				SecretName:      storagearchive.CredsSecretName(workspace),
				KopiaImage:      archiveCfg.KopiaImageOrDefault(),
				HomeBlockVolume: resolved.HomeBlockVolume,
				Config:          archiveCfg,
				Override:        workspace.Spec.Storage.Archive,
			}

			update.StorageArchive = archiveStatus(workspace, workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring, "")
		}

		reason, message, err = r.admitWorktreeMounts(ctx, workspace, projected.WorktreeMounts, projected.WorktreeModes())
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

			return r.setNotReady(ctx, key, update, reason, message, reconcilex.RequeueAfter(workspaceDependencyRequeue))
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

				return r.setNotReady(ctx, key, update, "RepositoryNotReady", "Repository is busy or not ready for mounting", reconcilex.RequeueAfter(workspaceDependencyRequeue))
			}
		}

		pod, err := workspaceobj.BuildRuntimePod(workspace, podInputs)
		if err != nil {
			return err
		}

		storagearchive.InjectRestoreInitContainer(pod, restore)

		err = controllerutil.SetControllerReference(workspace, pod, r.Scheme)
		if err != nil {
			return fmt.Errorf("set Workspace owner on runtime Pod: %w", err)
		}

		err = r.Create(ctx, pod)
		if err != nil {
			if !admissionRejected(err) {
				return fmt.Errorf("create Workspace runtime Pod: %w", err)
			}

			logf.FromContext(ctx).Info("API server rejected Workspace runtime Pod", "name", pod.Name, "message", err.Error())
			message := admissionRejectionMessage("Workspace runtime Pod", err)
			// Nothing was created from the holders admitted above. Release them
			// so a rejected Workspace does not block other writers or Repository
			// updates while it waits for the cause to clear.
			_, readErr := workspacemodel.NewRuntimePodStore(ctx.Kube()).GetOneOf(ctx, workspace)
			if readErr == nil {
				return reconcilex.NextLoop()
			}
			if !errors.IsNotFound(readErr) {
				return fmt.Errorf("verify runtime Pod absence after admission rejection: %w", readErr)
			}

			removed, releaseErr := r.removeHotMounts(ctx, workspace, resolved.ManagerConfig.HotMountImage)
			if releaseErr != nil {
				return releaseErr
			}
			if !removed {
				return r.setNotReady(ctx, key, update, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, message, reconcilex.RequeueAfter(min(workspaceDependencyRequeue, r.admissionRetries.record(retryKey))))
			}

			releaseErr = r.releaseWorktreeMounts(ctx, workspace, nil)
			if releaseErr != nil {
				return releaseErr
			}

			releaseErr = r.releaseRepositoryMounts(ctx, workspace)
			if releaseErr != nil {
				return releaseErr
			}

			return r.setNotReady(ctx, key, update, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, message, reconcilex.RequeueAfter(r.admissionRetries.record(retryKey)))
		}

		r.admissionRetries.clear(retryKey)
		logf.FromContext(ctx).Info("Created Workspace runtime Pod", "name", pod.Name)

		return r.setNotReady(ctx, key, update, workspaceobj.ReasonStarting, "Workspace runtime Pod is starting", reconcilex.Stop())
	}
	if !metav1.IsControlledBy(pod, workspace) {
		return r.setNotReady(ctx, key, update, "RuntimePodConflict", "A Pod with the Workspace runtime name exists but is not owned by this Workspace", reconcilex.Stop())
	}

	// The Pod may have terminated since the early recovery observation. Re-enter
	// recovery on the next turn rather than running readiness/mount logic on it.
	if k8sconditions.IsPodTerminal(pod) {
		return reconcilex.NextLoop()
	}

	expectedTopology, err := workspaceobj.ComputeTopologyHash(workspace, podInputs)
	if err != nil {
		return err
	}

	if pod.Annotations[warmPoolAdoptedTopologyPendingAnnotation] == warmPoolTopologyPendingValue {
		before := pod.DeepCopy()
		pod.Annotations[workspaceobj.WorkspaceTopologyAnnotation] = expectedTopology
		delete(pod.Annotations, warmPoolAdoptedTopologyPendingAnnotation)
		err := r.Patch(ctx, pod, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
		if err != nil {
			return fmt.Errorf("stamp adopted warm Pod topology: %w", err)
		}
	}

	if !pod.DeletionTimestamp.IsZero() {
		return r.setNotReady(ctx, key, update, "Stopping", "Workspace runtime Pod is stopping", reconcilex.RequeueAfter(workspaceDependencyRequeue))
	}

	currentClaims := deps.WriteClaims
	topologyChanged := pod.Annotations[workspaceobj.WorkspaceTopologyAnnotation] != expectedTopology
	if topologyChanged {
		currentClaims, err = r.workspacePodWriteClaims(ctx, pod)
		if err != nil {
			return err
		}
	}

	lost, claimReason, claimMessage, err := r.admitRuntimeWriters(ctx, workspace, pod, currentClaims)
	if err != nil {
		return err
	}

	if lost {
		// A Worktree this runtime already writes is held by someone else: stop
		// writing before anything else. This cannot happen through admission.
		if resolved.Runtime.OS() == corev1.Linux {
			removed, err := r.removeHotMounts(ctx, workspace, resolved.ManagerConfig.HotMountImage)
			if err != nil {
				return err
			}

			if !removed {
				return r.setNotReady(ctx, key, update, claimReason, claimMessage, reconcilex.RequeueAfter(workspaceDependencyRequeue))
			}
		}

		err := workspacemodel.NewRuntimePodStore(r.kube()).DeleteOneWithUID(ctx, pod)
		if err != nil {
			return fmt.Errorf("stop Workspace runtime after losing its Worktree writer: %w", err)
		}

		return r.setNotReady(ctx, key, update, claimReason, claimMessage, reconcilex.RequeueAfter(workspaceDependencyRequeue))
	}
	if claimReason != "" {
		// A newly requested mount can wait while the existing consumer runs.
		return r.setNotReady(ctx, key, update, claimReason, claimMessage, reconcilex.RequeueAfter(workspaceDependencyRequeue))
	}

	// Labels and annotations are mutable, so they reach the running Pod even
	// while a topology change waits for active executions.
	before := pod.DeepCopy()
	if workspaceobj.ApplyWorkspacePodMetadata(pod, workspace.Spec.PodMetadata) {
		err := r.Patch(ctx, pod, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
		if err != nil {
			return fmt.Errorf("update Workspace runtime Pod metadata: %w", err)
		}

		logf.FromContext(ctx).Info("Updated Workspace runtime Pod metadata", "name", pod.Name)
	}

	desiredResources := resolved.GPUPlan.Resources

	replaceForResources := !topologyChanged && workspaceobj.IsWorkspacePodRebuildRequiredForResourcesChanges(pod, desiredResources, resolved)

	if topologyChanged || replaceForResources {
		if active {
			blockedMessage := "Workspace topology changed while processes are active"
			if replaceForResources {
				blockedMessage = "Workspace resources changed while processes are active"
			}

			return r.setNotReady(ctx, key, update, "TopologyChangeBlocked", blockedMessage, reconcilex.Stop())
		}

		removed, err := r.removeHotMounts(ctx, workspace, resolved.ManagerConfig.HotMountImage)
		if err != nil {
			return err
		} else if !removed {
			return r.setNotReady(ctx, key, update, "Unmounting", "Workspace Worktree mounts are stopping", reconcilex.RequeueAfter(workspaceDependencyRequeue))
		}

		err = workspacemodel.NewRuntimePodStore(r.kube()).DeleteOneWithUID(ctx, pod)
		if err != nil {
			return fmt.Errorf("replace Workspace runtime Pod: %w", err)
		}

		replacingMessage := "Workspace runtime Pod topology changed"
		if replaceForResources {
			replacingMessage = "Workspace runtime Pod resources changed"
		}

		return r.setNotReady(ctx, key, update, "Replacing", replacingMessage, reconcilex.Stop())
	}

	reason, message, err := r.reconcileEnvironmentConfigMap(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	if reason != "" {
		return r.setNotReady(ctx, key, update, reason, message, reconcilex.RequeueAfter(workspaceDependencyRequeue))
	}

	allocated, resizeCond, err := reconcileRuntimePodResources(ctx, r.Client, pod, desiredResources)
	if err != nil {
		return err
	}

	update.RuntimeResize = &workspaceobj.ResizeObservation{
		Allocated: allocated,
		Condition: resizeCond,
	}
	update.Outdated = resolved.RuntimeDriftCondition(workspaceobj.PodRuntimeConfigOutdated(pod, resolved.ManagerConfig.RuntimeConfigHash))

	requeueAfter, err := r.ensureArchiveRestoreCredsFresh(ctx, workspace, resolved, pod)
	if err != nil {
		return err
	}

	next := reconcilex.Stop()
	if requeueAfter > 0 {
		next = reconcilex.RequeueAfter(requeueAfter)
	}

	if failureReason, failureMessage := workspaceobj.WorkspaceInitializationFailure(pod); failureReason != "" {
		return r.setNotReady(ctx, key, update, failureReason, failureMessage, next)
	}

	if schedulerMessage, unschedulable := k8sconditions.PodUnschedulable(pod); unschedulable {
		message := "Workspace runtime Pod cannot be scheduled: " + schedulerMessage
		return r.setNotReady(ctx, key, update, workspacesv1alpha1.WorkspaceReasonUnschedulable, message, next)
	}

	if !k8sconditions.IsPodReady(pod) {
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
			return r.setNotReady(ctx, key, update, reason, message, next)
		}

		// Distinguish a readiness probe flap on an already-running Pod from a
		// fresh Pod startup so metrics and callers do not misclassify transient
		// unhealthiness as a new cold start.
		previousReady := meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		if previousReady != nil && (previousReady.Status == metav1.ConditionTrue || previousReady.Reason == reasonNotReady) {
			return r.setNotReady(ctx, key, update, reasonNotReady, "Workspace runtime Pod is not ready", next)
		}

		return r.setNotReady(ctx, key, update, workspaceobj.ReasonStarting, "Workspace runtime Pod is starting", next)
	}

	if storagearchive.Enabled(workspace) {
		if storagearchive.IsRestoring(workspace) ||
			(workspace.Status.StorageArchive != nil && workspace.Status.StorageArchive.State == workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving) {
			err := r.deleteArchiveCredsSecret(ctx, workspace)
			if err != nil {
				return err
			}
		}

		update.StorageArchive = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
			State: workspacesv1alpha1.WorkspaceStorageArchiveStateActive,
		}
		if workspace.Status.StorageArchive != nil {
			update.StorageArchive.SnapshotID = workspace.Status.StorageArchive.SnapshotID
			update.StorageArchive.ArchivedAt = workspace.Status.StorageArchive.ArchivedAt
		}
	}
	if resolved.Runtime.OS() == corev1.Linux {
		modes := projected.WorktreeModes()
		reason, message, err := r.admitWorktreeMounts(ctx, workspace, projected.WorktreeMounts, modes)
		if err != nil {
			return err
		}

		if reason != "" {
			return r.setNotReady(ctx, key, update, reason, message, reconcilex.RequeueAfter(workspaceDependencyRequeue))
		}

		hotMountRetryKey := admissionRetryKey(workspace, admissionObjectHotMount)
		if retryAfter, pending := r.admissionRetries.pending(hotMountRetryKey); pending {
			return reconcilex.RequeueAfter(retryAfter)
		}

		hotMount, err := r.reconcileHotMounts(ctx, workspace, pod, projected.HotMounts, active, resolved.ManagerConfig.HotMountImage)
		if err != nil {
			return err
		}

		if !hotMount.ready {
			requeue := r.hotMountRequeueAfter(hotMountRetryKey, hotMount)
			return r.setNotReady(ctx, key, update, hotMount.reason, hotMount.message, reconcilex.RequeueAfter(requeue))
		}

		r.admissionRetries.clear(hotMountRetryKey)

		// A generation checkpoint survives intermediate status updates and a
		// topology revert. Acknowledge it only after releasing removed mounts and
		// downgrading writers, so interrupted changes retry without scanning on Ready.
		const annotation = "workspaces.rc.ayaka.io/worktree-mount-generation"

		generation := strconv.FormatInt(workspace.Generation, 10)
		if pod.Annotations[annotation] != generation {
			err = r.releaseWorktreeMounts(ctx, workspace, modes)
			if err != nil {
				return err
			}

			before := pod.DeepCopy()
			if pod.Annotations == nil {
				pod.Annotations = make(map[string]string)
			}

			pod.Annotations[annotation] = generation
			err = r.Patch(ctx, pod, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
			if err != nil {
				return fmt.Errorf("checkpoint Workspace Pod mount generation: %w", err)
			}
		}
	}

	return r.setWorkspaceStatus(ctx, key, &update, metav1.ConditionTrue, "WorkspaceReady", "Workspace runtime is ready")
}

func (r *WorkspaceReconciler) setNotReady(
	ctx *workspaceContext,
	key types.NamespacedName,
	update workspaceobj.WorkspaceStatusUpdate,
	reason string,
	message string,
	next error,
) error {
	err := r.setWorkspaceStatus(ctx, key, &update, metav1.ConditionFalse, reason, message)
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

func (r *WorkspaceReconciler) kube() *reconcilex.Kube {
	return reconcilex.NewKube(
		r.Client,
		reconcilex.WithLiveReader(r.APIReader),
		reconcilex.WithScheme(r.Scheme),
	)
}

//nolint:gocyclo // Preserve finalizer ordering and retry points across resources.
func (r *WorkspaceReconciler) finalizeWorkspace(ctx context.Context, scope *reconcilex.Scope[*workspacesv1alpha1.Workspace]) error {
	workspace := scope.Object()
	kube := scope.Kube()
	mgrCfg := r.resolveManagerConfig(ctx, workspace)

	processes, err := workspacemodel.NewExecStore(kube).ListManyInWorkspace(ctx, workspace)
	if err != nil {
		return fmt.Errorf("list processes while finalizing Workspace: %w", err)
	}

	var waiting []string

	for index := range processes {
		process := &processes[index]
		waiting = append(waiting, process.Name)

		if process.Status.Phase.Terminal() {
			err := r.Delete(ctx, process, client.Preconditions{UID: &process.UID})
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

	// Confirm the runtime name is still free after teardown. A foreign
	// replacement must not be deleted or treated as proof of safe release.
	if errors.IsNotFound(err) { //nolint:nestif // Release reservations only under live absence checks.
		current, readErr := podStore.GetOneOf(ctx, workspace)
		if readErr != nil && !errors.IsNotFound(readErr) {
			return fmt.Errorf("verify runtime Pod absence: %w", readErr)
		}
		if current != nil {
			setDeletionBlockedCondition(workspace, workspacesv1alpha1.WorkspaceReasonWaitingForPods, "Waiting for runtime Pod absence before releasing mounts")
			return reconcilex.RequeueAfter(workspaceDependencyRequeue)
		}

		helpers := workspacemodel.NewHotMountPodStore(kube)
		mounts, err := helpers.ListManyHelpersOf(ctx, workspace)
		if err != nil {
			return err
		}

		cleanups, err := helpers.ListManyCleanupsOf(ctx, workspace)
		if err != nil {
			return err
		}
		if len(mounts) > 0 || len(cleanups) > 0 {
			setDeletionBlockedCondition(workspace, workspacesv1alpha1.WorkspaceReasonWaitingForHotMounts, "Waiting for Worktree hot-mount cleanup Pods to finish")
			return reconcilex.RequeueAfter(workspaceDependencyRequeue)
		}
		// Spec and status can both omit a previously admitted mount. Enumerate
		// live resources and release only this Workspace UID's reservations.
		trees := new(repositoriesv1alpha1.WorktreeList)
		err = r.APIReader.List(ctx, trees, client.InNamespace(workspace.Namespace))
		if err != nil {
			return fmt.Errorf("list Worktrees to release Workspace mounts: %w", err)
		}

		access := r.worktreeAccess()

		holder := worktrees.WorkspaceHolder(workspace, worktrees.Read)
		for index := range trees.Items {
			tree := &trees.Items[index]
			err = access.Release(ctx, client.ObjectKeyFromObject(tree), tree.UID, holder.Key())
			if err != nil && !errors.IsNotFound(err) {
				return err
			}
		}

		err = worktrees.ReleaseLegacyWriteLeases(ctx, r.Client, r.APIReader, workspace.Namespace, workspace.Name, workspace.UID, nil)
		if err != nil {
			return err
		}

		repositories := new(repositoriesv1alpha1.RepositoryList)
		err = r.APIReader.List(ctx, repositories, client.InNamespace(workspace.Namespace))
		if err != nil {
			return fmt.Errorf("list Repositories to release Workspace mounts: %w", err)
		}

		gate := repositoryaccess.Gate{Client: r.Client, Reader: r.APIReader}

		reservation := repositoryaccess.Holder(repositoryaccess.KindWorkspace, workspace, repositoryaccess.Mount)
		for index := range repositories.Items {
			err = gate.Release(ctx, &repositories.Items[index], reservation.Key())
			if err != nil {
				return err
			}
		}
	}
	if storagearchive.Enabled(workspace) || workspace.Status.StorageArchive != nil { //nolint:nestif // Delete the prefix only after all archive consumers stop.
		removedHold, err := r.deleteArchiveHoldPod(ctx, workspace)
		if err != nil {
			return err
		}

		removedPush, err := r.deleteArchivePushJob(ctx, workspace)
		if err != nil {
			return err
		}

		removedRestore, err := r.deleteArchiveRestoreJob(ctx, workspace)
		if err != nil {
			return err
		}

		err = r.deleteArchiveCredsSecret(ctx, workspace)
		if err != nil {
			return err
		}
		if !removedHold || !removedPush || !removedRestore {
			setDeletionBlockedCondition(workspace, workspacesv1alpha1.WorkspaceReasonWaitingForPods, "Waiting for Workspace archive Pods and Jobs to finish")
			return reconcilex.RequeueAfter(workspaceDependencyRequeue)
		}
		if storagearchive.Enabled(workspace) && r.StorageArchiveClient != nil {
			target := mgrCfg.StorageArchive.ResolveTarget(workspace)
			if target.Bucket != "" {
				err = r.StorageArchiveClient.DeletePrefix(ctx, target.Bucket, target.Region, target.Prefix)
				if err != nil {
					return fmt.Errorf("delete Workspace S3 archive prefix: %w", err)
				}
			}
		}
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

func (r *WorkspaceReconciler) setWorkspaceStatus(
	ctx *workspaceContext,
	key types.NamespacedName,
	update *workspaceobj.WorkspaceStatusUpdate,
	readyStatus metav1.ConditionStatus,
	reason string,
	message string,
) error {
	var generation int64
	if update != nil {
		generation = update.Generation
	}

	return r.setWorkspaceStatusAtGeneration(ctx, key, generation, update, readyStatus, reason, message)
}

func (r *WorkspaceReconciler) setWorkspaceStatusAtGeneration(
	ctx *workspaceContext,
	key types.NamespacedName,
	observedGeneration int64,
	update *workspaceobj.WorkspaceStatusUpdate,
	readyStatus metav1.ConditionStatus,
	reason string,
	message string,
) error {
	var drift *metav1.Condition
	if update != nil {
		drift = update.Outdated
	}

	return r.writeWorkspaceStatus(ctx, key, update, metav1.Condition{
		Type:               workspacesv1alpha1.WorkspaceConditionReady,
		ObservedGeneration: observedGeneration,
		Status:             readyStatus,
		Reason:             reason,
		Message:            message,
	}, drift)
}

func (r *WorkspaceReconciler) writeWorkspaceStatus(
	ctx *workspaceContext,
	key types.NamespacedName,
	update *workspaceobj.WorkspaceStatusUpdate,
	ready metav1.Condition,
	drift *metav1.Condition,
) error {
	current := new(workspacesv1alpha1.Workspace)

	err := r.APIReader.Get(ctx, key, current)
	if err != nil {
		return fmt.Errorf("re-fetch Workspace before status update: %w", err)
	}

	observed := ctx.Object()
	if current.UID != observed.UID {
		return fmt.Errorf("workspace %s changed identity before status publication", key)
	}
	if !slices.Equal(current.Status.Environments, observed.Status.Environments) {
		return fmt.Errorf("workspace %s changed Environment pins before status publication", key)
	}

	readyStatus, reason := ready.Status, ready.Reason
	before := captureWorkspaceStatusSnapshot(current)
	now := r.clock().Now()
	// Ready=False transition times are shared by Stopping and Suspended. Track
	// confirmed suspension separately; reset on resume or a new spec generation.
	previousReady := meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
	workspaceobj.UpdateWorkspaceLifecycleTimestamps(current, previousReady, readyStatus, reason, now)

	generation := ready.ObservedGeneration
	if generation <= 0 {
		generation = current.Generation
	}

	current.Status.ObservedGeneration = generation
	if update != nil {
		current.Status.DataPlane = update.DataPlane
		workspaceobj.ApplyDockerStatus(current, update.DockerClaimName)
		if update.StorageArchive != nil {
			current.Status.StorageArchive = update.StorageArchive.DeepCopy()
		}
	}

	if current.Spec.OS == rcplatform.Darwin {
		current.Status.HomeVolumeClaimName = ""
		current.Status.HomeStorageCapacity = nil
	} else if update != nil && update.HomeClaimName != "" {
		current.Status.HomeVolumeClaimName = update.HomeClaimName
		if update.HomeStorageCapacity != nil {
			current.Status.HomeStorageCapacity = update.HomeStorageCapacity
		}
	}

	if update != nil {
		if current.Status.RuntimeImage == "" {
			current.Status.RuntimeImage = update.Image
		}

		current.Status.Environments = update.Environments

		switch {
		case reason == workspaceobj.ReasonSuspended || reason == workspacesv1alpha1.WorkspaceReasonRuntimeMissing || reason == "Replacing":
			current.Status.RuntimePodName = ""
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

		update.ApplyResize(current, generation)
	}

	if drift != nil {
		outdated := drift.DeepCopy()
		outdated.ObservedGeneration = generation
		meta.SetStatusCondition(&current.Status.Conditions, *outdated)
	}

	if readyStatus == metav1.ConditionTrue || reason == workspaceobj.ReasonSuspended {
		meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
			Type: workspacesv1alpha1.WorkspaceConditionDegraded, Status: metav1.ConditionFalse,
			ObservedGeneration: generation, Reason: reason, Message: ready.Message,
		})
	}

	if update != nil && update.StorageReady != nil {
		storage := *update.StorageReady
		storage.ObservedGeneration = generation
		meta.SetStatusCondition(&current.Status.Conditions, storage)
	}

	ready.ObservedGeneration = generation
	meta.SetStatusCondition(&current.Status.Conditions, ready)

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
