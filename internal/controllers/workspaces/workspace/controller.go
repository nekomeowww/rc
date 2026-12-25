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

// Package workspacectrl implements the Workspace Kubernetes controller: Home
// storage, the runtime Pod, Worktree mounts, and the retention policy that
// suspends and deletes idle Workspaces.
package workspacectrl

import (
	"context"
	"fmt"
	"sync"

	"github.com/nekomeowww/fo"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/metrics"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	workspaceFinalizer        = worktreeobj.WorkspaceCleanupFinalizer
	admissionSubjectRuntime   = "runtime-pod"
	admissionSubjectHomeClaim = "home-volume-claim"
)

// HistoryPruner applies a retention policy to one supervisor's history.
type HistoryPruner = workspaceobj.HistoryPruner

// ActivityReader reads the work a running supervisor recorded.
type ActivityReader = workspaceobj.ActivityReader

// WorkspaceReconciler reconciles Workspace storage, the runtime Pod, Worktree
// mounts, and the retention policy.
type WorkspaceReconciler struct {
	client.Client

	// APIReader bypasses the informer cache. It is read only right before
	// irreversible acts. SetupWithManager sets it from the manager.
	APIReader client.Reader
	Scheme    *runtime.Scheme
	// StorageArchive holds archive credentials loaded from the manager environment.
	StorageArchive archiveobj.Config
	// StorageArchiveClient mints scoped STS credentials and cleans up S3 prefixes.
	StorageArchiveClient archiveobj.Client
	// Metrics records OpenTelemetry Workspace lifecycle metrics when non-nil.
	Metrics *metrics.WorkspaceMetrics
	// Clock supplies current time for timestamps and metrics; defaults to clock.RealClock{}.
	Clock clock.PassiveClock
	// Config supplies hot-reloaded cluster-level defaults and lifecycle
	// timeouts.
	Config *managerconfig.Store
	// RolloutMetrics records progressive rollout evaluations when non-nil.
	RolloutMetrics *managerconfig.RolloutMetrics
	// ConfigReloadEvents wakes the reconciler to re-evaluate Outdated on config reload.
	ConfigReloadEvents <-chan event.GenericEvent
	// EventRecorder records Events about runtime resolution. Nil records none.
	EventRecorder events.EventRecorder
	// History prunes each running supervisor's finished process records.
	History workspaceobj.HistoryPruner
	// Activity reads the work a running supervisor recorded, such as tool
	// calls served by a resident agent. It is asked only at an idle deadline,
	// never polled. Nil disables the check.
	Activity workspaceobj.ActivityReader

	collabOnce       sync.Once
	clock            clock.PassiveClock
	admissionRetries *reconcilex.AdmissionRetries
	hotMounter       *workspace.HotMounter
	storageArchiver  *workspace.Archiver
	metricsTracker   workspaceMetricsTracker

	buildOnce sync.Once
	runner    *reconcilex.Reconciler[*workspacesv1alpha1.Workspace]
	buildErr  error
	// hooks adds the reconcilex hooks the manager carries. SetupWithManager
	// sets it before the first build.
	hooks reconcilex.Option
}

// Conditions a Workspace publishes. Ready copies the first counted condition
// that is not healthy, in this order.
var workspaceConditions = &reconcilex.ConditionSet{
	Ready:       workspacesv1alpha1.WorkspaceConditionReady,
	ReadyReason: workspaceobj.ReasonWorkspaceReady,
	Types: []*reconcilex.ConditionType{
		{Name: workspacesv1alpha1.WorkspaceConditionSuspended, Polarity: reconcilex.FalseIsHealthy, CountsTowardReady: true},
		{Name: workspacesv1alpha1.WorkspaceConditionStorageReady, CountsTowardReady: true},
		{Name: workspacesv1alpha1.WorkspaceConditionRuntimeReady, CountsTowardReady: true},
		{Name: workspacesv1alpha1.WorkspaceConditionMountsReady, CountsTowardReady: true},
		// RuntimeResolved and DependenciesReady do not count: a Workspace on
		// Hold keeps its running Pod Ready. Without a Pod, RuntimeReady
		// reports their reason, so Ready still names it.
		{Name: workspacesv1alpha1.WorkspaceConditionRuntimeResolved},
		{Name: workspacesv1alpha1.WorkspaceConditionDependenciesReady},
		{Name: workspacesv1alpha1.WorkspaceConditionOutdated, Polarity: reconcilex.FalseIsHealthy},
		{Name: workspacesv1alpha1.WorkspaceConditionResourcesResizing, Polarity: reconcilex.FalseIsHealthy},
		{Name: workspacesv1alpha1.WorkspaceConditionStorageResizing, Polarity: reconcilex.FalseIsHealthy},
	},
	// The finalizer sets DeletionBlocked while it waits.
	Retained: []string{
		workspacesv1alpha1.WorkspaceConditionDeletionBlocked,
	},
}

// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces/finalizers,verbs=update
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaceenvironments;actors,verbs=get;list;watch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaceexecs,verbs=get;list;watch;update;patch;delete
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositories,verbs=get;list;watch
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=worktrees,verbs=get;list;watch;patch
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims;pods;serviceaccounts;configmaps;secrets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=pods/exec;pods/log;pods/portforward,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=pods/resize,verbs=update;patch
// +kubebuilder:rbac:groups="",resources=events,verbs=get;list;watch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch
// +kubebuilder:rbac:groups=storage.k8s.io,resources=storageclasses,verbs=get;list;watch
// +kubebuilder:rbac:groups=snapshot.storage.k8s.io,resources=volumesnapshotcontents,verbs=get
// +kubebuilder:rbac:groups=snapshot.storage.k8s.io,resources=volumesnapshots,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=resource.k8s.io,resources=resourceclaimtemplates,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=roles;rolebindings,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=coordination.k8s.io,resources=leases,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaceexecs/status,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=configs.rc.ayaka.io,resources=runtimedefinitions,verbs=get;list;watch

// Reconcile runs one pass of the phase table over a Workspace.
func (r *WorkspaceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	runner, err := r.build()
	if err != nil {
		return ctrl.Result{}, err
	}

	return runner.Reconcile(ctx, req)
}

