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
// by name, so a replaced or ended Pod is noticed, and the executions that
// still have to start on the target the Pod's labels name. Those have no
// runtimePodName yet, and a target that already reports ready makes no event
// of its own when the cache catches up with its Pod.
func (r *WorkspaceExecReconciler) executionsForRuntimePod(ctx context.Context, object client.Object) []reconcile.Request {
	labels := object.GetLabels()
	workspace := labels[workspacesv1alpha1.WorkspaceManagedByLabel]
	environment := labels[workspacesv1alpha1.EnvironmentLabel]

	if workspace == "" && environment == "" {
		return nil
	}

	requests := r.enqueueIndexedExecs(ctx, object.GetNamespace(), workspaceexecs.PodIndex, object.GetName(), func(process workspacesv1alpha1.WorkspaceExec) bool {
		return !process.Status.Phase.Terminal() && process.Status.RuntimePodName == object.GetName()
	})

	for kind, name := range map[workspacesv1alpha1.WorkspaceExecTargetKind]string{
		workspacesv1alpha1.WorkspaceExecTargetWorkspace:            workspace,
		workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment: environment,
	} {
		if name == "" {
			continue
		}

		requests = append(requests, r.enqueueIndexedExecs(ctx, object.GetNamespace(), workspaceexecs.TargetIndex, name, func(process workspacesv1alpha1.WorkspaceExec) bool {
			return process.Spec.TargetRef.Kind == kind && process.Spec.TargetRef.Name == name && needsStart(&process)
		})...)
	}

	return lo.Uniq(requests)
}

// executionsForWorkspace wakes the executions that wait for a Workspace to
// become ready, and the deleting executions whose completion the Workspace
// has recorded as its idle clock or that the deleting Workspace releases.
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

		return (ready && needsStart(&process)) || releasesFinalizer(&process, workspace, workspace.Status.LastExecutionCompletedAt)
	})
}

// executionsForEnvironment wakes the executions that wait for a
// WorkspaceEnvironment draft editor, and the deleting executions whose
// completion the Environment has recorded as its idle clock or that the
// deleting Environment releases.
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

		return (ready && needsStart(&process)) || releasesFinalizer(&process, environment, environment.Status.LastExecutionCompletedAt)
	})
}

// releasesFinalizer reports whether process is deleting and its finalizer
// can now finish: its target's idle clock covers its completion, or the
// target is being deleted (see finalize).
func releasesFinalizer(process *workspacesv1alpha1.WorkspaceExec, target client.Object, recorded *metav1.Time) bool {
	return workspaceexecs.AwaitsIdleClock(process) &&
		(!target.GetDeletionTimestamp().IsZero() || workspaceexecs.CompletionRecorded(recorded, process.Status.CompletedAt))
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
