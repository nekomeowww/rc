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

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/executorlease"
	"github.com/nekomeowww/rc/internal/needypod"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/needy"
)

func (r *ActorReconciler) reconcileRun(ctx context.Context, scope *reconcilex.Scope[*workspacesv1alpha1.Actor]) error {
	actor := scope.Object()

	reason, message, err := r.acquireExecutorLeases(ctx, actor)
	if err != nil {
		return err
	}

	if reason != "" && actor.Status.RunID == "" {
		return joinReleaseError(r.fail(ctx, scope, reason, message), r.releaseExecutorLeases(ctx, actor))
	}

	daemon, err := r.daemons.Dial(ctx, actor.Namespace)
	if err != nil {
		if errors.Is(err, errNeedyDaemonNotReady) {
			return r.wait(scope, workspacesv1alpha1.ActorReasonWaitingForDaemon, "Waiting for the namespace's needy daemon", needyDaemonPoll)
		}

		return err
	}

	defer func() {
		_ = daemon.Close()
	}()

	if reason != "" {
		err = translateDaemonError(daemon.StopRunIfPresent(ctx, actor.Status.RunID))
		if err != nil {
			return err
		}

		return joinReleaseError(r.fail(ctx, scope, reason, message), r.releaseExecutorLeases(ctx, actor))
	}

	if actor.Status.RunID == "" {
		err = translateDaemonError(r.start(ctx, scope, daemon))
	} else {
		err = translateDaemonError(r.follow(ctx, scope, daemon))
	}

	if actor.Status.Phase.IsTerminal() {
		err = joinReleaseError(err, r.releaseExecutorLeases(ctx, actor))
	}

	return err
}

// start mints the runner credential, starts the runner Pod, and creates the
// run. Every step can repeat: the credential Secret and the Pod are looked up
// first, and a run that was created before a crash is found by its name.
func (r *ActorReconciler) start(ctx context.Context, scope *reconcilex.Scope[*workspacesv1alpha1.Actor], daemon *needy.Client) error {
	actor := scope.Object()
	cfg := r.config()

	executors, err := r.resolveExecutors(ctx, scope)
	if err != nil {
		return err
	}

	connected, err := checkExecutorConnections(ctx, daemon, executors)
	if err != nil {
		return err
	}

	if !connected {
		return r.wait(scope, "ExecutorWarming", "Waiting for the Workspace executor to connect to needy", actorPoll)
	}

	profileName, baseYAML, err := r.loadActorProfileSource(ctx, scope)
	if err != nil {
		if errors.Is(err, errActorInvalidSpec) {
			return r.fail(ctx, scope, workspacesv1alpha1.ActorReasonInvalidProfile, err.Error())
		}

		return err
	}

	actorEnv, err := r.resolveActorEnv(ctx, scope)
	if err != nil {
		if errors.Is(err, errActorInvalidSpec) {
			return r.fail(ctx, scope, workspacesv1alpha1.ActorReasonInvalidProfile, err.Error())
		}

		return err
	}

	runner := needypod.ActorRunnerName(string(actor.UID))

	profiles, err := needy.NewLaunchProfilesFromString(
		baseYAML,
		needy.WithActorRunner(runner),
		needy.WithActorEnv(actorEnv),
		needy.WithExecutors(executors),
	)
	if err != nil {
		return r.fail(ctx, scope, workspacesv1alpha1.ActorReasonInvalidProfile, err.Error())
	}

	err = r.provisionRunner(ctx, scope, daemon, cfg, runner)
	if err != nil {
		return err
	}

	err = r.awaitRunnerReady(ctx, scope, daemon, runner, profiles.PlacementYAML)
	if err != nil {
		return err
	}

	return r.launchRun(ctx, scope, daemon, profileName, profiles.RunYAML)
}