// workspaceController is the phase table. Each phase handler lives in its
// own file. kube is the handle the Reconciler uses; the handlers that write
// outside a pass use its client.
func (r *WorkspaceReconciler) workspaceController(kube *reconcilex.Kube) (*reconcilex.Controller[*workspacesv1alpha1.Workspace, *workspaceState], error) {
	const (
		suspended         = workspacesv1alpha1.WorkspaceConditionSuspended
		storageReady      = workspacesv1alpha1.WorkspaceConditionStorageReady
		runtimeReady      = workspacesv1alpha1.WorkspaceConditionRuntimeReady
		mountsReady       = workspacesv1alpha1.WorkspaceConditionMountsReady
		runtimeResolved   = workspacesv1alpha1.WorkspaceConditionRuntimeResolved
		dependenciesReady = workspacesv1alpha1.WorkspaceConditionDependenciesReady
	)

	handlers, err := r.newPhaseHandlers(kube)
	if err != nil {
		return nil, err
	}

	return reconcilex.NewController[*workspacesv1alpha1.Workspace, *workspaceState](
		workspaceConditions,
		func(ws *workspacesv1alpha1.Workspace) *[]metav1.Condition { return &ws.Status.Conditions },
		r.newState,
		[]*reconcilex.Phase[*workspaceState]{
			// The idle clock: status.lastExecutionCompletedAt belongs here.
			// It runs first so a pass that fails later still records it.
			{Name: "ExecutionClock", Handler: handlers.executionClock},
			// Sweeps executor leases and wakes an idle-suspended Workspace a
			// lease needs, before any phase acts on desiredState.
			{Name: "ExecutorLeases", Handler: handlers.executorLeases},
			// Plans the platform, Environments, and the RuntimeDefinition.
			{Owns: runtimeResolved, Handler: handlers.runtimeResolved},
			// ConfigMaps, Secrets, Repositories, and Worktrees the Pod uses.
			// Act labels the user Secrets the cache must hold.
			{Owns: dependenciesReady, Needs: []string{runtimeResolved}, Handler: handlers.dependencies},
			// Deletes a finished or failed runtime Pod once its diagnosis is
			// recorded, whatever the dependencies report.
			{Name: "RecoverTerminalRuntime", Handler: handlers.recoverTerminalRuntime},
			// Adopts a warm pool Pod before provisioning a new Home PVC.
			{Name: "ClaimWarmPod", Needs: []string{runtimeResolved}, Handler: handlers.claimWarmPod},
			// The Home PVC: provisioning, archive restore, fallback, resize.
			// status.homeVolumeClaimName and homeStorageCapacity belong here.
			{Owns: storageReady, Needs: []string{runtimeResolved}, Handler: handlers.storage},
			// Stops the runtime and archives the Home when desiredState is
			// Suspended. status.storageArchive belongs here and to
			// RuntimeReady, which prepares a wake.
			{Owns: suspended, Handler: handlers.suspended},
			// The runtime Pod. status.podName, runtime, runtimeImage,
			// dataPlane, and dockerVolumeClaimName belong here.
			{Owns: runtimeReady, Needs: []string{runtimeResolved, dependenciesReady, storageReady, suspended}, Handler: handlers.runtime},
			// Worktree hot mounts on a running Linux runtime.
			{Owns: mountsReady, Needs: []string{runtimeResolved, dependenciesReady, runtimeReady}, Handler: handlers.mounts},
			// status.allocatedResources belongs here.
			{Owns: workspacesv1alpha1.WorkspaceConditionResourcesResizing, Needs: []string{runtimeReady}, Handler: handlers.resourcesResizing},
			{Owns: workspacesv1alpha1.WorkspaceConditionStorageResizing, Needs: []string{storageReady}, Handler: handlers.storageResizing},
			{Owns: workspacesv1alpha1.WorkspaceConditionOutdated, Handler: handlers.outdated},
			// Retention: activity clocks and automatic suspension and
			// deletion. status.lifecycle, lastActivityTime,
			// runningSince, suspendedAt, and executionAdmissionClosed belong
			// here.
			{Name: "Retention", Handler: handlers.retention},
			{Name: "HistoryPruning", Handler: handlers.historyPruning},
		},
		reconcilex.WithFinalizer(workspaceFinalizer, r.finalizeWorkspace),
		// Lifecycle metrics follow written status only, so a pass whose
		// write conflicts records nothing and the next pass records the
		// transition once.
		reconcilex.WithStatusWritten(r.recordTransition),
		reconcilex.WithObservedGeneration(func(ws *workspacesv1alpha1.Workspace) *int64 { return &ws.Status.ObservedGeneration }),
	), nil
}

// phaseHandlers are the handlers of the Workspace phase table.
type phaseHandlers struct {
	executionClock         *ExecutionClockPhase
	executorLeases         *ExecutorLeasesPhase
	runtimeResolved        *RuntimeResolvedPhase
	dependencies           *DependenciesPhase
	recoverTerminalRuntime *RecoverTerminalRuntimePhase
	claimWarmPod           *ClaimWarmPodPhase
	storage                *StoragePhase
	suspended              *SuspendedPhase
	runtime                *RuntimePhase
	mounts                 *MountsPhase
	resourcesResizing      *ResourcesResizingPhase
	storageResizing        *StorageResizingPhase
	outdated               *OutdatedPhase
	retention              *RetentionPhase
	historyPruning         *HistoryPruningPhase
}

