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
	"errors"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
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

// AdmitExecution is the command's linearization point. The execution has
// already been persisted, so a deletion that closes the gate after this CAS
// will see the nonterminal execution in its subsequent uncached list. If
// closure wins first, this update conflicts or CheckAdmission rejects it.
// Retry through normal reconciliation. No caller may start the runtime when
// admission returns an error.
func AdmitExecution(
	session reconcilex.Session,
	expected *workspacesv1alpha1.Workspace,
	process *workspacesv1alpha1.WorkspaceExec,
) error {
	current := new(workspacesv1alpha1.Workspace)

	err := session.Kube().LiveReader().Get(session, client.ObjectKeyFromObject(expected), current)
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

	err = CheckAdmission(current)
	if err != nil {
		return err
	}
	// Keep this conditional Update even though status is unchanged: its
	// resourceVersion check orders admission against fence closure. Successful
	// no-op updates need not increment resourceVersion; the already persisted
	// execution protects the runtime in the post-closure active scan.
	err = session.Kube().Client().Status().Update(session, current)
	if err != nil {
		return fmt.Errorf("admit Workspace execution: %w", err)
	}

	return nil
}

// CloseAdmission prevents further admission before the final active-execution
// scan. The caller keeps the returned resourceVersion through DELETE;
// refreshing it after that scan would lose protection against a concurrent
// reopening.
func CloseAdmission(session reconcilex.Session, workspace *workspacesv1alpha1.Workspace) error {
	if !workspace.Status.ExecutionAdmissionClosed {
		before := workspace.DeepCopy()

		workspace.Status.ExecutionAdmissionClosed = true

		err := session.Kube().Client().Status().Patch(session, workspace, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
		if err != nil {
			return fmt.Errorf("close Workspace execution admission: %w", err)
		}
	}

	return ConfirmAdmissionClosed(session, workspace)
}

// ConfirmAdmissionClosed checks through the live APIReader that the closed
// execution admission fence of workspace is persisted at its
// resourceVersion.
func ConfirmAdmissionClosed(session reconcilex.Session, workspace *workspacesv1alpha1.Workspace) error {
	// An older CRD can prune this field. Confirm using a fresh object so response
	// decoding cannot leave an unpersisted value from the request in memory.
	// Do not replace the closed snapshot or its DELETE precondition with this read.
	confirmed := new(workspacesv1alpha1.Workspace)

	err := session.Kube().LiveReader().Get(session, client.ObjectKeyFromObject(workspace), confirmed)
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
func ReopenAdmission(session reconcilex.Session, expected *workspacesv1alpha1.Workspace) error {
	current := new(workspacesv1alpha1.Workspace)

	err := session.Kube().LiveReader().Get(session, client.ObjectKeyFromObject(expected), current)
	if err != nil {
		return client.IgnoreNotFound(err)
	}

	if current.UID != expected.UID || !current.DeletionTimestamp.IsZero() || !current.Status.ExecutionAdmissionClosed {
		return nil
	}

	before := current.DeepCopy()

	current.Status.ExecutionAdmissionClosed = false

	err = session.Kube().Client().Status().Patch(session, current, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	if err != nil {
		return fmt.Errorf("reopen Workspace execution admission: %w", err)
	}

	return nil
}
