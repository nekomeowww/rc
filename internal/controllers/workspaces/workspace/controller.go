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
	"reflect"
	"sync"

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
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	workspaceFinalizer        = worktrees.WorkspaceCleanupFinalizer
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
	StorageArchive storagearchive.Config
	// StorageArchiveClient mints scoped STS credentials and cleans up S3 prefixes.
	StorageArchiveClient storagearchive.Client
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
	collabMu         sync.Mutex
	clock            clock.PassiveClock
	admissionRetries *reconcilex.AdmissionRetries
	hotMounter       *workspace.HotMounter
	storageArchiver  *workspace.Archiver
	metricsTracker   workspaceMetricsTracker
	history          *workspaceobj.HistoryRetention

	runnerMu sync.Mutex
	runner   *reconcilex.Reconciler[*workspacesv1alpha1.Workspace]
	// runnerClients records the clients runner was built with, so a test
	// that swaps Client or APIReader gets a runner on the new ones.
	runnerClients [2]any
}

// Conditions a Workspace publishes. Ready copies the first counted condition
// that is not healthy, in this order.
var workspaceConditions = reconcilex.ConditionSet{
	Ready:       workspacesv1alpha1.WorkspaceConditionReady,
	ReadyReason: workspaceobj.ReasonWorkspaceReady,
	Types: []reconcilex.ConditionType{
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
	runner, err := r.ensureRunner()
	if err != nil {
		return ctrl.Result{}, err
	}

	return runner.Reconcile(ctx, req)
}

// workspaceController is the phase table. Each phase lives in its own file.
func (r *WorkspaceReconciler) workspaceController() reconcilex.Controller[*workspacesv1alpha1.Workspace, *workspaceState] {
	const (
		suspended         = workspacesv1alpha1.WorkspaceConditionSuspended
		storageReady      = workspacesv1alpha1.WorkspaceConditionStorageReady
		runtimeReady      = workspacesv1alpha1.WorkspaceConditionRuntimeReady
		mountsReady       = workspacesv1alpha1.WorkspaceConditionMountsReady
		runtimeResolved   = workspacesv1alpha1.WorkspaceConditionRuntimeResolved
		dependenciesReady = workspacesv1alpha1.WorkspaceConditionDependenciesReady
	)

	return reconcilex.Controller[*workspacesv1alpha1.Workspace, *workspaceState]{
		Conditions:           workspaceConditions,
		ConditionsOf:         func(ws *workspacesv1alpha1.Workspace) *[]metav1.Condition { return &ws.Status.Conditions },
		ObservedGenerationOf: func(ws *workspacesv1alpha1.Workspace) *int64 { return &ws.Status.ObservedGeneration },
		NewState:             r.newState,
		Phases: []reconcilex.Phase[*workspaceState]{
			// Sweeps executor leases and wakes an idle-suspended Workspace a
			// lease needs, before any phase acts on desiredState.
			{Name: "ExecutorLeases", Act: r.syncExecutorLeases},
			// Plans the platform, Environments, and the RuntimeDefinition.
			{Owns: runtimeResolved, Observe: observeRuntimeResolved},
			// ConfigMaps, Secrets, Repositories, and Worktrees the Pod uses.
			{Owns: dependenciesReady, Needs: []string{runtimeResolved}, Observe: observeDependencies},
			// Deletes a finished or failed runtime Pod once its diagnosis is
			// recorded, whatever the dependencies report.
			{Name: "RecoverTerminalRuntime", Act: recoverTerminalRuntime},
			// Adopts a warm pool Pod before provisioning a new Home PVC.
			{Name: "ClaimWarmPod", Needs: []string{runtimeResolved}, Act: claimWarmPod},
			// The Home PVC: provisioning, archive restore, fallback, resize.
			// status.homeVolumeClaimName and homeStorageCapacity belong here.
			{Owns: storageReady, Needs: []string{runtimeResolved}, Observe: observeStorage, Act: syncStorage, Blocked: blockedStorage},
			// Stops the runtime and archives the Home when desiredState is
			// Suspended. status.storageArchive belongs here and to
			// RuntimeReady, which prepares a wake.
			{Owns: suspended, Observe: observeSuspended, Act: syncSuspended},
			// The runtime Pod. status.podName, runtime, runtimeImage,
			// dataPlane, and dockerVolumeClaimName belong here.
			{
				Owns:    runtimeReady,
				Needs:   []string{runtimeResolved, dependenciesReady, storageReady, suspended},
				Observe: observeRuntime,
				Act:     syncRuntime,
				Blocked: blockedRuntime,
			},
			// Worktree hot mounts on a running Linux runtime.
			{Owns: mountsReady, Needs: []string{runtimeResolved, dependenciesReady, runtimeReady}, Observe: observeMounts, Act: syncMounts},
			// status.allocatedResources belongs here.
			{Owns: workspacesv1alpha1.WorkspaceConditionResourcesResizing, Needs: []string{runtimeReady}, Observe: observeResourcesResizing},
			{Owns: workspacesv1alpha1.WorkspaceConditionStorageResizing, Needs: []string{storageReady}, Observe: observeStorageResizing},
			{Owns: workspacesv1alpha1.WorkspaceConditionOutdated, Observe: observeOutdated},
			// Retention: activity clocks and automatic suspension and
			// deletion. status.lifecycle, lastActivityTime,
			// runningSince, suspendedAt, and executionAdmissionClosed belong
			// here.
			{Name: "Retention", Act: r.syncRetention},
			{Name: "HistoryPruning", Act: r.pruneHistory},
			{Name: "RecordMetrics", Act: r.recordMetrics},
		},
		Finalizer: workspaceFinalizer,
		Finalize:  r.finalizeWorkspace,
	}
}

// ensureRunner builds the reconcilex Reconciler once per pair of clients.
// SetupWithManager calls it at startup, so a bad phase table fails there.
func (r *WorkspaceReconciler) ensureRunner() (*reconcilex.Reconciler[*workspacesv1alpha1.Workspace], error) {
	r.ensureCollaborators()

	r.runnerMu.Lock()
	defer r.runnerMu.Unlock()

	clients := [2]any{r.Client, r.APIReader}
	if r.runner != nil && sameClients(r.runnerClients, clients) {
		return r.runner, nil
	}

	runner, err := reconcilex.New(
		"workspaces-workspace",
		r.kube(),
		r.workspaceController(),
		reconcilex.WithClock(r.clock),
		reconcilex.WithEventRecorder(r.EventRecorder),
	)
	if err != nil {
		return nil, fmt.Errorf("build Workspace reconciler: %w", err)
	}

	r.runner, r.runnerClients = runner, clients

	return runner, nil
}

// sameClients reports whether two client pairs are the same values. A client
// whose value cannot be compared, such as a test interceptor, counts as
// changed, so the runner starts over as after a manager restart.
func sameClients(a, b [2]any) bool {
	for i := range a {
		x, y := reflect.ValueOf(a[i]), reflect.ValueOf(b[i])
		if x.IsValid() != y.IsValid() {
			return false
		}

		if !x.IsValid() {
			continue
		}

		if !x.Comparable() || !y.Comparable() || !x.Equal(y) {
			return false
		}
	}

	return true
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