// checkExecutorConnections requires native capabilities from the daemon rather
// than trusting the Workspace's Pod readiness or its static credential.
func checkExecutorConnections(ctx context.Context, daemon *needy.Client, executors map[string]needy.ExecutorBinding) (bool, error) {
	for _, binding := range executors {
		if binding.Runner == "" {
			continue
		}

		connected, err := daemon.IsExecutorRunnerConnected(ctx, binding.Runner)
		if err != nil {
			return false, err
		}

		if !connected {
			return false, nil
		}
	}

	return true, nil
}

func (r *ActorReconciler) provisionRunner(
	ctx context.Context,
	scope *reconcilex.Scope[*workspacesv1alpha1.Actor],
	daemon *needy.Client,
	cfg Config,
	runner string,
) error {
	actor := scope.Object()

	minted, err := r.ensureRunnerCredential(ctx, scope, daemon, runner)
	if err != nil {
		return err
	}

	if minted {
		logf.FromContext(ctx).Info("Minted needy actor runner credential", "runner", runner)
	}
	// Known from here on, so that a failure below still revokes it.
	actor.Status.RunnerName = runner

	proxy := actor.Spec.Proxy

	err = r.ensureProxyPolicy(ctx, scope, cfg, proxy)
	if err != nil {
		if errors.Is(err, errActorInvalidSpec) {
			return r.fail(ctx, scope, workspacesv1alpha1.ActorReasonInvalidProfile, err.Error())
		}

		return err
	}

	pod, err := r.ensureRunnerPod(ctx, actor, cfg, runner, proxy)
	if err != nil {
		return err
	}

	if pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded {
		return r.fail(ctx, scope, workspacesv1alpha1.ActorReasonRunnerFailed, "The actor runner Pod ended before the run started")
	}

	if actor.Status.Phase != workspacesv1alpha1.ActorPhaseStarting {
		actor.Status.Phase = workspacesv1alpha1.ActorPhaseStarting
		actor.Status.PodName = pod.Name
		actor.Status.ObservedGeneration = scope.Generation()
		setActorReady(actor, metav1.ConditionFalse, workspacesv1alpha1.ActorReasonWaitingForRunner, "Waiting for the actor runner to connect")
		// Publish Starting before CreateRun, so a retry after a crash looks
		// for the run instead of creating a second one.
		err = scope.Checkpoint(ctx)
		if err != nil {
			return fmt.Errorf("checkpoint starting status: %w", err)
		}
	}

	return nil
}

func (r *ActorReconciler) awaitRunnerReady(
	ctx context.Context,
	scope *reconcilex.Scope[*workspacesv1alpha1.Actor],
	daemon *needy.Client,
	runner string,
	placementYAML string,
) error {
	online, err := daemon.IsActorRunnerConnected(ctx, runner)
	if err != nil {
		return err
	}

	err = reconcilex.Await(online, needyDaemonPoll)
	if err != nil {
		return err
	}

	err = daemon.CheckPlacement(ctx, placementYAML)
	if err != nil {
		if errors.Is(err, needy.ErrUnauthenticated) {
			return err
		}

		if errors.Is(err, needy.ErrPlacementUnavailable) {
			return r.wait(scope, "ExecutorWarming", "Waiting for executor placement to become available", actorPoll)
		}

		return r.fail(ctx, scope, workspacesv1alpha1.ActorReasonInvalidProfile, err.Error())
	}

	return nil
}

