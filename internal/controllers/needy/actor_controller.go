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

package needy

import (
	"context"
	"errors"
	"fmt"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/executorlease"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/needypod"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/needy"
)

const (
	actorFinalizer = "workspaces.rc.ayaka.io/actor"
	// actorCredentialRevokedAnnotation records that the actor runner's
	// credential was revoked after its Pod ended.
	actorCredentialRevokedAnnotation = "workspaces.rc.ayaka.io/needy-credential-revoked"
	annotationTrue                   = "true"
	needyDaemonPoll                  = 5 * time.Second
	actorPoll                        = 10 * time.Second
	// actorPodLinger is how long a runner Pod may outlive its ended run before
	// it is deleted. An ephemeral runner exits on its own when the actor ends.
	actorPodLinger = time.Minute
)

var (
	errNeedyDaemonNotReady = errors.New("the namespace's needy daemon is not ready")
	errActorInvalidSpec    = errors.New("invalid actor spec")
	errBridgePodConflict   = errors.New("bridge Pod is not owned by this Actor")
)

// ActorOption configures an ActorReconciler.
type ActorOption func(*ActorReconciler)

// WithActorManagerConfig supplies the validated configuration store shared with
// Workspaces. When set, each reconcile reads one immutable snapshot from store.
func WithActorManagerConfig(store *managerconfig.Store) ActorOption {
	return func(r *ActorReconciler) {
		r.managerConfig = store
	}
}

// WithActorAPIReader overrides the uncached reader used for executor lease
// admission (defaults to mgr.GetAPIReader() in SetupWithManager, or Client).
func WithActorAPIReader(reader client.Reader) ActorOption {
	return func(r *ActorReconciler) {
		r.apiReader = reader
	}
}

// WithActorDialer overrides the needy daemon dialer (defaults to needy.GRPCDialer).
func WithActorDialer(dialer needy.Dialer) ActorOption {
	return func(r *ActorReconciler) {
		if dialer != nil {
			r.dialer = dialer
		}
	}
}

// WithActorClock overrides the clock used for timestamps and deadlines (defaults to time.Now).
func WithActorClock(now func() time.Time) ActorOption {
	return func(r *ActorReconciler) {
		if now != nil {
			r.now = now
		}
	}
}

// ActorReconciler runs one needy run per Actor: it mints the actor runner's
// credential, starts the ephemeral runner Pod on a KVM node, creates the run
// on the namespace's daemon, and follows it until it ends. Status comes from
// the daemon's run record, never from the Pod's exit code: an ephemeral
// runner exits 0 whatever the actor's outcome.
type ActorReconciler struct {
	client.Client

	Scheme        *runtime.Scheme
	Config        Config
	managerConfig *managerconfig.Store
	apiReader     client.Reader
	kube          *reconcilex.Kube
	daemons       *daemonProvider
	runner        *reconcilex.Runner[*workspacesv1alpha1.Actor]
	dialer        needy.Dialer
	now           func() time.Time
}

// NewActorReconciler constructs an ActorReconciler with its Kube handle, daemon
// provider, and reconcile Runner initialized once.
func NewActorReconciler(c client.Client, scheme *runtime.Scheme, cfg Config, opts ...ActorOption) *ActorReconciler {
	reconciler := &ActorReconciler{
		Client: c,
		Scheme: scheme,
		Config: cfg,
		dialer: needy.GRPCDialer{},
		now:    time.Now,
	}

	for _, opt := range opts {
		if opt != nil {
			opt(reconciler)
		}
	}

	reconciler.kube = reconcilex.NewKube(c, reconcilex.WithScheme(scheme))
	reconciler.daemons = &daemonProvider{
		reader: c,
		dialer: reconciler.dialer,
	}
	reconciler.runner = reconcilex.NewRunner(
		"workspaces-actor",
		reconciler.kube,
		func() *workspacesv1alpha1.Actor { return new(workspacesv1alpha1.Actor) },
		reconcilex.WithFinalizer(actorFinalizer, reconciler.finalize),
		reconcilex.WithSteps(
			reconcilex.StepFunc("cleanup", reconciler.cleanUp),
			reconcilex.StepFunc("config-check", reconciler.checkConfig),
			reconcilex.StepFunc("run", reconciler.reconcileRun),
		),
	)

	return reconciler
}

// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=actors,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=actors/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=actors/finalizers,verbs=update
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces,verbs=get;list;watch;patch
// +kubebuilder:rbac:groups="",resources=pods;secrets;configmaps,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch
// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=get;list;watch;create;update;patch;delete

// Reconcile moves an Actor through Pending, Starting, Running, and one of the
// terminal phases.
func (r *ActorReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	return r.runner.Reconcile(ctx, request)
}

// SetupWithManager sets up the controller with the Manager.
func (r *ActorReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.apiReader == nil {
		r.apiReader = mgr.GetAPIReader()
	}

	daemonDeployment := builder.WithPredicates(predicate.NewPredicateFuncs(func(object client.Object) bool {
		return object.GetName() == needypod.DaemonName
	}))

	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.Actor{}).
		Owns(&corev1.Pod{}).
		Watches(&workspacesv1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(r.waitingActors)).
		Watches(&appsv1.Deployment{}, handler.EnqueueRequestsFromMapFunc(r.waitingActors), daemonDeployment).
		// CreateRun waits for the runner and the image; one slow start must
		// not hold every other Actor.
		WithOptions(controller.Options{MaxConcurrentReconciles: 4}).
		Named("workspaces-actor").
		Complete(r)
}

func (r *ActorReconciler) config() Config {
	return needypod.ResolveConfig(r.managerConfig, r.Config)
}

