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
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/oneshot"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// pass is the state one pass shares.
type pass struct {
	*reconcilex.Pass[*repositoriesv1alpha1.RepositorySync]

	record oneshot.Record
	holder string
	// repository is the referenced Repository from the cache, or nil.
	repository *repositoriesv1alpha1.Repository
	// terminalPersisted reports a terminal result read at the start of the
	// pass, so it is persisted and not only written in memory by this pass.
	terminalPersisted bool
}

func newPass(p *reconcilex.Pass[*repositoriesv1alpha1.RepositorySync]) (*pass, error) {
	request := p.Object()

	repository, err := p.Get[repositoriesv1alpha1.Repository](client.ObjectKey{Namespace: request.Namespace, Name: request.Spec.RepositoryRef.Name})
	if err != nil {
		return nil, err
	}

	record := oneshot.Record{
		JobName:     &request.Status.JobName,
		CompletedAt: &request.Status.CompletedAt,
		Conditions:  &request.Status.Conditions,
	}

	return &pass{
		Pass:              p,
		record:            record,
		holder:            volumeaccess.Holder(volumeaccess.KindRepositorySync, request, volumeaccess.Write).Key(),
		repository:        repository,
		terminalPersisted: record.Terminal() != nil,
	}, nil
}

func (req *pass) ttl() time.Duration {
	if ttl := req.Object().Spec.TTLSecondsAfterFinished; ttl != nil {
		return time.Duration(*ttl) * time.Second
	}

	return DefaultTTL
}
