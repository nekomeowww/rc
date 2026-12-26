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
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repositorysyncctrl "github.com/nekomeowww/rc/internal/controllers/repositories/repositorysync"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repotest"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

func TestVolumeReady(t *testing.T) {
	t.Parallel()

	t.Run("reports a missing Repository and creates nothing", func(t *testing.T) {
		t.Parallel()

		worktree := phaseWorktreeObject()
		kube := repotest.FakeBuilder(t, worktree).Build()
		result := reconcileWorktree(t, newReconciler(t, kube, kube), worktree)

		assert.Zero(t, result)
		current := currentWorktree(t, kube, worktree)
		volume := conditionOf(t, current, repositoriesv1alpha1.WorktreeConditionVolumeReady)
		assert.Equal(t, metav1.ConditionFalse, volume.Status)
		assert.Equal(t, string(repositoriesv1alpha1.WorktreeReasonRepositoryNotFound), volume.Reason)
		assert.Equal(t, string(repositoriesv1alpha1.WorktreeReasonRepositoryNotFound), conditionOf(t, current, repositoriesv1alpha1.WorktreeConditionReady).Reason, "Ready copies the first unhealthy condition")

		claims := new(corev1.PersistentVolumeClaimList)
		require.NoError(t, kube.List(t.Context(), claims))
		assert.Empty(t, claims.Items)
	})

	t.Run("waits without a requeue while the Repository is busy", func(t *testing.T) {
		t.Parallel()

		repository, source := phaseRepository(t)
		worktree := phaseWorktreeObject()
		// Another writer holds the Repository; its release changes the Lease,
		// which the controller watches.
		lease := &coordinationv1.Lease{Name: volumeaccess.LeaseKey(repository).Name, Namespace: phaseNamespace}
		require.NoError(t, holdset.Encode(lease, volumeaccess.StateAnnotation, holdset.State{Holders: []holdset.Holder{{Kind: volumeaccess.KindRepositorySync, Name: "sync", UID: "sync-uid", Mode: volumeaccess.Write}}}))
		kube := repotest.FakeBuilder(t, repository, source, lease, worktree).Build()
		result := reconcileWorktree(t, newReconciler(t, kube, kube), worktree)

		assert.Zero(t, result)
		volume := conditionOf(t, currentWorktree(t, kube, worktree), repositoriesv1alpha1.WorktreeConditionVolumeReady)
		assert.Equal(t, metav1.ConditionUnknown, volume.Status)
		assert.Equal(t, reasonRepositoryNotReady, volume.Reason)
	})

	t.Run("clones the Repository once and reports Provisioning", func(t *testing.T) {
		t.Parallel()

		repository, source := phaseRepository(t)
		worktree := phaseWorktreeObject()
		kube := repotest.FakeBuilder(t, repository, source, worktree).Build()
		r := newReconciler(t, kube, kube)
		reconcileWorktree(t, r, worktree)
		reconcileWorktree(t, r, worktree)

		claims := new(corev1.PersistentVolumeClaimList)
		require.NoError(t, kube.List(t.Context(), claims))

		clones := make([]corev1.PersistentVolumeClaim, 0, 1)
		for _, claim := range claims.Items {
			if metav1.IsControlledBy(&claim, worktree) {
				clones = append(clones, claim)
			}
		}

		require.Len(t, clones, 1, "a second pass does not clone again")
		claim := clones[0]
		assert.Equal(t, phaseParent, claim.Spec.DataSource.Name)

		current := currentWorktree(t, kube, worktree)
		assert.Equal(t, claim.Name, current.Status.VolumeClaimName)
		assert.Equal(t, phaseParent, current.Status.SourceVolumeClaimName)
		assert.Equal(t, reasonProvisioning, conditionOf(t, current, repositoriesv1alpha1.WorktreeConditionVolumeReady).Reason)
	})

	t.Run("reports a claim of another owner as a conflict", func(t *testing.T) {
		t.Parallel()

		repository, source := phaseRepository(t)
		worktree := phaseWorktreeObject()
		foreign := childClaim(t, worktree)
		foreign.OwnerReferences = nil
		kube := repotest.FakeBuilder(t, repository, source, foreign, worktree).Build()
		reconcileWorktree(t, newReconciler(t, kube, kube), worktree)

		volume := conditionOf(t, currentWorktree(t, kube, worktree), repositoriesv1alpha1.WorktreeConditionVolumeReady)
		assert.Equal(t, metav1.ConditionFalse, volume.Status)
		assert.Equal(t, string(repositoriesv1alpha1.WorktreeReasonVolumeClaimConflict), volume.Reason)
	})

	t.Run("reports a bound clone ready and releases the clone reservation", func(t *testing.T) {
		t.Parallel()

		repository, source := phaseRepository(t)
		worktree := phaseWorktreeObject()
		claim := childClaim(t, worktree)
		lease := &coordinationv1.Lease{Name: volumeaccess.LeaseKey(repository).Name, Namespace: phaseNamespace}
		require.NoError(t, holdset.Encode(lease, volumeaccess.StateAnnotation, holdset.State{Holders: []holdset.Holder{repoobj.CloneHolder(worktree)}}))
		kube := repotest.FakeBuilder(t, repository, source, claim, lease, worktree).Build()
		reconcileWorktree(t, newReconciler(t, kube, kube), worktree)

		volume := conditionOf(t, currentWorktree(t, kube, worktree), repositoriesv1alpha1.WorktreeConditionVolumeReady)
		assert.Equal(t, metav1.ConditionTrue, volume.Status)
		busy, err := (volumeaccess.Gate{Client: kube, Reader: kube}).Busy(t.Context(), repository, "another-writer")
		require.NoError(t, err)
		assert.False(t, busy)
	})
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

	claim := repoobj.WorktreeVolumeClaim(worktree, worktree.Status.VolumeClaimName, repository.Name, worktreeobj.Plan{StorageClassName: csiClass, Size: resource.MustParse("1Gi"), AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany}}, false)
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

