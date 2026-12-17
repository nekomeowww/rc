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
	"slices"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyv1 "github.com/nekomeowww/rc/apis/sdk/go/needy/v1"
	"github.com/nekomeowww/rc/internal/executorlease"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/needy"
)

const (
	actorFinalizer = "workspaces.rc.ayaka.io/actor"
	// actorCredentialRevokedAnnotation records that the actor runner's
	// credential was revoked after its Pod ended.
	actorCredentialRevokedAnnotation = "workspaces.rc.ayaka.io/needy-credential-revoked"
	annotationTrue                   = "true"
	actorRunnerContainer             = "runner"
	actorBridgeContainer             = "bridge"
	// actorCredentialDirectory holds the runner credential. It is not under
	// /var/run, which is /run in many images, where needy keeps its sockets.
	actorCredentialDirectory = "/etc/needy/credential"
	// actorProxyDirectory holds the proxy's USERNAME:PASSWORD.
	actorProxyDirectory       = "/etc/needy/proxy"
	actorProxyCredentialsFile = "credentials"
	actorProxyVolume          = "proxy"
	// actorStartGrace covers the runner Pod's start, the base image download,
	// and image preparation before the run can start.
	actorStartGrace = 15 * time.Minute
	// actorCreateTimeout bounds CreateRun, which waits for the runner and
	// prepares the actor's image.
	actorCreateTimeout = 20 * time.Minute
	actorCallTimeout   = 30 * time.Second
	actorPoll          = 10 * time.Second
	actorStopGrace     = 10 * time.Second
	// actorPodLinger is how long a runner Pod may outlive its ended run before
	// it is deleted. An ephemeral runner exits on its own when the actor ends.
	actorPodLinger = time.Minute
	// actorDefaultMaxRunDuration applies when the API default is absent.
	actorDefaultMaxRunDuration = 2 * time.Hour
	// actorBridgeDialScript relays stdio to a bridge Pod's TCP listener.
	// needy's connector_from_address accepts only exec: and unix: today, and
	// needy's executor-base image ships node (and python3) rather than nc.
	// It retries transient ECONNREFUSED/EHOSTUNREACH errors (200ms backoff up
	// to 15s) while the bridge container finishes binding its listener.
	actorBridgeDialScript = `const net=require("net"),host=process.argv[1],port=+process.argv[2],deadline=Date.now()+15000;process.stdout.on("error",()=>process.exit(0));(function dial(){let ok=false;const s=net.connect(port,host,()=>{ok=true;process.stdin.pipe(s);s.pipe(process.stdout);s.on("close",()=>{process.stdin.destroy();process.stdout.end()})});s.on("error",e=>{if(!ok&&(e.code==="ECONNREFUSED"||e.code==="EHOSTUNREACH")&&Date.now()<deadline){s.destroy();setTimeout(dial,200);return}process.exit(1)})})()`
)

var (
	errNeedyDaemonNotReady = errors.New("the namespace's needy daemon is not ready")
	errActorInvalidEnv     = errors.New("invalid actor env")
	errBridgePodConflict   = errors.New("bridge Pod is not owned by this Actor")
)

// ActorReconciler runs one needy run per Actor: it mints the actor runner's
// credential, starts the ephemeral runner Pod on a KVM node, creates the run
// on the namespace's daemon, and follows it until it ends. Status comes from
// the daemon's run record, never from the Pod's exit code: an ephemeral
// runner exits 0 whatever the actor's outcome.
type ActorReconciler struct {
	client.Client

	Scheme *runtime.Scheme
	Config Config
	// ManagerConfig supplies the validated configuration shared with Workspaces.
	ManagerConfig *managerconfig.Store
	// APIReader bypasses the cache for executor lease admission.
	APIReader client.Reader
	// Dialer defaults to needy.GRPCDialer.
	Dialer needy.Dialer
	// DaemonAddress overrides the daemon's in-cluster address, for a manager
	// that reaches the daemon another way.
	DaemonAddress func(namespace string) string
	// Now defaults to time.Now.
	Now func() time.Time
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
//
//nolint:nonamedreturns // Join cleanup errors without losing the reconcile result.
func (r *ActorReconciler) Reconcile(ctx context.Context, request ctrl.Request) (result ctrl.Result, returnedErr error) {
	// Pin a copy so concurrent reconciles never mutate shared configuration.
	reconciler := *r
	r = &reconciler
	r.Config = resolveConfig(r.ManagerConfig, r.Config)

	var actor workspacesv1alpha1.Actor

	err := r.Get(ctx, request.NamespacedName, &actor)
	if err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	defer func() {
		if actor.DeletionTimestamp != nil || actor.Status.Phase.IsTerminal() {
			returnedErr = errors.Join(returnedErr, r.releaseExecutorLeases(ctx, &actor))
		}
	}()

	if actor.DeletionTimestamp != nil {
		return r.finalize(ctx, &actor)
	}
	// Finalizers are patched: an update sends the whole spec, and the API
	// server compares it with the stored one for immutability, including
	// fields that only the typed object spells out.
	_, err = reconcilex.EnsureFinalizer(ctx, r.Client, &actor, actorFinalizer)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("patch: %w", err)
	}

	if actor.Status.Phase.IsTerminal() {
		return r.cleanUp(ctx, &actor)
	}

	if reason := r.Config.ActorUnavailableReason(); reason != "" {
		return r.wait(ctx, &actor, workspacesv1alpha1.ActorReasonNeedyNotConfigured, reason, time.Minute)
	}

	reason, message, err := r.acquireExecutorLeases(ctx, &actor)
	if err != nil {
		return ctrl.Result{}, err
	}

	if reason != "" && actor.Status.RunID == "" {
		return r.fail(ctx, &actor, reason, message)
	}

	daemon, err := r.dial(ctx, actor.Namespace)
	if errors.Is(err, errNeedyDaemonNotReady) {
		return r.wait(ctx, &actor, workspacesv1alpha1.ActorReasonWaitingForDaemon, "Waiting for the namespace's needy daemon", needyDaemonPoll)
	}

	if err != nil {
		return ctrl.Result{}, err
	}

	defer func() {
		_ = daemon.Close()
	}()

	if reason != "" {
		stopCtx, cancel := context.WithTimeout(ctx, actorCallTimeout)
		err := daemon.StopRun(stopCtx, actor.Status.RunID, actorStopGrace)

		cancel()

		if err != nil && !errors.Is(err, needy.ErrNotFound) {
			return ctrl.Result{}, err
		}

		return r.fail(ctx, &actor, reason, message)
	}

	if actor.Status.RunID == "" {
		return r.start(ctx, &actor, daemon)
	}

	return r.follow(ctx, &actor, daemon)
}