func (r *ActorReconciler) launchRun(
	ctx context.Context,
	scope *reconcilex.Scope[*workspacesv1alpha1.Actor],
	daemon *needy.Client,
	profileName string,
	profileYAML string,
) error {
	actor := scope.Object()

	// CreateRun may build an image for longer than the regular reasoning
	// grace. Bound this reservation by both the call and Actor deadlines.
	reason, message, err := r.acquireExecutorLeases(ctx, actor, executorlease.WithDuration(daemon.CreateTimeout()+2*daemon.CallTimeout()))
	if err != nil {
		return err
	}

	if reason != "" {
		return r.fail(ctx, scope, reason, message)
	}

	setActorReady(actor, metav1.ConditionFalse, workspacesv1alpha1.ActorReasonCreatingRun, "Creating the needy run")

	runName := needypod.ActorRunName(actor)

	run, err := daemon.EnsureRun(ctx, needy.RunSpec{
		Name:          runName,
		ProfileName:   profileName,
		ProfileYAML:   profileYAML,
		Args:          actor.Spec.Args,
		Terminal:      actor.Spec.Terminal,
		WaitForRunner: needypod.ActorStartGrace,
	})
	if err != nil {
		if errors.Is(err, needy.ErrUnauthenticated) {
			return err
		}

		// needy keeps a failed create as a failed run; the next attempt finds
		// it by name and publishes it.
		logf.FromContext(ctx).Error(err, "Could not create needy run", "run", runName)

		return reconcilex.RequeueAfter(actorPoll)
	}

	logf.FromContext(ctx).Info("Created needy run", "run", run.ID)

	now := metav1.NewTime(r.now())
	actor.Status.RunID = run.ID
	actor.Status.StartedAt = &now
	r.publishRun(actor, run)

	return reconcilex.RequeueAfter(actorPoll)
}

// follow publishes the run and stops it at its idle or maximum deadline.
func (r *ActorReconciler) follow(ctx context.Context, scope *reconcilex.Scope[*workspacesv1alpha1.Actor], daemon *needy.Client) error {
	actor := scope.Object()

	run, err := daemon.GetRun(ctx, actor.Status.RunID)
	if err != nil {
		if errors.Is(err, needy.ErrNotFound) {
			// The daemon lost its state: the run cannot be followed or resumed.
			return r.fail(ctx, scope, workspacesv1alpha1.ActorReasonRunLost, "The needy daemon has no record of the run")
		}

		return err
	}

	if !run.IsTerminal() {
		failure, err := r.bridgePodFailure(ctx, actor)
		if err != nil {
			return err
		}

		if failure != "" {
			err = daemon.StopRunIfPresent(ctx, run.ID)
			if err != nil {
				return err
			}

			logf.FromContext(ctx).Info("Stopped needy run after bridge Pod terminated", "run", run.ID, "message", failure)

			return r.fail(ctx, scope, workspacesv1alpha1.ActorReasonExecutorNotReady, failure)
		}
	}

	if !run.IsTerminal() && actor.Status.StopReason == "" {
		if reason := r.stopReason(actor, run); reason != "" {
			err = daemon.StopRunIfPresent(ctx, run.ID)
			if err != nil {
				return err
			}

			logf.FromContext(ctx).Info("Stopped needy run", "run", run.ID, "reason", reason)
			actor.Status.StopReason = reason
		}
	}

	r.publishRun(actor, run)

	if actor.Status.Phase.IsTerminal() {
		return reconcilex.RequeueAfter(time.Second)
	}

	return reconcilex.RequeueAfter(actorPoll)
}

