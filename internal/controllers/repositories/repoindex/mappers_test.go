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

package repoindex_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repoindex"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
)

const (
	namespace = "test"
	repoName  = "repo"
	repoClaim = "repo-claim"
)

func indexedClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	builder := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...)
	indexer := &builderIndexer{builder: builder}
	require.NoError(t, repoindex.Register(t.Context(), indexer))

	return builder.Build()
}

// builderIndexer registers indexes on a fake client builder.
type builderIndexer struct {
	builder *fake.ClientBuilder
}

func (b *builderIndexer) IndexField(_ context.Context, obj client.Object, field string, extract client.IndexerFunc) error {
	b.builder.WithIndex(obj, field, extract)
	return nil
}

func request(name string) reconcile.Request {
	return reconcile.Request{Namespace: namespace, Name: name}
}

func TestMappers(t *testing.T) {
	t.Parallel()

	repository := &repositoriesv1alpha1.Repository{Name: repoName, Namespace: namespace, UID: "repo-uid", Status: repositoriesv1alpha1.RepositoryStatus{VolumeClaimName: repoClaim}}
	sync := &repositoriesv1alpha1.RepositorySync{Name: "sync", Namespace: namespace, Spec: repositoriesv1alpha1.RepositorySyncSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repoName}}, Status: repositoriesv1alpha1.RepositorySyncStatus{JobName: "sync-job"}}
	other := &repositoriesv1alpha1.RepositorySync{Name: "other", Namespace: namespace, Spec: repositoriesv1alpha1.RepositorySyncSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: "elsewhere"}}}
	worktree := &repositoriesv1alpha1.Worktree{Name: "child", Namespace: namespace, Spec: repositoriesv1alpha1.WorktreeSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repoName}}, Status: repositoriesv1alpha1.WorktreeStatus{VolumeClaimName: "child-claim"}}
	kube := indexedClient(t, repository, sync, other, worktree)

	t.Run("maps a Repository to the syncs that reference it", func(t *testing.T) {
		t.Parallel()

		got := repoindex.ForRepository(kube, repoindex.RepositorySyncs)(t.Context(), repository)
		assert.Equal(t, []reconcile.Request{request("sync")}, got)
	})

	t.Run("maps an access Lease to the dependents of its owning Repository", func(t *testing.T) {
		t.Parallel()

		lease := &coordinationv1.Lease{Name: "rc-repository-x", Namespace: namespace, OwnerReferences: []metav1.OwnerReference{{APIVersion: repositoriesv1alpha1.GroupVersion.String(), Kind: "Repository", Name: repoName, UID: "repo-uid"}}}
		assert.Equal(t, []reconcile.Request{request("child")}, repoindex.ForAccessLease(kube, repoindex.CloningWorktrees)(t.Context(), lease))
		assert.Equal(t, []reconcile.Request{request(repoName)}, repoindex.ForAccessLease(kube, repoindex.Repositories)(t.Context(), lease))
	})

	t.Run("maps a Pod that mounts the parent volume to the Repository dependents", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{Name: "consumer", Namespace: namespace, Spec: corev1.PodSpec{Volumes: []corev1.Volume{{Name: "v", PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: repoClaim}}}}}
		assert.Equal(t, []reconcile.Request{request("sync")}, repoindex.ForPod(kube, repoindex.RepositorySyncs)(t.Context(), pod))
		assert.Equal(t, []reconcile.Request{request(repoName)}, repoindex.ForPod(kube, repoindex.Repositories)(t.Context(), pod))
	})

	t.Run("maps a Job of any owner to the object whose bootstrap Job name it holds", func(t *testing.T) {
		t.Parallel()

		worktreeJob := &batchv1.Job{Name: repoobj.WorktreeBootstrapJobName(worktree), Namespace: namespace}
		worktreeList := func() client.ObjectList { return new(repositoriesv1alpha1.WorktreeList) }
		assert.Equal(t, []reconcile.Request{request("child")}, repoindex.ForBootstrapJob(kube, worktreeList)(t.Context(), worktreeJob))

		repositoryJob := &batchv1.Job{Name: repoobj.RepositoryBootstrapJobName(repository), Namespace: namespace}
		repositoryList := func() client.ObjectList { return new(repositoriesv1alpha1.RepositoryList) }
		assert.Equal(t, []reconcile.Request{request(repoName)}, repoindex.ForBootstrapJob(kube, repositoryList)(t.Context(), repositoryJob))
	})

	t.Run("maps a Pod to the Worktrees whose volume it mounts", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{Name: "consumer", Namespace: namespace, Spec: corev1.PodSpec{Volumes: []corev1.Volume{{Name: "v", PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "child-claim"}}}}}
		assert.Equal(t, []reconcile.Request{request("child")}, repoindex.WorktreesUsingPod(kube)(t.Context(), pod))
	})

	t.Run("maps a clone claim to the dependents of its source Repository", func(t *testing.T) {
		t.Parallel()

		claim := &corev1.PersistentVolumeClaim{Name: "clone", Namespace: namespace, Spec: corev1.PersistentVolumeClaimSpec{DataSource: &corev1.TypedLocalObjectReference{Kind: "PersistentVolumeClaim", Name: repoClaim}}}
		assert.Equal(t, []reconcile.Request{request("sync")}, repoindex.ForClaim(kube, repoindex.RepositorySyncs)(t.Context(), claim))
	})

	t.Run("maps a Job Pod to the request that recorded the Job", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{Name: "sync-job-abc", Namespace: namespace, Labels: map[string]string{batchv1.JobNameLabel: "sync-job"}}
		got := repoindex.ForJobPod(kube, func() client.ObjectList { return new(repositoriesv1alpha1.RepositorySyncList) })(t.Context(), pod)
		assert.Equal(t, []reconcile.Request{request("sync")}, got)
	})
}