// SetupWithManager sets up the controller with the Manager.
func (r *ActorReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}

	daemonDeployment := builder.WithPredicates(predicate.NewPredicateFuncs(func(object client.Object) bool {
		return object.GetName() == needyDaemonName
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

// start mints the runner credential, starts the runner Pod, and creates the
// run. Every step can repeat: the credential Secret and the Pod are looked up
// first, and a run that was created before a crash is found by its name.
func (r *ActorReconciler) start(ctx context.Context, actor *workspacesv1alpha1.Actor, daemon needy.Daemon) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	executors, reason, message, failed, err := r.resolveExecutors(ctx, actor)
	if err != nil {
		return ctrl.Result{}, err
	}

	if failed {
		return r.fail(ctx, actor, reason, message)
	}

	if reason != "" {
		return r.wait(ctx, actor, reason, message, actorPoll)
	}

	connected, err := checkExecutorConnections(ctx, daemon, executors)
	if err != nil {
		return ctrl.Result{}, err
	}

	if !connected {
		return r.wait(ctx, actor, "ExecutorWarming", "Waiting for the Workspace executor to connect to needy", actorPoll)
	}

	text, profileName, err := r.profileText(ctx, actor)
	if err != nil {
		return r.fail(ctx, actor, workspacesv1alpha1.ActorReasonInvalidProfile, err.Error())
	}

	actorEnv, err := r.resolveActorEnv(ctx, actor)
	if errors.Is(err, errActorInvalidEnv) {
		return r.fail(ctx, actor, workspacesv1alpha1.ActorReasonInvalidProfile, err.Error())
	}

	if err != nil {
		return ctrl.Result{}, err
	}

	runner := needyActorRunnerName(string(actor.UID))

	profile, err := needy.ComposeProfile(text, needy.ProfileOptions{
		ActorRunner: runner,
		ActorEnv:    actorEnv,
		Executors:   executors,
	})
	if err != nil {
		return r.fail(ctx, actor, workspacesv1alpha1.ActorReasonInvalidProfile, err.Error())
	}

	minted, err := r.ensureRunnerCredential(ctx, actor, daemon, runner)
	if err != nil {
		return ctrl.Result{}, err
	}

	if minted {
		log.Info("Minted needy actor runner credential", "runner", runner)
	}
	// Known from here on, so that a failure below still revokes it.
	actor.Status.RunnerName = runner

	proxy := actor.Spec.Proxy

	err = r.ensureProxyPolicy(ctx, actor, proxy)
	if err != nil {
		return r.fail(ctx, actor, workspacesv1alpha1.ActorReasonInvalidProfile, err.Error())
	}

	pod, err := r.ensureRunnerPod(ctx, actor, runner, proxy)
	if err != nil {
		return ctrl.Result{}, err
	}

	if pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded {
		return r.fail(ctx, actor, workspacesv1alpha1.ActorReasonRunnerFailed, "The actor runner Pod ended before the run started")
	}

	if actor.Status.Phase != workspacesv1alpha1.ActorPhaseStarting {
		actor.Status.Phase = workspacesv1alpha1.ActorPhaseStarting
		actor.Status.PodName = pod.Name
		actor.Status.ObservedGeneration = actor.Generation
		setActorReady(actor, metav1.ConditionFalse, workspacesv1alpha1.ActorReasonWaitingForRunner, "Waiting for the actor runner to connect")
		// Publish Starting before CreateRun, so a retry after a crash looks
		// for the run instead of creating a second one.
		err := r.Status().Update(ctx, actor)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("update: %w", err)
		}
	}

	onlineContext, cancel := context.WithTimeout(ctx, actorCallTimeout)
	online, err := daemon.IsActorRunnerConnected(onlineContext, runner)

	cancel()

	if err != nil {
		return ctrl.Result{}, err
	}

	if !online {
		return ctrl.Result{RequeueAfter: needyDaemonPoll}, nil
	}

	placementProfile, err := needy.ComposeProfile(text, needy.ProfileOptions{
		ActorRunner: runner,
		Executors:   executors,
	})
	if err != nil {
		return r.fail(ctx, actor, workspacesv1alpha1.ActorReasonInvalidProfile, err.Error())
	}

	checkContext, cancel := context.WithTimeout(ctx, actorCallTimeout)
	err = daemon.CheckPlacement(checkContext, placementProfile)

	cancel()

	if errors.Is(err, needy.ErrUnauthenticated) {
		return ctrl.Result{RequeueAfter: needyDaemonPoll}, nil
	}

	if errors.Is(err, needy.ErrPlacementUnavailable) {
		return r.wait(ctx, actor, "ExecutorWarming", "Waiting for executor placement to become available", actorPoll)
	}

	if err != nil {
		return r.fail(ctx, actor, workspacesv1alpha1.ActorReasonInvalidProfile, err.Error())
	}

	setActorReady(actor, metav1.ConditionFalse, workspacesv1alpha1.ActorReasonCreatingRun, "Creating the needy run")
	runName := actorRunName(actor)
	lookupContext, cancel := context.WithTimeout(ctx, actorCallTimeout)
	run, err := daemon.GetRun(lookupContext, runName)

	cancel()

	if errors.Is(err, needy.ErrNotFound) {
		// CreateRun may build an image for longer than the regular reasoning
		// grace. Bound this reservation by both the call and Actor deadlines.
		reason, message, leaseErr := r.acquireExecutorLeases(ctx, actor, executorlease.WithDuration(actorCreateTimeout+2*actorCallTimeout))
		if leaseErr != nil {
			return ctrl.Result{}, leaseErr
		}

		if reason != "" {
			return r.fail(ctx, actor, reason, message)
		}

		createContext, cancel := context.WithTimeout(ctx, actorCreateTimeout)
		run, err = daemon.CreateRun(createContext, needy.RunSpec{
			Name:          runName,
			ProfileName:   profileName,
			ProfileYAML:   profile,
			Args:          actor.Spec.Args,
			Terminal:      actor.Spec.Terminal,
			WaitForRunner: actorStartGrace,
		})

		cancel()
	}

	if errors.Is(err, needy.ErrUnauthenticated) {
		return ctrl.Result{RequeueAfter: needyDaemonPoll}, nil
	}

	if err != nil {
		// needy keeps a failed create as a failed run; the next attempt finds
		// it by name and publishes it.
		log.Error(err, "Could not create needy run", "run", runName)
		return ctrl.Result{RequeueAfter: actorPoll}, nil
	}

	log.Info("Created needy run", "run", run.ID)

	now := metav1.NewTime(r.now())
	actor.Status.RunID = run.ID
	actor.Status.StartedAt = &now
	r.publishRun(actor, run)

	err = r.Status().Update(ctx, actor)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("update: %w", err)
	}

	return ctrl.Result{RequeueAfter: actorPoll}, nil
}

