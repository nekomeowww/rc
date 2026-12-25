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
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// pass is the state one pass shares.
type pass struct {
	*reconcilex.Pass[*repositoriesv1alpha1.RepositoryExec]

	record oneshot.Record
	holder string
}

func newPass(p *reconcilex.Pass[*repositoriesv1alpha1.RepositoryExec]) *pass {
	exec := p.Object()

	return &pass{
		Pass: p,
		record: oneshot.Record{
			JobName:     &exec.Status.JobName,
			CompletedAt: &exec.Status.CompletedAt,
			Conditions:  &exec.Status.Conditions,
		},
		holder: volumeaccess.Holder(volumeaccess.KindRepositoryExec, exec, volumeaccess.Write).Key(),
	}
}
