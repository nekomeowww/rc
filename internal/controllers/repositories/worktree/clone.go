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

package worktreectrl

import (
	"fmt"

	coordinationv1 "k8s.io/api/coordination/v1"
	storagev1 "k8s.io/api/storage/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
)

// cloneGate admits a Worktree clone against its source Repository.
func cloneGate(req *worktreePass) volumeaccess.Gate {
	return volumeaccess.Gate{Client: req.Kube().Client(), Reader: req.Kube().LiveReader()}
}

// releaseClone drops the Worktree's clone reservation on its Repository. It
// reads the Repository and its access Lease from the cache, so it costs no
// API call when nothing is reserved. A reservation that the cache does not
// show yet changes the Lease, and the Lease watch runs this again.
func releaseClone(req *worktreePass) error {
	worktree := req.Object()

	repository, err := req.Get[repositoriesv1alpha1.Repository](client.ObjectKey{Namespace: worktree.Namespace, Name: worktree.Spec.RepositoryRef.Name})
	if err != nil || repository == nil {
		return err
	}

	lease, err := req.Get[coordinationv1.Lease](volumeaccess.LeaseKey(repository))
	if err != nil {
		return err
	}

	key := repoobj.CloneHolder(worktree).Key()
	if !volumeaccess.Holds(lease, key) {
		return nil
	}

	err = cloneGate(req).Release(req, repository, key)
	if err != nil {
		return fmt.Errorf("release Worktree clone reservation: %w", err)
	}

	return nil
}

// allowsVolumeExpansion reports whether the StorageClass name sets
// allowVolumeExpansion. A missing class does not allow it.
func allowsVolumeExpansion(req *worktreePass, name string) (bool, error) {
	// NOTICE: read right before the child volume is created, which fixes
	// its size for good. StorageClasses are not cached.
	class, err := req.GetLive[storagev1.StorageClass](client.ObjectKey{Name: name})
	if err != nil {
		return false, err
	}

	return class != nil && class.AllowVolumeExpansion != nil && *class.AllowVolumeExpansion, nil
}