// newPhaseHandlers builds the phase handlers from the collaborators r holds.
// ensureCollaborators must have run.
func (r *WorkspaceReconciler) newPhaseHandlers(kube *reconcilex.Kube) (*phaseHandlers, error) {
	var (
		handlers phaseHandlers
		err      error
	)

	may := fo.NewMay0()

	handlers.executionClock, err = NewExecutionClockPhase()(NewExecutionClockPhaseParams{})
	may.Invoke(err)
	handlers.executorLeases, err = NewExecutorLeasesPhase()(NewExecutorLeasesPhaseParams{})
	may.Invoke(err)
	handlers.runtimeResolved, err = NewRuntimeResolvedPhase()(NewRuntimeResolvedPhaseParams{})
	may.Invoke(err)
	handlers.dependencies, err = NewDependenciesPhase()(NewDependenciesPhaseParams{})
	may.Invoke(err)
	handlers.recoverTerminalRuntime, err = NewRecoverTerminalRuntimePhase()(NewRecoverTerminalRuntimePhaseParams{HotMounter: r.hotMounter})
	may.Invoke(err)
	handlers.claimWarmPod, err = NewClaimWarmPodPhase()(NewClaimWarmPodPhaseParams{})
	may.Invoke(err)
	handlers.storage, err = NewStoragePhase()(NewStoragePhaseParams{Archiver: r.storageArchiver, AdmissionRetries: r.admissionRetries})
	may.Invoke(err)
	handlers.suspended, err = NewSuspendedPhase()(NewSuspendedPhaseParams{Archiver: r.storageArchiver, HotMounter: r.hotMounter})
	may.Invoke(err)
	handlers.runtime, err = NewRuntimePhase()(NewRuntimePhaseParams{
		Archiver:         r.storageArchiver,
		HotMounter:       r.hotMounter,
		AdmissionRetries: r.admissionRetries,
	})
	may.Invoke(err)
	handlers.mounts, err = NewMountsPhase()(NewMountsPhaseParams{HotMounter: r.hotMounter})
	may.Invoke(err)
	handlers.resourcesResizing, err = NewResourcesResizingPhase()(NewResourcesResizingPhaseParams{})
	may.Invoke(err)
	handlers.storageResizing, err = NewStorageResizingPhase()(NewStorageResizingPhaseParams{})
	may.Invoke(err)
	handlers.outdated, err = NewOutdatedPhase()(NewOutdatedPhaseParams{})
	may.Invoke(err)
	handlers.retention, err = NewRetentionPhase()(NewRetentionPhaseParams{Activity: r.Activity})
	may.Invoke(err)
	handlers.historyPruning, err = NewHistoryPruningPhase()(NewHistoryPruningPhaseParams{
		History: workspaceobj.NewHistoryRetention(kube.Client(), r.History, r.clock),
	})
	may.Invoke(err)

	err = may.CollectAsError()
	if err != nil {
		return nil, fmt.Errorf("build Workspace phase handlers: %w", err)
	}

	return &handlers, nil
}

// build makes the reconcilex Reconciler once, from the clients r holds at
// that moment, so its expectations and stale-read guard live as long as r.
// SetupWithManager calls it first, so a bad phase table fails setup; tests
// that drive r without a manager build it on their first Reconcile and
// build a new WorkspaceReconciler to change clients.
func (r *WorkspaceReconciler) build() (*reconcilex.Reconciler[*workspacesv1alpha1.Workspace], error) {
	r.buildOnce.Do(func() {
		r.ensureCollaborators()

		kube := r.kube()

		var ctl *reconcilex.Controller[*workspacesv1alpha1.Workspace, *workspaceState]

		ctl, r.buildErr = r.workspaceController(kube)
		if r.buildErr != nil {
			r.buildErr = fmt.Errorf("build Workspace phase handlers: %w", r.buildErr)
			return
		}

		r.runner, r.buildErr = reconcilex.New(
			"workspaces-workspace",
			kube,
			ctl,
			reconcilex.WithClock(r.clock),
			reconcilex.WithEventRecorder(r.EventRecorder),
			r.hooks,
		)
		if r.buildErr != nil {
			r.buildErr = fmt.Errorf("build Workspace reconciler: %w", r.buildErr)
		}
	})

	return r.runner, r.buildErr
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

func (r *WorkspaceReconciler) kube() *reconcilex.Kube {
	reader := r.APIReader
	if reader == nil {
		reader = r.Client
	}

	return reconcilex.NewKube(r.Client, reconcilex.WithLiveReader(reader), reconcilex.WithScheme(r.Scheme))
}

func (r *WorkspaceReconciler) resolveManagerConfig(ctx context.Context, ws *workspacesv1alpha1.Workspace) (workspaceobj.ReconciledManagerConfig, error) {
	target, err := r.Config.ResolveForWorkspace(ctx, ws, r.RolloutMetrics)
	if err != nil {
		return workspaceobj.ReconciledManagerConfig{}, err
	}

	return workspaceobj.ReconcileHomeConfig(target, r.StorageArchive), nil
}
