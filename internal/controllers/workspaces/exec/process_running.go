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

package execctrl

import (
	"context"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// observeProcessRunning reports the command from status alone. While the
// command waits to start, it repeats why TargetReady is not healthy, so Ready
// names the target.
func observeProcessRunning(pass *execPass) (reconcilex.Observation, error) {
	process := pass.Object()
	phase := process.Status.Phase

	switch {
	case phase.Terminal():
		kept, ok := keptObservation(process.Status.Conditions, ConditionProcessRunning)
		if ok && kept.Reason() == string(phase) {
			return kept, nil
		}

		return reconcilex.Unhealthy(string(phase), "%s", workspaceobj.TerminalProcessMessage(phase)), nil
	case phase == workspacesv1alpha1.WorkspaceExecPhaseRunning:
		return reconcilex.Healthy(reasonProcessRunning, "rc-kube owns the running process"), nil
	case phase == workspacesv1alpha1.WorkspaceExecPhaseStarting:
		return reconcilex.Unhealthy(workspaceobj.ReasonStarting, "rc-kube is starting the command"), nil
	}

	target := meta.FindStatusCondition(process.Status.Conditions, ConditionTargetReady)
	if target != nil && target.ObservedGeneration == pass.Generation() && !execConditions.IsHealthy(*target) {
		return reconcilex.Unhealthy(target.Reason, "%s", target.Message), nil
	}

	return reconcilex.Unhealthy(reasonPending, "Waiting to start the command"), nil
}

// driveProcess moves the command one step: it stops a command that never
// started, ends one whose runtime is lost, starts one whose target is ready,
// and otherwise stops or inspects it through rc-kube.
func (r *WorkspaceExecReconciler) driveProcess(pass *execPass) (reconcilex.Observation, error) {
	process := pass.Object()

	switch {
	case process.Status.Phase.Terminal():
		return reconcilex.Observation{}, nil
	case pass.lost != nil:
		return r.loseRuntime(pass)
	case !isClaimed(process) && desiredState(process) == workspacesv1alpha1.WorkspaceExecDesiredStateStopped:
		return endProcess(pass, workspacesv1alpha1.WorkspaceExecPhaseStopped, "StoppedBeforeStart", "Process was stopped before it started"), nil
	}

	if r.Runtime == nil {
		return reconcilex.Observation{}, errors.New("WorkspaceExec runtime client is not configured")
	}

	switch {
	case needsStart(process):
		if !isClaimed(process) {
			process.Status.Phase = workspacesv1alpha1.WorkspaceExecPhasePending
		}

		if pass.target == nil {
			// The target is not ready. Watches on the Workspace, the
			// WorkspaceEnvironment, and runtime Pods start the next pass.
			return observeProcessRunning(pass)
		}

		return r.startProcess(pass)
	case desiredState(process) == workspacesv1alpha1.WorkspaceExecDesiredStateStopped:
		return r.followProcess(pass, "stop", r.Runtime.Stop)
	default:
		return r.followProcess(pass, "inspect", r.Runtime.Inspect)
	}
}

// loseRuntime ends a WorkspaceExec whose claimed runtime Pod is gone.
func (r *WorkspaceExecReconciler) loseRuntime(pass *execPass) (reconcilex.Observation, error) {
	process := pass.Object()

	// NOTICE: uncached read before an irreversible outcome. Lost is final, so
	// the cache alone must not decide it.
	pod, err := pass.GetLive[corev1.Pod](originalPodKey(process))
	if err != nil {
		return reconcilex.Observation{}, err
	}

	loss := checkOriginalPod(process, pod)
	if loss == nil && pass.targetMoved {
		loss = pass.lost
	}

	if loss == nil {
		// The cache was behind; its Pod event starts the next pass.
		return observeProcessRunning(pass)
	}

	return endProcess(pass, workspacesv1alpha1.WorkspaceExecPhaseLost, loss.reason, loss.message), nil
}

// followProcess calls rc-kube on the claimed runtime Pod and records the
// state it reports.
func (r *WorkspaceExecReconciler) followProcess(
	pass *execPass,
	verb string,
	call func(ctx context.Context, target processruntime.Target, id string) (processruntime.State, error),
) (reconcilex.Observation, error) {
	process := pass.Object()

	platform, err := rcplatform.FromPod(pass.originalPod)
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("resolve original process runtime platform: %w", err)
	}

	target := &Target{
		Platform: platform,
		Runtime:  platform.ProcessTarget(process.Namespace, pass.originalPod.Name, workspaceobj.RuntimeContainerName),
		PodUID:   string(pass.originalPod.UID),
	}

	state, err := call(pass, target.Runtime, process.Name)
	if errors.Is(err, processruntime.ErrNotFound) {
		return endProcess(pass, workspacesv1alpha1.WorkspaceExecPhaseLost, "ProcessMissing", "rc-kube no longer owns the original process"), nil
	}

	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("%s process through rc-kube: %w", verb, err)
	}

	return applyRuntimeState(pass, target, state), nil
}

// applyRuntimeState records what rc-kube reported and, while the command
// runs, asks to inspect it again.
func applyRuntimeState(pass *execPass, target *Target, state processruntime.State) reconcilex.Observation {
	process := pass.Object()
	workspaceobj.ApplyRuntimeState(process, target, state, pass.Now())

	if !process.Status.Phase.Terminal() {
		// NOTICE: rc-kube cannot be watched; see processInspectInterval.
		pass.RequeueAt(pass.Now().Add(processInspectInterval))
	}

	observed, _ := observeProcessRunning(pass)

	return observed
}

// endProcess ends the command in phase, without a known exit code, and
// returns the observation that explains it. An earlier terminal outcome
// stays.
func endProcess(
	pass *execPass,
	phase workspacesv1alpha1.WorkspaceExecPhase,
	reason string,
	message string,
) reconcilex.Observation {
	process := pass.Object()
	if process.Status.Phase.Terminal() {
		observed, _ := observeProcessRunning(pass)
		return observed
	}

	workspaceobj.SetTerminalProcessStatus(process, phase, nil, reason, 0, pass.Now())

	return reconcilex.Unhealthy(string(phase), "%s", message)
}