// Shared identities for creation and restart-recovery fixtures.
const (
	cloneStorageTestClass             = "tns-iscsi"
	cloneStorageTestParent            = "parent"
	cloneStorageTestReplacement       = "replacement-parent"
	cloneStorageTestSpecChangedReason = "VolumeClaimSpecChanged"
	testCSIProvisioner                = "csi.example.com"
)

func cloneStorageFixture(t *testing.T) (client.WithWatch, *repositoriesv1alpha1.Repository, *corev1.PersistentVolumeClaim, *repositoriesv1alpha1.Worktree) {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, batchv1.AddToScheme(scheme))
	require.NoError(t, coordinationv1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
	require.NoError(t, storagev1.AddToScheme(scheme))

	repository := &repositoriesv1alpha1.Repository{
		Name: cloneStorageTestParent, Namespace: metav1.NamespaceDefault, UID: "parent-uid", Generation: 1,
		Spec:   repositoriesv1alpha1.RepositorySpec{Storage: repositoriesv1alpha1.RepositoryStorageSpec{StorageClassName: cloneStorageTestClass, Size: resource.MustParse("60Gi")}},
		Status: repositoriesv1alpha1.RepositoryStatus{VolumeClaimName: cloneStorageTestParent, ObservedGeneration: 1, Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.RepositoryConditionStorageReady, Status: metav1.ConditionTrue, ObservedGeneration: 1}}},
	}
	class := cloneStorageTestClass
	source := &corev1.PersistentVolumeClaim{
		Name: cloneStorageTestParent, Namespace: metav1.NamespaceDefault,
		Spec:   corev1.PersistentVolumeClaimSpec{StorageClassName: &class, AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("60Gi")}}},
		Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound, Capacity: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("60Gi")}},
	}
	worktree := &repositoriesv1alpha1.Worktree{
		Name: "clone-storage-child", Namespace: metav1.NamespaceDefault, UID: "child-uid", Generation: 1,
		Spec: repositoriesv1alpha1.WorktreeSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: cloneStorageTestParent}},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(worktree, source, repository).WithObjects(repository, source, worktree).Build()

	return c, repository, source, worktree
}

