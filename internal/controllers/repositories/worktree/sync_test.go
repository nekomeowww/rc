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
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repositorysyncctrl "github.com/nekomeowww/rc/internal/controllers/repositories/repositorysync"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repotest"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/internal/worktrees"
)

// syncFixture returns a fake client with a ready Repository and a sync
// request for it that has not been accepted yet.
func syncFixture(t *testing.T) (client.Client, *repositoriesv1alpha1.Repository, *repositoriesv1alpha1.RepositorySync) {
	t.Helper()

	repository := &repositoriesv1alpha1.Repository{
		Name: "source", Namespace: "default", UID: "repository", Generation: 1,
		Spec: repositoriesv1alpha1.RepositorySpec{
			Remote:  repositoriesv1alpha1.RepositoryRemoteSpec{URL: "https://example.com/project.git"},
			Ref:     "refs/heads/main",
			Storage: repositoriesv1alpha1.RepositoryStorageSpec{StorageClassName: csiClass, Size: resource.MustParse("1Gi")},
		},
		Status: repositoriesv1alpha1.RepositoryStatus{
			ObservedGeneration: 1,
			VolumeClaimName:    "source",
			Conditions: []metav1.Condition{{
				Type: repositoriesv1alpha1.RepositoryConditionStorageReady, Status: metav1.ConditionTrue, ObservedGeneration: 1,
			}},
		},
	}
	request := &repositoriesv1alpha1.RepositorySync{
		Name: "source-sync", Namespace: "default", UID: "sync", Generation: 1,
		Spec: repositoriesv1alpha1.RepositorySyncSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repository.Name}},
	}

	return repotest.FakeBuilder(t, repository, request).Build(), repository, request
}

func TestExistingWorktreeRemainsReadyDuringSync(t *testing.T) {
	t.Parallel()

	c, repository, request := syncFixture(t)
	worktree := &repositoriesv1alpha1.Worktree{
		Name: "existing", Namespace: repository.Namespace, UID: "worktree", Generation: 1,
		Spec: repositoriesv1alpha1.WorktreeSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repository.Name}},
		Status: repositoriesv1alpha1.WorktreeStatus{
			ObservedGeneration: 1,
			VolumeClaimName:    "existing",
			WorktreePath:       "/repository",
			Conditions: []metav1.Condition{
				{Type: repositoriesv1alpha1.WorktreeConditionCheckoutReady, Status: metav1.ConditionTrue, ObservedGeneration: 1},
				{Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue, ObservedGeneration: 1},
			},
		},
	}
	require.NoError(t, c.Create(t.Context(), worktree))

	claim := repoobj.WorktreeVolumeClaim(worktree, worktree.Status.VolumeClaimName, repository.Name, worktrees.Plan{StorageClassName: csiClass, Size: resource.MustParse("1Gi"), AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany}}, false)
	require.NoError(t, controllerutil.SetControllerReference(worktree, claim, c.Scheme()))
	claim.Status.Phase = corev1.ClaimBound
	require.NoError(t, c.Create(t.Context(), claim))

	syncs, err := repositorysyncctrl.New(repotest.Kube(c), repotest.RunnerImage)
	require.NoError(t, err)
	_, err = syncs.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(request)})
	require.NoError(t, err)

	controller := newReconciler(t, c, c)
	_, err = controller.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)})
	require.NoError(t, err)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(worktree), worktree))
	require.True(t, meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady))
}
