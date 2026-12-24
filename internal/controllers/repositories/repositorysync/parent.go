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

package repositorysyncctrl

import (
	"fmt"

	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
)

// markParent writes the sync's effect on its Repository's status: SyncRunning
// before the Job starts, and the result after it finishes. It applies only to
// the Repository incarnation and generation the sync recorded. mutate
// reports whether it changed the Repository.
//
// TODO: this is the one status write in the Repository group that a
// controller makes to an object it does not reconcile. Fold it into the
// Repository controller (observe the RepositorySyncs of a Repository through
// repoindex.SyncRepository, and acknowledge the result in a Repository status
// field the sync waits for before it releases) once that field is approved as
// an API change. Until then the write carries an optimistic lock, and the
// Repository controller leaves SyncRunning and SyncFailed alone.
func markParent(req *pass, mutate func(repository *repositoriesv1alpha1.Repository, generation int64) bool) error {
	request := req.Object()
	if req.repository == nil || string(req.repository.UID) != request.Status.RepositoryUID {
		return nil
	}

	key := client.ObjectKeyFromObject(req.repository)

	err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		// NOTICE: this write records that the parent volume is being reset,
		// or how the reset ended, before the Job starts or the reservation is
		// released. It must land, so it reads its base outside the cache.
		current, err := req.GetLive[repositoriesv1alpha1.Repository](key)
		if err != nil || current == nil || current.UID != req.repository.UID {
			return err
		}

		before := current.DeepCopy()
		if !mutate(current, request.Status.RepositoryGeneration) {
			return nil
		}

		return req.Kube().Client().Status().Patch(req, current, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	})
	if err != nil {
		return fmt.Errorf("record sync on Repository %s: %w", key.Name, err)
	}

	return nil
}
