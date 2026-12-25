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
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyobj "github.com/nekomeowww/rc/internal/objects/workspaces/needy"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/needy"
)

const messageExecutorsReady = "Every executor is ready"

// ExecutorsPhase owns ExecutorsReady: the executor Workspaces, their leases,
// and the bridge Pods.
type ExecutorsPhase struct{}

// NewExecutorsPhaseParams are the dependencies of ExecutorsPhase: it has none.
type NewExecutorsPhaseParams struct{}

// NewExecutorsPhase returns the constructor of ExecutorsPhase.
func NewExecutorsPhase() func(NewExecutorsPhaseParams) (*ExecutorsPhase, error) {
	return func(NewExecutorsPhaseParams) (*ExecutorsPhase, error) {
		return &ExecutorsPhase{}, nil
	}
}

// Observe reports the executor Workspaces and bridge Pods from the
// cache. Before the run starts it resolves the executor bindings; after, it
// reports a bridge Pod that ended, which Running turns into a failure.
func (p *ExecutorsPhase) Observe(state *pass) (reconcilex.Observation, error) {
	switch {
	case state.ended():
		return state.recorded(workspacesv1alpha1.ActorConditionExecutorsReady), nil
	case state.started():
		return state.observeStartedExecutors(), nil
	}

	obs := state.observeExecutorsBeforeStart()
	state.executorsReady = obs.IsHealthy()

	return obs, nil
}

func (s *pass) observeStartedExecutors() reconcilex.Observation {
	actor := s.Object()

	for _, binding := range actor.Spec.Executors {
		if binding.Endpoint == nil {
			continue
		}

		name := needyobj.ActorBridgePodName(actor, binding.Name)
		pod := s.bridgePods[binding.Name]

		switch {
		case pod == nil:
			s.executorFailure = "Executor " + binding.Name + " bridge Pod " + name + " terminated unexpectedly (Pod not found)"
		case !metav1.IsControlledBy(pod, actor):
			s.executorFailure = fmt.Sprintf("Executor %s bridge Pod %s is not owned by Actor %s", binding.Name, name, actor.Name)
		case pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded:
			s.executorFailure = fmt.Sprintf("Executor %s bridge Pod %s terminated unexpectedly (%s)", binding.Name, name, pod.Status.Phase)
		default:
			continue
		}

		return reconcilex.Unhealthy(workspacesv1alpha1.ActorReasonExecutorNotReady, "%s", s.executorFailure)
	}

	return reconcilex.Healthy(workspacesv1alpha1.ActorReasonExecutorsReady, messageExecutorsReady)
}

// observeExecutorsBeforeStart resolves every binding to a Workspace runner or
// a bridge Pod endpoint. It reports the first wait, unless a binding can
// never become ready.
func (s *pass) observeExecutorsBeforeStart() reconcilex.Observation {
	actor := s.Object()
	bindings := make(map[string]needy.ExecutorBinding, len(actor.Spec.Executors))

	var wait reconcilex.Observation

	waitFor := func(reason, format string, args ...any) {
		if wait.IsZero() {
			wait = reconcilex.Unhealthy(reason, format, args...)
		}
	}

	for _, binding := range actor.Spec.Executors {
		switch {
		case (binding.WorkspaceRef == nil) == (binding.Endpoint == nil):
			return s.fail(workspacesv1alpha1.ActorReasonInvalidProfile, "Executor %s must set exactly one of workspaceRef and endpoint", binding.Name)

		case binding.WorkspaceRef != nil:
			workspace := s.workspaces[binding.WorkspaceRef.Name]

			switch {
			case workspace == nil:
				waitFor(workspacesv1alpha1.ActorReasonExecutorNotReady, "Workspace %s of executor %s does not exist", binding.WorkspaceRef.Name, binding.Name)
			case workspace.Spec.Needy == nil || workspace.Spec.Needy.Executor == nil:
				waitFor(workspacesv1alpha1.ActorReasonExecutorNotReady, "Workspace %s of executor %s does not set spec.needy.executor", workspace.Name, binding.Name)
			case !isWorkspaceServing(workspace):
				waitFor(workspacesv1alpha1.ActorReasonWaitingForExecutor, "Waiting for Workspace %s to wake and become Ready", workspace.Name)
			default:
				bindings[binding.Name] = needy.ExecutorBinding{Runner: needyobj.WorkspaceRunnerName(workspace.Name)}
			}

		case binding.Endpoint != nil:
			name := needyobj.ActorBridgePodName(actor, binding.Name)
			pod := s.bridgePods[binding.Name]

			switch {
			case pod == nil:
				waitFor(workspacesv1alpha1.ActorReasonExecutorNotReady, "Waiting for bridge Pod %s of executor %s to be ready", name, binding.Name)
			case !metav1.IsControlledBy(pod, actor):
				return s.fail(workspacesv1alpha1.ActorReasonExecutorNotReady, "bridge Pod %s is not controlled by Actor %s", name, actor.Name)
			case pod.DeletionTimestamp != nil:
				waitFor(workspacesv1alpha1.ActorReasonExecutorNotReady, "Waiting for terminating bridge Pod %s of executor %s to finish deleting", name, binding.Name)
			case pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded:
				return s.fail(workspacesv1alpha1.ActorReasonExecutorNotReady, "Bridge Pod %s of executor %s ended before the run started", name, binding.Name)
			case !isBridgePodRunning(pod):
				waitFor(workspacesv1alpha1.ActorReasonExecutorNotReady, "Waiting for bridge Pod %s of executor %s to be running", name, binding.Name)
			default:
				bindings[binding.Name] = needy.ExecutorBinding{
					Endpoint: needy.BridgeDialEndpoint(pod.Status.PodIP, needyobj.ActorBridgePort(binding.Endpoint)),
				}
			}
		}
	}

	if !wait.IsZero() {
		return wait
	}

	s.executors = bindings

	return reconcilex.Healthy(workspacesv1alpha1.ActorReasonExecutorsReady, messageExecutorsReady)
}

