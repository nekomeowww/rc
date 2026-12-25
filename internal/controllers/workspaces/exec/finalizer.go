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
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// finalize stops a running command before its WorkspaceExec goes away, and
// waits until the target records the completion time as its idle clock.
func (r *WorkspaceExecReconciler) finalize(pass *reconcilex.Pass[*workspacesv1alpha1.WorkspaceExec]) (bool, error) {
	process := pass.Object()

	// NOTICE: uncached read before removing the finalizer, which is
	// irreversible. A target replaced under the same name must not receive
	// this execution's stop or idle clock.
	owner, err := workspaceexecs.ReadTarget(pass, pass.Kube().LiveReader(), process)
	if err != nil {
		return false, err
	}

	if owner != nil && owner.GetDeletionTimestamp().IsZero() && !process.Status.Phase.Terminal() && isClaimed(process) {
		stopped, err := r.stopDeletingProcess(pass, process)
		if err != nil || !stopped {
			return false, err
		}
	}

	// NOTICE: the target controller records the completion as its idle
	// clock (status.lastExecutionCompletedAt) from the executions it
	// observes, deleting ones included, so this WorkspaceExec stays until
	// the clock covers it. Its status write wakes this pass through the
	// target watch. This controller never writes the target's status.
	if owner != nil && owner.GetDeletionTimestamp().IsZero() && !workspaceexecs.CompletionRecorded(recordedIdleClock(owner), process.Status.CompletedAt) {
		return false, nil
	}

	return true, nil
}

// stopDeletingProcess stops the command on its claimed Pod and records the
// outcome in memory. It reports false while rc-kube is still stopping it.
func (r *WorkspaceExecReconciler) stopDeletingProcess(pass *reconcilex.Pass[*workspacesv1alpha1.WorkspaceExec], process *workspacesv1alpha1.WorkspaceExec) (bool, error) {
	if r.Runtime == nil {
		return false, errors.New("WorkspaceExec runtime client is not configured")
	}

	finish := func(phase workspacesv1alpha1.WorkspaceExecPhase, exitCode *int32) (bool, error) {
		workspaceobj.SetTerminalProcessStatus(process, phase, exitCode, "", 0, pass.Now())
		return true, nil
	}

	// NOTICE: uncached read before an irreversible outcome. A cache that has
	// not seen the claimed Pod would finalize the WorkspaceExec without
	// stopping its command, and a stale one would send the stop to a Pod
	// that replaced it under the same name.
	pod, err := pass.GetLive[corev1.Pod](originalPodKey(process))
	if err != nil {
		return false, fmt.Errorf("get original runtime Pod: %w", err)
	}

	if checkOriginalPod(process, pod) != nil {
		return finish(workspacesv1alpha1.WorkspaceExecPhaseLost, nil)
	}

	platform, err := podspec.FromPod(pod)
	if err != nil {
		return false, fmt.Errorf("resolve original process runtime platform: %w", err)
	}

	state, err := r.Runtime.Stop(pass, platform.ProcessTarget(process.Namespace, pod.Name, workspaceobj.RuntimeContainerName), process.Name)
	if errors.Is(err, processwire.ErrNotFound) {
		return finish(workspacesv1alpha1.WorkspaceExecPhaseLost, nil)
	}

	if err != nil {
		return false, fmt.Errorf("stop deleting process through rc-kube: %w", err)
	}

	phase := workspaceobj.RuntimePhase(state.Phase, state.ExitCode)
	if !phase.Terminal() {
		// NOTICE: rc-kube cannot be watched; see processInspectInterval.
		pass.RequeueAt(pass.Now().Add(processInspectInterval))
		return false, nil
	}

	return finish(phase, state.ExitCode)
}

// recordedIdleClock returns the idle clock target recorded, or nil for a
// target kind without one.
func recordedIdleClock(target client.Object) *metav1.Time {
	switch typed := target.(type) {
	case *workspacesv1alpha1.Workspace:
		return typed.Status.LastExecutionCompletedAt
	case *workspacesv1alpha1.WorkspaceEnvironment:
		return typed.Status.LastExecutionCompletedAt
	default:
		return nil
	}
}