// follow publishes the run and stops it at its idle or maximum deadline.
func (r *ActorReconciler) follow(ctx context.Context, actor *workspacesv1alpha1.Actor, daemon needy.Daemon) (ctrl.Result, error) {
	callContext, cancel := context.WithTimeout(ctx, actorCallTimeout)
	run, err := daemon.GetRun(callContext, actor.Status.RunID)

	cancel()

	switch {
	case errors.Is(err, needy.ErrNotFound):
		// The daemon lost its state: the run cannot be followed or resumed.
		return r.fail(ctx, actor, workspacesv1alpha1.ActorReasonRunLost, "The needy daemon has no record of the run")
	case errors.Is(err, needy.ErrUnauthenticated):
		return ctrl.Result{RequeueAfter: needyDaemonPoll}, nil
	case err != nil:
		return ctrl.Result{}, err
	}

	if !run.IsTerminal() {
		failure, err := r.bridgePodFailure(ctx, actor)
		if err != nil {
			return ctrl.Result{}, err
		}

		if failure != "" {
			stopContext, cancel := context.WithTimeout(ctx, actorCallTimeout)
			stopErr := daemon.StopRun(stopContext, run.ID, actorStopGrace)

			cancel()

			if stopErr != nil && !errors.Is(stopErr, needy.ErrNotFound) {
				return ctrl.Result{}, stopErr
			}

			logf.FromContext(ctx).Info("Stopped needy run after bridge Pod terminated", "run", run.ID, "message", failure)

			return r.fail(ctx, actor, workspacesv1alpha1.ActorReasonExecutorNotReady, failure)
		}
	}

	if !run.IsTerminal() && actor.Status.StopReason == "" {
		if reason := r.stopReason(actor, run); reason != "" {
			stopContext, cancel := context.WithTimeout(ctx, actorCallTimeout)
			err := daemon.StopRun(stopContext, run.ID, actorStopGrace)

			cancel()

			if err != nil && !errors.Is(err, needy.ErrNotFound) {
				return ctrl.Result{}, err
			}

			logf.FromContext(ctx).Info("Stopped needy run", "run", run.ID, "reason", reason)
			actor.Status.StopReason = reason
		}
	}

	r.publishRun(actor, run)

	err = r.Status().Update(ctx, actor)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("update: %w", err)
	}

	if actor.Status.Phase.IsTerminal() {
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}

	return ctrl.Result{RequeueAfter: actorPoll}, nil
}

func (r *ActorReconciler) stopReason(actor *workspacesv1alpha1.Actor, run needy.Run) string {
	now := r.now()
	if actor.Status.StartedAt != nil && now.Sub(actor.Status.StartedAt.Time) >= actorMaxRunDuration(actor) {
		return workspacesv1alpha1.ActorStopReasonMaxRunDuration
	}

	idle := actor.Spec.IdleTimeout
	if idle == nil || idle.Duration <= 0 {
		return ""
	}

	last := run.LastActivity
	if last.IsZero() && actor.Status.StartedAt != nil {
		last = actor.Status.StartedAt.Time
	}

	if !last.IsZero() && now.Sub(last) >= idle.Duration {
		return workspacesv1alpha1.ActorStopReasonIdle
	}

	return ""
}

// publishRun copies the run record into the status.
func (r *ActorReconciler) publishRun(actor *workspacesv1alpha1.Actor, run needy.Run) {
	actor.Status.ObservedGeneration = actor.Generation
	actor.Status.RunState = strings.TrimPrefix(run.State.String(), "RUN_STATE_")
	actor.Status.ActorState = strings.TrimPrefix(run.ActorState.String(), "ACTOR_STATE_")
	actor.Status.ExitCode = run.ExitCode

	actor.Status.Message = run.Failure

	if !run.LastActivity.IsZero() {
		last := metav1.NewTime(run.LastActivity)
		actor.Status.LastActivityTime = &last
	}

	if !run.IsTerminal() {
		actor.Status.Phase = workspacesv1alpha1.ActorPhaseRunning
		setActorReady(actor, metav1.ConditionTrue, workspacesv1alpha1.ActorReasonRunning, "The needy run is live")

		return
	}

	switch {
	case run.State == needyv1.RunState_RUN_STATE_FAILED:
		actor.Status.Phase = workspacesv1alpha1.ActorPhaseFailed
		setActorReady(actor, metav1.ConditionFalse, workspacesv1alpha1.ActorReasonRunFailed, run.Failure)
	case run.State == needyv1.RunState_RUN_STATE_STOPPED || actor.Status.StopReason != "":
		actor.Status.Phase = workspacesv1alpha1.ActorPhaseStopped
		setActorReady(actor, metav1.ConditionFalse, workspacesv1alpha1.ActorReasonCompleted, "The needy run was stopped")
	case run.ExitCode != nil && *run.ExitCode == 0:
		actor.Status.Phase = workspacesv1alpha1.ActorPhaseSucceeded
		setActorReady(actor, metav1.ConditionFalse, workspacesv1alpha1.ActorReasonCompleted, "The driving program exited")
	default:
		actor.Status.Phase = workspacesv1alpha1.ActorPhaseFailed
		setActorReady(actor, metav1.ConditionFalse, workspacesv1alpha1.ActorReasonRunFailed, "The driving program exited with an error")
	}

	if actor.Status.CompletedAt == nil {
		completed := metav1.NewTime(r.now())
		actor.Status.CompletedAt = &completed
	}
}

// cleanUp ends what a terminal Actor still holds: the runner Pod, then the
// runner credential, then the Actor itself after deleteAfterCompleted. The
// credential is revoked only after the Pod has ended, because an ephemeral
// runner whose credential is refused exits with an error.
func (r *ActorReconciler) cleanUp(ctx context.Context, actor *workspacesv1alpha1.Actor) (ctrl.Result, error) {
	err := r.deleteBridgePods(ctx, actor)
	if err != nil {
		return ctrl.Result{}, err
	}

	ended, result, err := r.endRunnerPod(ctx, actor)
	if err != nil || !ended {
		return result, err
	}

	if actor.Status.RunnerName != "" && actor.Annotations[actorCredentialRevokedAnnotation] == "" {
		err := r.revoke(ctx, actor)
		if err != nil {
			if errors.Is(err, errNeedyDaemonNotReady) {
				return ctrl.Result{RequeueAfter: needyDaemonPoll}, nil
			}

			return ctrl.Result{}, err
		}

		patch := client.MergeFrom(actor.DeepCopy())

		if actor.Annotations == nil {
			actor.Annotations = make(map[string]string)
		}

		actor.Annotations[actorCredentialRevokedAnnotation] = annotationTrue

		err = r.Patch(ctx, actor, patch)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("patch: %w", err)
		}

		logf.FromContext(ctx).Info("Revoked needy actor runner credential", "runner", actor.Status.RunnerName)
	}

	after := actor.Spec.DeleteAfterCompleted
	if after == nil || actor.Status.CompletedAt == nil {
		return ctrl.Result{}, nil
	}

	remaining := actor.Status.CompletedAt.Add(after.Duration).Sub(r.now())
	if remaining > 0 {
		return ctrl.Result{RequeueAfter: remaining}, nil
	}

	logf.FromContext(ctx).Info("Deleting completed Actor")

	err = r.Delete(ctx, actor)
	if err != nil && !apierrors.IsNotFound(err) {
		return ctrl.Result{}, fmt.Errorf("delete: %w", err)
	}

	return ctrl.Result{}, nil
}

