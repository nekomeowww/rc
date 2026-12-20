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

package workspaces

import (
	"context"
	"fmt"

	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/runtimepods"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// recoverRuntime runs before dependency resolution: losing a Worktree
// or Environment must not hide a terminal runtime or block its cleanup.
//
// Call stack:
// Reconcile -> recoverRuntime -> workspaceobj.PlanTerminalRuntime
//
//	-> persistTerminalRuntimePlan -> removeHotMounts -> Delete (UID precondition)
func (r *WorkspaceReconciler) recoverRuntime(ctx *workspaceContext, hotMountImage string) error {
	workspace := ctx.Object()
	observedGeneration := ctx.Generation()
	if workspace.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended {
		return nil
	}

	pod, err := runtimepods.FindOneLiveOf(ctx, workspace)
	if err != nil {
		return fmt.Errorf("get: %w", err)
	}

	if pod == nil || !runtimepods.IsOwnedBy(pod, workspace) || !conditions.IsPodTerminal(pod) {
		return nil
	}

	execs, err := workspaceexecs.FindManyLiveInWorkspace(ctx, workspace)
	if err != nil {
		return fmt.Errorf("list: %w", err)
	}

	bound := workspaceexecs.HasActiveOnPod(execs, pod)

	plan := workspaceobj.PlanTerminalRuntime(pod, bound)

	err = r.persistTerminalRuntimePlan(ctx, workspace, observedGeneration, plan)
	if err != nil {
		return err
	}

	if !plan.Replace {
		return reconcilex.RequeueAfter(workspaceDependencyRequeue)
	}
	// Do not release write reservations until the old runtime AND every helper
	// have disappeared. Failed helpers require their existing node cleanup Pods.
	removed, err := r.removeHotMounts(ctx, workspace, hotMountImage)
	if err != nil {
		return err
	}

	if !removed {
		plan.Message += "; waiting for old Worktree mounts to unmount"

		err = r.persistTerminalRuntimePlan(ctx, workspace, observedGeneration, plan)
		if err != nil {
			return err
		}

		return reconcilex.RequeueAfter(workspaceDependencyRequeue)
	}

	if pod.DeletionTimestamp.IsZero() {
		err = runtimepods.Delete(ctx, pod)
		if err != nil {
			return fmt.Errorf("delete terminal Workspace runtime Pod: %w", err)
		}
	}

	return reconcilex.RequeueAfter(workspaceDependencyRequeue)
}

// persistTerminalRuntimePlan records the real exit diagnosis before cleanup.
// No retry history is needed: the Pod and executions are re-observed on restart.
func (r *WorkspaceReconciler) persistTerminalRuntimePlan(ctx context.Context, workspace *workspacesv1alpha1.Workspace, observedGeneration int64, plan *workspaceobj.TerminalRuntimePlan) error {
	current := new(workspacesv1alpha1.Workspace)

	err := r.Get(ctx, client.ObjectKeyFromObject(workspace), current)
	if err != nil {
		return fmt.Errorf("get: %w", err)
	}

	previous := current.DeepCopy()
	before := captureWorkspaceStatusSnapshot(current)

	generation := observedGeneration
	if generation <= 0 {
		generation = current.Generation
	}

	current.Status.ObservedGeneration = generation
	// Ready carries the stable RuntimeTerminal reason; Degraded tells whether
	// the runtime completed or failed.
	meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
		Type: workspacesv1alpha1.WorkspaceConditionReady, Status: metav1.ConditionFalse,
		ObservedGeneration: generation, Reason: workspacesv1alpha1.WorkspaceReasonRuntimeTerminal, Message: plan.Message,
	})
	meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
		Type: workspacesv1alpha1.WorkspaceConditionDegraded, Status: metav1.ConditionTrue,
		ObservedGeneration: generation, Reason: plan.Reason, Message: plan.Message,
	})

	if apiequality.Semantic.DeepEqual(previous.Status, current.Status) {
		return nil
	}

	err = r.Status().Update(ctx, current)
	if err != nil {
		return fmt.Errorf("update: %w", err)
	}

	r.recordWorkspaceTransition(
		ctx,
		client.ObjectKeyFromObject(workspace),
		before,
		current,
		metav1.ConditionFalse,
		workspacesv1alpha1.WorkspaceReasonRuntimeTerminal,
		generation,
		r.clock().Now(),
	)

	return nil
}
