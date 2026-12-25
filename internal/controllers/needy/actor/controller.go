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

// Package actorctrl reconciles Actors: one needy run per Actor, on an
// ephemeral actor runner Pod, with commands routed to executor Workspaces or
// per-Actor bridge Pods. See ADR 0013.
package actorctrl

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/samber/lo"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	needyobj "github.com/nekomeowww/rc/internal/objects/workspaces/needy"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/needy"
)

const (
	// Finalizer stops a live run and revokes the runner credential before the
	// Actor goes away.
	Finalizer = "workspaces.rc.ayaka.io/actor"

	// NOTICE: the needy daemon is reached over gRPC and offers no watch, so
	// waits on it poll at these intervals: daemonPoll for the runner to
	// connect and for the daemon to load the manager's token, runPoll for
	// executor connections, placement, and the run record.
	daemonPoll = 5 * time.Second
	runPoll    = 10 * time.Second
	// configPoll rereads the manager's needy configuration while it cannot
	// run Actors. The configuration store is not a watch source of this
	// controller.
	configPoll = time.Minute
	// podLinger is how long a runner Pod may outlive its ended run before it
	// is deleted. An ephemeral runner exits on its own when the actor ends.
	podLinger = time.Minute

	// workers bounds concurrent passes: CreateRun waits for the runner and
	// the image, and one slow start must not hold every other Actor.
	workers = 4

	executorWorkspaceIndex = "spec.executors.workspaceRef.name"
	daemonDemandIndex      = "status.needsDaemon"
	needsDaemonValue       = "true"
)

// conditions is the Actor's condition vocabulary. Only Running counts toward
// Ready, so Ready is True while the run is live and otherwise copies the
// reason of Running. Running is listed first for that reason; the phases
// before it propagate their reason to it through Blocked.
var conditions = &reconcilex.ConditionSet{
	Ready:       workspacesv1alpha1.ActorConditionReady,
	ReadyReason: workspacesv1alpha1.ActorReasonRunning,
	Types: []*reconcilex.ConditionType{
		{
			Name:              workspacesv1alpha1.ActorConditionRunning,
			CountsTowardReady: true,
		},
		{Name: workspacesv1alpha1.ActorConditionDaemonReady},
		{Name: workspacesv1alpha1.ActorConditionExecutorsReady},
		{Name: workspacesv1alpha1.ActorConditionRunnerReady},
		{Name: workspacesv1alpha1.ActorConditionRunCreated},
	},
}

// newPhases returns the Actor's phase table.
func newPhases() ([]*reconcilex.Phase[*pass], error) {
	executors, err := NewExecutorsPhase()(NewExecutorsPhaseParams{})
	if err != nil {
		return nil, err
	}

	runner, err := NewRunnerPhase()(NewRunnerPhaseParams{})
	if err != nil {
		return nil, err
	}

	runCreated, err := NewRunCreatedPhase()(NewRunCreatedPhaseParams{})
	if err != nil {
		return nil, err
	}

	running, err := NewRunningPhase()(NewRunningPhaseParams{})
	if err != nil {
		return nil, err
	}

	return []*reconcilex.Phase[*pass]{
		// daemon_ready.go: the namespace's daemon Deployment and client token.
		{
			Owns:    workspacesv1alpha1.ActorConditionDaemonReady,
			Handler: reconcilex.ObserveFunc[*pass]((*pass).observeDaemon),
		},
		// executors_ready.go: executor Workspaces, leases, and bridge Pods.
		{
			Owns:    workspacesv1alpha1.ActorConditionExecutorsReady,
			Needs:   []string{workspacesv1alpha1.ActorConditionDaemonReady},
			Handler: executors,
		},
		// runner_ready.go: the runner credential, proxy policy, and runner Pod.
		// Owns status.runnerName and status.podName.
		{
			Owns: workspacesv1alpha1.ActorConditionRunnerReady,
			Needs: []string{
				workspacesv1alpha1.ActorConditionDaemonReady,
				workspacesv1alpha1.ActorConditionExecutorsReady,
			},
			Handler: runner,
		},
		// run_created.go: the needy run. Owns status.runID and status.startedAt.
		{
			Owns: workspacesv1alpha1.ActorConditionRunCreated,
			Needs: []string{
				workspacesv1alpha1.ActorConditionDaemonReady,
				workspacesv1alpha1.ActorConditionExecutorsReady,
				workspacesv1alpha1.ActorConditionRunnerReady,
			},
			Handler: runCreated,
		},
		// running.go: follows the run, stops it at its deadlines, and ends the
		// Actor. It needs nothing so that it can end the Actor whatever blocks
		// the start. Owns status.phase, message, completedAt, runState,
		// actorState, exitCode, lastActivityTime, and stopReason.
		{
			Owns:    workspacesv1alpha1.ActorConditionRunning,
			Handler: running,
		},
		// cleanup.go: what an ended Actor still holds, and its own deletion.
		{
			Name:    "CleanUp",
			Handler: reconcilex.ActFunc[*pass]((*pass).cleanUp),
		},
	}, nil
}