// endRunnerPod reports whether the runner Pod has ended. A Pod that keeps
// running after its run ended is deleted.
func (r *ActorReconciler) endRunnerPod(ctx context.Context, actor *workspacesv1alpha1.Actor) (bool, ctrl.Result, error) {
	var pod corev1.Pod

	err := r.Get(ctx, types.NamespacedName{Namespace: actor.Namespace, Name: actorPodName(actor)}, &pod)
	if apierrors.IsNotFound(err) {
		return true, ctrl.Result{}, nil
	}

	if err != nil {
		return false, ctrl.Result{}, fmt.Errorf("get: %w", err)
	}

	if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
		return true, ctrl.Result{}, nil
	}

	if actor.Status.CompletedAt != nil {
		if wait := actor.Status.CompletedAt.Add(actorPodLinger).Sub(r.now()); wait > 0 {
			return false, ctrl.Result{RequeueAfter: wait}, nil
		}
	}

	if pod.DeletionTimestamp == nil {
		err := r.Delete(ctx, &pod)
		if err != nil && !apierrors.IsNotFound(err) {
			return false, ctrl.Result{}, fmt.Errorf("delete: %w", err)
		}
	}

	return false, ctrl.Result{RequeueAfter: actorPoll}, nil
}

// finalize stops a live run before the Actor goes away. A namespace whose
// daemon is gone has nothing left to stop.
func (r *ActorReconciler) finalize(ctx context.Context, actor *workspacesv1alpha1.Actor) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(actor, actorFinalizer) {
		return ctrl.Result{}, nil
	}

	if actor.Status.RunID != "" && !actor.Status.Phase.IsTerminal() {
		daemon, err := r.dial(ctx, actor.Namespace)

		switch {
		case errors.Is(err, errNeedyDaemonNotReady):
			if !r.daemonGone(ctx, actor.Namespace) {
				return ctrl.Result{RequeueAfter: needyDaemonPoll}, nil
			}
		case err != nil:
			return ctrl.Result{}, err
		default:
			stopContext, cancel := context.WithTimeout(ctx, actorCallTimeout)
			err = daemon.StopRun(stopContext, actor.Status.RunID, actorStopGrace)

			cancel()

			_ = daemon.Close()

			if err != nil && !errors.Is(err, needy.ErrNotFound) {
				return ctrl.Result{}, err
			}

			logf.FromContext(ctx).Info("Stopped needy run of deleted Actor", "run", actor.Status.RunID)
		}
	}

	err := r.deleteBridgePods(ctx, actor)
	if err != nil {
		return ctrl.Result{}, err
	}

	if actor.Status.RunnerName != "" && actor.Annotations[actorCredentialRevokedAnnotation] == "" {
		err := r.revoke(ctx, actor)
		if err != nil && !errors.Is(err, errNeedyDaemonNotReady) {
			return ctrl.Result{}, err
		}
	}

	_, err = reconcilex.RemoveFinalizer(ctx, r.Client, actor, actorFinalizer)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("remove actor finalizer: %w", err)
	}

	return ctrl.Result{}, nil
}

func (r *ActorReconciler) daemonGone(ctx context.Context, namespace string) bool {
	var service corev1.Service

	err := r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: needyDaemonName}, &service)

	return apierrors.IsNotFound(err)
}

func (r *ActorReconciler) revoke(ctx context.Context, actor *workspacesv1alpha1.Actor) error {
	daemon, err := r.dial(ctx, actor.Namespace)
	if err != nil {
		return err
	}

	defer func() {
		_ = daemon.Close()
	}()

	callContext, cancel := context.WithTimeout(ctx, actorCallTimeout)
	defer cancel()

	err = daemon.RevokeRunnerCredential(callContext, actor.Status.RunnerName)
	if err != nil && !errors.Is(err, needy.ErrNotFound) {
		return err
	}

	return nil
}

// deleteBridgePods deletes any per-Actor bridge Pods owned by this Actor.
func (r *ActorReconciler) deleteBridgePods(ctx context.Context, actor *workspacesv1alpha1.Actor) error {
	for _, binding := range actor.Spec.Executors {
		if binding.Endpoint == nil {
			continue
		}

		name := actorBridgePodName(actor, binding.Name)

		var pod corev1.Pod

		err := r.Get(ctx, types.NamespacedName{Namespace: actor.Namespace, Name: name}, &pod)
		if apierrors.IsNotFound(err) {
			continue
		}

		if err != nil {
			return fmt.Errorf("get bridge Pod %s: %w", name, err)
		}

		if !metav1.IsControlledBy(&pod, actor) {
			continue
		}

		if pod.DeletionTimestamp != nil {
			continue
		}

		err = r.Delete(ctx, &pod)
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete bridge Pod %s: %w", pod.Name, err)
		}
	}

	return nil
}

// bridgePodFailure reports whether any endpoint bridge Pod for this Actor has
// terminated or disappeared while the run is active.
func (r *ActorReconciler) bridgePodFailure(ctx context.Context, actor *workspacesv1alpha1.Actor) (string, error) {
	for _, binding := range actor.Spec.Executors {
		if binding.Endpoint == nil {
			continue
		}

		name := actorBridgePodName(actor, binding.Name)

		var pod corev1.Pod

		err := r.Get(ctx, types.NamespacedName{Namespace: actor.Namespace, Name: name}, &pod)
		if apierrors.IsNotFound(err) {
			return fmt.Sprintf("Executor %s bridge Pod %s terminated unexpectedly (Pod not found)", binding.Name, name), nil
		}

		if err != nil {
			return "", fmt.Errorf("get bridge Pod %s: %w", name, err)
		}

		if !metav1.IsControlledBy(&pod, actor) {
			return fmt.Sprintf("Executor %s bridge Pod %s is not owned by Actor %s", binding.Name, name, actor.Name), nil
		}

		if pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded {
			return fmt.Sprintf("Executor %s bridge Pod %s terminated unexpectedly (%s)", binding.Name, name, pod.Status.Phase), nil
		}
	}

	return "", nil
}

