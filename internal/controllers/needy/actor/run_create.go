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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspacesmodel "github.com/nekomeowww/rc/internal/models/workspaces"
	needyobj "github.com/nekomeowww/rc/internal/objects/workspaces/needy"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/needy"
)

// RunCreatedPhase owns RunCreated: the needy run.
type RunCreatedPhase struct{}

// NewRunCreatedPhaseParams are the dependencies of RunCreatedPhase: it has none.
type NewRunCreatedPhaseParams struct{}

// NewRunCreatedPhase returns the constructor of RunCreatedPhase.
func NewRunCreatedPhase() func(NewRunCreatedPhaseParams) (*RunCreatedPhase, error) {
	return func(NewRunCreatedPhaseParams) (*RunCreatedPhase, error) {
		return &RunCreatedPhase{}, nil
	}
}

// Observe reports whether the Actor recorded its run.
func (p *RunCreatedPhase) Observe(state *pass) (reconcilex.Observation, error) {
	switch {
	case state.ended():
		return state.recorded(workspacesv1alpha1.ActorConditionRunCreated), nil
	case state.started():
		return reconcilex.Healthy(workspacesv1alpha1.ActorReasonRunCreated, "Created needy run %s", state.Object().Status.RunID), nil
	}

	return reconcilex.Unhealthy(workspacesv1alpha1.ActorReasonCreatingRun, "Creating the needy run"), nil
}

// Act creates the needy run. It writes no status ahead: a run created
// before a crash is found again by its deterministic name, so the next pass
// records it instead of creating a second one.
func (p *RunCreatedPhase) Act(state *pass) (reconcilex.Observation, error) {
	if !state.preparing() {
		return reconcilex.Observation{}, nil
	}

	actor := state.Object()

	daemon, err := state.daemon()
	if err != nil {
		return reconcilex.Observation{}, err
	}

	// CreateRun may build an image for longer than the regular reasoning
	// grace. Bound this reservation by both the call and Actor deadlines.
	refusal, err := state.admitExecutors(true, workspacesmodel.WithLeaseDuration(daemon.CreateTimeout()+2*daemon.CallTimeout()))
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if refusal != "" {
		return state.fail(workspacesv1alpha1.ActorReasonExecutorNotReady, "%s", refusal), nil
	}

	env, failed, err := state.resolveActorEnv()
	if err != nil || !failed.IsZero() {
		return failed, err
	}

	profiles, err := needy.NewLaunchProfilesFromString(
		state.baseProfile,
		needy.WithActorRunner(actor.Status.RunnerName),
		needy.WithActorEnv(env),
		needy.WithExecutors(state.executors),
	)
	if err != nil {
		return state.fail(workspacesv1alpha1.ActorReasonInvalidProfile, "%s", err.Error()), nil
	}

	runName := needyobj.ActorRunName(actor)

	run, err := daemon.EnsureRun(state, needy.RunSpec{
		Name:          runName,
		ProfileName:   state.profileName,
		ProfileYAML:   profiles.RunYAML,
		Args:          actor.Spec.Args,
		Terminal:      actor.Spec.Terminal,
		WaitForRunner: needyobj.ActorStartGrace,
	})
	if err != nil {
		if errors.Is(err, needy.ErrUnauthenticated) {
			return state.daemonError(err)
		}

		// needy keeps a failed create as a failed run; the next attempt finds
		// it by name and records it.
		logf.FromContext(state).Error(err, "Could not create needy run", "run", runName)
		// NOTICE: a failed create is a daemon state rc cannot watch.
		state.RequeueAt(state.Now().Add(runPoll))

		return reconcilex.Unhealthy(workspacesv1alpha1.ActorReasonCreatingRun, "Creating the needy run"), nil
	}

	logf.FromContext(state).Info("Created needy run", "run", run.ID)

	now := metav1.NewTime(state.Now())
	actor.Status.RunID = run.ID
	actor.Status.StartedAt = &now

	return reconcilex.Healthy(workspacesv1alpha1.ActorReasonRunCreated, "Created needy run %s", run.ID), nil
}

// resolveActorEnv resolves spec.env (literal values and Secret keys in the
// Actor's namespace) in memory, so Secret values are never stored on the
// Actor. A missing Secret or key fails the Actor.
func (s *pass) resolveActorEnv() (map[string]string, reconcilex.Observation, error) {
	actor := s.Object()
	if len(actor.Spec.Env) == 0 {
		return nil, reconcilex.Observation{}, nil
	}

	env := make(map[string]string, len(actor.Spec.Env))

	for _, item := range actor.Spec.Env {
		if item.Name == "" {
			return nil, s.fail(workspacesv1alpha1.ActorReasonInvalidProfile, "env entry has empty name"), nil
		}

		if item.ValueFrom == nil {
			env[item.Name] = item.Value
			continue
		}

		ref := item.ValueFrom.SecretKeyRef
		if ref == nil {
			return nil, s.fail(workspacesv1alpha1.ActorReasonInvalidProfile, "env %s only supports literal value or valueFrom.secretKeyRef", item.Name), nil
		}

		value, found, failed, err := s.readEnvSecret(item.Name, ref)
		if err != nil || !failed.IsZero() {
			return nil, failed, err
		}

		if found {
			env[item.Name] = value
		}
	}

	return env, reconcilex.Observation{}, nil
}

func (s *pass) readEnvSecret(name string, ref *corev1.SecretKeySelector) (string, bool, reconcilex.Observation, error) {
	optional := ref.Optional != nil && *ref.Optional

	// NOTICE: uncached read right before CreateRun, which starts the run
	// with these values. A user's Secret need not carry the label that the
	// manager's Secret cache may be restricted to.
	secret, err := s.GetLive[corev1.Secret](s.key(ref.Name))
	if err != nil {
		return "", false, reconcilex.Observation{}, fmt.Errorf("read env Secret %s: %w", ref.Name, err)
	}

	if secret == nil {
		if optional {
			return "", false, reconcilex.Observation{}, nil
		}

		return "", false, s.fail(workspacesv1alpha1.ActorReasonInvalidProfile, "env %s Secret %s not found", name, ref.Name), nil
	}

	value, found := secret.Data[ref.Key]
	if !found {
		if optional {
			return "", false, reconcilex.Observation{}, nil
		}

		return "", false, s.fail(workspacesv1alpha1.ActorReasonInvalidProfile, "env %s Secret %s has no key %s", name, ref.Name, ref.Key), nil
	}

	return string(value), true, reconcilex.Observation{}, nil
}

// Blocked reports the reason of the need that blocks the phase; see
// pass.blocked.
func (p *RunCreatedPhase) Blocked(state *pass, need metav1.Condition) reconcilex.Observation {
	return state.blocked(workspacesv1alpha1.ActorConditionRunCreated, need)
}
