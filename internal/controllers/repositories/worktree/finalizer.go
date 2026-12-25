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

package worktreectrl

import (
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// finalize closes admission, then waits until no holder, Workspace mount,
// Pod, or pending clone still uses the child volume. It reports what it
// waits for in DeletionBlocked. Every wait ends with a watch event: a
// released holder changes the Worktree, and Workspaces, Pods, and the owned
// PVC are watched.
func finalize(req *worktreePass) (bool, error) {
	worktree := req.Object()

	err := sweepHolders(req)
	if err != nil {
		return false, err
	}

	remaining, err := closeAdmission(req)
	if err != nil {
		return false, err
	}

	if wait := holderWait(remaining); wait != nil {
		return block(worktree, wait), nil
	}

	// Spec references are a conservative check, not a lock: the closed
	// fence makes a mount added after it harmless. An explicit PVC DELETE
	// instead waits for admitted and actual consumers only, so a suspended
	// Workspace's desired mount cannot strand an unused PVC in Terminating.
	blockers, err := worktreeobj.ReferenceBlockers(req, req.Kube().Client(), worktree.Namespace, worktree.Name)
	if err != nil {
		return false, err
	}

	if len(blockers) > 0 {
		return block(worktree, &cleanupWait{
			reason:  repositoriesv1alpha1.DeletionBlockedReasonWaitingForMounts,
			message: "Waiting for Workspaces that mount this Worktree: " + strings.Join(blockers, ", "),
		}), nil
	}

	// Cleanup resolves the same identity as provisioning, including a claim
	// created before its name was recorded. Absence at the default name
	// does not prove the selected claim is gone. A claim at that name that
	// this Worktree does not control is not an error here: cleanup goes on,
	// and the live read below leaves such a claim alone.
	claimName, _, err := volumeclaim.Resolve(req, req.Kube().Client(), worktree, volumeclaim.Worktree, 0, worktree.Status.VolumeClaimName)
	if err != nil && !volumeclaim.IsConflict(err) {
		return false, fmt.Errorf("resolve Worktree PersistentVolumeClaim: %w", err)
	}

	wait, err := podsWait(req, req.Kube().Client(), claimName)
	if err != nil {
		return false, err
	}

	if wait != nil {
		return block(worktree, wait), nil
	}

	// NOTICE: removing the finalizer lets garbage collection delete the
	// child volume, so the claim and its Pods are confirmed outside the
	// cache.
	claim, err := req.GetLive[corev1.PersistentVolumeClaim](client.ObjectKey{Namespace: worktree.Namespace, Name: claimName})
	if err != nil {
		return false, err
	}

	owned := claim != nil && metav1.IsControlledBy(claim, worktree)

	// Finish an admitted clone before releasing its source reservation:
	// deleting a pending PVC can leave a CSI CreateVolume operation in
	// flight.
	if owned && claim.DeletionTimestamp.IsZero() && claim.Status.Phase != corev1.ClaimBound {
		return block(worktree, &cleanupWait{
			reason:  repositoriesv1alpha1.DeletionBlockedReasonWaitingForVolume,
			message: "Waiting for PersistentVolumeClaim " + claim.Name + " to finish provisioning",
		}), nil
	}

	wait, err = podsWait(req, req.Kube().LiveReader(), claimName)
	if err != nil {
		return false, err
	}

	if wait != nil {
		return block(worktree, wait), nil
	}

	if owned {
		// Foreground garbage collection has already cancelled a terminating
		// claim, so it cannot bind now. Release the guard, then wait for the
		// claim to go; the source reservation stays until then.
		err := worktreeobj.ReleaseVolumeProtection(req, req.Kube().Client(), claim)
		if apierrors.IsConflict(err) {
			// The claim changed; its update event starts the next pass.
			return false, nil
		}

		if err != nil {
			return false, err
		}

		if !claim.DeletionTimestamp.IsZero() {
			return block(worktree, &cleanupWait{
				reason:  repositoriesv1alpha1.DeletionBlockedReasonWaitingForVolume,
				message: "Waiting for PersistentVolumeClaim " + claim.Name + " to be deleted",
			}), nil
		}
	}

	// Remaining finalizers belong to others; do not leave a stale blocker.
	// Removing it writes status, whose event runs the pass that finishes.
	if meta.RemoveStatusCondition(&worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionDeletionBlocked) {
		return false, nil
	}

	err = releaseClone(req)
	if err != nil {
		return false, err
	}

	return true, nil
}

// block records wait in DeletionBlocked and reports cleanup as not done.
func block(worktree *repositoriesv1alpha1.Worktree, wait *cleanupWait) bool {
	conditions.Set(&worktree.Status.Conditions, worktree.Generation, repositoriesv1alpha1.WorktreeConditionDeletionBlocked, metav1.ConditionTrue, wait.reason, wait.message)

	return false
}