// resolveExecutors maps each Actor executor binding to either a Workspace
// runner name or a per-Actor bridge Pod endpoint.
func (r *ActorReconciler) resolveExecutors(ctx context.Context, actor *workspacesv1alpha1.Actor) (map[string]needy.ExecutorBinding, string, string, bool, error) {
	bindings := make(map[string]needy.ExecutorBinding, len(actor.Spec.Executors))

	var (
		waitReason  string
		waitMessage string
	)

	for _, binding := range actor.Spec.Executors {
		switch {
		case (binding.WorkspaceRef == nil) == (binding.Endpoint == nil):
			return nil, workspacesv1alpha1.ActorReasonInvalidProfile, fmt.Sprintf("Executor %s must set exactly one of workspaceRef and endpoint", binding.Name), true, nil

		case binding.WorkspaceRef != nil:
			var workspace workspacesv1alpha1.Workspace

			err := r.Get(ctx, types.NamespacedName{Namespace: actor.Namespace, Name: binding.WorkspaceRef.Name}, &workspace)
			if apierrors.IsNotFound(err) {
				if waitReason == "" {
					waitReason = workspacesv1alpha1.ActorReasonExecutorNotReady
					waitMessage = fmt.Sprintf("Workspace %s of executor %s does not exist", binding.WorkspaceRef.Name, binding.Name)
				}

				continue
			}

			if err != nil {
				return nil, "", "", false, fmt.Errorf("get: %w", err)
			}

			if workspace.Spec.Needy == nil || workspace.Spec.Needy.Executor == nil {
				if waitReason == "" {
					waitReason = workspacesv1alpha1.ActorReasonExecutorNotReady
					waitMessage = fmt.Sprintf("Workspace %s of executor %s does not set spec.needy.executor", workspace.Name, binding.Name)
				}

				continue
			}

			ready := meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			if workspace.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended || ready == nil || ready.Status != metav1.ConditionTrue || ready.ObservedGeneration != workspace.Generation {
				waitReason = "WaitingForExecutor"
				waitMessage = fmt.Sprintf("Waiting for Workspace %s to wake and become Ready", workspace.Name)

				continue
			}

			bindings[binding.Name] = needy.ExecutorBinding{Runner: WorkspaceRunnerName(workspace.Name)}

		case binding.Endpoint != nil:
			pod, err := r.ensureBridgePod(ctx, actor, binding)
			if errors.Is(err, errBridgePodConflict) {
				return nil, workspacesv1alpha1.ActorReasonExecutorNotReady, err.Error(), true, nil
			}

			if err != nil {
				return nil, "", "", false, err
			}

			if pod == nil || pod.DeletionTimestamp != nil {
				if waitReason == "" {
					waitReason = workspacesv1alpha1.ActorReasonExecutorNotReady

					if pod != nil {
						waitMessage = fmt.Sprintf("Waiting for terminating bridge Pod %s of executor %s to finish deleting", pod.Name, binding.Name)
					} else {
						waitMessage = fmt.Sprintf("Waiting for bridge Pod %s of executor %s to be ready", actorBridgePodName(actor, binding.Name), binding.Name)
					}
				}

				continue
			}

			if pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded {
				return nil, workspacesv1alpha1.ActorReasonExecutorNotReady, fmt.Sprintf("Bridge Pod %s of executor %s ended before the run started", pod.Name, binding.Name), true, nil
			}

			if !isBridgePodRunning(pod) {
				if waitReason == "" {
					waitReason = workspacesv1alpha1.ActorReasonExecutorNotReady
					waitMessage = fmt.Sprintf("Waiting for bridge Pod %s of executor %s to be running", pod.Name, binding.Name)
				}

				continue
			}

			port := actorBridgePort(binding.Endpoint)
			bindings[binding.Name] = needy.ExecutorBinding{
				Endpoint: actorBridgeEndpoint(pod.Status.PodIP, port),
			}
		}
	}

	if waitReason != "" {
		return nil, waitReason, waitMessage, false, nil
	}

	return bindings, "", "", false, nil
}

// resolveActorEnv resolves Actor.Spec.Env (literal values and SecretKeyRef in
// the Actor's namespace) in-memory so secret values are never stored in the CRD.
func (r *ActorReconciler) resolveActorEnv(ctx context.Context, actor *workspacesv1alpha1.Actor) (map[string]string, error) {
	if len(actor.Spec.Env) == 0 {
		return nil, nil
	}

	env := make(map[string]string, len(actor.Spec.Env))
	secrets := make(map[string]*corev1.Secret)

	for _, item := range actor.Spec.Env {
		if item.Name == "" {
			return nil, fmt.Errorf("%w: env entry has empty name", errActorInvalidEnv)
		}

		if item.ValueFrom == nil {
			env[item.Name] = item.Value
			continue
		}

		ref := item.ValueFrom.SecretKeyRef
		if ref == nil {
			return nil, fmt.Errorf("%w: env %s only supports literal value or valueFrom.secretKeyRef", errActorInvalidEnv, item.Name)
		}

		optional := ref.Optional != nil && *ref.Optional

		secret, cached := secrets[ref.Name]
		if !cached {
			var fetched corev1.Secret

			err := r.Get(ctx, types.NamespacedName{Namespace: actor.Namespace, Name: ref.Name}, &fetched)
			if apierrors.IsNotFound(err) {
				if optional {
					continue
				}

				return nil, fmt.Errorf("%w: env %s Secret %s not found", errActorInvalidEnv, item.Name, ref.Name)
			}

			if err != nil {
				return nil, fmt.Errorf("read env Secret %s: %w", ref.Name, err)
			}

			secret = &fetched
			secrets[ref.Name] = secret
		}

		value, found := secret.Data[ref.Key]
		if !found {
			if optional {
				continue
			}

			return nil, fmt.Errorf("%w: env %s Secret %s has no key %s", errActorInvalidEnv, item.Name, ref.Name, ref.Key)
		}

		env[item.Name] = string(value)
	}

	return env, nil
}

func (r *ActorReconciler) ensureBridgePod(ctx context.Context, actor *workspacesv1alpha1.Actor, binding workspacesv1alpha1.ActorExecutor) (*corev1.Pod, error) {
	name := actorBridgePodName(actor, binding.Name)

	var pod corev1.Pod

	err := r.Get(ctx, types.NamespacedName{Namespace: actor.Namespace, Name: name}, &pod)
	if err == nil {
		if !metav1.IsControlledBy(&pod, actor) {
			return nil, fmt.Errorf("%w: bridge Pod %s is not controlled by Actor %s", errBridgePodConflict, name, actor.Name)
		}

		return &pod, nil
	}

	if !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("get bridge Pod %s: %w", name, err)
	}

	desired := actorBridgePod(actor, binding)

	err = controllerutil.SetControllerReference(actor, desired, r.Scheme)
	if err != nil {
		return nil, fmt.Errorf("set controller reference on bridge Pod %s: %w", name, err)
	}

	err = r.Create(ctx, desired)
	if apierrors.IsAlreadyExists(err) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("create bridge Pod %s: %w", name, err)
	}

	logf.FromContext(ctx).Info("Created needy executor bridge Pod", "pod", desired.Name, "executor", binding.Name)

	return desired, nil
}

