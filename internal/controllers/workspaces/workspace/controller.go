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

// Package workspacectrl implements the Workspace and WorkspaceRetention Kubernetes
// controllers.
package workspacectrl

import (
	"context"
	stderrors "errors"
	"fmt"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/clock"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/metrics"
	"github.com/nekomeowww/rc/internal/models/homeclaims"
	"github.com/nekomeowww/rc/internal/models/runtimepods"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/internal/worktrees"
	k8sconditions "github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	workspaceFinalizer        = worktrees.WorkspaceCleanupFinalizer
	admissionSubjectRuntime   = "runtime-pod"
	admissionSubjectHomeClaim = "home-volume-claim"
)

// WorkspaceReconciler reconciles persistent Workspace storage and runtime Pods.
type WorkspaceReconciler struct {
	client.Client

	// APIReader bypasses the informer cache; SetupWithManager sets it from the manager.
	APIReader client.Reader
	Scheme    *runtime.Scheme
	// StorageArchive holds archive credentials loaded from the manager environment.
	StorageArchive storagearchive.Config
	// StorageArchiveClient mints scoped STS credentials and cleans up S3 prefixes.
	StorageArchiveClient storagearchive.Client
	// Metrics records OpenTelemetry Workspace lifecycle metrics when non-nil.
	Metrics *metrics.WorkspaceMetrics
	// Clock supplies current time for timestamps and metrics; defaults to clock.RealClock{}.
	Clock clock.PassiveClock
	// Config supplies hot-reloaded cluster-level defaults.
	Config *managerconfig.Store
	// RolloutMetrics records progressive rollout evaluations when non-nil.
	RolloutMetrics *managerconfig.RolloutMetrics
	// ConfigReloadEvents wakes the reconciler to re-evaluate Outdated on config reload.
	ConfigReloadEvents <-chan event.GenericEvent

	collabOnce         sync.Once
	clock              clock.PassiveClock
	admissionRetries   *reconcilex.AdmissionRetries
	hotMounter         *workspace.HotMounter
	storageArchiver    *workspace.Archiver
	metricsTracker     workspaceMetricsTracker
	snapshotFallbackMu sync.Mutex
	snapshotFallbacks  map[types.UID]snapshotFallbackEntry
}

type snapshotFallbackEntry struct {
	snapshotName     string
	storageClassName string
}

type workspaceContext = reconcilex.Context[*workspacesv1alpha1.Workspace]

