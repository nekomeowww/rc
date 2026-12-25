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
	"k8s.io/apimachinery/pkg/api/equality"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// publishAccess mirrors the cached reservations in status.access. The mirror
// is an output only: admission never compares it.
func publishAccess(req *pass) (reconcilex.Observation, error) {
	state := req.reservations()
	repository := req.Object()

	var access *repositoriesv1alpha1.RepositoryAccessStatus
	if len(state.Holders) > 0 && req.lease != nil {
		access = &repositoriesv1alpha1.RepositoryAccessStatus{
			Mode:    string(state.Holders[0].Mode),
			Holders: repoobj.UsageReferences(state.Holders),
		}
	}

	if !equality.Semantic.DeepEqual(access, repository.Status.Access) {
		repository.Status.Access = access
	}

	return reconcilex.Observation{}, nil
}
