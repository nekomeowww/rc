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
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// persistTerminalRuntimePlan records the real exit diagnosis before cleanup.
// No retry history is needed: the Pod and executions are re-observed on restart.
func (r *WorkspaceReconciler) persistTerminalRuntimePlan(ctx context.Context, workspace *workspacesv1alpha1.Workspace, observedGeneration int64, plan *workspaceobj.TerminalRuntimePlan) error {
	current := new(workspacesv1alpha1.Workspace)

	err := r.APIReader.Get(ctx, client.ObjectKeyFromObject(workspace), current)
	if err != nil {
		return fmt.Errorf("get: %w", err)
	}

	if current.UID != workspace.UID {
		return reconcilex.Stop()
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