// TestWorktreeCloneRecoversSourceAfterStatusWriteFailure reproduces the durable
// PVC / missing Worktree status window, then restarts with a different parent.
func TestWorktreeCloneRecoversSourceAfterStatusWriteFailure(t *testing.T) {
	t.Parallel()

	for _, phase := range []corev1.PersistentVolumeClaimPhase{corev1.ClaimPending, corev1.ClaimBound} {
		t.Run(string(phase), func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			c, repository, source, worktree := cloneStorageFixture(t)
			// A source observation alone is not evidence that creation committed.
			worktree.Status.SourceVolumeClaimName = "previously-observed-parent"
			require.NoError(t, c.Status().Update(ctx, worktree))
			key := client.ObjectKeyFromObject(worktree)
			stoppedBeforeStatus := errors.New("controller stopped before Worktree status write")
			statusWrites := 0
			// ROOT CAUSE:
			// PVC Create commits the immutable clone source before Worktree status is
			// written. A restart can therefore observe a child with no status source.
			// Falling back to the current Repository source rewrites history and makes
			// the legitimate child permanently fail VolumeClaimSpecChanged.
			failingClient := interceptor.NewClient(c, interceptor.Funcs{
				SubResourcePatch: func(ctx context.Context, kubeClient client.Client, subresource string, object client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
					if _, ok := object.(*repositoriesv1alpha1.Worktree); ok && subresource == "status" {
						statusWrites++
						return stoppedBeforeStatus
					}

					return kubeClient.SubResource(subresource).Patch(ctx, object, patch, opts...)
				},
			})
			first := newReconciler(t, failingClient, failingClient)
			_, err := first.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.ErrorIs(t, err, stoppedBeforeStatus)
			require.Equal(t, 1, statusWrites)

			claim := new(corev1.PersistentVolumeClaim)
			claimKey := client.ObjectKey{Namespace: worktree.Namespace, Name: volumeclaim.Name(volumeclaim.Worktree, worktree.Name, 0)}
			require.NoError(t, c.Get(ctx, claimKey, claim), "PVC creation must have succeeded before the simulated restart")
			require.True(t, metav1.IsControlledBy(claim, worktree))
			require.Equal(t, source.Name, claim.Spec.DataSource.Name)
			require.NoError(t, c.Get(ctx, key, worktree))
			require.Equal(t, "previously-observed-parent", worktree.Status.SourceVolumeClaimName)
			require.Empty(t, worktree.Status.VolumeClaimName)
			stale := worktree.DeepCopy()

			repository.Status.VolumeClaimName = cloneStorageTestReplacement
			require.NoError(t, c.Status().Update(ctx, repository))

			claim.Status.Phase = phase
			require.NoError(t, c.Status().Update(ctx, claim))

			restarted := newReconciler(t, c, c)
			for range 2 {
				_, err = restarted.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)
				require.NoError(t, c.Get(ctx, key, worktree))
				condition := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
				require.NotNil(t, condition)

				wantReason := "Provisioning"
				if phase == corev1.ClaimBound {
					wantReason = "Initializing"
				}

				assert.Equal(t, wantReason, condition.Reason)
				assert.Equal(t, source.Name, worktree.Status.SourceVolumeClaimName, "persist the child PVC's committed creation-time source")
				assert.Equal(t, claim.Name, worktree.Status.VolumeClaimName)
			}

			persisted := new(corev1.PersistentVolumeClaim)
			require.NoError(t, c.Get(ctx, claimKey, persisted))
			assert.Equal(t, claim.Spec, persisted.Spec, "recovery must not rewrite or replace the independent child")

			busy, err := (volumeaccess.Gate{Client: c, Reader: c}).Busy(ctx, repository, "another-operation")
			require.NoError(t, err)
			assert.Equal(t, phase != corev1.ClaimBound, busy, "retain original admission until Bound, then release it despite the parent change")

			// ROOT CAUSE:
			// Explicit child deletion must not authorize a fresh clone from today's
			// parent. The live reader drives the durable deletion fence after restart.
			require.NoError(t, c.Delete(ctx, persisted))

			replacement := source.DeepCopy()
			replacement.Name, replacement.ResourceVersion = cloneStorageTestReplacement, ""
			require.NoError(t, c.Create(ctx, replacement))
			// The cache serves the Worktree from before its claim was recorded
			// once, as a cache that lags after a restart does.
			staleReads := 0
			cached := interceptor.NewClient(c, interceptor.Funcs{
				Get: func(ctx context.Context, kubeClient client.WithWatch, key client.ObjectKey, object client.Object, opts ...client.GetOption) error {
					if result, ok := object.(*repositoriesv1alpha1.Worktree); ok && staleReads == 0 {
						staleReads++

						stale.DeepCopyInto(result)

						return nil
					}

					return kubeClient.Get(ctx, key, object, opts...)
				},
				Create: func(ctx context.Context, kubeClient client.WithWatch, object client.Object, opts ...client.CreateOption) error {
					_, isClaim := object.(*corev1.PersistentVolumeClaim)
					require.False(t, isClaim, "a deleted child must never be cloned again")

					return kubeClient.Create(ctx, object, opts...)
				},
			})

			restarted = newReconciler(t, cached, c)
			for range 4 {
				_, err = restarted.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)
			}

			assert.True(t, apierrors.IsNotFound(c.Get(ctx, claimKey, new(corev1.PersistentVolumeClaim))))
			require.NoError(t, c.Get(ctx, key, worktree))
			ready := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
			require.NotNil(t, ready)
			// ROOT CAUSE:
			//
			// A missing recorded child was reported with the controller's own
			// VolumeDeleted reason instead of the API reason VolumeClaimLost,
			// which the storage design and rcctl doctor read.
			//
			// VolumeReady and Ready now report VolumeClaimLost.
			assert.Equal(t, string(repositoriesv1alpha1.WorktreeReasonVolumeClaimLost), ready.Reason)

			volumeReady := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionVolumeReady)
			require.NotNil(t, volumeReady)
			assert.Equal(t, string(repositoriesv1alpha1.WorktreeReasonVolumeClaimLost), volumeReady.Reason)
			assert.Equal(t, source.Name, worktree.Status.SourceVolumeClaimName)
			assert.True(t, meta.IsStatusConditionFalse(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionVolumeReady))

			busy, err = (volumeaccess.Gate{Client: c, Reader: c}).Busy(ctx, repository, "another-operation")
			require.NoError(t, err)
			assert.False(t, busy, "a deleted child must release its reservation")
		})
	}
}

