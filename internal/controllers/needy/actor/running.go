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

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyobj "github.com/nekomeowww/rc/internal/objects/workspaces/needy"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/needy"
)

// RunningPhase owns Running: it follows the run, stops it at its deadlines,
// and ends the Actor.
type RunningPhase struct{}

// NewRunningPhaseParams are the dependencies of RunningPhase: it has none.
type NewRunningPhaseParams struct{}

// NewRunningPhase returns the constructor of RunningPhase.
func NewRunningPhase() func(NewRunningPhaseParams) (*RunningPhase, error) {
	return func(NewRunningPhaseParams) (*RunningPhase, error) {
		return &RunningPhase{}, nil
	}
}

// Observe reports the run as the Actor recorded it. Before the run
// exists, it repeats why RunCreated waits, so Ready names the first cause.
func (p *RunningPhase) Observe(state *pass) (reconcilex.Observation, error) {
	switch {
	case state.ended():
		return state.recorded(workspacesv1alpha1.ActorConditionRunning), nil
	case state.abort != nil:
		return reconcilex.Unhealthy(state.abort.reason, "%s", state.abort.message), nil
	case state.started():
		return reconcilex.Healthy(workspacesv1alpha1.ActorReasonRunning, "The needy run is live"), nil
	}

	created := meta.FindStatusCondition(state.Object().Status.Conditions, workspacesv1alpha1.ActorConditionRunCreated)
	if created == nil || created.Reason == "" {
		return reconcilex.Unhealthy(workspacesv1alpha1.ActorReasonCreatingRun, "Creating the needy run"), nil
	}

	return reconcilex.Unhealthy(created.Reason, "%s", created.Message), nil
}

// Act ends an Actor with a permanent failure found in this pass,
// publishes the run of a started one, and stops the run at its deadlines.
func (p *RunningPhase) Act(state *pass) (reconcilex.Observation, error) {
	actor := state.Object()

	switch {
	case state.ended():
		return reconcilex.Observation{}, nil
	case state.abort != nil:
		return state.endWithFailure(state.abort.reason, state.abort.message)
	case !state.started():
		actor.Status.Phase = workspacesv1alpha1.ActorPhasePending
		if actor.Status.PodName != "" {
			actor.Status.Phase = workspacesv1alpha1.ActorPhaseStarting
		}

		return reconcilex.Observation{}, nil
	}

	daemon, err := state.daemon()
	if errors.Is(err, errDaemonNotReady) {
		return reconcilex.Unknown(workspacesv1alpha1.ActorReasonWaitingForDaemon, "Waiting for the namespace's needy daemon"), nil
	}

	if err != nil {
		return reconcilex.Observation{}, err
	}

	refusal, err := state.admitExecutors(false)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if refusal != "" {
		return state.endWithFailure(workspacesv1alpha1.ActorReasonExecutorNotReady, refusal)
	}

	run, err := daemon.GetRun(state, actor.Status.RunID)
	if err != nil {
		if errors.Is(err, needy.ErrNotFound) {
			// The daemon lost its state: the run cannot be followed or resumed.
			return state.endWithFailure(workspacesv1alpha1.ActorReasonRunLost, "The needy daemon has no record of the run")
		}

		return state.daemonError(err)
	}

	if !run.IsTerminal() && state.executorFailure != "" {
		logf.FromContext(state).Info("Stopping needy run after bridge Pod terminated", "run", run.ID, "message", state.executorFailure)

		return state.endWithFailure(workspacesv1alpha1.ActorReasonExecutorNotReady, state.executorFailure)
	}

	if !run.IsTerminal() && actor.Status.StopReason == "" {
		if reason := needyobj.ActorStopReason(actor, *run, state.Now()); reason != "" {
			err = daemon.StopRunIfPresent(state, run.ID)
			if err != nil {
				return state.daemonError(err)
			}

			logf.FromContext(state).Info("Stopped needy run", "run", run.ID, "reason", reason)
			actor.Status.StopReason = reason
		}
	}

	outcome := state.publishRun(*run)
	if !run.IsTerminal() {
		// NOTICE: the run record lives in the daemon, which rc cannot
		// watch. It is read again at runPoll; the idle and maximum run
		// deadlines are checked on each read.
		state.RequeueAt(state.Now().Add(runPoll))

		return reconcilex.Healthy(outcome.Reason, "%s", outcome.Message), nil
	}

	return reconcilex.Unhealthy(outcome.Reason, "%s", outcome.Message), nil
}

// publishRun copies the run record into the status.
func (s *pass) publishRun(run needy.Run) needyobj.ActorRunOutcome {
	status := &s.Object().Status
	status.RunState = run.StateName()
	status.ActorState = run.ActorStateName()
	status.ExitCode = run.ExitCode
	status.Message = run.Failure

	if !run.LastActivity.IsZero() {
		last := metav1.NewTime(run.LastActivity)
		status.LastActivityTime = &last
	}

	outcome := needyobj.NewActorRunOutcome(run, status.StopReason)
	status.Phase = outcome.Phase

	if outcome.Phase.IsTerminal() {
		s.markCompleted()
	}

	return outcome
}

// endWithFailure ends the Actor as Failed. A live run is stopped first, so
// the Actor never ends while its run goes on.
func (s *pass) endWithFailure(reason, message string) (reconcilex.Observation, error) {
	actor := s.Object()

	if s.started() {
		daemon, err := s.daemon()
		if errors.Is(err, errDaemonNotReady) {
			return reconcilex.Unhealthy(reason, "%s", message), nil
		}

		if err != nil {
			return reconcilex.Observation{}, err
		}

		err = daemon.StopRunIfPresent(s, actor.Status.RunID)
		if err != nil {
			return s.daemonError(err)
		}
	}

	logf.FromContext(s).Info("Actor failed", "reason", reason, "message", message)

	actor.Status.Phase = workspacesv1alpha1.ActorPhaseFailed
	actor.Status.Message = message

	s.markCompleted()

	return reconcilex.Unhealthy(reason, "%s", message), nil
}

func (s *pass) markCompleted() {
	status := &s.Object().Status
	if status.CompletedAt == nil {
		completed := metav1.NewTime(s.Now())
		status.CompletedAt = &completed
	}
}