func TestRegister(t *testing.T) {
	t.Parallel()

	t.Run("registers each index once per indexer", func(t *testing.T) {
		t.Parallel()

		indexer := &countingIndexer{}
		require.NoError(t, repoindex.Register(t.Context(), indexer))
		require.NoError(t, repoindex.Register(t.Context(), indexer))
		assert.Equal(t, 13, indexer.calls)
	})
}

func TestVolumeAttachmentMappers(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, storagev1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

	parentPV := "pv-parent"
	childPV := "pv-child"
	wtName := "wt-a"
	repo := &repositoriesv1alpha1.Repository{
		Namespace: namespace, Name: repoName,
		Status: repositoriesv1alpha1.RepositoryStatus{VolumeClaimName: "repo-a-pvc"},
	}
	parentClaim := &corev1.PersistentVolumeClaim{
		Namespace: namespace, Name: "repo-a-pvc",
		Spec: corev1.PersistentVolumeClaimSpec{VolumeName: parentPV},
	}
	wt := &repositoriesv1alpha1.Worktree{
		Namespace: namespace, Name: wtName,
		Spec:   repositoriesv1alpha1.WorktreeSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repoName}},
		Status: repositoriesv1alpha1.WorktreeStatus{VolumeClaimName: "worktree-wt-a"},
	}
	childClaim := &corev1.PersistentVolumeClaim{
		Namespace: namespace, Name: "worktree-wt-a",
		Spec: corev1.PersistentVolumeClaimSpec{VolumeName: childPV},
	}
	wtExec := &repositoriesv1alpha1.WorktreeExec{
		Namespace: namespace, Name: "wtexec-a",
		Spec: repositoriesv1alpha1.WorktreeExecSpec{WorktreeRef: repositoriesv1alpha1.WorktreeReference{Name: wtName}},
	}

	builder := fake.NewClientBuilder().WithScheme(scheme).WithObjects(repo, parentClaim, wt, childClaim, wtExec)
	builder = builder.WithIndex(&corev1.PersistentVolumeClaim{}, repoindex.ClaimVolumeNameField, func(o client.Object) []string {
		return repoindex.ClaimVolumeName.Extract(o.(*corev1.PersistentVolumeClaim))
	})
	builder = builder.WithIndex(&repositoriesv1alpha1.Repository{}, repoindex.VolumeClaimField, func(o client.Object) []string {
		return repoindex.RepositoryVolumeClaim.Extract(o.(*repositoriesv1alpha1.Repository))
	})
	builder = builder.WithIndex(&repositoriesv1alpha1.Worktree{}, repoindex.RepositoryRefField, func(o client.Object) []string {
		return repoindex.WorktreeRepository.Extract(o.(*repositoriesv1alpha1.Worktree))
	})
	builder = builder.WithIndex(&repositoriesv1alpha1.Worktree{}, repoindex.VolumeClaimField, func(o client.Object) []string {
		return repoindex.WorktreeVolumeClaim.Extract(o.(*repositoriesv1alpha1.Worktree))
	})
	builder = builder.WithIndex(&repositoriesv1alpha1.WorktreeExec{}, repoindex.WorktreeRefField, func(o client.Object) []string {
		return repoindex.WorktreeExecWorktree.Extract(o.(*repositoriesv1alpha1.WorktreeExec))
	})
	c := builder.Build()

	parentVA := &storagev1.VolumeAttachment{
		Name: "va-parent",
		Spec: storagev1.VolumeAttachmentSpec{Source: storagev1.VolumeAttachmentSource{PersistentVolumeName: &parentPV}},
	}
	childVA := &storagev1.VolumeAttachment{
		Name: "va-child",
		Spec: storagev1.VolumeAttachmentSpec{Source: storagev1.VolumeAttachmentSource{PersistentVolumeName: &childPV}},
	}

	assert.False(t, repoindex.VolumeAttachmentDeleted.Create(event.CreateEvent{Object: parentVA}))
	assert.False(t, repoindex.VolumeAttachmentDeleted.Update(event.UpdateEvent{ObjectOld: parentVA, ObjectNew: parentVA}))
	assert.True(t, repoindex.VolumeAttachmentDeleted.Delete(event.DeleteEvent{Object: parentVA}))

	assert.Equal(t,
		[]reconcile.Request{{Namespace: namespace, Name: repoName}},
		repoindex.ForVolumeAttachment(c, repoindex.Repositories)(t.Context(), parentVA),
	)
	assert.Equal(t,
		[]reconcile.Request{{Namespace: namespace, Name: wtName}},
		repoindex.WorktreesForVolumeAttachment(c)(t.Context(), parentVA),
	)
	assert.Equal(t,
		[]reconcile.Request{{Namespace: namespace, Name: wtName}},
		repoindex.WorktreesForVolumeAttachment(c)(t.Context(), childVA),
	)
	assert.Equal(t,
		[]reconcile.Request{{Namespace: namespace, Name: "wtexec-a"}},
		repoindex.WorktreeExecsForVolumeAttachment(c)(t.Context(), childVA),
	)
}

type countingIndexer struct {
	calls int
}

func (c *countingIndexer) IndexField(context.Context, client.Object, string, client.IndexerFunc) error {
	c.calls++
	return nil
}