// TestWorktreeCloneRecoveryUsesCommittedClaim checks controller orchestration.
// The dataSource/dataSourceRef field matrix belongs in worktreestorage/source_test.go.
func TestWorktreeCloneRecoveryUsesCommittedClaim(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name              string
		configure         func(*corev1.PersistentVolumeClaim)
		replaceRepository bool
		wantReason        string
	}{
		{name: "Repository removed"},
		{name: "Repository replaced", replaceRepository: true},
		{name: "malformed source", configure: func(claim *corev1.PersistentVolumeClaim) { claim.Spec.DataSource = nil }, wantReason: cloneStorageTestSpecChangedReason},
		{name: "owner incarnation mismatch", configure: func(claim *corev1.PersistentVolumeClaim) { claim.OwnerReferences[0].UID = "previous-worktree" }, wantReason: string(repositoriesv1alpha1.WorktreeReasonVolumeClaimConflict)},
		{name: "explicit storage conflict", configure: func(claim *corev1.PersistentVolumeClaim) {
			class := "unexpected-class"
			claim.Spec.StorageClassName = &class
		}, wantReason: cloneStorageTestSpecChangedReason},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			c, repository, source, worktree := cloneStorageFixture(t)
			worktree.Spec.Storage = &repositoriesv1alpha1.WorktreeStorageSpec{StorageClassName: cloneStorageTestClass}
			require.NoError(t, c.Update(ctx, worktree))
			// Legacy children keep their creation-time RWX default even on an RWO
			// source. Only explicit Worktree storage constrains an existing child.
			plan := worktreeobj.Plan{StorageClassName: cloneStorageTestClass, Size: resource.MustParse("60Gi"), AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany}}
			claimName := volumeclaim.Name(volumeclaim.Worktree, worktree.Name, 0)
			claim := repoobj.WorktreeVolumeClaim(worktree, claimName, source.Name, plan, false)
			require.NoError(t, controllerutil.SetControllerReference(worktree, claim, c.Scheme()))

			claim.Status.Phase = corev1.ClaimBound
			if tt.configure != nil {
				tt.configure(claim)
			}

			require.NoError(t, c.Create(ctx, claim))
			// Recovery starts from independently persisted objects; incorrect status
			// from an earlier controller must not override the child's source record.
			worktree.Status.SourceVolumeClaimName = cloneStorageTestReplacement
			require.NoError(t, c.Status().Update(ctx, worktree))
			require.NoError(t, c.Delete(ctx, repository))
			require.NoError(t, c.Delete(ctx, source))

			if tt.replaceRepository {
				repository.UID, repository.ResourceVersion = "new-repository-incarnation", ""
				repository.Spec.Storage.Size = resource.MustParse("90Gi")
				repository.Spec.Storage.StorageClassName = "new-parent-class"
				repository.Status.VolumeClaimName = cloneStorageTestReplacement
				require.NoError(t, c.Create(ctx, repository))
			}

			r := newReconciler(t, c, c)
			key := client.ObjectKeyFromObject(worktree)
			_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.NoError(t, c.Get(ctx, key, worktree))
			ready := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
			require.NotNil(t, ready)

			jobs := new(batchv1.JobList)
			require.NoError(t, c.List(ctx, jobs, client.InNamespace(worktree.Namespace)))

			if tt.wantReason != "" {
				assert.Equal(t, tt.wantReason, ready.Reason)
				assert.Empty(t, jobs.Items, "invalid or unowned storage must not be bootstrapped")

				if tt.wantReason == string(repositoriesv1alpha1.WorktreeReasonVolumeClaimConflict) {
					volumeReady := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionVolumeReady)
					require.NotNil(t, volumeReady)
					assert.Equal(t, metav1.ConditionFalse, volumeReady.Status, "deferred Workspaces must not mount a foreign claim")
					assert.Equal(t, tt.wantReason, volumeReady.Reason)
				}
			} else {
				assert.Equal(t, "Initializing", ready.Reason)
				assert.Equal(t, source.Name, worktree.Status.SourceVolumeClaimName)
				assert.Equal(t, claim.Name, worktree.Status.VolumeClaimName)
				assert.True(t, meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionVolumeReady))
				assert.Len(t, jobs.Items, 1)
			}

			persisted := new(corev1.PersistentVolumeClaim)
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(claim), persisted))
			assert.Equal(t, claim.Spec, persisted.Spec, "recovery must not rewrite the child")
		})
	}
}

