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

package worktrees

import (
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

// Holds reports whether the hold set recorded on worktree already holds
// holder in its mode. It reads only the object passed in, so callers can pass
// a Worktree from the informer cache: a holder is removed only by its owner,
// or by the Worktree controller after the owner is gone, so a cached holder
// is never one the owner has lost. An unreadable hold set reports false.
//
// A false result is not a refusal: admit through MountAccess.Admit, which
// reads the Worktree outside the cache, before creating a consumer.
func Holds(worktree *repositoriesv1alpha1.Worktree, holder holdset.Holder) bool {
	state, err := Decode(worktree)
	if err != nil {
		return false
	}

	existing, found := state.Find(holder.Key())

	return found && existing.Mode == holder.Mode
}

// EncodeHolds stores state in worktree's hold set annotation and removes the
// annotations written before the hold set. It changes only the object passed
// in; the caller writes it with an optimistic lock.
func EncodeHolds(worktree *repositoriesv1alpha1.Worktree, state holdset.State) error {
	err := holdset.Encode(worktree, HoldersAnnotation, state)
	if err != nil {
		return err
	}

	delete(worktree.Annotations, legacyMountHoldersAnnotation)
	delete(worktree.Annotations, legacyMountsClosedAnnotation)

	return nil
}
