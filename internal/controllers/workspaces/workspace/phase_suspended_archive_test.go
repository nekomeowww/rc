package workspacectrl

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	testingclock "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
)

func TestStorageArchive(t *testing.T) {
	t.Parallel()

	t.Run("archives and restores a Workspace", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

		mode := storagev1.VolumeBindingWaitForFirstConsumer
		sc := &storagev1.StorageClass{
			Name:              testArchiveStorageClass,
			Provisioner:       testArchiveProvisioner,
			VolumeBindingMode: &mode,
		}

		wsObj := &workspacesv1alpha1.Workspace{
			Name:      "arch-ws",
			Namespace: testNamespace,
			UID:       types.UID("arch-ws-uid"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image:        testRuntimeImage,
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: sc.Name,
					Size:             resource.MustParse("20Gi"),
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled:        true,
						AfterSuspended: &metav1.Duration{Duration: time.Hour},
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-arch-ws-home",
				SuspendedAt:         &metav1.Time{Time: now},
			},
		}

		homePVC := &corev1.PersistentVolumeClaim{
			UID:       testArchiveHomeUID,
			Name:      "workspace-arch-ws-home",
			Namespace: testNamespace,
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       testArchiveKind,
					Name:       wsObj.Name,
					UID:        wsObj.UID,
					Controller: new(true),
				},
			},
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: &sc.Name,
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceStorage: resource.MustParse("20Gi"),
					},
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{
				Phase: corev1.ClaimBound,
			},
		}

		kubeClient := fake.NewClientBuilder().WithScheme(scheme).
			WithStatusSubresource(wsObj, homePVC, &batchv1.Job{}).
			WithObjects(sc, wsObj, homePVC).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		archiveClient := &fakeStorageArchiveClient{}
		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Clock:     clk,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.StorageArchive.ClusterName = testArchiveCluster
				cfg.StorageArchive.Bucket = "example-workspace-archives"
				cfg.StorageArchive.Region = "us-east-2"
			}),
			StorageArchive: storagearchive.Config{
				RepoPasswordSecret: testArchiveHMACSecret,
			},
			StorageArchiveClient: archiveClient,
		}
		key := client.ObjectKeyFromObject(wsObj)

		// 1. Suspended within 1h: creates Hold Pod with do-not-disrupt and keeps PVC.
		{
			res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Greater(t, res.RequeueAfter, time.Duration(0), "requeues until archiveAfterSuspended elapses")

			holdPod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.HoldPodName(wsObj)}, holdPod))
			assert.Equal(t, "true", holdPod.Annotations[storagearchive.KarpenterDoNotDisruptKey])

			require.NoError(t, kubeClient.Get(ctx, key, wsObj))
			require.NotNil(t, wsObj.Status.StorageArchive)
			assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended, wsObj.Status.StorageArchive.State)
		}

		// 2. Advance clock past 1h: removes Hold Pod, then creates Archive Job + scoped STS Secret.
		{
			clk.Step(61 * time.Minute)

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			// Hold Pod deleted; next reconcile creates STS Secret + Archive Job.
			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.HoldPodName(wsObj)}, new(corev1.Pod))
			assert.True(t, apierrors.IsNotFound(err), "warm-suspend hold Pod must be deleted before running archive Job")

			job := new(batchv1.Job)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.PushJobName(wsObj)}, job))
			assert.Equal(t, "true", job.Spec.Template.Annotations[storagearchive.KarpenterDoNotDisruptKey])
			assert.Contains(t, archiveClient.mintedPrefixes, testArchiveCluster+"/"+testNamespace+"/"+wsObj.Name)

			secret := new(corev1.Secret)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.CredsSecretName(wsObj)}, secret))

			// Mark Archive Job succeeded -> one pass records Archived, and the
			// pass its status write starts deletes Secret, Job, and local PVC.
			job.Status.Succeeded = 1
			job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
			require.NoError(t, kubeClient.Status().Update(ctx, job))

			for range 2 {
				_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)
			}

			err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: homePVC.Name}, new(corev1.PersistentVolumeClaim))
			assert.True(t, apierrors.IsNotFound(err), "local PVC is deleted after verified S3 archive")

			err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.CredsSecretName(wsObj)}, new(corev1.Secret))
			assert.True(t, apierrors.IsNotFound(err), "temporary STS Secret is deleted after archive")

			require.NoError(t, kubeClient.Get(ctx, key, wsObj))
			require.NotNil(t, wsObj.Status.StorageArchive)
			assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchived, wsObj.Status.StorageArchive.State)
		}

		// 3. Wake from Archived: recreates empty PVC and injects restore-home initContainer with STS Secret isolated from main container.
		{
			require.NoError(t, kubeClient.Get(ctx, key, wsObj))
			wsObj.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
			require.NoError(t, kubeClient.Update(ctx, wsObj))

			// First reconcile recreates empty home PVC; second creates runtime Pod with restore initContainer.
			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			recreatedPVC := new(corev1.PersistentVolumeClaim)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: homePVC.Name}, recreatedPVC))
			recreatedPVC.Status.Phase = corev1.ClaimPending
			require.NoError(t, kubeClient.Status().Update(ctx, recreatedPVC))

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			pod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, key, pod))
			require.NotEmpty(t, pod.Spec.InitContainers)
			assert.Equal(t, storagearchive.RestoreInitName, pod.Spec.InitContainers[0].Name)
			assert.NotEmpty(t, pod.Spec.InitContainers[0].EnvFrom, "restore initContainer mounts temporary STS Secret")
			require.NotEmpty(t, pod.Spec.Containers, "runtime Pod must have at least one main container")

			for _, c := range pod.Spec.Containers {
				for _, ef := range c.EnvFrom {
					if ef.SecretRef != nil {
						assert.NotEqual(t, storagearchive.CredsSecretName(wsObj), ef.SecretRef.Name, "main container must never see archive STS credentials")
					}
				}
			}
		}

		// 4. Delete Workspace: cleans up S3 archive prefix before removing finalizer.
		{
			require.NoError(t, kubeClient.Delete(ctx, wsObj))

			for range 5 {
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)
			}

			assert.Contains(t, archiveClient.deletedPrefixes, testArchiveCluster+"/"+testNamespace+"/"+wsObj.Name)
		}
	})

	t.Run("rejects an empty repository password Secret", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

		mode := storagev1.VolumeBindingWaitForFirstConsumer
		sc := &storagev1.StorageClass{
			Name:              testArchiveStorageClass,
			Provisioner:       testArchiveProvisioner,
			VolumeBindingMode: &mode,
		}

		suspendedAt := metav1.NewTime(now.Add(-2 * time.Hour))
		wsObj := &workspacesv1alpha1.Workspace{
			Name:      "empty-secret-ws",
			Namespace: testNamespace,
			UID:       types.UID("empty-secret-uid"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image:        "alpine:3.20",
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testArchiveStorageClass,
					Size:             resource.MustParse("1Gi"),
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled: true,
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-empty-secret-ws-home",
				SuspendedAt:         &suspendedAt,
			},
		}

		homePVC := &corev1.PersistentVolumeClaim{
			Name:      "workspace-empty-secret-ws-home",
			Namespace: testNamespace,
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       testArchiveKind,
					Name:       wsObj.Name,
					UID:        wsObj.UID,
					Controller: new(true),
				},
			},
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: &sc.Name,
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceStorage: resource.MustParse("1Gi"),
					},
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(wsObj, homePVC, &batchv1.Job{}).
			WithObjects(sc, wsObj, homePVC).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		archiveClient := &fakeStorageArchiveClient{}
		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Clock:     clk,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.StorageArchive.ClusterName = testArchiveCluster
				cfg.StorageArchive.Bucket = testArchiveBucket
				cfg.StorageArchive.Region = testArchiveRegion
			}),
			StorageArchive: storagearchive.Config{
				RepoPasswordSecret: "",
			},
			StorageArchiveClient: archiveClient,
		}

		key := client.ObjectKeyFromObject(wsObj)
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		require.NoError(t, kubeClient.Get(ctx, key, wsObj))
		require.NotNil(t, wsObj.Status.StorageArchive)
		assert.Contains(t, wsObj.Status.StorageArchive.LastError, "RC_ARCHIVE_REPO_PASSWORD_SECRET")

		err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.CredsSecretName(wsObj)}, new(corev1.Secret))
		assert.True(t, apierrors.IsNotFound(err), "must not create credentials Secret when repo password secret is empty")
		assert.Empty(t, archiveClient.mintedPrefixes)
	})

	t.Run("skips an unbound pending PVC", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

		sc := &storagev1.StorageClass{
			Name:              testArchiveStorageClass,
			Provisioner:       testArchiveProvisioner,
			VolumeBindingMode: lo.ToPtr(storagev1.VolumeBindingWaitForFirstConsumer),
		}

		t.Run("NoPriorSnapshotLeavesPendingPVCUnbound", func(t *testing.T) {
			t.Parallel()

			suspendedAt := metav1.NewTime(now.Add(-2 * time.Hour))
			wsObj := &workspacesv1alpha1.Workspace{
				Name:       "unbound-new-ws",
				Namespace:  testNamespace,
				UID:        "uid-unbound-new",
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image:        testRuntimeImage,
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size:             resource.MustParse("20Gi"),
						StorageClassName: sc.Name,
						Archive: &workspacesv1alpha1.StorageArchiveSpec{
							Enabled:        true,
							AfterSuspended: &metav1.Duration{Duration: time.Hour},
						},
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: "workspace-unbound-new-ws-home",
					SuspendedAt:         &suspendedAt,
				},
			}

			homePVC := &corev1.PersistentVolumeClaim{
				Name:      "workspace-unbound-new-ws-home",
				Namespace: testNamespace,
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testArchiveKind,
						Name:       wsObj.Name,
						UID:        wsObj.UID,
						Controller: new(true),
					},
				},
				Spec: corev1.PersistentVolumeClaimSpec{
					StorageClassName: &sc.Name,
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceStorage: resource.MustParse("20Gi"),
						},
					},
				},
				Status: corev1.PersistentVolumeClaimStatus{
					Phase: corev1.ClaimPending,
				},
			}

			kubeClient := fake.NewClientBuilder().WithScheme(scheme).
				WithStatusSubresource(wsObj, homePVC, &batchv1.Job{}).
				WithObjects(sc.DeepCopy(), wsObj, homePVC).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				Build()

			reconciler := &WorkspaceReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
				Clock:     clk,
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.StorageArchive.ClusterName = testArchiveCluster
					cfg.StorageArchive.Bucket = "unbound-archives-bucket"
					cfg.StorageArchive.Region = testArchiveRegion
				}),
				StorageArchive: storagearchive.Config{
					RepoPasswordSecret: "unbound-hmac-secret",
				},
				StorageArchiveClient: &fakeStorageArchiveClient{},
			}

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(wsObj)})
			require.NoError(t, err)

			err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.HoldPodName(wsObj)}, new(corev1.Pod))
			assert.True(t, apierrors.IsNotFound(err), "must not create archive-hold Pod for unbound Pending PVC")

			err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.PushJobName(wsObj)}, new(batchv1.Job))
			assert.True(t, apierrors.IsNotFound(err), "must not create archive-push Job for unbound Pending PVC")

			pvc := new(corev1.PersistentVolumeClaim)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(homePVC), pvc))
			assert.Equal(t, corev1.ClaimPending, pvc.Status.Phase)
		})

		t.Run("PriorSnapshotRestoresArchivedStateAndDeletesUnusedPendingPVC", func(t *testing.T) {
			t.Parallel()

			archivedAt := metav1.NewTime(now.Add(-24 * time.Hour))
			suspendedAt := metav1.NewTime(now.Add(-10 * time.Minute))
			wsObj := &workspacesv1alpha1.Workspace{
				Name:       "unbound-snap-ws",
				Namespace:  testNamespace,
				UID:        "uid-unbound-snap",
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image:        testRuntimeImage,
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size:             resource.MustParse("20Gi"),
						StorageClassName: sc.Name,
						Archive: &workspacesv1alpha1.StorageArchiveSpec{
							Enabled:        true,
							AfterSuspended: &metav1.Duration{Duration: time.Hour},
						},
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: "workspace-unbound-snap-ws-home",
					SuspendedAt:         &suspendedAt,
					StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
						State:      workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
						SnapshotID: "snap-keep-me",
						ArchivedAt: &archivedAt,
					},
				},
			}

			homePVC := &corev1.PersistentVolumeClaim{
				UID:       testArchiveHomeUID,
				Name:      "workspace-unbound-snap-ws-home",
				Namespace: testNamespace,
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testArchiveKind,
						Name:       wsObj.Name,
						UID:        wsObj.UID,
						Controller: new(true),
					},
				},
				Spec: corev1.PersistentVolumeClaimSpec{
					StorageClassName: &sc.Name,
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceStorage: resource.MustParse("20Gi"),
						},
					},
				},
				Status: corev1.PersistentVolumeClaimStatus{
					Phase: corev1.ClaimPending,
				},
			}

			kubeClient := fake.NewClientBuilder().WithScheme(scheme).
				WithStatusSubresource(wsObj, homePVC, &batchv1.Job{}).
				WithObjects(sc.DeepCopy(), wsObj, homePVC).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				Build()

			reconciler := &WorkspaceReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
				Clock:     clk,
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.StorageArchive.ClusterName = testArchiveCluster
					cfg.StorageArchive.Bucket = "unbound-archives-bucket"
					cfg.StorageArchive.Region = testArchiveRegion
				}),
				StorageArchive: storagearchive.Config{
					RepoPasswordSecret: "unbound-hmac-secret",
				},
				StorageArchiveClient: &fakeStorageArchiveClient{},
			}

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(wsObj)})
			require.NoError(t, err)

			err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.HoldPodName(wsObj)}, new(corev1.Pod))
			assert.True(t, apierrors.IsNotFound(err), "must not create archive-hold Pod for unbound Pending PVC")

			err = kubeClient.Get(ctx, client.ObjectKeyFromObject(homePVC), new(corev1.PersistentVolumeClaim))
			assert.True(t, apierrors.IsNotFound(err), "unused Pending PVC must be deleted when restoring Archived state")

			updated := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(wsObj), updated))
			require.NotNil(t, updated.Status.StorageArchive)
			assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchived, updated.Status.StorageArchive.State)
			assert.Equal(t, "snap-keep-me", updated.Status.StorageArchive.SnapshotID)
			require.NotNil(t, updated.Status.StorageArchive.ArchivedAt)
			assert.True(t, archivedAt.Equal(updated.Status.StorageArchive.ArchivedAt))
		})
	})

	// ROOT CAUSE:
	//
	// When an Archived Workspace wakes, prepareArchiveRestore sets
	// Status.StorageArchive.State to Restoring (keeping the prior SnapshotID and
	// ArchivedAt) and creates a WaitForFirstConsumer home PVC. Once the runtime Pod
	// is scheduled onto a node, that empty PVC transitions to ClaimBound even if
	// the restore-home initContainer has not run yet (for example due to
	// FailedCreatePodSandBox, timeout, eviction, or early suspend). Previously,
	// reconcileSuspendedArchive only guarded isStorageArchived and
	// resolved.homeClaimUnbound, so suspending while State == Restoring with a
	// Bound PVC fell through to reconcileWarmSuspend/reconcileArchiveJob and
	// archived the empty PVC over the prior S3 snapshot.
	//
	// reconcileSuspendedArchive now guards State == Restoring alongside unbound
	// PVCs: it cleans up archive helper resources, deletes the incomplete local
	// PVC, and reverts Status.StorageArchive to Archived preserving the prior
	// SnapshotID and ArchivedAt without creating a hold Pod or archive Job.
	t.Run("archives on suspend", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

		sc := &storagev1.StorageClass{
			Name:              testArchiveStorageClass,
			Provisioner:       testArchiveProvisioner,
			VolumeBindingMode: lo.ToPtr(storagev1.VolumeBindingWaitForFirstConsumer),
		}

		t.Run("reverts restoring workspace with bound PVC to archived without creating hold pod or archive job", func(t *testing.T) {
			t.Parallel()

			archivedAt := metav1.NewTime(now.Add(-24 * time.Hour))
			suspendedAt := metav1.NewTime(now.Add(-2 * time.Hour))
			wsObj := &workspacesv1alpha1.Workspace{
				Name:       "restoring-bound-ws",
				Namespace:  testNamespace,
				UID:        types.UID("uid-restoring-bound"),
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image:        testRuntimeImage,
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size:             resource.MustParse("20Gi"),
						StorageClassName: sc.Name,
						Archive: &workspacesv1alpha1.StorageArchiveSpec{
							Enabled:        true,
							AfterSuspended: &metav1.Duration{Duration: time.Hour},
						},
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: "workspace-restoring-bound-ws-home",
					SuspendedAt:         &suspendedAt,
					StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
						State:      workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
						SnapshotID: "snap-prior-good",
						ArchivedAt: &archivedAt,
					},
				},
			}

			homePVC := &corev1.PersistentVolumeClaim{
				UID:       testArchiveHomeUID,
				Name:      "workspace-restoring-bound-ws-home",
				Namespace: testNamespace,
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testArchiveKind,
						Name:       wsObj.Name,
						UID:        wsObj.UID,
						Controller: new(true),
					},
				},
				Spec: corev1.PersistentVolumeClaimSpec{
					StorageClassName: &sc.Name,
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceStorage: resource.MustParse("20Gi"),
						},
					},
				},
				Status: corev1.PersistentVolumeClaimStatus{
					Phase: corev1.ClaimBound,
				},
			}

			credsSecret := &corev1.Secret{
				Name:      storagearchive.CredsSecretName(wsObj),
				Namespace: testNamespace,
			}

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(wsObj, homePVC, &batchv1.Job{}).
				WithObjects(sc.DeepCopy(), wsObj, homePVC, credsSecret).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				Build()

			archiveClient := &fakeStorageArchiveClient{}
			reconciler := &WorkspaceReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
				Clock:     clk,
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.StorageArchive.ClusterName = testArchiveCluster
					cfg.StorageArchive.Bucket = "restoring-archives-bucket"
					cfg.StorageArchive.Region = testArchiveRegion
				}),
				StorageArchive: storagearchive.Config{
					RepoPasswordSecret: "restoring-hmac-secret",
				},
				StorageArchiveClient: archiveClient,
			}

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(wsObj)})
			require.NoError(t, err)

			err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.HoldPodName(wsObj)}, new(corev1.Pod))
			assert.True(t, apierrors.IsNotFound(err), "must not create archive-hold Pod when suspending a Restoring Workspace")

			err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.PushJobName(wsObj)}, new(batchv1.Job))
			assert.True(t, apierrors.IsNotFound(err), "must not create archive-push Job when suspending a Restoring Workspace")

			err = kubeClient.Get(ctx, client.ObjectKeyFromObject(credsSecret), new(corev1.Secret))
			assert.True(t, apierrors.IsNotFound(err), "archive creds Secret must be cleaned up")

			err = kubeClient.Get(ctx, client.ObjectKeyFromObject(homePVC), new(corev1.PersistentVolumeClaim))
			assert.True(t, apierrors.IsNotFound(err), "incomplete bound home PVC must be deleted when reverting to Archived")

			assert.Empty(t, archiveClient.mintedPrefixes, "must not mint credentials for an archive push")

			updated := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(wsObj), updated))
			require.NotNil(t, updated.Status.StorageArchive)
			assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchived, updated.Status.StorageArchive.State)
			assert.Equal(t, "snap-prior-good", updated.Status.StorageArchive.SnapshotID)
			require.NotNil(t, updated.Status.StorageArchive.ArchivedAt)
			assert.True(t, archivedAt.Equal(updated.Status.StorageArchive.ArchivedAt))

			// StorageReady observed the bound claim before the Suspended phase
			// deleted it; the pass that the deletion starts reports Archived.
			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(wsObj)})
			require.NoError(t, err)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(wsObj), updated))

			storageCond := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionStorageReady)
			require.NotNil(t, storageCond)
			assert.Equal(t, metav1.ConditionTrue, storageCond.Status)
			assert.Equal(t, "Archived", storageCond.Reason)
		})

		// ROOT CAUSE:
		//
		// When a Workspace is in StorageArchive.State == Restoring with a valid
		// SnapshotID and its incomplete restore PVC is deleted (e.g. node loss or
		// status-update race after deleting the unrestored PVC), workspace_controller
		// checked only isStorageArchived(workspace) and reported VolumeClaimLost.
		//
		// A Restoring Workspace with a durable S3 SnapshotID must revert to Archived
		// when Suspended (and recreate the PVC when Running) rather than bricking in
		// VolumeClaimLost.
		t.Run("reverts restoring workspace with missing PVC to archived instead of VolumeClaimLost", func(t *testing.T) {
			t.Parallel()

			archivedAt := metav1.NewTime(now.Add(-2 * time.Hour))
			wsObj := &workspacesv1alpha1.Workspace{
				Name:      "restoring-missing-pvc-ws",
				Namespace: testNamespace,
				UID:       types.UID("uid-restoring-missing-pvc-ws"),
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image:        "ubuntu:24.04",
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size:             resource.MustParse("20Gi"),
						StorageClassName: testArchiveStorageClass,
						Archive: &workspacesv1alpha1.StorageArchiveSpec{
							Enabled: true,
						},
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: "workspace-restoring-missing-pvc-ws-home",
					StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
						State:      workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
						SnapshotID: "snap-prior-good",
						ArchivedAt: &archivedAt,
					},
				},
			}

			credsSecret := &corev1.Secret{
				Name:      storagearchive.CredsSecretName(wsObj),
				Namespace: testNamespace,
			}

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(wsObj, &batchv1.Job{}).
				WithObjects(sc.DeepCopy(), wsObj, credsSecret).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				Build()

			reconciler := &WorkspaceReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
				Clock:     clk,
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.StorageArchive.ClusterName = testArchiveCluster
					cfg.StorageArchive.Bucket = "restoring-archives-bucket"
					cfg.StorageArchive.Region = testArchiveRegion
				}),
				StorageArchive: storagearchive.Config{
					RepoPasswordSecret: "restoring-hmac-secret",
				},
				StorageArchiveClient: &fakeStorageArchiveClient{},
			}

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(wsObj)})
			require.NoError(t, err)

			updated := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(wsObj), updated))
			require.NotNil(t, updated.Status.StorageArchive)
			assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchived, updated.Status.StorageArchive.State)
			assert.Equal(t, "snap-prior-good", updated.Status.StorageArchive.SnapshotID)

			storageCond := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionStorageReady)
			require.NotNil(t, storageCond)
			assert.Equal(t, metav1.ConditionTrue, storageCond.Status)
			assert.Equal(t, "Archived", storageCond.Reason)
		})

		// ROOT CAUSE:
		//
		// buildArchivePushJob only copied Workspace tolerations and omitted
		// node.kubernetes.io/unschedulable:NoSchedule. Cordoning a node with bound
		// node-local TopoLVM PVCs prevented archive-push Jobs from scheduling onto
		// that node to drain and archive the volumes to S3.
		t.Run("archive-push Job tolerates unschedulable nodes", func(t *testing.T) {
			t.Parallel()

			wsObj := &workspacesv1alpha1.Workspace{
				Name:      "cordon-archive-ws",
				Namespace: testNamespace,
				UID:       types.UID("uid-cordon-archive-ws"),
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image: "ubuntu:24.04",
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size:             resource.MustParse("20Gi"),
						StorageClassName: testArchiveStorageClass,
						Archive: &workspacesv1alpha1.StorageArchiveSpec{
							Enabled: true,
						},
					},
				},
			}

			cfg := storagearchive.Config{
				ClusterName:   testArchiveCluster,
				DefaultBucket: "test-bucket",
				DefaultRegion: testArchiveRegion,
			}
			target := cfg.ResolveTarget(wsObj)
			job := storagearchive.BuildPushJob(wsObj, "workspace-cordon-archive-ws-home", false, "rc-kube:latest", cfg, target, rcplatform.Placement{})

			assert.Contains(t, job.Spec.Template.Spec.Tolerations, corev1.Toleration{
				Key:      corev1.TaintNodeUnschedulable,
				Operator: corev1.TolerationOpExists,
				Effect:   corev1.TaintEffectNoSchedule,
			})
		})
	})

	t.Run("pushes and restores an ext4 block volume", func(t *testing.T) {
		t.Parallel()

		envMap := func(envs []corev1.EnvVar) map[string]string {
			out := make(map[string]string, len(envs))
			for _, e := range envs {
				out[e.Name] = e.Value
			}

			return out
		}

		newBlockFixture := func(
			t *testing.T,
			name string,
			desired workspacesv1alpha1.WorkspaceDesiredState,
			volumeMode corev1.PersistentVolumeMode,
			archiveStatus *workspacesv1alpha1.WorkspaceStorageArchiveStatus,
			configYAML string,
		) (*workspacesv1alpha1.Workspace, client.Client, *WorkspaceReconciler) {
			t.Helper()

			scheme := newArchiveTestScheme(t)
			now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
			clk := testingclock.NewFakeClock(now)
			suspendedAt := metav1.NewTime(now.Add(-2 * time.Hour))

			wsObj := &workspacesv1alpha1.Workspace{
				Name:       name,
				Namespace:  testNamespace,
				UID:        types.UID("uid-" + name),
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					RuntimeClassName: new("kata-clh"),
					DesiredState:     desired,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size:       resource.MustParse("10Gi"),
						VolumeMode: &volumeMode,
						Archive:    &workspacesv1alpha1.StorageArchiveSpec{Enabled: true},
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: name + "-home",
					StorageArchive:      archiveStatus,
				},
			}
			if desired == workspacesv1alpha1.WorkspaceDesiredStateSuspended {
				wsObj.Status.SuspendedAt = &suspendedAt
			}

			pvc := &corev1.PersistentVolumeClaim{
				UID:       testArchiveHomeUID,
				Name:      name + "-home",
				Namespace: testNamespace,
				Spec: corev1.PersistentVolumeClaimSpec{
					AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
					VolumeMode:  &volumeMode,
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceStorage: resource.MustParse("10Gi"),
						},
					},
				},
				Status: corev1.PersistentVolumeClaimStatus{
					Phase: corev1.ClaimBound,
				},
			}
			require.NoError(t, controllerutil.SetControllerReference(wsObj, pvc, scheme))

			archiveClient := &fakeStorageArchiveClient{
				mintFunc: func(_ string, attempt int) (*storagearchive.Credentials, error) {
					return &storagearchive.Credentials{
						AccessKeyID:     fmt.Sprintf("ASIA%d", attempt),
						SecretAccessKey: fmt.Sprintf("secret-%d", attempt),
						SessionToken:    fmt.Sprintf("token-%d", attempt),
						Expiration:      clk.Now().Add(time.Hour),
					}, nil
				},
			}

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(&workspacesv1alpha1.Workspace{}, &batchv1.Job{}, &corev1.Pod{}, &corev1.PersistentVolumeClaim{}).
				WithObjects(wsObj, pvc).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				Build()

			store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte(configYAML), "rv-1")
			require.NoError(t, err)

			reconciler := &WorkspaceReconciler{
				Client:               kubeClient,
				APIReader:            kubeClient,
				Scheme:               scheme,
				Clock:                clk,
				Config:               store,
				StorageArchive:       storagearchive.Config{RepoPasswordSecret: "test-repo-pass"},
				StorageArchiveClient: archiveClient,
			}

			return wsObj, kubeClient, reconciler
		}

		const blockFormatRolloutYAML = `
apiVersion: config.rc.ayaka.io/v1alpha1
storageArchive:
  clusterName: example-cluster
  bucket: example-bucket
  region: us-east-2
  endpoint: http://s3.example.com:9000
  blockArchiveImage: example.com/block-archive:v1
  format: kopia
  restoreMode: pod
rollouts:
  archiveFormat:
    rules:
      - name: kata-ext4-block
        matchRuntimeClasses: ["kata-clh"]
        value: ext4-block
`

		t.Run("PushJobRendersRawBlockWithoutMountHomeSidecar", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			wsObj, kubeClient, reconciler := newBlockFixture(
				t,
				"ws-block-push",
				workspacesv1alpha1.WorkspaceDesiredStateSuspended,
				corev1.PersistentVolumeBlock,
				nil,
				blockFormatRolloutYAML,
			)
			key := client.ObjectKeyFromObject(wsObj)

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			job := new(batchv1.Job)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.PushJobName(wsObj)}, job))
			assert.Nil(t, job.Spec.Template.Spec.RuntimeClassName, "ext4-block push Job must run on native runc")
			assert.Empty(t, job.Spec.Template.Spec.InitContainers, "ext4-block push Job must not attach mount-home sidecar")
			require.Len(t, job.Spec.Template.Spec.Volumes, 1, "ext4-block push Job must only attach home PVC volume")
			assert.Equal(t, storagearchive.HomeVolumeName, job.Spec.Template.Spec.Volumes[0].Name)

			require.Len(t, job.Spec.Template.Spec.Containers, 1)
			c := job.Spec.Template.Spec.Containers[0]
			assert.Equal(t, storagearchive.BlockPushContainerName, c.Name)
			assert.Equal(t, "example.com/block-archive:v1", c.Image)
			assert.Empty(t, c.VolumeMounts)
			require.Len(t, c.VolumeDevices, 1)
			assert.Equal(t, "/dev/rc-block-home", c.VolumeDevices[0].DevicePath)
			require.NotNil(t, c.SecurityContext)
			require.NotNil(t, c.SecurityContext.RunAsUser)
			assert.Zero(t, *c.SecurityContext.RunAsUser)
			require.NotNil(t, c.SecurityContext.AllowPrivilegeEscalation)
			assert.False(t, *c.SecurityContext.AllowPrivilegeEscalation)
			require.NotNil(t, c.SecurityContext.Capabilities)
			assert.Equal(t, []corev1.Capability{corev1.Capability("ALL")}, c.SecurityContext.Capabilities.Drop)

			envs := envMap(c.Env)
			assert.Equal(t, "example-bucket", envs["ARCHIVE_BUCKET"])
			assert.Equal(t, "us-east-2", envs["ARCHIVE_REGION"])
			assert.Equal(t, "example-cluster/"+testNamespace+"/ws-block-push", envs["ARCHIVE_PREFIX"])
			assert.Equal(t, "/dev/rc-block-home", envs["ARCHIVE_BLOCK_DEVICE"])
			assert.Equal(t, "http://s3.example.com:9000", envs["ARCHIVE_ENDPOINT_URL"])
			assert.Equal(t, "true", envs["ARCHIVE_DISABLE_TLS"])
		})

		t.Run("PushJobFallsBackToKopiaForFilesystemPVC", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			wsObj, kubeClient, reconciler := newBlockFixture(
				t,
				"ws-fs-fallback",
				workspacesv1alpha1.WorkspaceDesiredStateSuspended,
				corev1.PersistentVolumeFilesystem,
				nil,
				blockFormatRolloutYAML,
			)
			key := client.ObjectKeyFromObject(wsObj)

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			job := new(batchv1.Job)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.PushJobName(wsObj)}, job))
			require.Len(t, job.Spec.Template.Spec.Containers, 1)
			c := job.Spec.Template.Spec.Containers[0]
			assert.Equal(t, "kopia-archive", c.Name, "Filesystem PVC must fall back to kopia even when format=ext4-block")
			assert.Empty(t, c.VolumeDevices)
			assert.Len(t, c.VolumeMounts, 2)
		})

		t.Run("RestoreJobRendersRawBlockForExt4BlockSnapshotEvenInPodMode", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			archivedAt := metav1.NewTime(time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC))
			wsObj, kubeClient, reconciler := newBlockFixture(
				t,
				"ws-block-restore",
				workspacesv1alpha1.WorkspaceDesiredStateRunning,
				corev1.PersistentVolumeBlock,
				&workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
					SnapshotID: "ext4-block:20261214T100000Z",
					ArchivedAt: &archivedAt,
				},
				blockFormatRolloutYAML,
			)
			key := client.ObjectKeyFromObject(wsObj)

			// 1. Wake creates standalone runc block-restore Job even though restoreMode is "pod".
			res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Zero(t, res.RequeueAfter, "the Job watch starts the next pass")

			job := new(batchv1.Job)
			jobKey := client.ObjectKey{Namespace: testNamespace, Name: storagearchive.RestoreJobName(wsObj)}
			require.NoError(t, kubeClient.Get(ctx, jobKey, job))
			assert.Nil(t, job.Spec.Template.Spec.RuntimeClassName)
			assert.Nil(t, job.Spec.Template.Spec.SecurityContext, "block restore Job must not inherit non-root AgentPodSecurityContext")
			assert.Empty(t, job.Spec.Template.Spec.InitContainers, "block restore Job must not attach mount-home sidecar")
			require.Len(t, job.Spec.Template.Spec.Volumes, 1)

			require.Len(t, job.Spec.Template.Spec.Containers, 1)
			c := job.Spec.Template.Spec.Containers[0]
			assert.Equal(t, storagearchive.BlockRestoreContainerName, c.Name)
			assert.Equal(t, "example.com/block-archive:v1", c.Image)
			assert.Empty(t, c.VolumeMounts)
			require.Len(t, c.VolumeDevices, 1)
			assert.Equal(t, "/dev/rc-block-home", c.VolumeDevices[0].DevicePath)

			envs := envMap(c.Env)
			assert.Equal(t, "ext4-block:20261214T100000Z", envs["ARCHIVE_SNAPSHOT_ID"])
			assert.Equal(t, "/dev/rc-block-home", envs["ARCHIVE_BLOCK_DEVICE"])

			// 2. Complete restore Job -> deletes Job and launches runtime Pod without restore-home.
			job.Status.Succeeded = 1
			job.Status.Conditions = []batchv1.JobCondition{
				{Type: batchv1.JobComplete, Status: corev1.ConditionTrue},
			}
			require.NoError(t, kubeClient.Status().Update(ctx, job))

			// One pass records State=Active; the pass its status write starts
			// deletes the restore Job.
			for range 2 {
				_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)
			}

			// Next reconcile confirms the restore Job is absent and creates the runtime Pod.
			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			pod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, key, pod))
			assert.False(t, storagearchive.PodHasRestoreInitContainer(pod))
		})

		t.Run("LegacyKopiaSnapshotRestoresViaKopiaWhenFormatIsExt4Block", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			archivedAt := metav1.NewTime(time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC))
			wsObj, kubeClient, reconciler := newBlockFixture(
				t,
				"ws-legacy-kopia",
				workspacesv1alpha1.WorkspaceDesiredStateRunning,
				corev1.PersistentVolumeBlock,
				&workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
					SnapshotID: "snap-legacy-kopia-123",
					ArchivedAt: &archivedAt,
				},
				blockFormatRolloutYAML,
			)
			key := client.ObjectKeyFromObject(wsObj)

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			// restoreMode is "pod" and snapshot is legacy kopia -> must restore via kopia initContainer (zero data loss).
			assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.RestoreJobName(wsObj)}, new(batchv1.Job))))

			pod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, key, pod))
			assert.True(t, storagearchive.PodHasRestoreInitContainer(pod), "legacy Kopia snapshot must restore via Kopia even when format=ext4-block")
		})

		t.Run("ValidatesSnapshotIDFormat", func(t *testing.T) {
			t.Parallel()

			assert.True(t, storagearchive.IsValidSnapshotID("ext4-block:20261214T120000Z"))
			assert.True(t, storagearchive.IsValidSnapshotID("c0cc6df9a8ef3019cfed509a04cf3bf9"))
			assert.False(t, storagearchive.IsValidSnapshotID(""))
			assert.False(t, storagearchive.IsValidSnapshotID("ext4-block:"))
			assert.False(t, storagearchive.IsValidSnapshotID("AWS_SECRET_ACCESS_KEY=leaked"))
			assert.False(t, storagearchive.IsValidSnapshotID("snap with spaces"))
		})
	})

	// ROOT CAUSE:
	//
	// failArchiveJob and setArchiveConfigInvalid constructed a fresh
	// WorkspaceStorageArchiveStatus without copying SnapshotID and ArchivedAt from
	// workspace.Status.StorageArchive, wiping previously recorded archive metadata
	// whenever an archive Job failed or archive configuration became invalid.
	//
	// Preserve SnapshotID and ArchivedAt when workspace.Status.StorageArchive is
	// non-nil in both failArchiveJob and setArchiveConfigInvalid.
	t.Run("keeps metadata after a failure", func(t *testing.T) {
		t.Parallel()

		t.Run("preserves SnapshotID and ArchivedAt in setArchiveConfigInvalid", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := newArchiveTestScheme(t)
			archivedAt := metav1.NewTime(time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Second))

			ws := &workspacesv1alpha1.Workspace{
				Name:      "archive-cfg-invalid-ws",
				Namespace: testNamespace,
				UID:       "archive-cfg-invalid-ws-uid",
				Status: workspacesv1alpha1.WorkspaceStatus{
					StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
						State:      workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
						SnapshotID: "snap-keep-cfg",
						ArchivedAt: &archivedAt,
					},
				},
			}

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(ws).
				WithObjects(ws).
				Build()

			ws.Spec.Storage = &workspacesv1alpha1.PersistentStorageSpec{
				Size: resource.MustParse("1Gi"),
				Archive: &workspacesv1alpha1.StorageArchiveSpec{
					Enabled: true,
				},
			}
			require.NoError(t, kubeClient.Update(ctx, ws))
			ws.Status.StorageArchive = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
				State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
				SnapshotID: "snap-keep-cfg",
				ArchivedAt: &archivedAt,
			}
			require.NoError(t, kubeClient.Status().Update(ctx, ws))

			reconciler := &WorkspaceReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
				Config:    newTestManagerConfigStore(t),
			}

			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime:       testRCPlatform(t),
				ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
			}
			domain := newTestDomainWorkspace(ws, resolved)
			err := reconciler.archiver().SyncSuspended(ctx, reconciler.kube().Client(), reconciler.kube().LiveReader(), domain)
			blocker, ok := conditions.AsBlockedError(err)
			require.True(t, ok, "got %v", err)
			assert.Equal(t, "ArchiveConfigInvalid", blocker.Reason)
			assert.Zero(t, blocker.RetryAfter)

			updated := ws.DeepCopy()
			workspaceobj.ApplyStorageArchiveStatus(updated, resolved)
			require.NotNil(t, updated.Status.StorageArchive)
			assert.Equal(t, "snap-keep-cfg", updated.Status.StorageArchive.SnapshotID)
			require.NotNil(t, updated.Status.StorageArchive.ArchivedAt)
			assert.True(t, archivedAt.Equal(updated.Status.StorageArchive.ArchivedAt))
		})

		t.Run("preserves SnapshotID and ArchivedAt in failArchiveJob", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := newArchiveTestScheme(t)
			archivedAt := metav1.NewTime(time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Second))

			ws := &workspacesv1alpha1.Workspace{
				Name:      "archive-job-fail-ws",
				Namespace: testNamespace,
				UID:       "archive-job-fail-ws-uid",
				Status: workspacesv1alpha1.WorkspaceStatus{
					StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
						State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
						SnapshotID: "snap-keep-fail",
						ArchivedAt: &archivedAt,
					},
				},
			}

			job := &batchv1.Job{
				Name:      storagearchive.PushJobName(ws),
				Namespace: testNamespace,
				UID:       "archive-push-job-uid",
				OwnerReferences: []metav1.OwnerReference{
					*metav1.NewControllerRef(ws, workspacesv1alpha1.GroupVersion.WithKind(testArchiveKind)),
				},
			}

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(ws, job).
				WithObjects(ws, job).
				Build()

			ws.Spec.Storage = &workspacesv1alpha1.PersistentStorageSpec{
				Size: resource.MustParse("1Gi"),
				Archive: &workspacesv1alpha1.StorageArchiveSpec{
					Enabled: true,
				},
			}
			job.Status.Conditions = []batchv1.JobCondition{
				{
					Type:   batchv1.JobFailed,
					Status: corev1.ConditionTrue,
				},
			}

			require.NoError(t, kubeClient.Update(ctx, ws))
			require.NoError(t, kubeClient.Status().Update(ctx, job))

			archiveCfg := storagearchive.Config{
				DefaultBucket:      testArchiveBucket,
				RepoPasswordSecret: testArchiveHMACSecret,
			}
			reconciler := &WorkspaceReconciler{
				Client:         kubeClient,
				APIReader:      kubeClient,
				Scheme:         scheme,
				Config:         newTestManagerConfigStore(t, withTestStorageArchive(archiveCfg)),
				StorageArchive: archiveCfg,
			}

			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime:       testRCPlatform(t),
				ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
			}
			domain := newTestDomainWorkspace(ws, resolved)

			// Pass 1 records the failure; pass 2 sees it recorded and deletes
			// the failed Job.
			err := reconciler.archiver().SyncSuspended(ctx, reconciler.kube().Client(), reconciler.kube().LiveReader(), domain)
			blocker, ok := conditions.AsBlockedError(err)
			require.True(t, ok, "got %v", err)
			assert.Equal(t, "ArchiveFailed", blocker.Reason)

			recordTestArchiveStatus(domain)
			err = reconciler.archiver().SyncSuspended(ctx, reconciler.kube().Client(), reconciler.kube().LiveReader(), domain)
			blocker, ok = conditions.AsBlockedError(err)
			require.True(t, ok, "got %v", err)
			assert.Equal(t, 30*time.Second, blocker.RetryAfter)

			updated := ws.DeepCopy()
			workspaceobj.ApplyStorageArchiveStatus(updated, resolved)
			require.NotNil(t, updated.Status.StorageArchive)
			assert.Equal(t, "snap-keep-fail", updated.Status.StorageArchive.SnapshotID)
			require.NotNil(t, updated.Status.StorageArchive.ArchivedAt)
			assert.True(t, archivedAt.Equal(updated.Status.StorageArchive.ArchivedAt))
		})
	})

	// ROOT CAUSE:
	//
	// cleanupWorkspaceArchive ignored whether the archive hold Pod, push Job, and
	// restore Job had actually terminated before calling StorageArchiveClient.DeletePrefix
	// and letting reconcileWorkspaceDeletion remove the Workspace finalizer. An
	// in-flight archive push Job could continue writing objects to S3 after
	// DeletePrefix ran, leaving orphaned objects in S3.
	//
	// Return (done bool, err error) from cleanupWorkspaceArchive and wait until the
	// hold Pod, push Job, and restore Job are all confirmed absent (removed == true)
	// before calling DeletePrefix and removing the Workspace finalizer.
	t.Run("cleans up the archive", func(t *testing.T) {
		t.Parallel()

		t.Run("waits for terminating push job before calling DeletePrefix and removing workspace finalizer", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := newArchiveTestScheme(t)
			now := metav1.Now()

			const keepFinalizer = "example.com/keep"

			ws := &workspacesv1alpha1.Workspace{
				Name:              "delete-race-ws",
				Namespace:         testNamespace,
				UID:               "delete-race-ws-uid",
				DeletionTimestamp: &now,
				Finalizers: []string{
					workspaceFinalizer,
					keepFinalizer,
				},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
					Image:        testRuntimeImage,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("10Gi"),
						Archive: &workspacesv1alpha1.StorageArchiveSpec{
							Enabled: true,
						},
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
						State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
					},
				},
			}

			pushJob := &batchv1.Job{
				Name:       storagearchive.PushJobName(ws),
				Namespace:  testNamespace,
				Finalizers: []string{"example.com/job-running"},
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testArchiveKind,
						Name:       ws.Name,
						UID:        ws.UID,
						Controller: new(true),
					},
				},
			}

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(ws, pushJob).
				WithObjects(ws, pushJob).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				Build()

			archiveClient := &fakeStorageArchiveClient{}
			reconciler := &WorkspaceReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.StorageArchive.ClusterName = testArchiveCluster
					cfg.StorageArchive.Bucket = auditTestArchiveBucket
					cfg.StorageArchive.Region = testArchiveRegion
				}),
				StorageArchive: storagearchive.Config{
					RepoPasswordSecret: testArchiveHMACSecret,
				},
				StorageArchiveClient: archiveClient,
			}

			key := client.ObjectKeyFromObject(ws)
			res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Zero(t, res.RequeueAfter, "the Job watch starts the next pass while the push Job terminates")
			assert.Empty(t, archiveClient.deletedPrefixes, "DeletePrefix must not run while push Job still exists")

			updated := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kubeClient.Get(ctx, key, updated))
			assert.Contains(t, updated.Finalizers, workspaceFinalizer, "Workspace finalizer must stay until archive Jobs are absent")

			// Remove the Job's finalizer so it is confirmed absent.
			terminatingJob := new(batchv1.Job)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(pushJob), terminatingJob))
			terminatingJob.Finalizers = nil
			require.NoError(t, kubeClient.Update(ctx, terminatingJob))
			assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, client.ObjectKeyFromObject(pushJob), new(batchv1.Job))))

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Contains(t, archiveClient.deletedPrefixes, testArchiveCluster+"/"+testNamespace+"/"+ws.Name)

			// Another finalizer keeps the Workspace: the cleared blocker is
			// written first, and the next pass removes the finalizer.
			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			require.NoError(t, kubeClient.Get(ctx, key, updated))
			assert.NotContains(t, updated.Finalizers, workspaceFinalizer, "Workspace finalizer must be removed once cleanup completes")
		})
	})

	// ROOT CAUSE:
	//
	// Archive cleanup deleted the Home PVC and hold Pod by name after observing
	// them. If another object took the same name, the old pass deleted it too.
	// Retrying with a fresh UID still deleted a foreign Pod. A successful Job
	// with the expected name could also falsely authorize Home deletion.
	// Check ownership on each observation and pin each deletion to its UID.
	t.Run("cleans up with the archive identity", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name       string
			state      workspacesv1alpha1.WorkspaceStorageArchiveState
			hold       bool
			foreignJob string
			swapPush   bool
		}{
			{name: "after a successful push", state: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving},
			{name: "when resuming cleanup", state: workspacesv1alpha1.WorkspaceStorageArchiveStateArchived},
			{name: "when cancelling a restore", state: workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring},
			{name: "when releasing a hold Pod", state: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving, hold: true},
			{name: "when deleting the completed push Job", state: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving, swapPush: true},
			{name: "rejects a successful foreign push Job", state: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving, foreignJob: "push"},
			{name: "rejects a successful foreign restore Job", state: workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring, foreignJob: "restore"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx := t.Context()
				scheme := newArchiveTestScheme(t)
				ws := &workspacesv1alpha1.Workspace{
					Name:       "archive-race",
					Namespace:  testNamespace,
					UID:        "archive-race-workspace-uid",
					Finalizers: []string{workspaceFinalizer},
					Spec: workspacesv1alpha1.WorkspaceSpec{
						Image:        testRuntimeImage,
						DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
						Storage: &workspacesv1alpha1.PersistentStorageSpec{
							Size:    resource.MustParse("10Gi"),
							Archive: &workspacesv1alpha1.StorageArchiveSpec{Enabled: true},
						},
					},
					Status: workspacesv1alpha1.WorkspaceStatus{
						HomeVolumeClaimName: "archive-race-home",
						StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
							State:      tc.state,
							SnapshotID: "snapshot",
						},
					},
				}

				claim := &corev1.PersistentVolumeClaim{
					Name:      ws.Status.HomeVolumeClaimName,
					Namespace: ws.Namespace,
					UID:       testArchiveHomeUID,
					Spec: corev1.PersistentVolumeClaimSpec{
						Resources: corev1.VolumeResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceStorage: ws.Spec.Storage.Size},
						},
					},
					Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
				}
				require.NoError(t, controllerutil.SetControllerReference(ws, claim, scheme))

				var target client.Object = claim

				objects := []client.Object{ws, claim}
				switch {
				case tc.foreignJob != "":
					other := ws.DeepCopy()
					other.UID = "previous-workspace"
					job := &batchv1.Job{
						Name:      storagearchive.PushJobName(ws),
						Namespace: ws.Namespace,
						UID:       "foreign-job",
						Status:    batchv1.JobStatus{Succeeded: 1},
					}
					if tc.foreignJob == "restore" {
						ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
						job.Name = storagearchive.RestoreJobName(ws)
					}

					require.NoError(t, controllerutil.SetControllerReference(other, job, scheme))
					objects = append(objects, job)
					target = job
				case tc.hold:
					target = &corev1.Pod{
						Name:      storagearchive.HoldPodName(ws),
						Namespace: ws.Namespace,
						UID:       "hold-uid",
					}
					require.NoError(t, controllerutil.SetControllerReference(ws, target, scheme))
					objects = append(objects, target)
				case tc.state == workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving:
					job := &batchv1.Job{
						Name:      storagearchive.PushJobName(ws),
						UID:       "completed-job",
						Namespace: ws.Namespace,
						Status:    batchv1.JobStatus{Succeeded: 1},
					}
					require.NoError(t, controllerutil.SetControllerReference(ws, job, scheme))
					objects = append(objects, job)
					if tc.swapPush {
						target = job
					}
				}

				replaced := false
				key := client.ObjectKeyFromObject(target)
				kube := fake.NewClientBuilder().WithScheme(scheme).
					WithStatusSubresource(ws, claim, &batchv1.Job{}).
					WithObjects(objects...).
					WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
					WithInterceptorFuncs(interceptor.Funcs{
						Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
							if tc.foreignJob != "" || replaced || client.ObjectKeyFromObject(obj) != key {
								return c.Delete(ctx, obj, opts...)
							}

							// The fake client does not enforce UID preconditions.
							replacement, ok := target.DeepCopyObject().(client.Object)
							require.True(t, ok)

							replaced = true

							replacement.SetUID("replacement")
							replacement.SetOwnerReferences(nil)
							replacement.SetResourceVersion("")
							require.NoError(t, c.Delete(ctx, target))
							require.NoError(t, c.Create(ctx, replacement))

							pre := new(client.DeleteOptions).ApplyOptions(opts).Preconditions
							if pre != nil && pre.UID != nil && *pre.UID == target.GetUID() {
								return apierrors.NewConflict(corev1.Resource("objects"), key.Name, errors.New("UID changed"))
							}

							return c.Delete(ctx, obj, opts...)
						},
					}).Build()
				r := &WorkspaceReconciler{
					Client:    kube,
					APIReader: kube,
					Scheme:    scheme,
					Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
						cfg.StorageArchive.ClusterName = testArchiveCluster
						cfg.StorageArchive.Bucket = testArchiveBucket
						cfg.StorageArchive.Region = testArchiveRegion
					}),
					StorageArchive: storagearchive.Config{
						RepoPasswordSecret: testArchiveHMACSecret,
					},
				}

				req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)}
				if tc.state == workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving && !tc.hold && tc.foreignJob == "" {
					// The first pass records Archived and deletes nothing.
					_, err := r.Reconcile(ctx, req)
					require.NoError(t, err)
					require.False(t, replaced, "delete nothing before Archived is persisted")
				}

				_, err := r.Reconcile(ctx, req)
				if tc.foreignJob != "" {
					require.ErrorContains(t, err, "not controlled by Workspace")
					require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(claim), claim))
					require.NoError(t, kube.Get(ctx, key, target))
					require.NoError(t, kube.Get(ctx, req.NamespacedName, ws))
					assert.Equal(t, tc.state, ws.Status.StorageArchive.State)

					return
				}

				assert.True(t, apierrors.IsConflict(err), "expected a UID conflict, got %v", err)
				require.NoError(t, kube.Get(ctx, key, target))
				assert.Equal(t, types.UID("replacement"), target.GetUID())

				_, err = r.Reconcile(ctx, req)
				if tc.hold || tc.swapPush {
					require.ErrorContains(t, err, "not controlled by Workspace")
					require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(claim), claim))
				} else {
					// Foreign PVCs are reported as a storage conflict on the Workspace.
					require.NoError(t, err)
				}

				require.NoError(t, kube.Get(ctx, key, target))
				require.Equal(t, types.UID("replacement"), target.GetUID())
			})
		}
	})
}