// Option configures a Reconciler.
type Option func(*Reconciler)

// WithManagerConfig supplies the validated configuration store shared with
// Workspaces. When set, each pass reads one immutable snapshot from store.
func WithManagerConfig(store *managerconfig.Store) Option {
	return func(r *Reconciler) {
		r.managerConfig = store
	}
}

// WithAPIReader sets the uncached reader used right before executor lease
// admission and for Actor env Secrets. It defaults to the manager's API
// reader in SetupWithManager, or to the client.
func WithAPIReader(reader client.Reader) Option {
	return func(r *Reconciler) {
		r.apiReader = reader
	}
}

// WithDialer overrides the needy daemon dialer. It defaults to
// needy.GRPCDialer.
func WithDialer(dialer needy.Dialer) Option {
	return func(r *Reconciler) {
		if dialer != nil {
			r.dialer = dialer
		}
	}
}

// WithClock overrides the clock of the pass. It defaults to time.Now.
func WithClock(now func() time.Time) Option {
	return func(r *Reconciler) {
		if now != nil {
			r.now = now
		}
	}
}

// Reconciler runs one needy run per Actor. Status comes from the daemon's run
// record, never from the runner Pod's exit code: an ephemeral runner exits 0
// whatever the actor's outcome.
type Reconciler struct {
	// Config is the manager's needy configuration, used when no
	// configuration store is set.
	Config needyobj.Config

	client        client.Client
	scheme        *runtime.Scheme
	managerConfig *managerconfig.Store
	apiReader     client.Reader
	dialer        needy.Dialer
	now           func() time.Time

	buildOnce sync.Once
	inner     *reconcilex.Reconciler[*workspacesv1alpha1.Actor]
	buildErr  error
	// hooks adds the reconcilex hooks the manager carries. SetupWithManager
	// sets it before the first build.
	hooks reconcilex.Option
}

// NewReconciler returns the Actor Reconciler. Its phase table is built once,
// by SetupWithManager or, without a manager, by the first Reconcile; a table
// that does not validate is reported there.
func NewReconciler(c client.Client, scheme *runtime.Scheme, cfg needyobj.Config, opts ...Option) *Reconciler {
	r := &Reconciler{
		Config: cfg,
		client: c,
		scheme: scheme,
		dialer: needy.GRPCDialer{},
		now:    time.Now,
	}

	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}

	return r
}

// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=actors,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=actors/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=actors/finalizers,verbs=update
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces,verbs=get;list;watch;patch
// +kubebuilder:rbac:groups="",resources=pods;secrets;configmaps,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch
// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=get;list;watch;create;update;patch;delete

// Reconcile runs one pass over the Actor named by req.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	inner, err := r.build()
	if err != nil {
		return ctrl.Result{}, err
	}

	ctx, closeDaemons := withDaemonConns(ctx, r.dialer)
	defer closeDaemons()

	return inner.Reconcile(ctx, req)
}

