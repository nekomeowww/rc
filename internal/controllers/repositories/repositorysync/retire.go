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
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// retire hands a finished Job to Kubernetes retention, waits for the
// Repository controller to release the reservation, then deletes the sync
// when its retention ends. The retention clock starts at completedAt, so it
// survives manager restarts.
func retire(req *pass) (reconcilex.Observation, error) {
	// NOTICE: retirement may delete the sync, and the deletion changes its
	// resourceVersion, so the status write of this pass would conflict and
	// lose a result this pass recorded. Only a persisted result retires.
	if !req.terminalPersisted {
		return reconcilex.Observation{}, nil
	}

	released, err := settle(req)
	if err != nil || !released {
		return reconcilex.Observation{}, err
	}

	return reconcilex.Observation{}, oneshot.Expire(req.Pass, req.record, req.ttl())
}

// finalize stops the Job of a deleted sync and waits for the Repository
// controller to release the reservation. That controller reports a sync
// deleted while it ran as SyncFailed first.
func finalize(p *reconcilex.Pass[*repositoriesv1alpha1.RepositorySync]) (bool, error) {
	req, err := newPass(p)
	if err != nil {
		return false, err
	}

	return settle(req)
}

// settle stops or retains the sync's Job and reports whether the Repository
// no longer holds the sync. The Repository controller releases a sync's
// reservation once its status records the sync's result and the Job and its
// Pods have stopped, and the Lease change wakes the sync.
func settle(req *pass) (bool, error) {
	if jobName := req.Object().Status.JobName; jobName != "" {
		_, err := oneshot.SettleJob(req.Pass, jobName, false)
		if err != nil {
			return false, err
		}
	}

	held, err := oneshot.CheckHeld(req.Pass, req.Object().Spec.RepositoryRef.Name, req.holder)

	return !held, err
}