func (r *ActorReconciler) executorReader() client.Reader {
	if r.apiReader != nil {
		return r.apiReader
	}

	return r.Client
}

func (r *ActorReconciler) checkConfig(_ context.Context, scope *reconcilex.Scope[*workspacesv1alpha1.Actor]) error {
	if reason := r.config().ActorUnavailableReason(); reason != "" {
		return r.wait(scope, workspacesv1alpha1.ActorReasonNeedyNotConfigured, reason, time.Minute)
	}

	return nil
}

// wait publishes a Pending reason without failing the Actor.
func (r *ActorReconciler) wait(scope *reconcilex.Scope[*workspacesv1alpha1.Actor], reason, message string, after time.Duration) error {
	actor := scope.Object()
	if actor.Status.Phase == "" {
		actor.Status.Phase = workspacesv1alpha1.ActorPhasePending
	}

	actor.Status.ObservedGeneration = scope.Generation()

	return reconcilex.AwaitCondition(&actor.Status.Conditions, metav1.Condition{
		Type:               workspacesv1alpha1.ActorConditionReady,
		Status:             metav1.ConditionFalse,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: scope.Generation(),
	}, after)
}

// fail ends the Actor without a run, or with a run that cannot be followed.
func (r *ActorReconciler) fail(ctx context.Context, scope *reconcilex.Scope[*workspacesv1alpha1.Actor], reason, message string) error {
	logf.FromContext(ctx).Info("Actor failed", "reason", reason, "message", message)

	actor := scope.Object()
	actor.Status.Phase = workspacesv1alpha1.ActorPhaseFailed
	actor.Status.Message = message
	actor.Status.ObservedGeneration = scope.Generation()
	now := metav1.NewTime(r.now())
	actor.Status.CompletedAt = &now
	setActorReady(actor, metav1.ConditionFalse, reason, message)

	return reconcilex.RequeueAfter(time.Second)
}

// waitingActors requeues the namespace's live Actors when a Workspace or the
// daemon's Deployment changes.
func (r *ActorReconciler) waitingActors(ctx context.Context, object client.Object) []reconcile.Request {
	var actors workspacesv1alpha1.ActorList

	err := r.List(ctx, &actors, client.InNamespace(object.GetNamespace()))
	if err != nil {
		logf.FromContext(ctx).Error(err, "Could not list Actors for watch enqueue", "namespace", object.GetNamespace())
		return nil
	}

	var requests []reconcile.Request

	for _, actor := range actors.Items {
		if !actor.Status.Phase.IsTerminal() {
			requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&actor)})
		}
	}

	return requests
}

// acquireExecutorLeases publishes intent before daemon/image preparation and
// renews it during running polls, including LLM turns without executor traffic.
func (r *ActorReconciler) acquireExecutorLeases(ctx context.Context, actor *workspacesv1alpha1.Actor, opts ...executorlease.Option) (string, string, error) {
	for _, binding := range actor.Spec.Executors {
		if binding.WorkspaceRef == nil {
			continue
		}

		var workspace workspacesv1alpha1.Workspace

		err := r.executorReader().Get(ctx, client.ObjectKey{Namespace: actor.Namespace, Name: binding.WorkspaceRef.Name}, &workspace)
		if err != nil {
			if apierrors.IsNotFound(err) {
				return workspacesv1alpha1.ActorReasonExecutorNotReady, "Executor Workspace does not exist", nil
			}

			return "", "", fmt.Errorf("read executor Workspace: %w", err)
		}

		if workspace.DeletionTimestamp != nil {
			return workspacesv1alpha1.ActorReasonExecutorNotReady, "Executor Workspace is deleting", nil
		}

		if workspace.Spec.Needy == nil || workspace.Spec.Needy.Executor == nil {
			return workspacesv1alpha1.ActorReasonExecutorNotReady, "Workspace does not set spec.needy.executor", nil
		}

		now := r.now()

		created := actor.CreationTimestamp.Time
		if created.IsZero() {
			created = now
		}

		maxRun := needypod.ActorMaxRunDuration(actor)
		if actor.Status.StartedAt != nil && !now.Before(actor.Status.StartedAt.Add(maxRun)) {
			// follow owns stopping at the Actor deadline; an expired lease must not
			// replace its MaxRunDuration outcome with an executor admission failure.
			continue
		}

		until := created.Add(maxRun + needypod.ActorStartGrace)
		if actor.Status.StartedAt != nil {
			until = actor.Status.StartedAt.Add(maxRun)
		}

		admitted, err := executorlease.Acquire(ctx, r.Client, r.executorReader(), &workspace, actor, now, until, opts...)
		if err != nil {
			return "", "", err
		}

		if !admitted {
			return workspacesv1alpha1.ActorReasonExecutorNotReady, "Executor use refused by owner suspension, deletion, temporary retention, or maximum duration", nil
		}
	}

	return "", "", nil
}

func (r *ActorReconciler) releaseExecutorLeases(ctx context.Context, actor *workspacesv1alpha1.Actor) error {
	for _, binding := range actor.Spec.Executors {
		if binding.WorkspaceRef == nil {
			continue
		}

		err := executorlease.Release(ctx, r.Client, r.executorReader(), client.ObjectKey{Namespace: actor.Namespace, Name: binding.WorkspaceRef.Name}, actor.UID)
		if err != nil {
			return err
		}
	}

	return nil
}

func joinReleaseError(err, releaseErr error) error {
	if releaseErr == nil {
		return err
	}

	if err == nil || reconcilex.IsControlError(err) {
		return releaseErr
	}

	return errors.Join(err, releaseErr)
}
