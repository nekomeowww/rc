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

package actorctrl

import (
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyobj "github.com/nekomeowww/rc/internal/objects/workspaces/needy"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/needy"
)

const messageRunnerConnected = "The actor runner is connected"

// secretConsumerNeedy marks the Secrets needy creates, so the manager's
// Secret cache, which may be restricted to that label, keeps them.
const secretConsumerNeedy = "needy"

// RunnerPhase owns RunnerReady: the runner credential, the proxy policy,
// and the runner Pod.
type RunnerPhase struct{}

// NewRunnerPhaseParams are the dependencies of RunnerPhase: it has none.
type NewRunnerPhaseParams struct{}

// NewRunnerPhase returns the constructor of RunnerPhase.
func NewRunnerPhase() func(NewRunnerPhaseParams) (*RunnerPhase, error) {
	return func(NewRunnerPhaseParams) (*RunnerPhase, error) {
		return &RunnerPhase{}, nil
	}
}

// Observe reports the actor runner Pod from the cache.
func (p *RunnerPhase) Observe(state *pass) (reconcilex.Observation, error) {
	switch {
	case state.ended():
		return state.recorded(workspacesv1alpha1.ActorConditionRunnerReady), nil
	case state.started():
		return reconcilex.Healthy(workspacesv1alpha1.ActorReasonRunnerConnected, messageRunnerConnected), nil
	}

	actor := state.Object()
	pod := state.runnerPod

	switch {
	case pod == nil:
		return reconcilex.Unhealthy(workspacesv1alpha1.ActorReasonWaitingForRunner, "Waiting for the actor runner Pod"), nil
	case !metav1.IsControlledBy(pod, actor):
		return state.fail(workspacesv1alpha1.ActorReasonRunnerFailed, "Runner Pod %s is not controlled by Actor %s", pod.Name, actor.Name), nil
	case pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded:
		return state.fail(workspacesv1alpha1.ActorReasonRunnerFailed, "The actor runner Pod ended before the run started"), nil
	}

	return reconcilex.Unhealthy(workspacesv1alpha1.ActorReasonWaitingForRunner, "Waiting for the actor runner to connect"), nil
}

// Act checks the profile, mints the runner's credential, admits the
// runner Pod to its proxy, starts the Pod, and waits until the runner is
// connected and the daemon accepts the placement. Every step can repeat: each
// child is looked up by its deterministic name first.
func (p *RunnerPhase) Act(state *pass) (reconcilex.Observation, error) {
	if !state.preparing() {
		return reconcilex.Observation{}, nil
	}

	actor := state.Object()
	runner := needyobj.ActorRunnerName(string(actor.UID))

	failed, err := state.loadProfileSource()
	if err != nil || !failed.IsZero() {
		return failed, err
	}

	profiles, err := needy.NewLaunchProfilesFromString(
		state.baseProfile,
		needy.WithActorRunner(runner),
		needy.WithExecutors(state.executors),
	)
	if err != nil {
		return state.fail(workspacesv1alpha1.ActorReasonInvalidProfile, "%s", err.Error()), nil
	}

	daemon, err := state.daemon()
	if err != nil {
		return reconcilex.Observation{}, err
	}

	err = state.ensureRunnerCredential(daemon, runner)
	if err != nil {
		return state.daemonError(err)
	}

	// Known from here on, so that a failure below still revokes it.
	actor.Status.RunnerName = runner

	failed, err = state.ensureProxyPolicy()
	if err != nil || !failed.IsZero() {
		return failed, err
	}

	err = state.ensureRunnerPod(runner)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	online, err := daemon.IsActorRunnerConnected(state, runner)
	if err != nil {
		return state.daemonError(err)
	}

	if !online {
		// NOTICE: the runner's connection is a daemon state rc cannot watch.
		state.RequeueAt(state.Now().Add(daemonPoll))

		return reconcilex.Unhealthy(workspacesv1alpha1.ActorReasonWaitingForRunner, "Waiting for the actor runner to connect"), nil
	}

	err = daemon.CheckPlacement(state, profiles.PlacementYAML)

	switch {
	case err == nil:
		return reconcilex.Healthy(workspacesv1alpha1.ActorReasonRunnerConnected, messageRunnerConnected), nil
	case errors.Is(err, needy.ErrUnauthenticated):
		return state.daemonError(err)
	case errors.Is(err, needy.ErrPlacementUnavailable):
		// NOTICE: placement capacity is a daemon state rc cannot watch.
		state.RequeueAt(state.Now().Add(runPoll))

		return reconcilex.Unhealthy(workspacesv1alpha1.ActorReasonExecutorWarming, "Waiting for executor placement to become available"), nil
	default:
		return state.fail(workspacesv1alpha1.ActorReasonInvalidProfile, "%s", err.Error()), nil
	}
}