// TestWorktreeCloneLargerThanSourceExpandsAfterBind covers a Worktree that asks
// for more space than its Repository volume. CSI drivers that clone at the
// source size grow the block device for a larger request but leave the
// filesystem at the source size, so rc clones at the source size and then
// expands the bound claim, which makes the kubelet grow the filesystem.
func TestWorktreeCloneLargerThanSourceExpandsAfterBind(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	c, _, _, worktree := cloneStorageFixture(t)
	require.NoError(t, c.Create(ctx, &storagev1.StorageClass{
		Name:                 cloneStorageTestClass,
		Provisioner:          testCSIProvisioner,
		AllowVolumeExpansion: new(true),
	}))

	worktree.Spec.Storage = &repositoriesv1alpha1.WorktreeStorageSpec{Size: quantityPointer("80Gi")}
	require.NoError(t, c.Update(ctx, worktree))
	key := client.ObjectKeyFromObject(worktree)
	reconciler := newReconciler(t, c, c)
	claimKey := client.ObjectKey{Namespace: worktree.Namespace, Name: volumeclaim.Name(volumeclaim.Worktree, worktree.Name, 0)}
	reconcileReason := func() string {
		t.Helper()

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.NoError(t, c.Get(ctx, key, worktree))
		ready := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
		require.NotNil(t, ready)

		return ready.Reason
	}

	assert.Equal(t, "Provisioning", reconcileReason())

	claim := new(corev1.PersistentVolumeClaim)
	require.NoError(t, c.Get(ctx, claimKey, claim))
	assert.Equal(t, "60Gi", claim.Spec.Resources.Requests.Storage().String(), "clone at the source size")
	assert.Equal(t, "80Gi", claim.Annotations[repoobj.WorktreeExpandToAnnotation], "record the size to expand to")

	claim.Status.Phase = corev1.ClaimBound
	claim.Status.Capacity = corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("60Gi")}
	require.NoError(t, c.Status().Update(ctx, claim))
	assert.Equal(t, "Expanding", reconcileReason())
	require.NoError(t, c.Get(ctx, claimKey, claim))
	assert.Equal(t, "80Gi", claim.Spec.Resources.Requests.Storage().String(), "expand the bound clone")
	assert.False(t, meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionVolumeReady), "do not mount a volume that is still expanding")
	assert.Equal(t, "Expanding", reconcileReason(), "wait while the volume has not grown")
	assert.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKey{Namespace: worktree.Namespace, Name: repoobj.WorktreeBootstrapJobName(worktree)}, new(batchv1.Job))), "do not check out before the volume grew")

	// The resizer grew the volume; the kubelet grows the filesystem when the
	// bootstrap Job mounts it.
	claim.Status.Conditions = []corev1.PersistentVolumeClaimCondition{{Type: corev1.PersistentVolumeClaimFileSystemResizePending, Status: corev1.ConditionTrue}}
	require.NoError(t, c.Status().Update(ctx, claim))
	assert.Equal(t, "Initializing", reconcileReason())
	assert.True(t, meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionVolumeReady))
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: worktree.Namespace, Name: repoobj.WorktreeBootstrapJobName(worktree)}, new(batchv1.Job)))
}

