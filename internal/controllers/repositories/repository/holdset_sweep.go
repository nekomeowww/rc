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

package repositoryctrl

import (
	"fmt"

	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/nekomeowww/rc/internal/controllers/repositories/holders"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// sweepHolders removes reservations whose owner is gone, only while no Pod
// uses the parent volume and no pending clone reads it. Owners release their
// own reservations; this covers owners that were force-deleted.
func sweepHolders(req *pass) (reconcilex.Observation, error) {
	repository := req.Object()

	// The cache finds candidates, so a Repository whose owners all exist
	// costs no API call.
	candidate, err := holders.AnyOwnerGone(req, req.cachedReader(), repository.Namespace, req.reservations())
	if err != nil || !candidate {
		return reconcilex.Observation{}, err
	}

	gate := req.gate()
	stopped, checked := false, false

	// NOTICE: removing a reservation lets another writer in, so both the
	// owner's absence and the stopped consumers are confirmed outside the
	// cache.
	removed, err := holdset.Sweep(req, gate.Store(repository), func(holder holdset.Holder) (bool, error) {
		gone, err := holders.OwnerGone(req, req.Kube().LiveReader(), repository.Namespace, holder)
		if err != nil || !gone {
			return false, err
		}

		if !checked {
			stopped, err = gate.ConsumersStopped(req, repository)
			if err != nil {
				return false, err
			}

			checked = true
		}

		return stopped, nil
	})
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("sweep Repository holders: %w", err)
	}

	for _, holder := range removed {
		logf.FromContext(req).Info("Removed stale Repository holder", "repository", repository.Name, "holder", holder.Kind+"/"+holder.Name, "mode", holder.Mode)
	}

	return reconcilex.Observation{}, nil
}
