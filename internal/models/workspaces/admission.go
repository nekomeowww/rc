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

// Package workspaces provides stateless Kubernetes admission fencing and
// Actor executor-lease coordination on Workspace objects.
package workspaces

import (
	"context"
	"errors"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

var (
	// ErrAdmissionClosed means the Workspace is deleting or no longer admits new
	// executions.
	ErrAdmissionClosed = errors.New("workspace execution admission is closed")
	// ErrAdmissionOwnerChanged prevents an old execution from targeting a
	// replacement Workspace that happens to reuse its owner's name.
	ErrAdmissionOwnerChanged = errors.New("workspace execution owner has changed")
)

// CheckAdmission rejects a deleting or fenced Workspace before a client creates
// resources. This is early feedback only; every controller Runtime.Start must
// also call AdmitExecution.
func CheckAdmission(workspace *workspacesv1alpha1.Workspace) error {
	if !workspace.DeletionTimestamp.IsZero() || workspace.Status.ExecutionAdmissionClosed {
		return fmt.Errorf("%w: %s/%s", ErrAdmissionClosed, workspace.Namespace, workspace.Name)
	}

	return nil
}

// AdmitExecution is the command's linearization point: an uncached read of
// the Workspace that rejects a deleting, fenced, or replaced owner. It writes
// nothing, so the Workspace controller stays the only writer of Workspace
// status (ADR 0017). No caller may start the runtime when admission returns
// an error.
//
// NOTICE: a read is enough. process is persisted and not terminal before
// this read, and retention persists the closed fence before its uncached scan
// of active executions. If the fence closes before this read, the read
// rejects the execution; if it closes after, the scan sees the execution and
// the Workspace is not deleted. An uncached Get without a resourceVersion is
// served as a consistent read.
// Reference: https://kubernetes.io/docs/reference/using-api/api-concepts/#semantics-for-get-and-list
// (retrieved 2026-12-24; the page has no versioned permalink).
func AdmitExecution(
	ctx context.Context, live client.Reader,
	expected *workspacesv1alpha1.Workspace,
	process *workspacesv1alpha1.WorkspaceExec,
) error {
	current := new(workspacesv1alpha1.Workspace)

	err := live.Get(ctx, client.ObjectKeyFromObject(expected), current)
	if err != nil {
		return fmt.Errorf("get Workspace for execution admission: %w", err)
	}

	if current.UID != expected.UID {
		return ErrAdmissionOwnerChanged
	}

	owner := metav1.GetControllerOf(process)
	if owner != nil && (owner.UID != current.UID || owner.Kind != "Workspace" || owner.Name != current.Name || owner.APIVersion != workspacesv1alpha1.SchemeGroupVersion.String()) {
		return ErrAdmissionOwnerChanged
	}

	return CheckAdmission(current)
}

// CloseAdmission prevents further admission before the final active-execution
// scan. The caller keeps the returned resourceVersion through DELETE;
// refreshing it after that scan would lose protection against a concurrent
// reopening.
func CloseAdmission(ctx context.Context, kube client.Client, live client.Reader, workspace *workspacesv1alpha1.Workspace) error {
	if !workspace.Status.ExecutionAdmissionClosed {
		before := workspace.DeepCopy()

		workspace.Status.ExecutionAdmissionClosed = true

		err := kube.Status().Patch(ctx, workspace, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
		if err != nil {
			return fmt.Errorf("close Workspace execution admission: %w", err)
		}
	}

	return ConfirmAdmissionClosed(ctx, live, workspace)
}

// ConfirmAdmissionClosed checks through the live APIReader that the closed
// execution admission fence of workspace is persisted at its
// resourceVersion.
func ConfirmAdmissionClosed(ctx context.Context, live client.Reader, workspace *workspacesv1alpha1.Workspace) error {
	// An older CRD can prune this field. Confirm using a fresh object so response
	// decoding cannot leave an unpersisted value from the request in memory.
	// Do not replace the closed snapshot or its DELETE precondition with this read.
	confirmed := new(workspacesv1alpha1.Workspace)

	err := live.Get(ctx, client.ObjectKeyFromObject(workspace), confirmed)
	if err != nil {
		return fmt.Errorf("confirm Workspace execution admission fence: %w", err)
	}

	if !confirmed.Status.ExecutionAdmissionClosed || confirmed.UID != workspace.UID || confirmed.ResourceVersion != workspace.ResourceVersion {
		return errors.New("workspace execution fence was not persisted or changed before confirmation; verify the installed CRD")
	}

	return nil
}

// ReopenAdmission cancels an unsuccessful deletion or recovers a persisted
// fence after controller restart. A successful DELETE leaves deletionTimestamp
// set, so it cannot reopen. Reopening itself changes resourceVersion,
// invalidating any concurrent DELETE prepared under the old closed state.
func ReopenAdmission(ctx context.Context, kube client.Client, live client.Reader, expected *workspacesv1alpha1.Workspace) error {
	current := new(workspacesv1alpha1.Workspace)

	err := live.Get(ctx, client.ObjectKeyFromObject(expected), current)
	if err != nil {
		return client.IgnoreNotFound(err)
	}

	if current.UID != expected.UID || !current.DeletionTimestamp.IsZero() || !current.Status.ExecutionAdmissionClosed {
		return nil
	}

	before := current.DeepCopy()

	current.Status.ExecutionAdmissionClosed = false

	err = kube.Status().Patch(ctx, current, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	if err != nil {
		return fmt.Errorf("reopen Workspace execution admission: %w", err)
	}

	return nil
}