func TestWorktreeCloneExpansionWaitsForCapacityOrReportsResizeErrors(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		status     corev1.PersistentVolumeClaimStatus
		wantReason string
		wantText   string
	}{
		"capacity reached": {
			status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound, Capacity: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("80Gi")}},
			wantReason: "Initializing",
		},
		"controller resize error": {
			status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound, Capacity: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("60Gi")}, Conditions: []corev1.PersistentVolumeClaimCondition{{
				Type: corev1.PersistentVolumeClaimControllerResizeError, Status: corev1.ConditionTrue, Message: "volume is in use",
			}}},
			wantReason: "Expanding",
			wantText:   "volume is in use",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			c, _, _, worktree := cloneStorageFixture(t)
			require.NoError(t, c.Create(ctx, &storagev1.StorageClass{
				Name:                 cloneStorageTestClass,
				Provisioner:          testCSIProvisioner,
				AllowVolumeExpansion: new(true),
			}))

			worktree.Spec.Storage = &repositoriesv1alpha1.WorktreeStorageSpec{Size: quantityPointer("80Gi")}
			require.NoError(t, c.Update(ctx, worktree))
			key := client.ObjectKeyFromObject(worktree)
			reconciler := newReconciler(t, c, c)
			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			claim := new(corev1.PersistentVolumeClaim)
			require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: worktree.Namespace, Name: volumeclaim.Name(volumeclaim.Worktree, worktree.Name, 0)}, claim))
			claim.Spec.Resources.Requests[corev1.ResourceStorage] = resource.MustParse("80Gi")
			require.NoError(t, c.Update(ctx, claim))
			claim.Status = tt.status
			require.NoError(t, c.Status().Update(ctx, claim))

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.NoError(t, c.Get(ctx, key, worktree))
			ready := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
			require.NotNil(t, ready)
			assert.Equal(t, tt.wantReason, ready.Reason)
			assert.Contains(t, ready.Message, tt.wantText)
		})
	}
}

