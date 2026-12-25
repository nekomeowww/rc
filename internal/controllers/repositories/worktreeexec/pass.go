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

package worktreeexecctrl

import (
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/oneshot"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// pass is the state one pass shares.
type pass struct {
	*reconcilex.Pass[*repositoriesv1alpha1.WorktreeExec]

	record oneshot.Record
	holder holdset.Holder
	// worktree is the referenced Worktree from the cache, or nil.
	worktree *repositoriesv1alpha1.Worktree
}

func newPass(p *reconcilex.Pass[*repositoriesv1alpha1.WorktreeExec]) (*pass, error) {
	exec := p.Object()

	worktree, err := p.Get[repositoriesv1alpha1.Worktree](client.ObjectKey{Namespace: exec.Namespace, Name: exec.Spec.WorktreeRef.Name})
	if err != nil {
		return nil, err
	}

	return &pass{
		Pass: p,
		record: oneshot.Record{
			JobName:     &exec.Status.JobName,
			CompletedAt: &exec.Status.CompletedAt,
			Conditions:  &exec.Status.Conditions,
		},
		holder:   repoobj.ExecHolder(exec),
		worktree: worktree,
	}, nil
}

func (req *pass) access() worktreeobj.MountAccess {
	return worktreeobj.MountAccess{Client: req.Kube().Client(), Reader: req.Kube().LiveReader()}
}