// loadProfileSource reads the base profile and its source name from
// spec.profile: a builtin, a ConfigMap key, or inline YAML. A missing
// ConfigMap or key fails the Actor; an API error is retried.
func (s *pass) loadProfileSource() (reconcilex.Observation, error) {
	actor := s.Object()
	profile := actor.Spec.Profile

	switch {
	case profile.Builtin != "":
		s.profileName = "builtin:" + profile.Builtin
		s.baseProfile = needy.BuiltinProfile(profile.Builtin)
	case profile.ConfigMapKeyRef != nil:
		ref := profile.ConfigMapKeyRef

		configMap, err := s.Get[corev1.ConfigMap](s.key(ref.Name))
		if err != nil {
			return reconcilex.Observation{}, fmt.Errorf("read profile ConfigMap %s: %w", ref.Name, err)
		}

		if configMap == nil {
			return s.fail(workspacesv1alpha1.ActorReasonInvalidProfile, "profile ConfigMap %s not found", ref.Name), nil
		}

		text, found := configMap.Data[ref.Key]
		if !found {
			return s.fail(workspacesv1alpha1.ActorReasonInvalidProfile, "profile ConfigMap %s has no key %s", ref.Name, ref.Key), nil
		}

		s.profileName = "configmap:" + ref.Name + "/" + ref.Key
		s.baseProfile = text
	default:
		s.profileName = "actor:" + actor.Name
		s.baseProfile = profile.Inline
	}

	return reconcilex.Observation{}, nil
}

// ensureRunnerCredential mints the runner's credential once and keeps it in
// a Secret that the Actor owns.
func (s *pass) ensureRunnerCredential(daemon *needy.Client, runner string) error {
	actor := s.Object()
	existing := s.credential

	if existing != nil {
		if !metav1.IsControlledBy(existing, actor) {
			return fmt.Errorf("runner credential Secret %s is not controlled by Actor %s", existing.Name, actor.Name)
		}

		if needy.IsMintedCredential(string(existing.Data[needyobj.CredentialKey]), runner) {
			return nil
		}
	}

	credential, err := daemon.MintFreshCredential(s, runner, needyobj.ActorMaxRunDuration(actor)+needyobj.ActorStartGrace)
	if err != nil {
		return err
	}

	data := map[string][]byte{needyobj.CredentialKey: []byte(credential)}

	if existing == nil {
		secret := &corev1.Secret{
			Namespace: actor.Namespace,
			Name:      needyobj.ActorCredentialSecretName(actor),
			Labels: map[string]string{
				workspacesv1alpha1.NeedyComponentLabel: needyobj.ComponentActor.String(),
				metadata.LabelSecretConsumer:           secretConsumerNeedy,
			},
			Data: data,
		}

		err = s.Create(secret)
		if err != nil {
			return err
		}

		s.credential = secret
	} else {
		updated := existing.DeepCopy()
		updated.Data = data

		// NOTICE: Pass.Apply never writes data, and a Secret holding a
		// credential for another runner name must be overwritten in place.
		err = s.Kube().Client().Patch(s, updated, client.MergeFromWithOptions(existing, client.MergeFromWithOptimisticLock{}))
		if err != nil {
			return fmt.Errorf("update runner credential Secret %s: %w", existing.Name, err)
		}

		s.credential = updated
	}

	logf.FromContext(s).Info("Minted needy actor runner credential", "runner", runner)

	return nil
}

// ensureProxyPolicy admits the runner Pod to its proxy before the Pod starts.
// The Actor owns the policy. Without the manager's NetworkPolicies nothing
// restricts the Pod, and a policy for the proxy alone would restrict it to
// the proxy.
func (s *pass) ensureProxyPolicy() (reconcilex.Observation, error) {
	actor := s.Object()
	proxy := actor.Spec.Proxy

	if proxy == nil || !s.cfg.NetworkPolicies {
		return reconcilex.Observation{}, nil
	}

	desired, err := needyobj.ActorProxyPolicy(actor, proxy)
	if err != nil {
		return s.fail(workspacesv1alpha1.ActorReasonInvalidProfile, "%s", err.Error()), nil
	}

	if desired == nil {
		return reconcilex.Observation{}, nil
	}

	existing, err := s.Get[networkingv1.NetworkPolicy](s.key(desired.Name))
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if existing == nil {
		err = s.Create(desired)
		if err != nil {
			return reconcilex.Observation{}, fmt.Errorf("create proxy NetworkPolicy %s: %w", desired.Name, err)
		}

		return reconcilex.Observation{}, nil
	}

	if !metav1.IsControlledBy(existing, actor) {
		return reconcilex.Observation{}, fmt.Errorf("proxy NetworkPolicy %s is not controlled by Actor %s", existing.Name, actor.Name)
	}

	if equality.Semantic.DeepEqual(existing.Spec, desired.Spec) {
		return reconcilex.Observation{}, nil
	}

	updated := existing.DeepCopy()
	updated.Spec = desired.Spec

	// NOTICE: Pass.Apply never syncs spec; the policy spec follows the
	// Actor's proxy, so it is patched here.
	err = s.Kube().Client().Patch(s, updated, client.MergeFromWithOptions(existing, client.MergeFromWithOptimisticLock{}))
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("update proxy NetworkPolicy %s: %w", existing.Name, err)
	}

	return reconcilex.Observation{}, nil
}

// ensureRunnerPod creates the ephemeral runner Pod once.
func (s *pass) ensureRunnerPod(runner string) error {
	actor := s.Object()

	if s.runnerPod == nil {
		desired := needyobj.ActorRunnerPod(actor, s.cfg, actor.Spec.Proxy)

		err := s.Create(desired)
		if err != nil {
			return err
		}

		logf.FromContext(s).Info("Created needy actor runner Pod", "pod", desired.Name, "runner", runner)
		s.runnerPod = desired
	}

	actor.Status.PodName = s.runnerPod.Name

	return nil
}

// Blocked reports the reason of the need that blocks the phase; see
// pass.blocked.
func (p *RunnerPhase) Blocked(state *pass, need metav1.Condition) reconcilex.Observation {
	return state.blocked(workspacesv1alpha1.ActorConditionRunnerReady, need)
}
