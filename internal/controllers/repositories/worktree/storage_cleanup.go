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
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// cleanupWait explains why Worktree cleanup cannot go on yet. Its reason is
// one of the DeletionBlockedReason* API constants.
type cleanupWait struct {
	reason  string
	message string
}

// closeAdmission closes the hold set for good and returns the holders that
// remain. Even with no visible Pod yet, an admitted creator keeps cleanup
// waiting; a mount added to a spec after this point cannot get access.
func closeAdmission(req *worktreePass) ([]holdset.Holder, error) {
	state, err := worktreeobj.Decode(req.Object())
	if err != nil {
		return nil, fmt.Errorf("close Worktree admission: %w", err)
	}

	if state.Closed {
		return state.Holders, nil
	}

	// The optimistic lock makes this a compare-and-swap: an admission that
	// raced the close changes the object, and the next pass sees its holder.
	state.Closed = true

	err = writeHolds(req, state)
	if err != nil {
		return nil, fmt.Errorf("close Worktree admission: %w", err)
	}

	return state.Holders, nil
}

// holderWait reports holders admitted before the fence closed. A writer is
// reported as WaitingForWriter; readers as WaitingForMounts.
func holderWait(remaining []holdset.Holder) *cleanupWait {
	if len(remaining) == 0 {
		return nil
	}

	writers := make([]string, 0)
	readers := make([]string, 0, len(remaining))

	for _, holder := range remaining {
		name := holder.Kind + "/" + holder.Name
		if holder.Mode == worktreeobj.Write {
			writers = append(writers, name)
		} else {
			readers = append(readers, name)
		}
	}

	if len(writers) > 0 {
		return &cleanupWait{reason: repositoriesv1alpha1.DeletionBlockedReasonWaitingForWriter, message: "Waiting for writers to release the Worktree: " + strings.Join(writers, ", ")}
	}

	return &cleanupWait{reason: repositoriesv1alpha1.DeletionBlockedReasonWaitingForMounts, message: "Waiting for admitted Workspace mounts to be released: " + strings.Join(readers, ", ")}
}

// podsWait reports Pods in reader that still use the child volume.
func podsWait(req *worktreePass, reader client.Reader, claimName string) (*cleanupWait, error) {
	consumers, err := volumeclaim.ActivePodsUsingClaim(req, reader, req.Object().Namespace, claimName)
	if err != nil || len(consumers) == 0 {
		return nil, err
	}

	slices.Sort(consumers)

	return &cleanupWait{reason: repositoriesv1alpha1.DeletionBlockedReasonWaitingForPods, message: "Waiting for Pods using the Worktree volume to stop: " + strings.Join(consumers, ", ")}, nil
}

// reconcileStorageDeletion handles a direct PVC DELETE without deleting the
// live Worktree or silently cloning replacement data. The fence stays closed
// after the PVC is gone, and other Kubernetes storage finalizers stay intact.
func reconcileStorageDeletion(req *pass, claimName string) (reconcilex.Observation, error) {
	worktree := req.Object()

	claim, err := req.Get[corev1.PersistentVolumeClaim](client.ObjectKey{Namespace: worktree.Namespace, Name: claimName})
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if !worktreeobj.MountsClosed(worktree) {
		// NOTICE: closing the fence is irreversible, so the missing or
		// terminating child is confirmed outside the cache first.
		live, err := req.GetLive[corev1.PersistentVolumeClaim](client.ObjectKey{Namespace: worktree.Namespace, Name: claimName})
		if err != nil {
			return reconcilex.Observation{}, err
		}

		if live != nil && (!metav1.IsControlledBy(live, worktree) || live.DeletionTimestamp.IsZero()) {
			// The cache is behind; the claim's event wakes the next pass.
			return reconcilex.Observation{}, nil
		}

		claim = live
	}

	remaining, err := closeAdmission(req.Pass)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	wait, err := podsWait(req.Pass, req.cachedReader(), claimName)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if holderWait(remaining) != nil || wait != nil {
		return reconcilex.Unhealthy(reasonVolumeDeleting, "Storage deletion requested; waiting for mounts, writers and Pods to stop"), nil
	}

	if claim == nil {
		if condition := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionVolumeReady); condition != nil && condition.Reason == string(repositoriesv1alpha1.WorktreeReasonVolumeClaimLost) {
			// A clone reservation the cache shows only after VolumeClaimLost
			// was recorded is still released: the Worktree exists, so the
			// Repository's sweep of gone owners never removes it.
			return reconcilex.Observation{}, releaseClone(req.Pass)
		}

		return storageDeleted(req, claimName)
	}

	if !metav1.IsControlledBy(claim, worktree) || claim.DeletionTimestamp.IsZero() {
		return reconcilex.Unhealthy(reasonVolumeDeletionFenced, "Storage admission is permanently closed; inspect the Worktree before replacing it"), nil
	}

	// NOTICE: releasing the volume guard lets Kubernetes delete the data,
	// so the stopped Pods are confirmed outside the cache.
	wait, err = podsWait(req.Pass, req.Kube().LiveReader(), claimName)
	if err != nil || wait != nil {
		return reconcilex.Unhealthy(reasonVolumeDeleting, "Storage deletion requested; waiting for mounts, writers and Pods to stop"), err
	}

	err = worktreeobj.ReleaseVolumeProtection(req, req.Kube().Client(), claim)
	if err != nil && !apierrors.IsConflict(err) {
		return reconcilex.Observation{}, err
	}

	// The claim's deletion event wakes the next pass.
	return reconcilex.Unhealthy(reasonVolumeDeleting, "Storage deletion requested; waiting for PVC cleanup"), nil
}

// storageDeleted records a deleted child volume once it is gone, and frees
// the Repository from a clone that will not finish.
func storageDeleted(req *pass, claimName string) (reconcilex.Observation, error) {
	worktree := req.Object()

	// NOTICE: VolumeClaimLost is final, so the cached absence is confirmed
	// outside the cache first.
	live, err := req.GetLive[corev1.PersistentVolumeClaim](client.ObjectKey{Namespace: worktree.Namespace, Name: claimName})
	if err != nil || live != nil {
		// The cache is behind; the claim's event wakes the next pass.
		return reconcilex.Observation{}, err
	}

	err = releaseClone(req.Pass)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	return reconcilex.Unhealthy(repositoriesv1alpha1.WorktreeReasonVolumeClaimLost, "Child volume %s is gone; this Worktree will not recreate a checkout", claimName), nil
}
