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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// finalize stops a running command before its WorkspaceExec goes away, and
// keeps the completion time on the target as its idle clock.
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

	err = syncTargetIdleClock(pass, pass.Kube().Client(), owner, process.Status.CompletedAt)
	if err != nil {
		return false, err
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

	pod, err := pass.Get[corev1.Pod](originalPodKey(process))
	if err != nil {
		return false, fmt.Errorf("get original runtime Pod: %w", err)
	}

	if checkOriginalPod(process, pod) != nil {
		return finish(workspacesv1alpha1.WorkspaceExecPhaseLost, nil)
	}

	platform, err := rcplatform.FromPod(pod)
	if err != nil {
		return false, fmt.Errorf("resolve original process runtime platform: %w", err)
	}

	state, err := r.Runtime.Stop(pass, platform.ProcessTarget(process.Namespace, pod.Name, workspaceobj.RuntimeContainerName), process.Name)
	if errors.Is(err, processruntime.ErrNotFound) {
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

// syncTargetIdleClock monotonically advances target's LastExecutionCompletedAt
// so removing expired WorkspaceExec history does not reset target idleness.
//
// NOTICE: this writes the status of another object, the Workspace or
// WorkspaceEnvironment, because the WorkspaceExec that knows the completion
// time is about to disappear. The patch carries an optimistic lock, so a
// concurrent status write of the owning controller wins and this pass
// retries.
func syncTargetIdleClock(ctx context.Context, kube client.Client, target client.Object, completedAt *metav1.Time) error {
	if completedAt == nil || target == nil || !target.GetDeletionTimestamp().IsZero() {
		return nil
	}

	before, ok := target.DeepCopyObject().(client.Object)
	if !ok {
		return fmt.Errorf("deep copy %T for idle clock", target)
	}

	var last **metav1.Time

	switch typed := target.(type) {
	case *workspacesv1alpha1.Workspace:
		last = &typed.Status.LastExecutionCompletedAt
	case *workspacesv1alpha1.WorkspaceEnvironment:
		last = &typed.Status.LastExecutionCompletedAt
	default:
		return nil
	}

	if *last != nil && !completedAt.After((*last).Time) {
		return nil
	}

	*last = completedAt.DeepCopy()

	err := kube.Status().Patch(ctx, target, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	if err != nil {
		return fmt.Errorf("update target idle clock: %w", err)
	}

	return nil
}
