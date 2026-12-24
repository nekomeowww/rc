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

package repositoryexecctrl

import (
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/oneshot"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// release drops the Repository reservation once the result is recorded and
// the Job's Pods have stopped. The Job and Pod watches wake it while it waits.
func release(req *pass) (reconcilex.Observation, error) {
	if req.record.Terminal() == nil {
		return reconcilex.Observation{}, nil
	}

	_, err := oneshot.ReleaseRepository(req.Pass, req.Object().Spec.RepositoryRef.Name, req.holder, req.Object().Status.JobName)

	return reconcilex.Observation{}, err
}

// finalize stops the Job of a deleted exec and releases the Repository once
// its Pods have stopped.
func finalize(p *reconcilex.Pass[*repositoriesv1alpha1.RepositoryExec]) (bool, error) {
	req := newPass(p, "")

	return oneshot.ReleaseRepository(p, p.Object().Spec.RepositoryRef.Name, req.holder, p.Object().Status.JobName)
}
