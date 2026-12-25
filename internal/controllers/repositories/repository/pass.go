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
	coordinationv1 "k8s.io/api/coordination/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// pass is the state one pass shares.
type pass struct {
	*reconcilex.Pass[*repositoriesv1alpha1.Repository]

	// persisted is the Repository as read at the start of the pass. The
	// access gate compares it with the API before it admits the bootstrap,
	// and the release phase reads the recorded result from it.
	persisted *repositoriesv1alpha1.Repository
	// lease is the access Lease from the cache, or nil.
	lease  *coordinationv1.Lease
	holder holdset.Holder
}

func newPass(p *reconcilex.Pass[*repositoriesv1alpha1.Repository]) (*pass, error) {
	repository := p.Object()

	lease, err := p.Get[coordinationv1.Lease](volumeaccess.LeaseKey(repository))
	if err != nil {
		return nil, err
	}

	return &pass{
		Pass:      p,
		persisted: repository.DeepCopy(),
		lease:     lease,
		holder:    volumeaccess.Holder(volumeaccess.KindRepository, repository, volumeaccess.Write),
	}, nil
}

func (req *pass) gate() volumeaccess.Gate {
	return volumeaccess.Gate{Client: req.Kube().Client(), Reader: req.Kube().LiveReader()}
}

// reservations returns the hold set of the cached access Lease. An
// unreadable Lease reads as one unknown holder, so nothing treats it as free.
func (req *pass) reservations() holdset.State {
	if req.lease == nil {
		return holdset.State{}
	}

	state, err := volumeaccess.Decode(req.lease)
	if err != nil {
		return holdset.State{Holders: []holdset.Holder{{Kind: "Unknown"}}}
	}

	return state
}

// cachedReader reads from the manager cache.
func (req *pass) cachedReader() client.Reader {
	return req.Kube().Client()
}