// actorBridgePod constructs a per-Actor isolated bridge Pod for an RBEP
// endpoint executor. Bridge credentials in endpoint.Env stay strictly inside
// this Pod and are never passed to the Actor runner or VM.
func actorBridgePod(actor *workspacesv1alpha1.Actor, binding workspacesv1alpha1.ActorExecutor) *corev1.Pod {
	endpoint := binding.Endpoint
	port := actorBridgePort(endpoint)
	automount := false
	deadline := int64((actorMaxRunDuration(actor) + actorStartGrace).Seconds())

	env := make([]corev1.EnvVar, len(endpoint.Env))
	for i := range endpoint.Env {
		env[i] = *endpoint.Env[i].DeepCopy()
	}

	return &corev1.Pod{
		Namespace: actor.Namespace,
		Name:      actorBridgePodName(actor, binding.Name),
		Labels: map[string]string{
			workspacesv1alpha1.NeedyComponentLabel: needyComponentBridge,
			workspacesv1alpha1.NeedyActorLabel:     actor.Name,
			workspacesv1alpha1.NeedyExecutorLabel:  binding.Name,
			appNameLabel:                           needyAppName,
		},
		Annotations: map[string]string{"karpenter.sh/do-not-disrupt": annotationTrue},
		Spec: corev1.PodSpec{
			RestartPolicy:                 corev1.RestartPolicyNever,
			AutomountServiceAccountToken:  &automount,
			ActiveDeadlineSeconds:         &deadline,
			TerminationGracePeriodSeconds: new(int64(30)),
			SecurityContext: &corev1.PodSecurityContext{
				RunAsUser:    new(needyDaemonUser),
				RunAsGroup:   new(needyDaemonUser),
				RunAsNonRoot: new(true),
				SeccompProfile: &corev1.SeccompProfile{
					Type: corev1.SeccompProfileTypeRuntimeDefault,
				},
			},
			Containers: []corev1.Container{
				{
					Name:      actorBridgeContainer,
					Image:     endpoint.Image,
					Command:   slices.Clone(endpoint.Command),
					Args:      slices.Clone(endpoint.Args),
					Env:       env,
					Resources: *endpoint.Resources.DeepCopy(),
					Ports: []corev1.ContainerPort{
						{
							Name:          needyBridgePortName,
							ContainerPort: port,
							Protocol:      corev1.ProtocolTCP,
						},
					},
					// NOTICE: Do not attach a TCPSocket ReadinessProbe here. Under Cilium with
					// strict Ingress NetworkPolicies (needy-bridge admits only needy-daemon Pods),
					// kubelet's host-originated TCPSocket probes are dropped and deadlock the Pod
					// in NotReady. An Exec probe would couple bridge Pods to a specific shell or
					// runtime in the image. Instead, the controller waits for the bridge container
					// to reach Running and actorBridgeDialScript retries transient dial errors.
					SecurityContext: &corev1.SecurityContext{
						AllowPrivilegeEscalation: new(false),
						RunAsNonRoot:             new(true),
						Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{corev1.Capability("ALL")}},
						SeccompProfile: &corev1.SeccompProfile{
							Type: corev1.SeccompProfileTypeRuntimeDefault,
						},
					},
				},
			},
		},
	}
}

func actorBridgePort(endpoint *workspacesv1alpha1.ActorExecutorEndpoint) int32 {
	if endpoint != nil && endpoint.Port > 0 {
		return endpoint.Port
	}

	return needyBridgeDefaultPort
}

func actorBridgeEndpoint(podIP string, port int32) string {
	return fmt.Sprintf("exec:node -e '%s' %s %d", actorBridgeDialScript, podIP, port)
}

func isBridgePodRunning(pod *corev1.Pod) bool {
	if pod.Status.Phase != corev1.PodRunning || pod.Status.PodIP == "" {
		return false
	}

	for _, status := range pod.Status.ContainerStatuses {
		if status.Name == actorBridgeContainer && status.State.Running != nil {
			return true
		}
	}

	return false
}

// profileText returns the profile YAML and the name needy records for it.
func (r *ActorReconciler) profileText(ctx context.Context, actor *workspacesv1alpha1.Actor) (string, string, error) {
	profile := actor.Spec.Profile

	switch {
	case profile.Builtin != "":
		return needy.BuiltinProfile(profile.Builtin), "builtin:" + profile.Builtin, nil
	case profile.ConfigMapKeyRef != nil:
		var configMap corev1.ConfigMap

		reference := profile.ConfigMapKeyRef

		err := r.Get(ctx, types.NamespacedName{Namespace: actor.Namespace, Name: reference.Name}, &configMap)
		if err != nil {
			return "", "", fmt.Errorf("read profile ConfigMap %s: %w", reference.Name, err)
		}

		text, found := configMap.Data[reference.Key]
		if !found {
			return "", "", fmt.Errorf("profile ConfigMap %s has no key %s", reference.Name, reference.Key)
		}

		return text, "configmap:" + reference.Name + "/" + reference.Key, nil
	default:
		return profile.Inline, "actor:" + actor.Name, nil
	}
}

// ensureRunnerCredential mints the actor runner's credential once and keeps it
// in a Secret that the Actor owns. It reports whether it minted one.
func (r *ActorReconciler) ensureRunnerCredential(ctx context.Context, actor *workspacesv1alpha1.Actor, daemon needy.Daemon, runner string) (bool, error) {
	key := types.NamespacedName{Namespace: actor.Namespace, Name: actorCredentialSecretName(actor)}

	var existing corev1.Secret

	err := r.Get(ctx, key, &existing)
	if err == nil && needy.IsMintedCredential(string(existing.Data[CredentialKey]), runner) {
		return false, nil
	}

	if err != nil && !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("get: %w", err)
	}

	callContext, cancel := context.WithTimeout(ctx, actorCallTimeout)
	defer cancel()
	// A credential minted before a crash, but never stored, still holds the
	// name; revoking it first lets the name be minted again.
	err = daemon.RevokeRunnerCredential(callContext, runner)
	if err != nil && !errors.Is(err, needy.ErrNotFound) {
		return false, err
	}

	credential, err := daemon.MintRunnerCredential(callContext, runner, actorMaxRunDuration(actor)+actorStartGrace)
	if err != nil {
		return false, err
	}

	secret := &corev1.Secret{Namespace: key.Namespace, Name: key.Name}

	_, err = controllerutil.CreateOrUpdate(ctx, r.Client, secret, func() error {
		secret.Labels = map[string]string{workspacesv1alpha1.NeedyComponentLabel: needyComponentActor}
		secret.Data = map[string][]byte{CredentialKey: []byte(credential)}

		return controllerutil.SetControllerReference(actor, secret, r.Scheme)
	})
	if err != nil {
		return false, fmt.Errorf("create or update: %w", err)
	}

	return true, nil
}

