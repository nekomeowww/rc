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

	logf "sigs.k8s.io/controller-runtime/pkg/log"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/holders"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// worktreePass is the pass of both the phases and Finalize.
type worktreePass = reconcilex.Pass[*repositoriesv1alpha1.Worktree]

// sweepHolders removes holders whose owner is gone, only while no Pod uses
// the child volume. Owners release their own holders; this covers owners
// that were force-deleted. It runs before deletion too, so a holder whose
// owner is gone cannot keep the finalizer forever. A holder kept for a
// running Pod is swept again when that Pod changes.
func sweepHolders(req *worktreePass) error {
	worktree := req.Object()

	state, err := worktreeobj.Decode(worktree)
	if err != nil || len(state.Holders) == 0 {
		return err
	}

	// The cache finds candidates, so a Worktree whose owners all exist
	// costs no API call.
	candidate, err := holders.AnyOwnerGone(req, req.Kube().Client(), worktree.Namespace, state)
	if err != nil || !candidate {
		return err
	}

	// NOTICE: removing a holder lets another writer in, so both the owner's
	// absence and the stopped Pods are confirmed outside the cache.
	consumers, err := volumeclaim.ActivePodsUsingClaim(req, req.Kube().LiveReader(), worktree.Namespace, worktree.Status.VolumeClaimName)
	if err != nil || len(consumers) > 0 {
		return err
	}

	removed := make([]holdset.Holder, 0, len(state.Holders))

	for _, holder := range state.Holders {
		gone, err := holders.OwnerGone(req, req.Kube().LiveReader(), worktree.Namespace, holder)
		if err != nil {
			return err
		}

		if gone {
			removed = append(removed, holder)
		}
	}

	if len(removed) == 0 {
		return nil
	}

	for _, holder := range removed {
		state.Remove(holder.Key())
	}

	err = writeHolds(req, state)
	if err != nil {
		return fmt.Errorf("sweep Worktree holders: %w", err)
	}

	for _, holder := range removed {
		logf.FromContext(req).Info("Removed stale Worktree holder", "worktree", worktree.Name, "holder", holder.Kind+"/"+holder.Name, "mode", holder.Mode)
	}

	return nil
}

// writeHolds writes state as the Worktree's hold set. The optimistic lock of
// the object patch makes it a compare-and-swap against the admissions that
// write the same annotation, as holdset.Update does.
func writeHolds(req *worktreePass, state holdset.State) error {
	next := req.Object().DeepCopy()

	err := worktreeobj.EncodeHolds(next, state)
	if err != nil {
		return err
	}

	return req.PatchObject(func(worktree *repositoriesv1alpha1.Worktree) {
		worktree.SetAnnotations(next.GetAnnotations())
	})
}