// Act admits the Actor to its executor Workspaces, creates its
// bridge Pods, and, once every executor looks ready, asks the daemon whether
// the executors are connected. It acts only before the run starts.
func (p *ExecutorsPhase) Act(state *pass) (reconcilex.Observation, error) {
	if !state.preparing() {
		return reconcilex.Observation{}, nil
	}

	refusal, err := state.admitExecutors(false)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if refusal != "" {
		return state.fail(workspacesv1alpha1.ActorReasonExecutorNotReady, "%s", refusal), nil
	}

	err = state.createBridgePods()
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if !state.executorsReady {
		return reconcilex.Observation{}, nil
	}

	return state.checkExecutorConnections()
}

func (s *pass) createBridgePods() error {
	actor := s.Object()

	for _, binding := range actor.Spec.Executors {
		if binding.Endpoint == nil || s.bridgePods[binding.Name] != nil {
			continue
		}

		desired := needyobj.ActorBridgePod(actor, binding)

		err := s.Create(desired)
		if err != nil {
			if apierrors.IsAlreadyExists(err) {
				// The cache has not seen the Pod yet; its watch event starts
				// the next pass.
				continue
			}

			return err
		}

		logf.FromContext(s).Info("Created needy executor bridge Pod", "pod", desired.Name, "executor", binding.Name)
	}

	return nil
}

// checkExecutorConnections requires the daemon to see each Workspace
// executor connected, rather than trusting the Workspace's readiness or its
// static credential.
func (s *pass) checkExecutorConnections() (reconcilex.Observation, error) {
	daemon, err := s.daemon()
	if err != nil {
		return reconcilex.Observation{}, err
	}

	for _, binding := range s.executors {
		if binding.Runner == "" {
			continue
		}

		connected, err := daemon.IsExecutorRunnerConnected(s, binding.Runner)
		if err != nil {
			return s.daemonError(err)
		}

		if !connected {
			// NOTICE: executor connections are a daemon state rc cannot watch.
			s.RequeueAt(s.Now().Add(runPoll))

			return reconcilex.Unhealthy(workspacesv1alpha1.ActorReasonExecutorWarming, "Waiting for the Workspace executor to connect to needy"), nil
		}
	}

	return reconcilex.Observation{}, nil
}

// isWorkspaceServing reports whether an executor Workspace is awake and Ready
// for its current generation.
func isWorkspaceServing(workspace *workspacesv1alpha1.Workspace) bool {
	ready := meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)

	return workspace.Spec.DesiredState != workspacesv1alpha1.WorkspaceDesiredStateSuspended &&
		ready != nil &&
		ready.Status == metav1.ConditionTrue &&
		ready.ObservedGeneration == workspace.Generation
}

func isBridgePodRunning(pod *corev1.Pod) bool {
	if pod.Status.Phase != corev1.PodRunning || pod.Status.PodIP == "" {
		return false
	}

	for _, status := range pod.Status.ContainerStatuses {
		if status.Name == needyobj.ActorBridgeContainer && status.State.Running != nil {
			return true
		}
	}

	return false
}

// Blocked reports the reason of the need that blocks the phase; see
// pass.blocked.
func (p *ExecutorsPhase) Blocked(state *pass, need metav1.Condition) reconcilex.Observation {
	return state.blocked(workspacesv1alpha1.ActorConditionExecutorsReady, need)
}