func (r *ActorReconciler) ensureRunnerPod(ctx context.Context, actor *workspacesv1alpha1.Actor, runner string, proxy *workspacesv1alpha1.ActorProxy) (*corev1.Pod, error) {
	var pod corev1.Pod

	err := r.Get(ctx, types.NamespacedName{Namespace: actor.Namespace, Name: actorPodName(actor)}, &pod)
	if err == nil {
		return &pod, nil
	}

	if !apierrors.IsNotFound(err) {
		if err != nil {
			return nil, fmt.Errorf("get: %w", err)
		}

		return nil, nil
	}

	desired := actorRunnerPod(actor, r.Config, proxy)

	err = controllerutil.SetControllerReference(actor, desired, r.Scheme)
	if err != nil {
		return nil, fmt.Errorf("set controller reference: %w", err)
	}

	err = r.Create(ctx, desired)
	if err != nil {
		return nil, fmt.Errorf("create: %w", err)
	}

	logf.FromContext(ctx).Info("Created needy actor runner Pod", "pod", desired.Name, "runner", runner)

	return desired, nil
}

// actorRunnerPod runs the ephemeral actor runner. The runner never listens:
// it dials the daemon's control port and gateway, and the VM has no network
// interface. The credential stays in the runner and never enters the VM.
func actorRunnerPod(actor *workspacesv1alpha1.Actor, config Config, proxy *workspacesv1alpha1.ActorProxy) *corev1.Pod {
	options := needy.ActorRunnerOptions{
		Address:        "tcp://" + DaemonAddress(actor.Namespace),
		Gateway:        "tcp://" + needyGatewayAddress(actor.Namespace),
		CredentialFile: actorCredentialDirectory + "/" + CredentialKey,
		WorkDirectory:  needyDataDirectory + "/vm",
	}
	if proxy != nil {
		options.Upstream = proxy.URL
		if proxy.CredentialsSecretRef != nil {
			options.UpstreamCredentialsFile = actorProxyDirectory + "/" + actorProxyCredentialsFile
		}
	}

	serve := needy.ActorRunnerCommand(options)

	resources := *actor.Spec.Resources.DeepCopy()
	if resources.Requests == nil {
		resources.Requests = corev1.ResourceList{
			corev1.ResourceCPU:              resource.MustParse("1500m"),
			corev1.ResourceMemory:           resource.MustParse("4Gi"),
			corev1.ResourceEphemeralStorage: resource.MustParse("10Gi"),
		}
	}

	automount := false
	deadline := int64((actorMaxRunDuration(actor) + actorStartGrace).Seconds())

	spec := corev1.PodSpec{
		RestartPolicy:                 corev1.RestartPolicyNever,
		AutomountServiceAccountToken:  &automount,
		ActiveDeadlineSeconds:         &deadline,
		TerminationGracePeriodSeconds: new(int64(30)),
		SecurityContext:               needyPodSecurityContext(config, true),
		Containers: []corev1.Container{
			{
				Name:      actorRunnerContainer,
				Image:     config.Image,
				Command:   []string{"sh", "-c", needyPullBaseScript + "mkdir -p " + needyDataDirectory + "/vm\nexec " + shellescape.QuoteCommand(serve)},
				Env:       needyEnvironment(),
				Resources: resources,
				VolumeMounts: []corev1.VolumeMount{
					{
						Name:      needyDataVolume,
						MountPath: needyDataDirectory,
					},
					{
						Name:      needyStateVolume,
						MountPath: needyStateDirectory,
					},
					{
						Name:      needyRuntimeVolume,
						MountPath: needyRuntimeDirectory,
					},
					{
						Name:      "credential",
						MountPath: actorCredentialDirectory,
						ReadOnly:  true,
					},
				},
				SecurityContext: needyContainerSecurityContext(),
			},
		},
		Volumes: []corev1.Volume{
			{
				Name:     needyDataVolume,
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
			{
				Name:     needyStateVolume,
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
			{
				Name:     needyRuntimeVolume,
				EmptyDir: &corev1.EmptyDirVolumeSource{Medium: corev1.StorageMediumMemory},
			},
			{
				Name: "credential",
				Secret: &corev1.SecretVolumeSource{
					SecretName:  actorCredentialSecretName(actor),
					DefaultMode: new(int32(0o440)),
				},
			},
		},
	}
	if reference := proxyCredentialsReference(proxy); reference != nil {
		// needy refuses a credentials file that other users can read; 0440
		// with the Pod's fsGroup is the narrowest a Secret volume gives.
		spec.Volumes = append(spec.Volumes, corev1.Volume{
			Name: actorProxyVolume,
			Secret: &corev1.SecretVolumeSource{
				SecretName: reference.Name,
				Items: []corev1.KeyToPath{
					{
						Key:  reference.Key,
						Path: actorProxyCredentialsFile,
					},
				},
				DefaultMode: new(int32(0o440)),
			},
		})
		spec.Containers[0].VolumeMounts = append(spec.Containers[0].VolumeMounts, corev1.VolumeMount{
			Name:      actorProxyVolume,
			MountPath: actorProxyDirectory,
			ReadOnly:  true,
		})
	}

	applyNeedyKVM(&spec, config)

	return &corev1.Pod{
		Namespace: actor.Namespace,
		Name:      actorPodName(actor),
		Labels: map[string]string{
			workspacesv1alpha1.NeedyComponentLabel: needyComponentActor,
			workspacesv1alpha1.NeedyActorLabel:     actor.Name,
			appNameLabel:                           needyAppName,
		},
		// A node consolidation would end the run.
		Annotations: map[string]string{"karpenter.sh/do-not-disrupt": annotationTrue},
		Spec:        spec,
	}
}

func proxyCredentialsReference(proxy *workspacesv1alpha1.ActorProxy) *corev1.SecretKeySelector {
	if proxy == nil {
		return nil
	}

	return proxy.CredentialsSecretRef
}

// ensureProxyPolicy admits the actor runner Pod to its proxy before the
// Pod starts. The Actor owns the policy. Without the manager's
// NetworkPolicies nothing restricts the Pod, and a policy for the proxy
// alone would restrict it to the proxy.
func (r *ActorReconciler) ensureProxyPolicy(ctx context.Context, actor *workspacesv1alpha1.Actor, proxy *workspacesv1alpha1.ActorProxy) error {
	if proxy == nil || !r.Config.NetworkPolicies {
		return nil
	}

	desired, err := actorProxyPolicy(actor, proxy)
	if err != nil || desired == nil {
		return err
	}

	policy := &networkingv1.NetworkPolicy{Namespace: actor.Namespace, Name: desired.Name}

	_, err = controllerutil.CreateOrUpdate(ctx, r.Client, policy, func() error {
		policy.Labels = desired.Labels
		policy.Spec = desired.Spec

		return controllerutil.SetControllerReference(actor, policy, r.Scheme)
	})
	if err != nil {
		return fmt.Errorf("create or update: %w", err)
	}

	return nil
}

func (r *ActorReconciler) dial(ctx context.Context, namespace string) (needy.Daemon, error) {
	var deployment appsv1.Deployment

	err := r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: needyDaemonName}, &deployment)
	if apierrors.IsNotFound(err) || (err == nil && deployment.Status.AvailableReplicas == 0) {
		return nil, errNeedyDaemonNotReady
	}

	if err != nil {
		return nil, fmt.Errorf("get: %w", err)
	}

	var secret corev1.Secret

	err = r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: needyClientSecretName}, &secret)
	if apierrors.IsNotFound(err) || (err == nil && len(secret.Data[needyClientTokenKey]) == 0) {
		return nil, errNeedyDaemonNotReady
	}

	if err != nil {
		return nil, fmt.Errorf("get: %w", err)
	}

	dialer := r.Dialer
	if dialer == nil {
		dialer = needy.GRPCDialer{}
	}

	address := DaemonAddress(namespace)
	if r.DaemonAddress != nil {
		address = r.DaemonAddress(namespace)
	}

	return dialer.Dial(ctx, address, string(secret.Data[needyClientTokenKey]))
}

