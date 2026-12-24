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

	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
)

// executionsForRuntimePod wakes the active executions bound to a runtime Pod
// by name, so a replaced or ended Pod is noticed.
func (r *WorkspaceExecReconciler) executionsForRuntimePod(ctx context.Context, object client.Object) []reconcile.Request {
	labels := object.GetLabels()
	if labels[workspacesv1alpha1.WorkspaceManagedByLabel] == "" && labels[workspacesv1alpha1.EnvironmentLabel] == "" {
		return nil
	}

	return r.enqueueIndexedExecs(ctx, object.GetNamespace(), workspaceexecs.PodIndex, object.GetName(), func(process workspacesv1alpha1.WorkspaceExec) bool {
		return !process.Status.Phase.Terminal() && process.Status.RuntimePodName == object.GetName()
	})
}

// executionsForWorkspace wakes the executions that wait for a Workspace to
// become ready, and the deleting executions whose completion the Workspace
// has recorded as its idle clock.
func (r *WorkspaceExecReconciler) executionsForWorkspace(ctx context.Context, object client.Object) []reconcile.Request {
	workspace, ok := object.(*workspacesv1alpha1.Workspace)
	if !ok {
		return nil
	}

	ready := workspacePodName(workspace) != "" && meta.IsStatusConditionTrue(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)

	return r.enqueueIndexedExecs(ctx, workspace.Namespace, workspaceexecs.TargetIndex, workspace.Name, func(process workspacesv1alpha1.WorkspaceExec) bool {
		if process.Spec.TargetRef.Kind != workspacesv1alpha1.WorkspaceExecTargetWorkspace || process.Spec.TargetRef.Name != workspace.Name {
			return false
		}

		return (ready && needsStart(&process)) || idleClockRecorded(&process, workspace.Status.LastExecutionCompletedAt)
	})
}

// executionsForEnvironment wakes the executions that wait for a
// WorkspaceEnvironment draft editor, and the deleting executions whose
// completion the Environment has recorded as its idle clock.
func (r *WorkspaceExecReconciler) executionsForEnvironment(ctx context.Context, object client.Object) []reconcile.Request {
	environment, ok := object.(*workspacesv1alpha1.WorkspaceEnvironment)
	if !ok {
		return nil
	}

	ready := environment.Status.EditorPodName != "" && conditions.ReadyAtGeneration(
		environment.Status.Conditions,
		workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady,
		environment.Generation,
		environment.Status.ObservedGeneration,
	)

	return r.enqueueIndexedExecs(ctx, environment.Namespace, workspaceexecs.TargetIndex, environment.Name, func(process workspacesv1alpha1.WorkspaceExec) bool {
		if process.Spec.TargetRef.Kind != workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment || process.Spec.TargetRef.Name != environment.Name {
			return false
		}

		pending := !process.Status.Phase.Terminal() && process.Status.RuntimePodUID == ""

		return (ready && pending) || idleClockRecorded(&process, environment.Status.LastExecutionCompletedAt)
	})
}

// idleClockRecorded reports whether process is deleting and its target's
// idle clock now covers its completion, so its finalizer can finish.
func idleClockRecorded(process *workspacesv1alpha1.WorkspaceExec, recorded *metav1.Time) bool {
	return workspaceexecs.AwaitsIdleClock(process) && workspaceexecs.CompletionRecorded(recorded, process.Status.CompletedAt)
}

func (r *WorkspaceExecReconciler) enqueueIndexedExecs(ctx context.Context, namespace, index, value string, keep func(workspacesv1alpha1.WorkspaceExec) bool) []reconcile.Request {
	processes := new(workspacesv1alpha1.WorkspaceExecList)

	err := r.List(ctx, processes, client.InNamespace(namespace), client.MatchingFields{index: value})
	if err != nil {
		logf.FromContext(ctx).Error(err, "Could not list WorkspaceExecs", "index", index, "value", value)
		return nil
	}

	return lo.FilterMap(processes.Items, func(process workspacesv1alpha1.WorkspaceExec, _ int) (reconcile.Request, bool) {
		if !keep(process) {
			return reconcile.Request{}, false
		}

		return reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&process)}, true
	})
}