// SetupWithManager registers the field indexes and the controller.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.hooks = reconcilex.WithManagerHooks(mgr)

	if r.apiReader == nil {
		r.apiReader = mgr.GetAPIReader()
	}

	_, err := r.build()
	if err != nil {
		return err
	}

	ctx := context.Background()

	err = executorWorkspaces.Register(ctx, mgr)
	if err != nil {
		return err
	}

	err = daemonDemand.Register(ctx, mgr)
	if err != nil {
		return err
	}

	newList := func() client.ObjectList { return new(workspacesv1alpha1.ActorList) }
	daemonDeployment := builder.WithPredicates(predicate.NewPredicateFuncs(func(object client.Object) bool {
		return object.GetName() == needyobj.DaemonName
	}))
	daemonClientSecret := builder.WithPredicates(predicate.NewPredicateFuncs(func(object client.Object) bool {
		return object.GetName() == needyobj.ClientSecretName
	}))
	// DaemonReady needs the Deployment and the manager's client Secret; the
	// namespace controller writes them separately, so either can come last.
	needsDaemon := handler.EnqueueRequestsFromMapFunc(daemonDemand.EnqueueMapper(mgr.GetClient(), newList, func(client.Object) string { return needsDaemonValue }))

	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.Actor{}).
		Owns(&corev1.Pod{}).
		Watches(
			&workspacesv1alpha1.Workspace{},
			handler.EnqueueRequestsFromMapFunc(executorWorkspaces.EnqueueMapper(mgr.GetClient(), newList, nil)),
		).
		Watches(&appsv1.Deployment{}, needsDaemon, daemonDeployment).
		Watches(&corev1.Secret{}, needsDaemon, daemonClientSecret).
		WithOptions(controller.Options{MaxConcurrentReconciles: workers}).
		Named("workspaces-actor").
		Complete(r)
}

// build makes the reconcilex Reconciler once, so its expectations and
// stale-read guard live as long as r.
func (r *Reconciler) build() (*reconcilex.Reconciler[*workspacesv1alpha1.Actor], error) {
	r.buildOnce.Do(func() {
		reader := r.apiReader
		if reader == nil {
			reader = r.client
		}

		kube := reconcilex.NewKube(r.client, reconcilex.WithLiveReader(reader), reconcilex.WithScheme(r.scheme))

		phases, err := newPhases()
		if err != nil {
			r.buildErr = fmt.Errorf("build Actor phase handlers: %w", err)
			return
		}

		r.inner, r.buildErr = reconcilex.New("workspaces-actor", kube, reconcilex.NewController[*workspacesv1alpha1.Actor, *pass](
			conditions,
			func(a *workspacesv1alpha1.Actor) *[]metav1.Condition { return &a.Status.Conditions },
			r.newPass,
			phases,
			reconcilex.WithFinalizer(Finalizer, r.finalize),
			reconcilex.WithObservedGeneration(func(a *workspacesv1alpha1.Actor) *int64 { return &a.Status.ObservedGeneration }),
		), reconcilex.WithClock(funcClock(r.now)), r.hooks)
	})

	return r.inner, r.buildErr
}

func (r *Reconciler) config() needyobj.Config {
	return needyobj.ResolveConfig(r.managerConfig, r.Config)
}

// executorWorkspaces indexes Actors by the Workspaces they use as executors,
// so a Workspace event wakes only those Actors.
var executorWorkspaces = reconcilex.FieldIndex[*workspacesv1alpha1.Actor]{
	Field: executorWorkspaceIndex,
	Extract: func(actor *workspacesv1alpha1.Actor) []string {
		return lo.FilterMap(actor.Spec.Executors, func(binding workspacesv1alpha1.ActorExecutor, _ int) (string, bool) {
			if binding.WorkspaceRef == nil {
				return "", false
			}

			return binding.WorkspaceRef.Name, binding.WorkspaceRef.Name != ""
		})
	},
}

// daemonDemand indexes the Actors that need their namespace's daemon, so a
// daemon Deployment event wakes only those Actors.
var daemonDemand = reconcilex.FieldIndex[*workspacesv1alpha1.Actor]{
	Field: daemonDemandIndex,
	Extract: func(actor *workspacesv1alpha1.Actor) []string {
		if !needyobj.ActorNeedsDaemon(actor) {
			return nil
		}

		return []string{needsDaemonValue}
	},
}

// funcClock adapts a time source to clock.PassiveClock.
type funcClock func() time.Time

func (c funcClock) Now() time.Time {
	return c()
}

func (c funcClock) Since(t time.Time) time.Duration {
	return c().Sub(t)
}