// wait publishes a Pending reason without failing the Actor.
func (r *ActorReconciler) wait(ctx context.Context, actor *workspacesv1alpha1.Actor, reason, message string, after time.Duration) (ctrl.Result, error) {
	changed := actor.Status.Phase == ""
	if changed {
		actor.Status.Phase = workspacesv1alpha1.ActorPhasePending
	}

	actor.Status.ObservedGeneration = actor.Generation
	if setActorReady(actor, metav1.ConditionFalse, reason, message) || changed {
		err := r.Status().Update(ctx, actor)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("update: %w", err)
		}
	}

	return ctrl.Result{RequeueAfter: after}, nil
}

// fail ends the Actor without a run, or with a run that cannot be followed.
func (r *ActorReconciler) fail(ctx context.Context, actor *workspacesv1alpha1.Actor, reason, message string) (ctrl.Result, error) {
	logf.FromContext(ctx).Info("Actor failed", "reason", reason, "message", message)

	actor.Status.Phase = workspacesv1alpha1.ActorPhaseFailed
	actor.Status.Message = message
	actor.Status.ObservedGeneration = actor.Generation
	now := metav1.NewTime(r.now())
	actor.Status.CompletedAt = &now
	setActorReady(actor, metav1.ConditionFalse, reason, message)

	err := r.Status().Update(ctx, actor)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("update: %w", err)
	}

	return ctrl.Result{RequeueAfter: time.Second}, nil
}

func setActorReady(actor *workspacesv1alpha1.Actor, status metav1.ConditionStatus, reason, message string) bool {
	return meta.SetStatusCondition(&actor.Status.Conditions, metav1.Condition{
		Type:               workspacesv1alpha1.ActorConditionReady,
		Status:             status,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: actor.Generation,
	})
}

func actorMaxRunDuration(actor *workspacesv1alpha1.Actor) time.Duration {
	if actor.Spec.MaxRunDuration == nil || actor.Spec.MaxRunDuration.Duration <= 0 {
		return actorDefaultMaxRunDuration
	}

	return actor.Spec.MaxRunDuration.Duration
}

func actorPodName(actor *workspacesv1alpha1.Actor) string {
	return actor.Name + "-runner"
}

func actorCredentialSecretName(actor *workspacesv1alpha1.Actor) string {
	return actor.Name + "-needy-runner"
}

// actorRunName names the run in needy. needy run names are not unique; the
// UID suffix keeps a lookup after a crash unambiguous.
func actorRunName(actor *workspacesv1alpha1.Actor) string {
	return actor.Name + "-" + strings.ReplaceAll(string(actor.UID), "-", "")[:8]
}

func (r *ActorReconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}

	return time.Now()
}

// waitingActors requeues the namespace's live Actors when a
// Workspace or the daemon's Deployment changes.
func (r *ActorReconciler) waitingActors(ctx context.Context, object client.Object) []reconcile.Request {
	var actors workspacesv1alpha1.ActorList

	err := r.List(ctx, &actors, client.InNamespace(object.GetNamespace()))
	if err != nil {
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

func (r *ActorReconciler) executorReader() client.Reader {
	if r.APIReader != nil {
		return r.APIReader
	}

	return r.Client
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
		if apierrors.IsNotFound(err) {
			return workspacesv1alpha1.ActorReasonExecutorNotReady, "Executor Workspace does not exist", nil
		}

		if err != nil {
			return "", "", fmt.Errorf("read executor Workspace: %w", err)
		}

		if workspace.DeletionTimestamp != nil {
			return workspacesv1alpha1.ActorReasonExecutorNotReady, "Executor Workspace is deleting", nil
		}

		if workspace.Spec.Needy == nil || workspace.Spec.Needy.Executor == nil {
			return workspacesv1alpha1.ActorReasonExecutorNotReady, "Workspace does not set spec.needy.executor", nil
		}

		created := actor.CreationTimestamp.Time
		if created.IsZero() {
			created = r.now()
		}

		if actor.Status.StartedAt != nil && !r.now().Before(actor.Status.StartedAt.Add(actorMaxRunDuration(actor))) {
			// follow owns stopping at the Actor deadline; an expired lease must not
			// replace its MaxRunDuration outcome with an executor admission failure.
			continue
		}

		until := created.Add(actorMaxRunDuration(actor) + actorStartGrace)
		if actor.Status.StartedAt != nil {
			until = actor.Status.StartedAt.Add(actorMaxRunDuration(actor))
		}

		admitted, err := executorlease.Acquire(ctx, r.Client, r.executorReader(), &workspace, actor, r.now(), until, opts...)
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

// checkExecutorConnections requires native capabilities from the daemon rather
// than trusting the Workspace's Pod readiness or its static credential.
func checkExecutorConnections(ctx context.Context, daemon needy.Daemon, executors map[string]needy.ExecutorBinding) (bool, error) {
	for _, binding := range executors {
		if binding.Runner == "" {
			continue
		}

		checkCtx, cancel := context.WithTimeout(ctx, actorCallTimeout)
		connected, err := daemon.IsExecutorRunnerConnected(checkCtx, binding.Runner)

		cancel()

		if err != nil {
			return false, err
		}

		if !connected {
			return false, nil
		}
	}

	return true, nil
}
