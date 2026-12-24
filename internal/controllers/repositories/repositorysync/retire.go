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
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/oneshot"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// retire releases the Repository once the result is recorded and the Job's
// Pods have stopped, then deletes the sync when its retention ends. The
// retention clock starts at completedAt, so it survives manager restarts.
func retire(req *pass) (reconcilex.Observation, error) {
	// NOTICE: retirement may delete the sync, and the deletion changes its
	// resourceVersion, so the status write of this pass would conflict and
	// lose a result this pass recorded. Only a persisted result retires.
	if !req.terminalPersisted {
		return reconcilex.Observation{}, nil
	}

	released, err := oneshot.ReleaseRepository(req.Pass, req.Object().Spec.RepositoryRef.Name, req.holder, req.Object().Status.JobName)
	if err != nil || !released {
		return reconcilex.Observation{}, err
	}

	return reconcilex.Observation{}, oneshot.Expire(req.Pass, req.record, req.ttl())
}

// finalize fails the parent of a sync deleted while it ran, stops its Job,
// and releases the Repository once the Job's Pods have stopped.
func finalize(p *reconcilex.Pass[*repositoriesv1alpha1.RepositorySync]) (bool, error) {
	req, err := newPass(p, "")
	if err != nil {
		return false, err
	}

	request := p.Object()
	if request.Status.JobName != "" && req.record.Terminal() == nil {
		err := markParent(req, func(repository *repositoriesv1alpha1.Repository, generation int64) bool {
			return repoobj.SetStorageReady(repository, generation, metav1.ConditionFalse, ReasonSyncFailed, "Sync request was deleted", "", nil)
		})
		if err != nil {
			return false, err
		}
	}

	return oneshot.ReleaseRepository(p, request.Spec.RepositoryRef.Name, req.holder, request.Status.JobName)
}