type workspacePassState struct {
	resolved        *workspaceobj.ResolvedWorkspace
	clearRuntimePod bool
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
// +kubebuilder:rbac:groups=snapshot.storage.k8s.io,resources=volumesnapshots,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=resource.k8s.io,resources=resourceclaimtemplates,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=roles;rolebindings,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=coordination.k8s.io,resources=leases,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaceexecs/status,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=configs.rc.ayaka.io,resources=runtimedefinitions,verbs=get;list;watch

func (r *WorkspaceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	r.ensureCollaborators()

	pass := &workspacePassState{}
	runner := reconcilex.NewRunner(
		"workspaces-workspace",
		r.kube(),
		func() *workspacesv1alpha1.Workspace { return new(workspacesv1alpha1.Workspace) },
		reconcilex.WithFinalizer(workspaceFinalizer, r.finalizeWorkspace),
		reconcilex.WithRunnerOptimisticLock[*workspacesv1alpha1.Workspace](),
		reconcilex.WithClock[*workspacesv1alpha1.Workspace](r.clock),
		reconcilex.WithOnStatusCommitted(func(before, after *workspacesv1alpha1.Workspace) {
			if ready := meta.FindStatusCondition(after.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady); ready != nil {
				r.recordWorkspaceTransition(
					ctx, client.ObjectKeyFromObject(after), captureWorkspaceStatusSnapshot(before),
					after, ready.Status, ready.Reason, after.Status.ObservedGeneration, r.clock.Now(),
				)
			}
		}),
		reconcilex.WithOnConditionError(func(scope *reconcilex.Scope[*workspacesv1alpha1.Workspace], ce *reconcilex.ConditionError) {
			var podName *string
			if pass.clearRuntimePod {
				podName = new("")
			}

			applyWorkspaceStatus(scope.Object(), scope.Generation(), pass.resolved, metav1.ConditionFalse, ce.Reason, ce.Message, podName)
		}),
		reconcilex.WithReconciler(func(wsCtx *workspaceContext) error {
			return r.reconcileWorkspace(wsCtx, pass)
		}),
	)

	return runner.Reconcile(ctx, req)
}

func (r *WorkspaceReconciler) ensureCollaborators() {
	r.collabOnce.Do(func() {
		r.clock = reconcilex.NewDynamicClock(func() clock.PassiveClock { return r.Clock })
		r.admissionRetries = reconcilex.NewAdmissionRetries(reconcilex.WithAdmissionRetryClock(r.clock))
		r.hotMounter = workspace.NewHotMounter(r.clock, r.admissionRetries)
		r.storageArchiver = workspace.NewArchiver(r.StorageArchiveClient, r.clock)
	})
}

func (r *WorkspaceReconciler) archiver() *workspace.Archiver {
	r.ensureCollaborators()
	return r.storageArchiver
}

// kube reads Client and APIReader on each pass rather than freezing them in
// collabOnce so tests can swap intercepting clients between Reconcile calls.
func (r *WorkspaceReconciler) kube() *reconcilex.Kube {
	return reconcilex.NewKube(r.Client, reconcilex.WithLiveReader(r.APIReader), reconcilex.WithScheme(r.Scheme))
}

func (r *WorkspaceReconciler) resolveManagerConfig(ctx context.Context, ws *workspacesv1alpha1.Workspace) (workspaceobj.ReconciledManagerConfig, error) {
	target, err := r.Config.ResolveForWorkspace(ctx, ws, r.RolloutMetrics)
	if err != nil {
		return workspaceobj.ReconciledManagerConfig{}, err
	}

	return workspaceobj.ReconcileHomeConfig(target, r.StorageArchive), nil
}

func statusCheckpoint(ctx *workspaceContext, ws *workspace.Workspace) func(reason, message string) error {
	return func(reason, message string) error {
		applyWorkspaceStatus(ws.Raw, ctx.Generation(), ws.Plan, metav1.ConditionFalse, reason, message, nil)
		return ctx.Checkpoint()
	}
}

func requeueCondition(reason, message string, requeueAfter time.Duration) error {
	return &reconcilex.ConditionError{Reason: reason, Message: message, RequeueAfter: requeueAfter}
}

func (r *WorkspaceReconciler) reconcileWorkspace(ctx *workspaceContext, pass *workspacePassState) error {
	ws := workspace.New(ctx.Object())

	cfg, err := r.resolveManagerConfig(ctx, ws.Raw)
	if err != nil {
		return err
	}

	// Stage 1: Observe cached Pod, release claims if absent, and run terminal recovery.
	err = ws.LoadPod(ctx)
	if err != nil {
		return err
	}
	if ws.Pod == nil {
		_, err = workspace.ReleaseAllClaims(ctx, ws.Raw, r.hotMounter, cfg.HotMountImage)
		if err != nil {
			return err
		}
	}
	if ws.Pod == nil || k8sconditions.IsPodTerminal(ws.Pod) {
		err = ws.RecoverTerminalRuntime(ctx, r.hotMounter, cfg.HotMountImage, func(plan *workspaceobj.TerminalRuntimePlan, checkpoint bool) error {
			applyTerminalRuntimePlan(ws.Raw, ctx.Generation(), plan)
			if checkpoint {
				return ctx.Checkpoint()
			}

			return nil
		})
		if err != nil {
			return err
		}
	}

	// Stage 2: Plan platform, Home PVC, Environments, RuntimeDefinitions, and image moves.
	ws.Plan, err = workspaceobj.PlanPlatform(ws.Raw, cfg)
	if err != nil {
		return err
	}

	ws.Plan.ObservedGeneration = ctx.Generation()

	err = ws.LoadHome(ctx)
	if err != nil {
		return r.handleHomeLoadError(ctx, ws, err)
	}

	err = ws.ResolveEnvironments(ctx)
	if err != nil {
		return err
	}

	pass.resolved = ws.Plan

	err = ws.ResolveRuntime(ctx)
	if err != nil {
		return err
	}

	err = ws.MoveToDesiredImage(ctx, func(image string) error {
		ws.Raw.Status.RuntimeImage = image
		return ctx.Checkpoint()
	})
	if err != nil {
		return err
	}

	// Stage 3: Fast-path WarmPool Pod adoption before provisioning a new Home PVC.
	claimed, err := ws.TryClaimWarmPoolPod(ctx, commitWarmPoolClaimStatus(ctx, ws.Raw, ws.Plan))
	if err != nil {
		return err
	}
	if claimed {
		return reconcilex.NextLoop()
	}

	// Stage 4: Home PVC provisioning, binding, archive-recovery, or online resize.
	err = ws.ApplyObservedHome()
	if err != nil {
		pass.resolved = nil
		return err
	}

	err = r.reconcileHomeVolume(ctx, ws)
	if err != nil {
		return err
	}

	// Stage 5: Resolve dependencies and branch on desiredState.
	suspend := ws.DesiredSuspended()

	err = ws.ResolveDependencies(ctx)
	if err != nil {
		condErr, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		if !ok || !suspend || condErr.Reason != workspaceobj.ReasonWorktreeDeleting {
			return err
		}
	}

	summary, err := workspaceexecs.SummarizeForWorkspace(ctx, ws.Raw)
	if err != nil {
		return err
	}
	if suspend {
		return r.suspendWorkspace(ctx, ws, summary.Active > 0)
	}

	return r.reconcileRunning(ctx, pass, ws, summary.Active > 0)
}

func (r *WorkspaceReconciler) reconcileHomeVolume(ctx *workspaceContext, ws *workspace.Workspace) error {
	switch {
	case ws.IsDarwin():
		return nil

	case ws.Home == nil && homeclaims.NeedsProvisioning(ws.Raw):
		retryKey := reconcilex.FormatAdmissionRetryKey(ws.Raw.UID, ws.Raw.Generation, admissionSubjectHomeClaim)
		if retryAfter, pending := r.admissionRetries.Pending(retryKey); pending {
			return reconcilex.RequeueAfter(retryAfter)
		}

		claimName := ws.Plan.HomeClaimName
		if claimName == "" {
			claimName = volumeclaim.Name(volumeclaim.WorkspaceHome, ws.Raw.Name, 0)
		}

		storageSpec := ws.Plan.Storage
		sourceClaimName := ws.Plan.SourceClaimName
		sourceSnapshotName := ""
		if homeclaims.RecoverableFromArchive(ws.Raw) {
			if snapName, ok := storagearchive.VolumeSnapshotNameFromID(ws.Raw.Status.StorageArchive.SnapshotID); ok {
				sourceSnapshotName = snapName
				sourceClaimName = ""

				if fallbackSC := r.getSnapshotFallback(ws.Raw.UID, snapName); fallbackSC != "" {
					storageSpec.StorageClassName = fallbackSC
				} else if restoreSC := ws.Plan.ManagerConfig.StorageArchive.ResolveVolumeSnapshotRestoreStorageClass(ws.Raw); restoreSC != "" {
					storageSpec.StorageClassName = restoreSC
				}
			}
		}

		claim := homeclaims.New(ws.Raw, homeclaims.Inputs{
			Name:               claimName,
			Storage:            storageSpec,
			Image:              ws.Plan.Image,
			Revision:           ws.Plan.Revision,
			Environment:        ws.Plan.Environment,
			SourceClaimName:    sourceClaimName,
			SourceSnapshotName: sourceSnapshotName,
		})

		err := homeclaims.Create(ctx, ws.Raw, claim)
		if err != nil {
			if !reconcilex.IsAdmissionRejected(err) {
				return fmt.Errorf("create Workspace home PersistentVolumeClaim: %w", err)
			}

			message := reconcilex.FormatAdmissionRejection("Workspace home PersistentVolumeClaim", err)
			logf.FromContext(ctx).Info("API server rejected Workspace home PersistentVolumeClaim", "name", claimName, "message", err.Error())
			ws.Plan.SetStorage(metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, message)
			ws.Plan.HomeClaimName = ""

			return reconcilex.RetryableRejection(workspacesv1alpha1.WorkspaceReasonAdmissionRejected, message, r.admissionRetries.Record(retryKey))
		}

		ws.Plan.HomeClaimName = claim.Name

		r.admissionRetries.Clear(retryKey)
		logf.FromContext(ctx).Info("Created Workspace home PersistentVolumeClaim", "name", claim.Name)

		return checkpointHomeProvisioning(ctx, ws)

	case ws.Home == nil && homeclaims.RecoverableFromArchive(ws.Raw):
		ws.Plan.HomeClaimMissing = true

		msg := "Workspace home volume is archived in S3"
		if ws.Raw.Status.StorageArchive != nil && storagearchive.IsVolumeSnapshot(ws.Raw.Status.StorageArchive.SnapshotID) {
			msg = "Workspace home volume is archived as a VolumeSnapshot"
		}

		ws.Plan.SetStorage(metav1.ConditionTrue, "Archived", msg)

		return nil

	case ws.Home == nil:
		if storagearchive.IsArchiving(ws.Raw) {
			finalized, err := r.archiver().FinalizeSucceededPushWithMissingHome(ctx, ws, statusCheckpoint(ctx, ws))
			if err != nil {
				return err
			}
			if finalized {
				return reconcilex.NextLoop()
			}
		}

		message := fmt.Sprintf("Workspace home PVC %s is missing; restore it or recreate the Workspace", ws.Plan.HomeClaimName)
		ws.Plan.SetStorage(metav1.ConditionFalse, workspacesv1alpha1.ReasonVolumeClaimLost, message)

		return reconcilex.PermanentRejection(workspacesv1alpha1.ReasonVolumeClaimLost, message)

	case !ws.HomeBound():
		failureReason, failureMessage, err := volumeclaim.FailureReason(ctx, r.Client, ws.Home)
		if err != nil {
			return err
		}
		if failureReason != "" {
			if failureReason == volumeclaim.ReasonProvisioningFailed {
				handled, fbErr := r.tryVolumeSnapshotFallback(ctx, ws)
				if handled || fbErr != nil {
					return fbErr
				}
			}

			ws.Plan.SetStorage(metav1.ConditionFalse, failureReason, failureMessage)

			return reconcilex.PermanentRejection(failureReason, failureMessage)
		}

		waitForConsumer, err := volumeclaim.BindsOnFirstConsumer(ctx, r.Client, ws.Home)
		if err != nil {
			return err
		}
		if !waitForConsumer {
			return checkpointHomeProvisioning(ctx, ws)
		}

		ws.Plan.SetStorage(metav1.ConditionFalse, "WaitingForFirstConsumer", fmt.Sprintf("Workspace home PVC %s is waiting for a consumer Pod to bind", ws.Home.Name))

		return nil

	default:
		r.clearSnapshotFallback(ws.Raw.UID)
		ws.Plan.SetStorage(metav1.ConditionTrue, workspacesv1alpha1.ReasonVolumeClaimBound, fmt.Sprintf("Workspace home PVC %s is bound", ws.Home.Name))

		return ws.SyncHomeSize(ctx)
	}
}

func (r *WorkspaceReconciler) getSnapshotFallback(uid types.UID, snapName string) string {
	r.snapshotFallbackMu.Lock()
	defer r.snapshotFallbackMu.Unlock()

	if entry, ok := r.snapshotFallbacks[uid]; ok && entry.snapshotName == snapName {
		return entry.storageClassName
	}

	return ""
}

func (r *WorkspaceReconciler) setSnapshotFallback(uid types.UID, snapName, storageClassName string) {
	r.snapshotFallbackMu.Lock()
	defer r.snapshotFallbackMu.Unlock()

	if r.snapshotFallbacks == nil {
		r.snapshotFallbacks = map[types.UID]snapshotFallbackEntry{}
	}

	r.snapshotFallbacks[uid] = snapshotFallbackEntry{
		snapshotName:     snapName,
		storageClassName: storageClassName,
	}
}

func (r *WorkspaceReconciler) clearSnapshotFallback(uid types.UID) {
	r.snapshotFallbackMu.Lock()
	defer r.snapshotFallbackMu.Unlock()

	delete(r.snapshotFallbacks, uid)
}

func (r *WorkspaceReconciler) tryVolumeSnapshotFallback(ctx *workspaceContext, ws *workspace.Workspace) (bool, error) {
	snapName, ok := homeclaims.SourceSnapshot(ws.Home)
	if !ok {
		return false, nil
	}

	fallbackSC := ws.Plan.ManagerConfig.StorageArchive.ResolveVolumeSnapshotFallbackStorageClass(ws.Raw)
	currentSC := ptr.Deref(ws.Home.Spec.StorageClassName, "")
	if fallbackSC == "" || fallbackSC == currentSC {
		return false, nil
	}

	r.setSnapshotFallback(ws.Raw.UID, snapName, fallbackSC)

	if ws.Pod != nil && ws.PodOwned() && !k8sconditions.IsPodReady(ws.Pod) && ws.Pod.DeletionTimestamp.IsZero() {
		err := ws.DeletePod(ctx)
		if err != nil {
			return true, fmt.Errorf("delete Workspace runtime Pod for VolumeSnapshot fallback: %w", err)
		}
	}

	_, err := homeclaims.DeleteWithUID(ctx, ws.Raw.Namespace, ws.Home.Name, ws.Home.UID)
	if err != nil {
		return true, err
	}

	msg := "Retrying VolumeSnapshot restore with fallback StorageClass " + fallbackSC
	logf.FromContext(ctx).Info("Falling back to secondary StorageClass after VolumeSnapshot provisioning failure",
		"pvc", ws.Home.Name,
		"snapshot", snapName,
		"fromStorageClass", currentSC,
		"fallbackStorageClass", fallbackSC,
	)
	ws.Plan.SetStorage(metav1.ConditionFalse, "VolumeSnapshotFallback", msg)

	return true, reconcilex.RetryableRejection("VolumeSnapshotFallback", msg, workspaceobj.DefaultDependencyRequeue)
}

func checkpointHomeProvisioning(ctx *workspaceContext, ws *workspace.Workspace) error {
	ws.Plan.SetStorage(metav1.ConditionFalse, workspaceobj.ReasonProvisioning, "Workspace home volume is provisioning")
	applyWorkspaceStatus(ws.Raw, ctx.Generation(), ws.Plan, metav1.ConditionFalse, workspaceobj.ReasonProvisioning, "Workspace home volume is provisioning", nil)

	err := ctx.Checkpoint()
	if err != nil {
		return err
	}

	err = ws.CreateEnvironmentClaims(ctx)
	if err != nil {
		return err
	}

	return reconcilex.Stop()
}

func (r *WorkspaceReconciler) reconcileRunning(ctx *workspaceContext, pass *workspacePassState, ws *workspace.Workspace, active bool) error {
	if reason, message := workspaceobj.ValidateWorkspacePodMetadata(ws.Raw.Spec.PodMetadata); reason != "" {
		return reconcilex.PermanentRejection(reason, message)
	}

	err := ws.SyncInfra(ctx)
	if err != nil {
		return err
	}
	if ws.Pod == nil {
		// Verify absence live before creating a new Pod so RWO volumes are never double-mounted.
		err = ws.LoadPodLive(ctx)
		if err != nil {
			return err
		}
	}
	if ws.Pod == nil {
		return r.createRuntimePod(ctx, pass, ws)
	}

	return r.syncRunningPod(ctx, ws, active)
}

func (r *WorkspaceReconciler) createRuntimePod(ctx *workspaceContext, pass *workspacePassState, ws *workspace.Workspace) error {
	log := logf.FromContext(ctx)

	// A Ready runtime vanished without controller deletion; publish once before replacing.
	if meta.IsStatusConditionTrue(ws.Raw.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady) && ws.Raw.Status.RuntimePodName != "" {
		return reconcilex.RetryableRejection(workspacesv1alpha1.WorkspaceReasonRuntimeMissing, fmt.Sprintf("Workspace runtime Pod %s is missing; creating a replacement", ws.Raw.Status.RuntimePodName), workspaceobj.DefaultDependencyRequeue)
	}

	pass.clearRuntimePod = true

	released, err := workspace.ReleaseAllClaims(ctx, ws.Raw, r.hotMounter, ws.RunnerImage())
	if err != nil {
		return err
	}
	if !released {
		return reconcilex.RetryableRejection(workspaceobj.ReasonUnmounting, "Previous Workspace Worktree mounts are stopping", workspaceobj.DefaultDependencyRequeue)
	}

	retryKey := reconcilex.FormatAdmissionRetryKey(ws.Raw.UID, ws.Raw.Generation, admissionSubjectRuntime)
	if retryAfter, pending := r.admissionRetries.Pending(retryKey); pending {
		return reconcilex.RequeueAfter(retryAfter)
	}

	err = ws.CreateEnvironmentClaims(ctx)
	if err != nil {
		return err
	}

	err = ws.SyncEnvironmentConfigMap(ctx)
	if err != nil {
		return err
	}

	err = r.archiver().PrepareWake(ctx, ws, statusCheckpoint(ctx, ws))
	if err != nil {
		return err
	}

	err = ws.AdmitAllMountClaims(ctx)
	if err != nil {
		return err
	}

	pod, err := workspaceobj.BuildRuntimePod(ws.Raw, ws.Plan)
	if err != nil {
		return err
	}

	storagearchive.InjectRestoreInitContainer(pod, ws.Plan.RestoreArchive)

	err = runtimepods.Create(ctx, ws.Raw, pod)
	if err != nil {
		if !reconcilex.IsAdmissionRejected(err) {
			return fmt.Errorf("create Workspace runtime Pod: %w", err)
		}

		log.Info("API server rejected Workspace runtime Pod", "name", pod.Name, "message", err.Error())
		message := reconcilex.FormatAdmissionRejection("Workspace runtime Pod", err)

		// Release admitted holders so a rejected Workspace does not block others.
		_, releaseErr := workspace.ReleaseAllClaims(ctx, ws.Raw, r.hotMounter, ws.RunnerImage())
		if releaseErr != nil {
			return releaseErr
		}

		return reconcilex.RetryableRejection(workspacesv1alpha1.WorkspaceReasonAdmissionRejected, message, r.admissionRetries.Record(retryKey))
	}

	r.admissionRetries.Clear(retryKey)

	pass.clearRuntimePod = false

	log.Info("Created Workspace runtime Pod", "name", pod.Name)
	applyWorkspaceStatus(ws.Raw, ctx.Generation(), ws.Plan, metav1.ConditionFalse, workspaceobj.ReasonStarting, "Workspace runtime Pod is starting", &pod.Name)

	return reconcilex.Stop()
}

func (r *WorkspaceReconciler) syncRunningPod(ctx *workspaceContext, ws *workspace.Workspace, active bool) error {
	if !ws.PodOwned() {
		return reconcilex.PermanentRejection(workspaceobj.ReasonRuntimePodConflict, "A Pod with the Workspace runtime name exists but is not owned by this Workspace")
	}
	if k8sconditions.IsPodTerminal(ws.Pod) {
		return reconcilex.NextLoop()
	}

	expectedTopology, err := workspaceobj.ComputeTopologyHash(ws.Raw, ws.Plan)
	if err != nil {
		return err
	}

	err = ws.StampAdoptedTopology(ctx, expectedTopology)
	if err != nil {
		return err
	}
	if !ws.Pod.DeletionTimestamp.IsZero() {
		return reconcilex.PermanentRejection(workspaceobj.ReasonStopping, "Workspace runtime Pod is stopping")
	}

	err = ws.EnforceRunningWriteClaims(ctx, expectedTopology, r.hotMounter)
	if err != nil {
		return err
	}

	err = ws.SyncPodMetadata(ctx)
	if err != nil {
		return err
	}
	if topologyChanged, resourcesChanged := ws.PodNeedsRebuild(expectedTopology, ws.Plan.GPUPlan.Resources); topologyChanged || resourcesChanged {
		return r.replaceRunningPod(ctx, ws, resourcesChanged, active)
	}

	err = ws.SyncEnvironmentConfigMap(ctx)
	if err != nil {
		return err
	}

	err = ws.SyncPodResources(ctx)
	if err != nil {
		return err
	}

	archiver := r.archiver()

	if ws.Pod.Spec.NodeName != "" || k8sconditions.IsPodReady(ws.Pod) {
		err = archiver.ReleaseHoldOnScheduledPod(ctx, ws)
		if err != nil {
			return err
		}
	}

	requeueAfter, err := archiver.EnsureRestoreCredsFresh(ctx, ws)
	if err != nil {
		return err
	}
	if failureReason, failureMessage := workspaceobj.WorkspaceInitializationFailure(ws.Pod); failureReason != "" {
		return requeueCondition(failureReason, failureMessage, requeueAfter)
	}
	if schedulerMessage, unschedulable := k8sconditions.PodUnschedulable(ws.Pod); unschedulable {
		return requeueCondition(workspacesv1alpha1.WorkspaceReasonUnschedulable, "Workspace runtime Pod cannot be scheduled: "+schedulerMessage, requeueAfter)
	}

	if !k8sconditions.IsPodReady(ws.Pod) {
		pending, err := ws.EnsureEnvironmentClaimsReady(ctx, requeueAfter)
		if err != nil {
			return err
		}
		if pending && (requeueAfter == 0 || workspaceobj.DefaultDependencyRequeue < requeueAfter) {
			requeueAfter = workspaceobj.DefaultDependencyRequeue
		}

		previousReady := meta.FindStatusCondition(ws.Raw.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		if previousReady != nil && (previousReady.Status == metav1.ConditionTrue || previousReady.Reason == workspaceobj.ReasonNotReady) {
			return requeueCondition(workspaceobj.ReasonNotReady, "Workspace runtime Pod is not ready", requeueAfter)
		}

		return requeueCondition(workspaceobj.ReasonStarting, "Workspace runtime Pod is starting", requeueAfter)
	}

	err = archiver.MarkActive(ctx, ws)
	if err != nil {
		return err
	}

	if ws.IsLinux() {
		err = ws.SyncLinuxHotMounts(ctx, r.hotMounter, active)
		if err != nil {
			return err
		}
	}

	applyWorkspaceStatus(ws.Raw, ctx.Generation(), ws.Plan, metav1.ConditionTrue, workspaceobj.ReasonWorkspaceReady, "Workspace runtime is ready", nil)

	return nil
}

func (r *WorkspaceReconciler) replaceRunningPod(ctx *workspaceContext, ws *workspace.Workspace, resourcesChanged, active bool) error {
	subject := "topology"
	if resourcesChanged {
		subject = "resources"
	}
	if active {
		return reconcilex.PermanentRejection(workspaceobj.ReasonTopologyChangeBlocked, "Workspace "+subject+" changed while processes are active")
	}

	removed, err := r.hotMounter.RemoveAll(ctx, ws.Raw, ws.RunnerImage())
	if err != nil {
		return err
	}
	if !removed {
		return reconcilex.RetryableRejection(workspaceobj.ReasonUnmounting, "Workspace Worktree mounts are stopping", workspaceobj.DefaultDependencyRequeue)
	}

	if ws.Pod.DeletionTimestamp.IsZero() {
		err = ws.DeletePod(ctx)
		if err != nil {
			return fmt.Errorf("replace Workspace runtime Pod: %w", err)
		}
	}

	return reconcilex.PermanentRejection(workspaceobj.ReasonReplacing, "Workspace runtime Pod "+subject+" changed")
}

func (r *WorkspaceReconciler) handleHomeLoadError(ctx *workspaceContext, ws *workspace.Workspace, loadErr error) error {
	if !volumeclaim.IsConflict(loadErr) {
		return fmt.Errorf("get Workspace home PersistentVolumeClaim: %w", loadErr)
	}

	if volumeclaim.IsTerminating(loadErr) && ws.DesiredSuspended() {
		archived, cleanupErr := r.releaseTerminatingHomeConsumers(ctx, ws)
		if cleanupErr != nil {
			return cleanupErr
		}
		if archived {
			return reconcilex.Stop()
		}
	}

	ws.Plan.SetStorage(metav1.ConditionFalse, workspacesv1alpha1.ReasonVolumeClaimConflict, loadErr.Error())
	applyWorkspaceStatus(ws.Raw, ctx.Generation(), ws.Plan, metav1.ConditionFalse, workspacesv1alpha1.ReasonVolumeClaimConflict, loadErr.Error(), nil)

	return reconcilex.Stop()
}

// releaseTerminatingHomeConsumers tears down Workspace-owned runtime and
// archive helper Pods when a suspended Workspace's Home PVC is already
// Terminating, breaking the pvc-protection deadlock where LoadHome's
// VolumeClaimConflict previously short-circuited before suspendWorkspace.
// Returns (true, nil) when a succeeded push Job was checkpointed into Archived.
func (r *WorkspaceReconciler) releaseTerminatingHomeConsumers(ctx *workspaceContext, ws *workspace.Workspace) (bool, error) {
	summary, err := workspaceexecs.SummarizeForWorkspace(ctx, ws.Raw)
	if err != nil {
		return false, err
	}
	if summary.Active > 0 {
		return false, nil
	}

	err = ws.LoadPodLive(ctx)
	if err != nil {
		return false, fmt.Errorf("get runtime Pod for terminating home PVC: %w", err)
	}
	if ws.Pod != nil && ws.PodOwned() && ws.Pod.DeletionTimestamp.IsZero() {
		err = ws.DeletePod(ctx)
		if err != nil {
			return false, fmt.Errorf("delete Workspace runtime Pod holding terminating home PVC: %w", err)
		}

		logf.FromContext(ctx).Info("Deleted Workspace runtime Pod holding terminating home PVC", "name", ws.Pod.Name)
	}

	return r.archiver().CleanupForTerminatingHome(ctx, ws, statusCheckpoint(ctx, ws))
}