func TestWorktreeCloneLargerThanSourceWithoutExpansionRequestsTheFullSize(t *testing.T) {
	t.Parallel()

	for name, class := range map[string]*storagev1.StorageClass{
		"expansion disabled": {ObjectMeta: metav1.ObjectMeta{Name: cloneStorageTestClass}, Provisioner: testCSIProvisioner},
		"class not found":    nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()

			c, _, _, worktree := cloneStorageFixture(t)

			if class != nil {
				require.NoError(t, c.Create(ctx, class))
			}

			worktree.Spec.Storage = &repositoriesv1alpha1.WorktreeStorageSpec{Size: quantityPointer("80Gi")}
			require.NoError(t, c.Update(ctx, worktree))
			reconciler := newReconciler(t, c, c)
			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(worktree)})
			require.NoError(t, err)

			claim := new(corev1.PersistentVolumeClaim)
			require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: worktree.Namespace, Name: volumeclaim.Name(volumeclaim.Worktree, worktree.Name, 0)}, claim))
			assert.Equal(t, "80Gi", claim.Spec.Resources.Requests.Storage().String(), "a class that cannot expand gets the full size at creation")
			assert.NotContains(t, claim.Annotations, repoobj.WorktreeExpandToAnnotation)
		})
	}
}

func quantityPointer(value string) *resource.Quantity {
	quantity := resource.MustParse(value)
	return &quantity
}

// ROOT CAUSE:
//
// A Worktree whose clone could never be planned, for example one smaller
// than its source, acquired the clone reservation, failed the plan, and
// released the reservation on every pass. The Lease change started the next
// pass, so the unchanged spec wrote the access Lease in a loop.
//
// The plan is now checked against the cached source before the reservation
// is acquired, and confirmed against the live source after admission.
func TestWorktreeClonePlanFailure(t *testing.T) {
	t.Parallel()

	t.Run("does not write the access Lease for a clone smaller than its source", func(t *testing.T) {
		t.Parallel()

		base, _, _, worktree := cloneStorageFixture(t)
		worktree.Spec.Storage = &repositoriesv1alpha1.WorktreeStorageSpec{Size: quantityPointer("50Gi")}
		require.NoError(t, base.Update(t.Context(), worktree))

		counter := k8stest.NewCallCounter()
		c := counter.Wrap(base)
		reconciler := newReconciler(t, c, c)
		key := client.ObjectKeyFromObject(worktree)

		for range 3 {
			_, err := reconciler.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
		}

		require.NoError(t, base.Get(t.Context(), key, worktree))
		assert.Equal(t, string(repositoriesv1alpha1.WorktreeReasonCloneSizeTooSmall), meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionVolumeReady).Reason)

		counter.Reset()

		for range 2 {
			_, err := reconciler.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
		}

		assert.Zero(t, counter.Snapshot().ObjectWrites(), "an unchanged invalid spec writes nothing")
	})
}