func (r *ActorReconciler) stopReason(actor *workspacesv1alpha1.Actor, run *needy.Run) string {
	now := r.now()
	if actor.Status.StartedAt != nil && now.Sub(actor.Status.StartedAt.Time) >= needypod.ActorMaxRunDuration(actor) {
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
func (r *ActorReconciler) publishRun(actor *workspacesv1alpha1.Actor, run *needy.Run) {
	actor.Status.ObservedGeneration = actor.Generation
	actor.Status.RunState = run.StateName()
	actor.Status.ActorState = run.ActorStateName()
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
	case run.IsFailed():
		actor.Status.Phase = workspacesv1alpha1.ActorPhaseFailed
		setActorReady(actor, metav1.ConditionFalse, workspacesv1alpha1.ActorReasonRunFailed, run.Failure)
	case run.IsStopped() || actor.Status.StopReason != "":
		actor.Status.Phase = workspacesv1alpha1.ActorPhaseStopped
		setActorReady(actor, metav1.ConditionFalse, workspacesv1alpha1.ActorReasonCompleted, "The needy run was stopped")
	case run.IsSucceeded():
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

// resolveActorEnv resolves Actor.Spec.Env (literal values and SecretKeyRef in
// the Actor's namespace) in-memory so secret values are never stored in the CRD.
func (r *ActorReconciler) resolveActorEnv(ctx context.Context, scope *reconcilex.Scope[*workspacesv1alpha1.Actor]) (map[string]string, error) {
	actor := scope.Object()
	if len(actor.Spec.Env) == 0 {
		return nil, nil
	}

	env := make(map[string]string, len(actor.Spec.Env))

	for _, item := range actor.Spec.Env {
		if item.Name == "" {
			return nil, fmt.Errorf("%w: env entry has empty name", errActorInvalidSpec)
		}

		if item.ValueFrom == nil {
			env[item.Name] = item.Value
			continue
		}

		ref := item.ValueFrom.SecretKeyRef
		if ref == nil {
			return nil, fmt.Errorf("%w: env %s only supports literal value or valueFrom.secretKeyRef", errActorInvalidSpec, item.Name)
		}

		value, found, err := scope.ReadSecretKey(ctx, ref)
		if err != nil {
			if apierrors.IsNotFound(err) {
				return nil, fmt.Errorf("%w: env %s Secret %s not found", errActorInvalidSpec, item.Name, ref.Name)
			}

			if errors.Is(err, reconcilex.ErrKeyNotFound) {
				return nil, fmt.Errorf("%w: env %s Secret %s has no key %s", errActorInvalidSpec, item.Name, ref.Name, ref.Key)
			}

			return nil, fmt.Errorf("read env Secret %s: %w", ref.Name, err)
		}

		if !found {
			continue
		}

		env[item.Name] = string(value)
	}

	return env, nil
}

// loadActorProfileSource loads the base needy profile YAML and its source
// identifier from Actor.Spec.Profile (builtin, ConfigMapKeyRef, or inline).
func (r *ActorReconciler) loadActorProfileSource(
	ctx context.Context,
	scope *reconcilex.Scope[*workspacesv1alpha1.Actor],
) (string, string, error) {
	actor := scope.Object()
	profile := actor.Spec.Profile

	switch {
	case profile.Builtin != "":
		return "builtin:" + profile.Builtin, needy.BuiltinProfile(profile.Builtin), nil
	case profile.ConfigMapKeyRef != nil:
		ref := profile.ConfigMapKeyRef

		text, found, err := scope.ReadConfigMapKey(ctx, ref)
		if err != nil {
			if apierrors.IsNotFound(err) {
				return "", "", fmt.Errorf("%w: profile ConfigMap %s not found", errActorInvalidSpec, ref.Name)
			}

			if errors.Is(err, reconcilex.ErrKeyNotFound) {
				return "", "", fmt.Errorf("%w: profile ConfigMap %s has no key %s", errActorInvalidSpec, ref.Name, ref.Key)
			}

			return "", "", fmt.Errorf("read profile ConfigMap %s: %w", ref.Name, err)
		}

		if !found {
			return "", "", fmt.Errorf("%w: profile ConfigMap %s key %s not found", errActorInvalidSpec, ref.Name, ref.Key)
		}

		return "configmap:" + ref.Name + "/" + ref.Key, text, nil
	default:
		return "actor:" + actor.Name, profile.Inline, nil
	}
}

// ensureRunnerCredential mints the actor runner's credential once and keeps it
// in a Secret that the Actor owns. It reports whether it minted one.
func (r *ActorReconciler) ensureRunnerCredential(
	ctx context.Context,
	scope *reconcilex.Scope[*workspacesv1alpha1.Actor],
	daemon *needy.Client,
	runner string,
) (bool, error) {
	actor := scope.Object()
	key := types.NamespacedName{Namespace: actor.Namespace, Name: needypod.ActorCredentialSecretName(actor)}

	var existing corev1.Secret

	err := r.Get(ctx, key, &existing)
	if err == nil && needy.IsMintedCredential(string(existing.Data[needypod.CredentialKey]), runner) {
		return false, nil
	}

	if err != nil && !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("get runner credential Secret %s: %w", key.Name, err)
	}

	credential, err := daemon.MintFreshCredential(ctx, runner, needypod.ActorMaxRunDuration(actor)+needypod.ActorStartGrace)
	if err != nil {
		return false, err
	}

	secret := &corev1.Secret{Namespace: key.Namespace, Name: key.Name}

	_, err = scope.EnsureOwned(ctx, secret, func() error {
		secret.Labels = map[string]string{workspacesv1alpha1.NeedyComponentLabel: needypod.ComponentActor.String()}
		secret.Data = map[string][]byte{needypod.CredentialKey: []byte(credential)}

		return nil
	})
	if err != nil {
		return false, fmt.Errorf("ensure runner credential Secret %s: %w", key.Name, err)
	}

	return true, nil
}

func (r *ActorReconciler) ensureRunnerPod(ctx context.Context, actor *workspacesv1alpha1.Actor, cfg Config, runner string, proxy *workspacesv1alpha1.ActorProxy) (*corev1.Pod, error) {
	podName := needypod.ActorPodName(actor)

	var pod corev1.Pod

	err := r.Get(ctx, types.NamespacedName{Namespace: actor.Namespace, Name: podName}, &pod)
	if err == nil {
		return &pod, nil
	}

	if !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("get runner Pod %s: %w", podName, err)
	}

	desired := needypod.ActorRunnerPod(actor, cfg, proxy)

	err = controllerutil.SetControllerReference(actor, desired, r.Scheme)
	if err != nil {
		return nil, fmt.Errorf("set controller reference on runner Pod %s: %w", podName, err)
	}

	err = r.Create(ctx, desired)
	if err != nil {
		if apierrors.IsAlreadyExists(err) {
			err = r.Get(ctx, types.NamespacedName{Namespace: actor.Namespace, Name: podName}, &pod)
			if err != nil {
				return nil, fmt.Errorf("get existing runner Pod %s: %w", podName, err)
			}

			return &pod, nil
		}

		return nil, fmt.Errorf("create runner Pod %s: %w", podName, err)
	}

	logf.FromContext(ctx).Info("Created needy actor runner Pod", "pod", desired.Name, "runner", runner)

	return desired, nil
}

// ensureProxyPolicy admits the actor runner Pod to its proxy before the
// Pod starts. The Actor owns the policy. Without the manager's
// NetworkPolicies nothing restricts the Pod, and a policy for the proxy
// alone would restrict it to the proxy.
func (r *ActorReconciler) ensureProxyPolicy(ctx context.Context, scope *reconcilex.Scope[*workspacesv1alpha1.Actor], cfg Config, proxy *workspacesv1alpha1.ActorProxy) error {
	if proxy == nil || !cfg.NetworkPolicies {
		return nil
	}

	actor := scope.Object()

	desired, err := needypod.ActorProxyPolicy(actor, proxy)
	if err != nil {
		return fmt.Errorf("%w: %w", errActorInvalidSpec, err)
	}

	if desired == nil {
		return nil
	}

	policy := &networkingv1.NetworkPolicy{Namespace: actor.Namespace, Name: desired.Name}

	_, err = scope.EnsureOwned(ctx, policy, func() error {
		policy.Labels = desired.Labels
		policy.Spec = desired.Spec

		return nil
	})
	if err != nil {
		return fmt.Errorf("ensure proxy NetworkPolicy %s: %w", desired.Name, err)
	}

	return nil
}
