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
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	testingclock "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	"github.com/nekomeowww/rc/internal/podvolume"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	testArchiveStorageClass    = "topolvm-thin"
	testArchiveProvisioner     = "topolvm.io"
	testArchiveCluster         = "example-cluster"
	testArchiveRegion          = "us-east-2"
	testArchiveBucket          = "workspace-archives-bucket"
	testArchiveHMACSecret      = "test-hmac-secret"
	testArchiveKind            = "Workspace"
	testArchiveHomeUID         = "archive-home-uid"
	testSelectedNodeAnnotation = "volume.kubernetes.io/selected-node"
	testPVCProtectionFinalizer = "kubernetes.io/pvc-protection"
	testRuntimeContainerName   = "rc-kube"
)

type fakeStorageArchiveClient struct {
	mintedPrefixes  []string
	mintedDurations []time.Duration
	deletedPrefixes []string
	mintFunc        func(prefix string, call int) (*storagearchive.Credentials, error)
}

func (f *fakeStorageArchiveClient) MintScopedCredentials(_ context.Context, _, _, prefix string, sessionDuration time.Duration) (*storagearchive.Credentials, error) {
	f.mintedPrefixes = append(f.mintedPrefixes, prefix)
	f.mintedDurations = append(f.mintedDurations, sessionDuration)

	if f.mintFunc != nil {
		return f.mintFunc(prefix, len(f.mintedPrefixes))
	}

	return &storagearchive.Credentials{
		AccessKeyID:     "ASIATESTACCESSKEY",
		SecretAccessKey: "test-secret-key",
		SessionToken:    "test-session-token",
	}, nil
}

func (f *fakeStorageArchiveClient) DeletePrefix(_ context.Context, _, _, prefix string) error {
	f.deletedPrefixes = append(f.deletedPrefixes, prefix)

	return nil
}

func newArchiveTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()

	scheme := newTestScheme(t)

	return scheme
}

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
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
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

			// Mark Archive Job succeeded -> controller deletes Secret, Job, and local PVC.
			job.Status.Succeeded = 1
			job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
			require.NoError(t, kubeClient.Status().Update(ctx, job))

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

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
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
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
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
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
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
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
				UID:       types.UID("uid-restoring-bound-creds"),
			}
			require.NoError(t, controllerutil.SetControllerReference(wsObj, credsSecret, scheme))

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(wsObj, homePVC, &batchv1.Job{}).
				WithObjects(sc.DeepCopy(), wsObj, homePVC, credsSecret).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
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
				UID:       types.UID("uid-restoring-missing-pvc-creds"),
			}
			require.NoError(t, controllerutil.SetControllerReference(wsObj, credsSecret, scheme))

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(wsObj, &batchv1.Job{}).
				WithObjects(sc.DeepCopy(), wsObj, credsSecret).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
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
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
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
			assert.Equal(t, workspaceDependencyRequeue, res.RequeueAfter)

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

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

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

			wsCtx := newTestWorkspaceContext(t, ctx, reconciler, ws)
			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime:       testRCPlatform(t),
				ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
			}
			err := reconciler.archiver().SyncSuspended(wsCtx, &workspace.Workspace{Raw: ws, Plan: resolved}, nil)
			rej, ok := errors.AsType[*reconcilex.ConditionError](err)
			require.True(t, ok)
			assert.Equal(t, "ArchiveConfigInvalid", rej.Reason)
			assert.Zero(t, rej.RequeueAfter)
			applyWorkspaceStatus(wsCtx.Object(), wsCtx.Generation(), resolved, metav1.ConditionFalse, rej.Reason, rej.Message, nil)
			require.NoError(t, wsCtx.Flush(ctx))

			updated := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(ws), updated))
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

			wsCtx := newTestWorkspaceContext(t, ctx, reconciler, ws)
			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime:       testRCPlatform(t),
				ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
			}
			checkpoint := func(reason, message string) error {
				applyWorkspaceStatus(wsCtx.Object(), wsCtx.Generation(), resolved, metav1.ConditionFalse, reason, message, nil)
				return wsCtx.Checkpoint()
			}
			err := reconciler.archiver().SyncSuspended(wsCtx, &workspace.Workspace{Raw: ws, Plan: resolved}, checkpoint)
			require.Equal(t, reconcilex.RequeueAfter(30*time.Second), err)
			require.NoError(t, wsCtx.Flush(ctx))

			updated := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(ws), updated))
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
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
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
			assert.Positive(t, res.RequeueAfter, "must requeue while archive push Job is terminating")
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
					WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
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

func TestStorageArchiveWake(t *testing.T) {
	t.Parallel()

	t.Run("cancels an in-flight Job on wake", func(t *testing.T) {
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
			Name:      "wake-race-ws",
			Namespace: testNamespace,
			UID:       types.UID("wake-race-uid"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image:        "alpine:3.20",
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testArchiveStorageClass,
					Size:             resource.MustParse("1Gi"),
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled: true,
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-wake-race-ws-home",
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
				},
			},
		}

		homePVC := &corev1.PersistentVolumeClaim{
			Name:      "workspace-wake-race-ws-home",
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

		inFlightJob := &batchv1.Job{
			Name:      storagearchive.PushJobName(wsObj),
			Namespace: testNamespace,
			UID:       "in-flight-job",
			Status: batchv1.JobStatus{
				Succeeded: 1,
			},
		}

		require.NoError(t, controllerutil.SetControllerReference(wsObj, inFlightJob, scheme))

		credsSecret := &corev1.Secret{
			Name:      storagearchive.CredsSecretName(wsObj),
			Namespace: testNamespace,
			UID:       types.UID("uid-in-flight-creds"),
		}
		require.NoError(t, controllerutil.SetControllerReference(wsObj, credsSecret, scheme))

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(wsObj, homePVC, &batchv1.Job{}).
			WithObjects(sc, wsObj, homePVC, inFlightJob, credsSecret).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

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
				RepoPasswordSecret: testArchiveHMACSecret,
			},
			StorageArchiveClient: &fakeStorageArchiveClient{},
		}

		key := client.ObjectKeyFromObject(wsObj)

		// First reconcile cancels the in-flight/stale archive Job and deletes the temp Secret before creating the runtime Pod.
		res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		assert.Positive(t, res.RequeueAfter)

		err = kubeClient.Get(ctx, client.ObjectKeyFromObject(inFlightJob), new(batchv1.Job))
		assert.True(t, apierrors.IsNotFound(err), "stale archive Job must be deleted on wake")

		err = kubeClient.Get(ctx, client.ObjectKeyFromObject(credsSecret), new(corev1.Secret))
		assert.True(t, apierrors.IsNotFound(err), "archive creds Secret must be deleted when cancelling archive Job")

		err = kubeClient.Get(ctx, key, new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "runtime Pod must wait until archive Job is gone")

		// Second reconcile now proceeds to create the runtime Pod cleanly.
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		pod := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, key, pod))
		assert.Equal(t, wsObj.Name, pod.Name)
	})

	t.Run("refreshes restore credentials", func(t *testing.T) {
		t.Parallel()

		newRestoreFixture := func(t *testing.T, now time.Time) (
			*testingclock.FakeClock,
			*workspacesv1alpha1.Workspace,
			*fakeStorageArchiveClient,
			client.Client,
			*WorkspaceReconciler,
		) {
			t.Helper()

			scheme := newArchiveTestScheme(t)
			clk := testingclock.NewFakeClock(now)

			mode := storagev1.VolumeBindingWaitForFirstConsumer
			sc := &storagev1.StorageClass{
				Name:              testArchiveStorageClass,
				Provisioner:       testArchiveProvisioner,
				VolumeBindingMode: &mode,
			}

			wsObj := &workspacesv1alpha1.Workspace{
				Name:      "restore-sts-ws",
				Namespace: testNamespace,
				UID:       types.UID("restore-sts-uid"),
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image:        testRuntimeImage,
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						StorageClassName: sc.Name,
						Size:             resource.MustParse("20Gi"),
						Archive: &workspacesv1alpha1.StorageArchiveSpec{
							Enabled: true,
						},
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: "workspace-restore-sts-ws-home",
					StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
						State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
						SnapshotID: "snap-restore-1",
					},
				},
			}

			homePVC := &corev1.PersistentVolumeClaim{
				Name:      "workspace-restore-sts-ws-home",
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
				Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
			}

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(wsObj, homePVC, &batchv1.Job{}).
				WithObjects(sc, wsObj, homePVC).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
				Build()

			archiveClient := &fakeStorageArchiveClient{
				mintFunc: func(_ string, call int) (*storagearchive.Credentials, error) {
					return &storagearchive.Credentials{
						AccessKeyID:     fmt.Sprintf("ASIATEST%d", call),
						SecretAccessKey: fmt.Sprintf("secret-%d", call),
						SessionToken:    fmt.Sprintf("token-%d", call),
						Expiration:      clk.Now().UTC().Add(time.Hour),
					}, nil
				},
			}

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
					RepoPasswordSecret: testArchiveHMACSecret,
				},
				StorageArchiveClient: archiveClient,
			}

			return clk, wsObj, archiveClient, kubeClient, reconciler
		}

		t.Run("RefreshesWhenExpiringWithinMarginAndOnCrashLoopBackOff", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
			clk, wsObj, archiveClient, kubeClient, reconciler := newRestoreFixture(t, start)
			key := client.ObjectKeyFromObject(wsObj)

			// Initial reconcile creates the runtime Pod with restore-home and mints STS token #1 (expires 13:00).
			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.Len(t, archiveClient.mintedPrefixes, 1)

			secret := new(corev1.Secret)
			secretKey := client.ObjectKey{Namespace: testNamespace, Name: storagearchive.CredsSecretName(wsObj)}
			require.NoError(t, kubeClient.Get(ctx, secretKey, secret))
			assert.Equal(t, "token-1", string(secret.Data[storagearchive.SecretKeySessionToken]))
			assert.Equal(t, start.Add(time.Hour).Format(time.RFC3339), secret.Annotations[storagearchive.CredsExpiresAtAnnotation])

			// 10 minutes later (50m left > 10m margin): must NOT re-mint, and should requeue at refresh margin (40m).
			clk.Step(10 * time.Minute)

			res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Len(t, archiveClient.mintedPrefixes, 1, "fresh STS token should not be re-minted")
			assert.Equal(t, 40*time.Minute, res.RequeueAfter)

			// Advance to 52 minutes (8m left <= 10m margin) while restore-home is still waiting.
			clk.Step(42 * time.Minute)

			pod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, key, pod))
			pod.Status.Phase = corev1.PodPending
			pod.Status.InitContainerStatuses = []corev1.ContainerStatus{
				{
					Name: storagearchive.RestoreInitName,
					State: corev1.ContainerState{
						Waiting: &corev1.ContainerStateWaiting{Reason: "PodInitializing"},
					},
				},
			}
			require.NoError(t, kubeClient.Status().Update(ctx, pod))

			res, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.Len(t, archiveClient.mintedPrefixes, 2, "expiring STS token must be refreshed")
			assert.Equal(t, 50*time.Minute, res.RequeueAfter)

			require.NoError(t, kubeClient.Get(ctx, secretKey, secret))
			assert.Equal(t, "token-2", string(secret.Data[storagearchive.SecretKeySessionToken]))
			assert.Equal(t, clk.Now().UTC().Add(time.Hour).Format(time.RFC3339), secret.Annotations[storagearchive.CredsExpiresAtAnnotation])

			// Advance past token #2 expiry and put restore-home into CrashLoopBackOff (exit code 1).
			clk.Step(65 * time.Minute)

			require.NoError(t, kubeClient.Get(ctx, key, pod))
			pod.Status.InitContainerStatuses = []corev1.ContainerStatus{
				{
					Name: storagearchive.RestoreInitName,
					State: corev1.ContainerState{
						Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"},
					},
					LastTerminationState: corev1.ContainerState{
						Terminated: &corev1.ContainerStateTerminated{ExitCode: 1},
					},
				},
			}
			require.NoError(t, kubeClient.Status().Update(ctx, pod))

			res, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.Len(t, archiveClient.mintedPrefixes, 3, "expired STS token must be refreshed during CrashLoopBackOff")
			assert.Equal(t, 50*time.Minute, res.RequeueAfter)

			require.NoError(t, kubeClient.Get(ctx, secretKey, secret))
			assert.Equal(t, "token-3", string(secret.Data[storagearchive.SecretKeySessionToken]))
		})

		t.Run("RecreatesMissingCredsSecretWhileRestoring", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
			_, wsObj, archiveClient, kubeClient, reconciler := newRestoreFixture(t, start)
			key := client.ObjectKeyFromObject(wsObj)

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.Len(t, archiveClient.mintedPrefixes, 1)

			secretKey := client.ObjectKey{Namespace: testNamespace, Name: storagearchive.CredsSecretName(wsObj)}
			secret := new(corev1.Secret)
			require.NoError(t, kubeClient.Get(ctx, secretKey, secret))
			require.NoError(t, kubeClient.Delete(ctx, secret))

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.Len(t, archiveClient.mintedPrefixes, 2)

			recreated := new(corev1.Secret)
			require.NoError(t, kubeClient.Get(ctx, secretKey, recreated))
			assert.Equal(t, "token-2", string(recreated.Data[storagearchive.SecretKeySessionToken]))
		})

		t.Run("SkipsRefreshAfterRestoreInitSucceeded", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
			clk, wsObj, archiveClient, kubeClient, reconciler := newRestoreFixture(t, start)
			key := client.ObjectKeyFromObject(wsObj)

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.Len(t, archiveClient.mintedPrefixes, 1)

			clk.Step(2 * time.Hour)

			pod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, key, pod))
			pod.Status.InitContainerStatuses = []corev1.ContainerStatus{
				{
					Name: storagearchive.RestoreInitName,
					State: corev1.ContainerState{
						Terminated: &corev1.ContainerStateTerminated{ExitCode: 0},
					},
				},
			}
			require.NoError(t, kubeClient.Status().Update(ctx, pod))

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Len(t, archiveClient.mintedPrefixes, 1, "completed restore-home must not trigger STS refresh")
		})

		t.Run("SkipsRefreshForStaticCredentials", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
			clk, wsObj, archiveClient, kubeClient, reconciler := newRestoreFixture(t, start)
			archiveClient.mintFunc = func(_ string, _ int) (*storagearchive.Credentials, error) {
				return &storagearchive.Credentials{
					AccessKeyID:     "AKIASTATIC",
					SecretAccessKey: "static-secret",
				}, nil
			}

			key := client.ObjectKeyFromObject(wsObj)

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.Len(t, archiveClient.mintedPrefixes, 1)

			secret := new(corev1.Secret)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.CredsSecretName(wsObj)}, secret))
			assert.Empty(t, secret.Annotations[storagearchive.CredsExpiresAtAnnotation])

			clk.Step(2 * time.Hour)

			res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Len(t, archiveClient.mintedPrefixes, 1, "static credentials must never be refreshed")
			assert.Zero(t, res.RequeueAfter)
		})

		t.Run("HotReloadedManagerConfigUpdatesMintSessionDuration", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
			clk, wsObj, archiveClient, kubeClient, reconciler := newRestoreFixture(t, start)

			initialYAML := "storageArchive:\n  clusterName: example-cluster\n  bucket: workspace-archives-bucket\n  region: us-east-2\n"
			store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte(initialYAML), "rv-1")
			require.NoError(t, err)

			reconciler.Config = store
			key := client.ObjectKeyFromObject(wsObj)

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.Equal(t, []time.Duration{time.Hour}, archiveClient.mintedDurations)

			// Hot-reload sessionDuration to 2h and advance past refresh margin.
			_, err = store.ReloadFromYAML([]byte(initialYAML+"  sessionDuration: 2h\n"), "rv-2")
			require.NoError(t, err)

			clk.Step(55 * time.Minute)

			pod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, key, pod))
			pod.Status.Phase = corev1.PodPending
			require.NoError(t, kubeClient.Status().Update(ctx, pod))

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Equal(t, []time.Duration{time.Hour, 2 * time.Hour}, archiveClient.mintedDurations)
		})
	})

	t.Run("runs the restore Job of a standalone runc Workspace", func(t *testing.T) {
		t.Parallel()

		newArchivedWorkspaceFixture := func(
			t *testing.T,
			name string,
			runtimeClass string,
			volumeMode corev1.PersistentVolumeMode,
			configYAML string,
		) (*testingclock.FakeClock, *workspacesv1alpha1.Workspace, *fakeStorageArchiveClient, client.Client, *WorkspaceReconciler) {
			t.Helper()

			scheme := newArchiveTestScheme(t)
			now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
			clk := testingclock.NewFakeClock(now)
			archivedAt := metav1.NewTime(now.Add(-2 * time.Hour))

			var rcPtr *string
			if runtimeClass != "" {
				rcPtr = new(runtimeClass)
			}

			wsObj := &workspacesv1alpha1.Workspace{
				Name:       name,
				Namespace:  testNamespace,
				UID:        types.UID("uid-" + name),
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					RuntimeClassName: rcPtr,
					NodeSelector:     map[string]string{"topology.kubernetes.io/zone": "us-east-2a"},
					Tolerations: []corev1.Toleration{
						{Key: "workload", Operator: corev1.TolerationOpEqual, Value: "devices", Effect: corev1.TaintEffectNoSchedule},
					},
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size:       resource.MustParse("10Gi"),
						VolumeMode: &volumeMode,
						Archive:    &workspacesv1alpha1.StorageArchiveSpec{Enabled: true},
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: name + "-home",
					StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
						State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
						SnapshotID: "snap-abc123",
						ArchivedAt: &archivedAt,
					},
				},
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
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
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

			return clk, wsObj, archiveClient, kubeClient, reconciler
		}

		const gvisorJobRolloutYAML = `
apiVersion: config.rc.ayaka.io/v1alpha1
storageArchive:
  clusterName: example-cluster
  bucket: example-bucket
  region: us-east-2
  restoreMode: pod
rollouts:
  archiveRestoreMode:
    rules:
      - name: gvisor-runc-restore
        matchRuntimeClasses: ["gvisor"]
        value: job
`

		t.Run("FilesystemHomePVCFullLifecycle", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			clk, wsObj, archiveClient, kubeClient, reconciler := newArchivedWorkspaceFixture(
				t,
				"ws-job-fs",
				"gvisor",
				corev1.PersistentVolumeFilesystem,
				gvisorJobRolloutYAML,
			)
			key := client.ObjectKeyFromObject(wsObj)

			// 1. Wake from Archived -> creates standalone runc Job, no runtime Pod yet.
			res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Equal(t, workspaceDependencyRequeue, res.RequeueAfter)

			job := new(batchv1.Job)
			jobKey := client.ObjectKey{Namespace: testNamespace, Name: storagearchive.RestoreJobName(wsObj)}
			require.NoError(t, kubeClient.Get(ctx, jobKey, job))
			assert.Nil(t, job.Spec.Template.Spec.RuntimeClassName, "restore Job must run on native host runc")
			assert.Equal(t, map[string]string{"topology.kubernetes.io/zone": "us-east-2a"}, job.Spec.Template.Spec.NodeSelector)
			require.Len(t, job.Spec.Template.Spec.Tolerations, 1)
			assert.Equal(t, "workload", job.Spec.Template.Spec.Tolerations[0].Key)
			require.NotNil(t, job.Spec.Template.Spec.SecurityContext)
			require.NotNil(t, job.Spec.Template.Spec.SecurityContext.RunAsUser)
			assert.Equal(t, rcplatform.AgentUserID, *job.Spec.Template.Spec.SecurityContext.RunAsUser)
			assert.Empty(t, job.Spec.Template.Spec.InitContainers)
			require.Len(t, job.Spec.Template.Spec.Containers, 1)
			assert.Equal(t, storagearchive.RestoreInitName, job.Spec.Template.Spec.Containers[0].Name)

			pod := new(corev1.Pod)
			err = kubeClient.Get(ctx, key, pod)
			assert.True(t, apierrors.IsNotFound(err), "runtime Pod must not be created while restore Job is running")

			secret := new(corev1.Secret)
			secretKey := client.ObjectKey{Namespace: testNamespace, Name: storagearchive.CredsSecretName(wsObj)}
			require.NoError(t, kubeClient.Get(ctx, secretKey, secret))
			assert.Len(t, archiveClient.mintedPrefixes, 1)

			// 2. Advance clock past STS refresh margin -> refreshes creds while Job is still running.
			clk.Step(55 * time.Minute)

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Len(t, archiveClient.mintedPrefixes, 2, "expiring STS creds must be refreshed while restore Job runs")

			// 3. Complete restore Job -> deletes Job + creds Secret, transitions to Active, creates runtime Pod WITHOUT restore-home.
			require.NoError(t, kubeClient.Get(ctx, jobKey, job))
			job.Status.Succeeded = 1
			job.Status.Conditions = []batchv1.JobCondition{
				{Type: batchv1.JobComplete, Status: corev1.ConditionTrue},
			}
			require.NoError(t, kubeClient.Status().Update(ctx, job))

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			err = kubeClient.Get(ctx, jobKey, new(batchv1.Job))
			assert.True(t, apierrors.IsNotFound(err), "completed restore Job must be deleted")

			err = kubeClient.Get(ctx, secretKey, new(corev1.Secret))
			assert.True(t, apierrors.IsNotFound(err), "creds Secret must be deleted after restore Job completes")

			// Next reconcile confirms the restore Job is absent and creates the runtime Pod.
			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			require.NoError(t, kubeClient.Get(ctx, key, pod))
			require.NotNil(t, pod.Spec.RuntimeClassName)
			assert.Equal(t, "gvisor", *pod.Spec.RuntimeClassName)
			assert.False(t, storagearchive.PodHasRestoreInitContainer(pod), "runtime Pod must NOT have restore-home initContainer after restore Job completed")

			updatedWS := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kubeClient.Get(ctx, key, updatedWS))
			require.NotNil(t, updatedWS.Status.StorageArchive)
			assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateActive, updatedWS.Status.StorageArchive.State)
			assert.Equal(t, "snap-abc123", updatedWS.Status.StorageArchive.SnapshotID)
		})

		t.Run("BlockHomePVCFullLifecycle", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			_, wsObj, _, kubeClient, reconciler := newArchivedWorkspaceFixture(
				t,
				"ws-job-block",
				"gvisor",
				corev1.PersistentVolumeBlock,
				gvisorJobRolloutYAML,
			)
			key := client.ObjectKeyFromObject(wsObj)

			// 1. Wake creates standalone runc Job with RW mount-home sidecar.
			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			job := new(batchv1.Job)
			jobKey := client.ObjectKey{Namespace: testNamespace, Name: storagearchive.RestoreJobName(wsObj)}
			require.NoError(t, kubeClient.Get(ctx, jobKey, job))
			assert.Nil(t, job.Spec.Template.Spec.RuntimeClassName)
			require.Len(t, job.Spec.Template.Spec.InitContainers, 1)
			assert.Equal(t, "mount-home", job.Spec.Template.Spec.InitContainers[0].Name)
			assert.NotContains(t, job.Spec.Template.Spec.InitContainers[0].Args, "--read-only", "restore Job mount-home sidecar must mount RW")

			require.Len(t, job.Spec.Template.Spec.Containers, 1)
			restoreContainer := job.Spec.Template.Spec.Containers[0]
			assert.Equal(t, storagearchive.RestoreInitName, restoreContainer.Name)
			require.Len(t, restoreContainer.VolumeMounts, 2)
			assert.False(t, restoreContainer.VolumeMounts[0].ReadOnly)
			assert.Equal(t, storagearchive.KopiaTmpMountPath, restoreContainer.VolumeMounts[1].MountPath)

			// 2. Complete Job -> runtime Pod created without restore-home.
			job.Status.Succeeded = 1
			job.Status.Conditions = []batchv1.JobCondition{
				{Type: batchv1.JobComplete, Status: corev1.ConditionTrue},
			}
			require.NoError(t, kubeClient.Status().Update(ctx, job))

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			// Next reconcile confirms the restore Job is absent and creates the runtime Pod.
			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			pod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, key, pod))
			assert.False(t, storagearchive.PodHasRestoreInitContainer(pod))
		})

		t.Run("SuspendMidRestoreCancelsJobDeletesPartialPVCAndReturnsToArchived", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			_, wsObj, _, kubeClient, reconciler := newArchivedWorkspaceFixture(
				t,
				"ws-job-suspend",
				"gvisor",
				corev1.PersistentVolumeFilesystem,
				gvisorJobRolloutYAML,
			)
			key := client.ObjectKeyFromObject(wsObj)

			// Start restore Job.
			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			jobKey := client.ObjectKey{Namespace: testNamespace, Name: storagearchive.RestoreJobName(wsObj)}
			require.NoError(t, kubeClient.Get(ctx, jobKey, new(batchv1.Job)))

			// Suspend mid-restore.
			require.NoError(t, kubeClient.Get(ctx, key, wsObj))
			wsObj.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
			require.NoError(t, kubeClient.Update(ctx, wsObj))

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, jobKey, new(batchv1.Job))), "restore Job must be deleted on suspend")
			assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.CredsSecretName(wsObj)}, new(corev1.Secret))), "creds Secret must be deleted on suspend")
			assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: wsObj.Name + "-home"}, new(corev1.PersistentVolumeClaim))), "partial PVC must be deleted on suspend")

			require.NoError(t, kubeClient.Get(ctx, key, wsObj))
			require.NotNil(t, wsObj.Status.StorageArchive)
			assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchived, wsObj.Status.StorageArchive.State)
			assert.Equal(t, "snap-abc123", wsObj.Status.StorageArchive.SnapshotID)
		})

		t.Run("RestoreJobFailureReportsDegradedAndRecreatesOnRetry", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			clk, wsObj, _, kubeClient, reconciler := newArchivedWorkspaceFixture(
				t,
				"ws-job-fail",
				"gvisor",
				corev1.PersistentVolumeFilesystem,
				gvisorJobRolloutYAML,
			)
			key := client.ObjectKeyFromObject(wsObj)

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			job := new(batchv1.Job)
			jobKey := client.ObjectKey{Namespace: testNamespace, Name: storagearchive.RestoreJobName(wsObj)}
			require.NoError(t, kubeClient.Get(ctx, jobKey, job))
			job.Status.Conditions = []batchv1.JobCondition{
				{Type: batchv1.JobFailed, Status: corev1.ConditionTrue},
			}
			require.NoError(t, kubeClient.Status().Update(ctx, job))

			res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Equal(t, 30*time.Second, res.RequeueAfter)
			assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, jobKey, new(batchv1.Job))), "failed restore Job must be deleted for retry")

			require.NoError(t, kubeClient.Get(ctx, key, wsObj))
			require.NotNil(t, wsObj.Status.StorageArchive)
			assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring, wsObj.Status.StorageArchive.State)
			assert.Contains(t, wsObj.Status.StorageArchive.LastError, "archive restore Job failed")

			// An immediate watch-triggered reconcile during backoff must wait rather than recreating the Job.
			res, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Equal(t, 30*time.Second, res.RequeueAfter)
			assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, jobKey, new(batchv1.Job))), "restore Job must not be recreated before backoff expires")

			// Advancing past backoff recreates the restore Job.
			clk.Step(30 * time.Second)

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.NoError(t, kubeClient.Get(ctx, jobKey, job))

			// A second consecutive failure doubles the backoff to 1m.
			job.Status.Conditions = []batchv1.JobCondition{
				{Type: batchv1.JobFailed, Status: corev1.ConditionTrue},
			}
			require.NoError(t, kubeClient.Status().Update(ctx, job))

			res, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Equal(t, time.Minute, res.RequeueAfter)
		})

		t.Run("DefaultPodModeRemainsUnchanged", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			_, wsObj, _, kubeClient, reconciler := newArchivedWorkspaceFixture(
				t,
				"ws-pod-mode",
				"kata-clh",
				corev1.PersistentVolumeFilesystem,
				gvisorJobRolloutYAML,
			)
			key := client.ObjectKeyFromObject(wsObj)

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.RestoreJobName(wsObj)}, new(batchv1.Job))), "pod mode must not create restore Job")

			pod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, key, pod))
			assert.True(t, storagearchive.PodHasRestoreInitContainer(pod), "pod mode must inject restore-home initContainer")
		})
	})

	// ROOT CAUSE:
	//
	// completeArchiveRestoreJob deleted the restore Job before persisting
	// Status.StorageArchive.State=Active and discarded the `removed` return value
	// from deleteArchiveRestoreJob. If a subsequent step failed, the next reconcile
	// saw State=Restoring with no restore Job and restarted restore from scratch;
	// if the restore Job was still terminating, the reconciler fell through and
	// created the runtime Pod concurrently with the terminating restore Job.
	//
	// Persist State=Active to Workspace.Status before deleting the restore Job, and
	// wait for deleteArchiveRestoreJob to confirm removed==true before creating the
	// runtime Pod.
	t.Run("completes the restore Job", func(t *testing.T) {
		t.Parallel()

		t.Run("persists active state before deleting restore job and waits for removal before creating runtime pod", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := newArchiveTestScheme(t)
			archivedAt := metav1.NewTime(time.Now().Add(-time.Hour).UTC().Truncate(time.Second))

			ws := &workspacesv1alpha1.Workspace{
				Name:       "restore-order-ws",
				Namespace:  testNamespace,
				UID:        "restore-order-ws-uid",
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
					Image:        testRuntimeImage,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("10Gi"),
						Archive: &workspacesv1alpha1.StorageArchiveSpec{
							Enabled: true,
						},
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: "workspace-restore-order-ws-home",
					StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
						State:      workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
						SnapshotID: "snap-order-1",
						ArchivedAt: &archivedAt,
					},
				},
			}

			homePVC := &corev1.PersistentVolumeClaim{
				Name:      "workspace-restore-order-ws-home",
				Namespace: testNamespace,
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testArchiveKind,
						Name:       ws.Name,
						UID:        ws.UID,
						Controller: new(true),
					},
				},
				Spec: corev1.PersistentVolumeClaimSpec{
					AccessModes: []corev1.PersistentVolumeAccessMode{
						corev1.ReadWriteOnce,
					},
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

			restoreJob := &batchv1.Job{
				Name:       storagearchive.RestoreJobName(ws),
				Namespace:  testNamespace,
				Finalizers: []string{"example.com/keep-terminating"},
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testArchiveKind,
						Name:       ws.Name,
						UID:        ws.UID,
						Controller: new(true),
					},
				},
				Status: batchv1.JobStatus{
					Succeeded: 1,
					Conditions: []batchv1.JobCondition{
						{
							Type:   batchv1.JobComplete,
							Status: corev1.ConditionTrue,
						},
					},
				},
			}

			var stateAtJobDelete workspacesv1alpha1.WorkspaceStorageArchiveState

			baseClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(ws, homePVC, restoreJob).
				WithObjects(ws, homePVC, restoreJob).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
				Build()

			wrappedClient := interceptor.NewClient(baseClient, interceptor.Funcs{
				Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					if job, ok := obj.(*batchv1.Job); ok && job.Name == storagearchive.RestoreJobName(ws) {
						latest := new(workspacesv1alpha1.Workspace)
						err := c.Get(ctx, client.ObjectKeyFromObject(ws), latest)
						if err == nil && latest.Status.StorageArchive != nil {
							stateAtJobDelete = latest.Status.StorageArchive.State
						}
					}

					return c.Delete(ctx, obj, opts...)
				},
			})

			reconciler := &WorkspaceReconciler{
				Client:    wrappedClient,
				APIReader: wrappedClient,
				Scheme:    scheme,
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.StorageArchive.ClusterName = testArchiveCluster
					cfg.StorageArchive.Bucket = auditTestArchiveBucket
					cfg.StorageArchive.Region = testArchiveRegion
					cfg.StorageArchive.RestoreMode = auditTestRestoreModeJob
				}),
				StorageArchive: storagearchive.Config{
					RepoPasswordSecret: testArchiveHMACSecret,
				},
				StorageArchiveClient: &fakeStorageArchiveClient{},
			}

			key := client.ObjectKeyFromObject(ws)
			res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Positive(t, res.RequeueAfter, "must requeue while restore Job is terminating")
			assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateActive, stateAtJobDelete, "State=Active must be persisted before deleting restore Job")
			assert.True(t, apierrors.IsNotFound(baseClient.Get(ctx, key, new(corev1.Pod))), "runtime Pod must not be created while restore Job still exists")

			// A second reconcile while the restore Job is still terminating (now with State=Active)
			// must still wait for the restore Job to be absent before creating the runtime Pod.
			res, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Positive(t, res.RequeueAfter)
			assert.True(t, apierrors.IsNotFound(baseClient.Get(ctx, key, new(corev1.Pod))), "runtime Pod must still wait until restore Job is confirmed absent")

			// Clear finalizer so the restore Job is fully removed, then reconcile.
			terminatingJob := new(batchv1.Job)
			require.NoError(t, baseClient.Get(ctx, client.ObjectKeyFromObject(restoreJob), terminatingJob))
			terminatingJob.Finalizers = nil
			require.NoError(t, baseClient.Update(ctx, terminatingJob))
			assert.True(t, apierrors.IsNotFound(baseClient.Get(ctx, client.ObjectKeyFromObject(restoreJob), new(batchv1.Job))))

			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.NoError(t, baseClient.Get(ctx, key, new(corev1.Pod)), "runtime Pod must be created once restore Job is absent")
		})
	})

	// ROOT CAUSE:
	//
	// WorkspaceReconciler.Reconcile ran admitWorktreeMounts and Repository
	// gate.Acquire BEFORE deleteArchiveHoldPod, deleteArchivePushJob,
	// reconcileArchiveRestoreJob, and prepareArchiveRestore. Every 2s requeue while
	// waking an archived Workspace acquired and then released (at the top of the
	// next reconcile) Worktree and Repository locks. In addition, when Repository
	// admission failed, the reconciler called releaseRepositoryMounts but forgot
	// to call releaseWorktreeMounts, stranding Worktree holders.
	//
	// Run archive hold-pod cleanup, push-job cancellation, restore-job
	// reconciliation, and restore preparation BEFORE acquiring Worktree/Repository
	// locks, and release Worktree mounts when Repository admission fails.
	t.Run("orders the wake locks", func(t *testing.T) {
		t.Parallel()

		t.Run("does not acquire worktree locks while archive restore job is running", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := newArchiveTestScheme(t)
			archivedAt := metav1.NewTime(time.Now().Add(-time.Hour).UTC().Truncate(time.Second))

			wt := &repositoriesv1alpha1.Worktree{
				Name:      "wake-wt",
				Namespace: testNamespace,
				UID:       "wake-wt-uid",
				Status: repositoriesv1alpha1.WorktreeStatus{
					VolumeClaimName: "wake-wt-pvc",
					WorktreePath:    repositoryRootMountPath,
					Conditions: []metav1.Condition{
						{
							Type:   repositoriesv1alpha1.WorktreeConditionReady,
							Status: metav1.ConditionTrue,
							Reason: auditTestReadyReason,
						},
					},
				},
			}

			ws := &workspacesv1alpha1.Workspace{
				Name:       "wake-lock-ws",
				Namespace:  testNamespace,
				UID:        "wake-lock-ws-uid",
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
					Image:        testRuntimeImage,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("10Gi"),
						Archive: &workspacesv1alpha1.StorageArchiveSpec{
							Enabled: true,
						},
					},
					Mounts: []workspacesv1alpha1.WorkspaceMount{
						{
							Name: auditTestMountName,
							Path: auditTestMountName,
							WorktreeRef: &workspacesv1alpha1.LocalReference{
								Name: wt.Name,
							},
						},
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: "workspace-wake-lock-ws-home",
					StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
						State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
						SnapshotID: "snap-wake-lock-1",
						ArchivedAt: &archivedAt,
					},
				},
			}

			homePVC := &corev1.PersistentVolumeClaim{
				Name:      "workspace-wake-lock-ws-home",
				Namespace: testNamespace,
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testArchiveKind,
						Name:       ws.Name,
						UID:        ws.UID,
						Controller: new(true),
					},
				},
				Spec: corev1.PersistentVolumeClaimSpec{
					AccessModes: []corev1.PersistentVolumeAccessMode{
						corev1.ReadWriteOnce,
					},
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

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(ws, homePVC, wt, &batchv1.Job{}).
				WithObjects(ws, homePVC, wt).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
				Build()

			reconciler := &WorkspaceReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.StorageArchive.ClusterName = testArchiveCluster
					cfg.StorageArchive.Bucket = auditTestArchiveBucket
					cfg.StorageArchive.Region = testArchiveRegion
					cfg.StorageArchive.RestoreMode = auditTestRestoreModeJob
				}),
				StorageArchive: storagearchive.Config{
					RepoPasswordSecret: testArchiveHMACSecret,
				},
				StorageArchiveClient: &fakeStorageArchiveClient{},
			}

			_, err := reconciler.Reconcile(ctx, reconcile.Request{
				NamespacedName: client.ObjectKeyFromObject(ws),
			})
			require.NoError(t, err)

			// Restore Job must have been created, and the Worktree must NOT have acquired a holder lock.
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.RestoreJobName(ws)}, new(batchv1.Job)))
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(wt), wt))
			state, err := worktrees.Decode(wt)
			require.NoError(t, err)
			assert.Empty(t, state.Holders, "Worktree lock must not be acquired while archive restore Job is running")
		})

		t.Run("releases worktree mounts when repository admission fails", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := newArchiveTestScheme(t)

			wt := &repositoriesv1alpha1.Worktree{
				Name:      "repo-fail-wt",
				Namespace: testNamespace,
				UID:       "repo-fail-wt-uid",
				Status: repositoriesv1alpha1.WorktreeStatus{
					VolumeClaimName: "repo-fail-wt-pvc",
					WorktreePath:    repositoryRootMountPath,
					Conditions: []metav1.Condition{
						{
							Type:   repositoriesv1alpha1.WorktreeConditionReady,
							Status: metav1.ConditionTrue,
							Reason: auditTestReadyReason,
						},
					},
				},
			}

			// Repository is Ready, but its deletion fence / exclusive holder is set
			// via a deleting timestamp so gate.Acquire returns not admitted.
			now := metav1.Now()
			repo := &repositoriesv1alpha1.Repository{
				Name:              "busy-repo",
				Namespace:         testNamespace,
				UID:               "busy-repo-uid",
				DeletionTimestamp: &now,
				Finalizers:        []string{"example.com/keep"},
				Status: repositoriesv1alpha1.RepositoryStatus{
					VolumeClaimName: "busy-repo-pvc",
					Conditions: []metav1.Condition{
						{
							Type:   repositoriesv1alpha1.RepositoryConditionStorageReady,
							Status: metav1.ConditionTrue,
							Reason: auditTestReadyReason,
						},
					},
				},
			}

			ws := &workspacesv1alpha1.Workspace{
				Name:       "repo-fail-ws",
				Namespace:  testNamespace,
				UID:        "repo-fail-ws-uid",
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
					Image:        testRuntimeImage,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("10Gi"),
					},
					Mounts: []workspacesv1alpha1.WorkspaceMount{
						{
							Name: auditTestMountName,
							Path: auditTestMountName,
							WorktreeRef: &workspacesv1alpha1.LocalReference{
								Name: wt.Name,
							},
						},
						{
							Name: "repo",
							Path: "repo",
							RepositoryRef: &workspacesv1alpha1.LocalReference{
								Name: repo.Name,
							},
						},
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: "workspace-repo-fail-ws-home",
				},
			}

			homePVC := &corev1.PersistentVolumeClaim{
				Name:      "workspace-repo-fail-ws-home",
				Namespace: testNamespace,
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testArchiveKind,
						Name:       ws.Name,
						UID:        ws.UID,
						Controller: new(true),
					},
				},
				Spec: corev1.PersistentVolumeClaimSpec{
					AccessModes: []corev1.PersistentVolumeAccessMode{
						corev1.ReadWriteOnce,
					},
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

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(ws, homePVC, wt, repo).
				WithObjects(ws, homePVC, wt, repo).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
				Build()

			reconciler := &WorkspaceReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
				Config:    newTestManagerConfigStore(t),
			}

			_, err := reconciler.Reconcile(ctx, reconcile.Request{
				NamespacedName: client.ObjectKeyFromObject(ws),
			})
			require.NoError(t, err)

			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(wt), wt))
			state, err := worktrees.Decode(wt)
			require.NoError(t, err)
			assert.Empty(t, state.Holders, "Worktree holders must be released when Repository admission fails")
		})
	})

	t.Run("deletes the hold Pod asynchronously on a block RWO wake", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name               string
			volumeMode         corev1.PersistentVolumeMode
			accessMode         corev1.PersistentVolumeAccessMode
			expectImmediatePod bool
		}{
			{
				name:               "BlockRWOCreatesRuntimePodImmediately",
				volumeMode:         corev1.PersistentVolumeBlock,
				accessMode:         corev1.ReadWriteOnce,
				expectImmediatePod: true,
			},
			{
				name:               "FilesystemRWOWaitsSynchronously",
				volumeMode:         corev1.PersistentVolumeFilesystem,
				accessMode:         corev1.ReadWriteOnce,
				expectImmediatePod: false,
			},
			{
				name:               "BlockRWOPWaitsSynchronously",
				volumeMode:         corev1.PersistentVolumeBlock,
				accessMode:         corev1.ReadWriteOncePod,
				expectImmediatePod: false,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				scheme := newWarmWakeTestScheme(t)
				ws := &workspacesv1alpha1.Workspace{
					Name:       "ws-wake",
					Namespace:  testNamespace,
					UID:        types.UID("uid-ws-wake"),
					Finalizers: []string{workspaceFinalizer},
					Spec: workspacesv1alpha1.WorkspaceSpec{
						DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
						Storage: &workspacesv1alpha1.PersistentStorageSpec{
							Archive: &workspacesv1alpha1.StorageArchiveSpec{Enabled: true},
						},
					},
					Status: workspacesv1alpha1.WorkspaceStatus{
						HomeVolumeClaimName: "ws-wake-home",
						StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
							State: workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
						},
					},
				}

				homePVC := &corev1.PersistentVolumeClaim{
					Name:      "ws-wake-home",
					Namespace: testNamespace,
					Spec: corev1.PersistentVolumeClaimSpec{
						AccessModes: []corev1.PersistentVolumeAccessMode{tc.accessMode},
						VolumeMode:  ptr.To(tc.volumeMode),
						Resources: corev1.VolumeResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
						},
					},
					Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
				}
				require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

				holdPod := &corev1.Pod{
					Name:       storagearchive.HoldPodName(ws),
					Namespace:  testNamespace,
					Finalizers: []string{"test.example.com/hold"},
				}
				require.NoError(t, controllerutil.SetControllerReference(ws, holdPod, scheme))

				fc := fake.NewClientBuilder().
					WithScheme(scheme).
					WithStatusSubresource(ws, homePVC).
					WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
					WithObjects(ws, homePVC, holdPod).
					Build()

				r := &WorkspaceReconciler{
					Client:    fc,
					APIReader: fc,
					Scheme:    scheme,
					Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
						cfg.Runtime.RunnerImage = testWarmWakeRunnerImage
						cfg.Runtime.RCKubeImage = testWarmWakeRCKubeImage
					}),
				}

				res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
				require.NoError(t, err)

				// In all cases, delete must have been requested on the hold Pod.
				gotHold := new(corev1.Pod)
				require.NoError(t, fc.Get(context.Background(), client.ObjectKeyFromObject(holdPod), gotHold))
				assert.False(t, gotHold.DeletionTimestamp.IsZero(), "archive-hold Pod deletion must be triggered")

				runtimePod := new(corev1.Pod)
				podErr := fc.Get(context.Background(), client.ObjectKeyFromObject(ws), runtimePod)

				if tc.expectImmediatePod {
					require.NoError(t, podErr, "Block RWO wake should create runtime Pod in the same Reconcile")
					assert.Zero(t, res.RequeueAfter)
				} else {
					assert.True(t, apierrors.IsNotFound(podErr), "non-Block or RWOP wake must wait for hold Pod removal")
					assert.Equal(t, workspaceDependencyRequeue, res.RequeueAfter)
				}
			})
		}
	})

	t.Run("skips deleting the credentials Secret on a ready warm wake", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name         string
			archiveState workspacesv1alpha1.WorkspaceStorageArchiveState
			expectDelete bool
		}{
			{
				name:         "WarmSuspendedSkipsDelete",
				archiveState: workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
				expectDelete: false,
			},
			{
				name:         "ActiveSkipsDelete",
				archiveState: workspacesv1alpha1.WorkspaceStorageArchiveStateActive,
				expectDelete: false,
			},
			{
				name:         "RestoringDeletesCredsSecret",
				archiveState: workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
				expectDelete: true,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				scheme := newWarmWakeTestScheme(t)
				ws := &workspacesv1alpha1.Workspace{
					Name:       "ws-ready",
					Namespace:  testNamespace,
					UID:        types.UID("uid-ws-ready"),
					Finalizers: []string{workspaceFinalizer},
					Spec: workspacesv1alpha1.WorkspaceSpec{
						DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
						Storage: &workspacesv1alpha1.PersistentStorageSpec{
							Archive: &workspacesv1alpha1.StorageArchiveSpec{Enabled: true},
						},
					},
					Status: workspacesv1alpha1.WorkspaceStatus{
						HomeVolumeClaimName: "ws-ready-home",
					},
				}

				homePVC := &corev1.PersistentVolumeClaim{
					Name:      "ws-ready-home",
					Namespace: testNamespace,
					Status:    corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
				}
				require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

				credsSecret := &corev1.Secret{
					Name:      storagearchive.CredsSecretName(ws),
					Namespace: testNamespace,
					UID:       types.UID("uid-ws-ready-creds"),
				}
				require.NoError(t, controllerutil.SetControllerReference(ws, credsSecret, scheme))

				secretDeletes := 0
				baseClient := fake.NewClientBuilder().
					WithScheme(scheme).
					WithStatusSubresource(ws, homePVC).
					WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
					WithObjects(ws, homePVC, credsSecret).
					WithInterceptorFuncs(interceptor.Funcs{
						Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
							if _, ok := obj.(*corev1.Secret); ok && obj.GetName() == storagearchive.CredsSecretName(ws) {
								secretDeletes++
							}

							return c.Delete(ctx, obj, opts...)
						},
					}).
					Build()

				r := &WorkspaceReconciler{
					Client:    baseClient,
					APIReader: baseClient,
					Scheme:    scheme,
					Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
						cfg.Runtime.RunnerImage = testWarmWakeRunnerImage
						cfg.Runtime.RCKubeImage = testWarmWakeRCKubeImage
					}),
				}

				// First reconcile creates the runtime Pod.
				_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
				require.NoError(t, err)

				// Mark runtime Pod Ready and reset Workspace archive state to tc.archiveState.
				pod := new(corev1.Pod)
				require.NoError(t, baseClient.Get(context.Background(), client.ObjectKeyFromObject(ws), pod))
				pod.Status.Phase = corev1.PodRunning
				pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
				require.NoError(t, baseClient.Status().Update(context.Background(), pod))

				wsLatest := new(workspacesv1alpha1.Workspace)
				require.NoError(t, baseClient.Get(context.Background(), client.ObjectKeyFromObject(ws), wsLatest))
				wsLatest.Status.StorageArchive = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{State: tc.archiveState}
				require.NoError(t, baseClient.Status().Update(context.Background(), wsLatest))

				secretDeletes = 0
				_, err = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
				require.NoError(t, err)

				if tc.expectDelete {
					assert.Equal(t, 1, secretDeletes, "Restoring transition must delete archive creds Secret")
				} else {
					assert.Zero(t, secretDeletes, "warm wake should not fire blind DELETE on archive creds Secret")
				}
			})
		}
	})
}

func TestArchiveHelperPods(t *testing.T) {
	t.Parallel()

	t.Run("pass the target through the environment", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "env-ws",
			Namespace: testNamespace,
		}
		cfg := storagearchive.Config{
			Endpoint:   "http://s3.example.com:9000/",
			KopiaImage: "kopia/kopia:0.22.3",
		}

		target := storagearchive.Target{
			Bucket:   "my-bucket",
			Region:   testArchiveRegion,
			Prefix:   "cluster/ns/env-ws",
			Endpoint: "http://s3.example.com:9000/",
		}

		job := storagearchive.BuildPushJob(ws, "workspace-env-ws-home", false, "rc-kube:latest", cfg, target, rcplatform.Placement{})
		require.NotNil(t, job.Spec.ActiveDeadlineSeconds)
		assert.Equal(t, storagearchive.JobActiveDeadlineSeconds, *job.Spec.ActiveDeadlineSeconds)

		c := job.Spec.Template.Spec.Containers[0]
		envMap := make(map[string]string, len(c.Env))

		for _, e := range c.Env {
			envMap[e.Name] = e.Value
		}

		assert.Equal(t, "my-bucket", envMap["ARCHIVE_BUCKET"])
		assert.Equal(t, testArchiveRegion, envMap["ARCHIVE_REGION"])
		assert.Equal(t, "cluster/ns/env-ws/", envMap["ARCHIVE_PREFIX"])
		assert.Equal(t, "s3.example.com:9000", envMap["ARCHIVE_ENDPOINT"])
		assert.Equal(t, "true", envMap["ARCHIVE_DISABLE_TLS"])

		restoreTarget := target
		restoreTarget.SnapshotID = "snap-abc123"

		pod := &corev1.Pod{}
		storagearchive.InjectRestoreInitContainer(pod, &storagearchive.RestorePlan{
			Target:     restoreTarget,
			SecretName: storagearchive.CredsSecretName(ws),
			KopiaImage: "kopia/kopia:0.22.3",
		})
		require.Len(t, pod.Spec.InitContainers, 1)

		initEnv := make(map[string]string, len(pod.Spec.InitContainers[0].Env))

		for _, e := range pod.Spec.InitContainers[0].Env {
			initEnv[e.Name] = e.Value
		}

		assert.Equal(t, "snap-abc123", initEnv["ARCHIVE_SNAPSHOT_ID"])
	})

	t.Run("keep the PVC writable and mount it read-only", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "ro-test-ws",
			Namespace: testNamespace,
		}
		homeClaim := "workspace-ro-test-ws-home"
		cfg := storagearchive.Config{}
		placement := rcplatform.Placement{}

		t.Run("ArchiveHoldPod", func(t *testing.T) {
			t.Parallel()

			hold := storagearchive.BuildHoldPod(ws, homeClaim, false, cfg, placement)
			require.Len(t, hold.Spec.Volumes, 1)
			require.NotNil(t, hold.Spec.Volumes[0].PersistentVolumeClaim)
			assert.Equal(t, homeClaim, hold.Spec.Volumes[0].PersistentVolumeClaim.ClaimName)
			assert.False(t, hold.Spec.Volumes[0].PersistentVolumeClaim.ReadOnly, "PVC source must stay RW to avoid XFS RO superblock reuse on fast wake")

			require.Len(t, hold.Spec.Containers, 1)
			require.Len(t, hold.Spec.Containers[0].VolumeMounts, 1)
			assert.True(t, hold.Spec.Containers[0].VolumeMounts[0].ReadOnly, "container VolumeMount must stay RO")
		})

		t.Run("ArchivePushJob", func(t *testing.T) {
			t.Parallel()

			target := storagearchive.Target{
				Bucket: "my-bucket",
				Region: testArchiveRegion,
				Prefix: "cluster/ns/ro-test-ws",
			}

			job := storagearchive.BuildPushJob(ws, homeClaim, false, "rc-kube:latest", cfg, target, placement)
			podSpec := job.Spec.Template.Spec
			require.Len(t, podSpec.Volumes, 2)
			require.NotNil(t, podSpec.Volumes[0].PersistentVolumeClaim)
			assert.Equal(t, homeClaim, podSpec.Volumes[0].PersistentVolumeClaim.ClaimName)
			assert.False(t, podSpec.Volumes[0].PersistentVolumeClaim.ReadOnly, "PVC source must stay RW to avoid XFS RO superblock reuse on fast wake")
			require.NotNil(t, podSpec.Volumes[1].EmptyDir)
			assert.Equal(t, corev1.StorageMediumMemory, podSpec.Volumes[1].EmptyDir.Medium)

			require.Len(t, podSpec.Containers, 1)
			require.Len(t, podSpec.Containers[0].VolumeMounts, 2)
			assert.True(t, podSpec.Containers[0].VolumeMounts[0].ReadOnly, "container VolumeMount must stay RO")
			assert.Equal(t, storagearchive.KopiaTmpMountPath, podSpec.Containers[0].VolumeMounts[1].MountPath)
		})
	})

	t.Run("support the block volume mode", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "block-ws",
			Namespace: testNamespace,
		}
		homeClaim := "workspace-block-ws-home"
		cfg := storagearchive.Config{}
		placement := rcplatform.Placement{}
		target := storagearchive.Target{
			Bucket:     "block-bucket",
			Region:     testArchiveRegion,
			Prefix:     "cluster/ns/block-ws",
			SnapshotID: "snap-block-1",
		}

		expectedBlock := podvolume.BlockMount{Name: storagearchive.HomeVolumeName, PVCVolumeName: storagearchive.HomeVolumeName}

		t.Run("ArchiveHoldPodUsesBlockDevice", func(t *testing.T) {
			t.Parallel()

			hold := storagearchive.BuildHoldPod(ws, homeClaim, true, cfg, placement)
			require.Len(t, hold.Spec.Containers, 1)
			assert.Empty(t, hold.Spec.Containers[0].VolumeMounts)
			require.Len(t, hold.Spec.Containers[0].VolumeDevices, 1)
			assert.Equal(t, storagearchive.HomeVolumeName, hold.Spec.Containers[0].VolumeDevices[0].Name)
			assert.Equal(t, expectedBlock.DevicePath(), hold.Spec.Containers[0].VolumeDevices[0].DevicePath)
		})

		t.Run("ArchivePushJobUsesMountHomeReadOnly", func(t *testing.T) {
			t.Parallel()

			job := storagearchive.BuildPushJob(ws, homeClaim, true, "rc-kube:latest", cfg, target, placement)
			spec := job.Spec.Template.Spec
			require.Len(t, spec.InitContainers, 1)
			assert.Equal(t, expectedBlock.ContainerName(), spec.InitContainers[0].Name)
			assert.Contains(t, spec.InitContainers[0].Args, "--read-only")
			require.Len(t, spec.Containers, 1)
			require.Len(t, spec.Containers[0].VolumeMounts, 2)
			assert.Equal(t, expectedBlock.BridgeVolumeName(), spec.Containers[0].VolumeMounts[0].Name)
			assert.True(t, spec.Containers[0].VolumeMounts[0].ReadOnly)
			assert.Equal(t, storagearchive.KopiaTmpMountPath, spec.Containers[0].VolumeMounts[1].MountPath)
		})

		t.Run("ArchiveRestoreInitContainerFollowsMountHome", func(t *testing.T) {
			t.Parallel()

			pod := &corev1.Pod{
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{
						{Name: expectedBlock.ContainerName()},
						{Name: rcplatform.SeedHomeContainerName},
					},
				},
			}

			storagearchive.InjectRestoreInitContainer(pod, &storagearchive.RestorePlan{
				Target:          target,
				SecretName:      storagearchive.CredsSecretName(ws),
				KopiaImage:      storagearchive.DefaultKopiaImage,
				HomeBlockVolume: true,
			})

			require.Len(t, pod.Spec.InitContainers, 3)
			assert.Equal(t, expectedBlock.ContainerName(), pod.Spec.InitContainers[0].Name)
			assert.Equal(t, storagearchive.RestoreInitName, pod.Spec.InitContainers[1].Name)
			assert.Equal(t, rcplatform.SeedHomeContainerName, pod.Spec.InitContainers[2].Name)

			restore := pod.Spec.InitContainers[1]
			require.Len(t, restore.VolumeMounts, 2)
			assert.Equal(t, expectedBlock.BridgeVolumeName(), restore.VolumeMounts[0].Name)
			assert.Equal(t, storagearchive.HomeMountPath, restore.VolumeMounts[0].MountPath)
			require.NotNil(t, restore.VolumeMounts[0].MountPropagation)
			assert.Equal(t, corev1.MountPropagationHostToContainer, *restore.VolumeMounts[0].MountPropagation)
			assert.Equal(t, storagearchive.KopiaTmpMountPath, restore.VolumeMounts[1].MountPath)
		})
	})

	t.Run("tune the kopia script and tmpfs", func(t *testing.T) {
		t.Parallel()

		t.Run("ConfigurableKopiaCacheAndTmpfsSize", func(t *testing.T) {
			t.Parallel()

			customTmpfs := resource.MustParse("2Gi")
			cfg := storagearchive.Config{
				DefaultBucket:        "custom-cache-bucket",
				DefaultRegion:        testArchiveRegion,
				KopiaContentCacheMB:  96,
				KopiaMetadataCacheMB: 256,
				KopiaTmpfsSize:       &customTmpfs,
				KopiaExtraArgs:       []string{"--max-list-cache-duration=2m"},
				KopiaExtraEnvs: []corev1.EnvVar{
					{Name: "GOMEMLIMIT", Value: "3072MiB"},
					{Name: "KOPIA_CUSTOM_FLAG", Value: "enabled"},
				},
			}
			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-custom-cache",
				Namespace: testNamespace,
			}
			target := storagearchive.Target{
				Bucket:     "custom-cache-bucket",
				Region:     testArchiveRegion,
				Prefix:     "example-cluster/default/ws-custom-cache",
				SnapshotID: "snap-456",
			}
			placement := rcplatform.Placement{
				NodeSelector: map[string]string{"archive-pool": "workers"},
			}

			restoreJob := storagearchive.BuildRestoreJob(ws, "ws-custom-cache-home", false, "rc-kube:latest", cfg, target, placement)

			var foundVol *corev1.Volume

			for i := range restoreJob.Spec.Template.Spec.Volumes {
				if restoreJob.Spec.Template.Spec.Volumes[i].Name == storagearchive.KopiaTmpVolumeName {
					foundVol = &restoreJob.Spec.Template.Spec.Volumes[i]
					break
				}
			}

			require.NotNil(t, foundVol)
			require.NotNil(t, foundVol.EmptyDir)
			require.NotNil(t, foundVol.EmptyDir.SizeLimit)
			assert.True(t, customTmpfs.Equal(*foundVol.EmptyDir.SizeLimit))

			container := restoreJob.Spec.Template.Spec.Containers[0]
			require.Len(t, container.Command, 4)
			assert.Equal(t, "--", container.Command[3])
			assert.Equal(t, []string{"--max-list-cache-duration=2m"}, container.Args)

			envMap := make(map[string]string)
			for _, e := range container.Env {
				envMap[e.Name] = e.Value
			}

			assert.Equal(t, "96", envMap["ARCHIVE_KOPIA_CONTENT_CACHE_MB"])
			assert.Equal(t, "256", envMap["ARCHIVE_KOPIA_METADATA_CACHE_MB"])
			assert.Equal(t, "3072MiB", envMap["GOMEMLIMIT"])
			assert.Equal(t, "enabled", envMap["KOPIA_CUSTOM_FLAG"])
		})

		t.Run("MemoryEmptyDirMountedOnPushRestoreInitAndRestoreJob", func(t *testing.T) {
			t.Parallel()

			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-tuning",
				Namespace: testNamespace,
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Archive: &workspacesv1alpha1.StorageArchiveSpec{Enabled: true},
					},
				},
			}
			target := storagearchive.Target{
				Bucket:     "example-bucket",
				Region:     testArchiveRegion,
				Prefix:     "example-cluster/default/ws-tuning",
				SnapshotID: "snap-123",
			}
			cfg := storagearchive.Config{DefaultBucket: "example-bucket", DefaultRegion: testArchiveRegion}
			placement := rcplatform.Placement{
				NodeSelector: map[string]string{"pool": "devices"},
			}
			expectedLimit := resource.MustParse(storagearchive.DefaultKopiaTmpfsSize)

			assertKopiaTmpfs := func(t *testing.T, volumes []corev1.Volume, mounts []corev1.VolumeMount) {
				t.Helper()

				var foundVol *corev1.Volume

				for i := range volumes {
					if volumes[i].Name == storagearchive.KopiaTmpVolumeName {
						foundVol = &volumes[i]
						break
					}
				}

				require.NotNil(t, foundVol, "kopia-tmp volume must be present")
				require.NotNil(t, foundVol.EmptyDir)
				assert.Equal(t, corev1.StorageMediumMemory, foundVol.EmptyDir.Medium)
				require.NotNil(t, foundVol.EmptyDir.SizeLimit)
				assert.True(t, expectedLimit.Equal(*foundVol.EmptyDir.SizeLimit))

				var foundMount *corev1.VolumeMount

				for i := range mounts {
					if mounts[i].Name == storagearchive.KopiaTmpVolumeName {
						foundMount = &mounts[i]
						break
					}
				}

				require.NotNil(t, foundMount, "kopia-tmp mount must be present")
				assert.Equal(t, storagearchive.KopiaTmpMountPath, foundMount.MountPath)
			}

			pushJob := storagearchive.BuildPushJob(ws, "ws-tuning-home", false, "rc-kube:latest", cfg, target, placement)
			assertKopiaTmpfs(t, pushJob.Spec.Template.Spec.Volumes, pushJob.Spec.Template.Spec.Containers[0].VolumeMounts)

			restoreJob := storagearchive.BuildRestoreJob(ws, "ws-tuning-home", false, "rc-kube:latest", cfg, target, placement)
			assertKopiaTmpfs(t, restoreJob.Spec.Template.Spec.Volumes, restoreJob.Spec.Template.Spec.Containers[0].VolumeMounts)

			pod := &corev1.Pod{}
			storagearchive.InjectRestoreInitContainer(pod, &storagearchive.RestorePlan{
				Target:     target,
				SecretName: storagearchive.CredsSecretName(ws),
				KopiaImage: storagearchive.DefaultKopiaImage,
				Config:     cfg,
			})
			assertKopiaTmpfs(t, pod.Spec.Volumes, pod.Spec.InitContainers[0].VolumeMounts)
		})
	})

	t.Run("disable service links", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "ws-service-links",
			Namespace: testNamespace,
		}
		cfg := storagearchive.Config{
			Endpoint:          "https://s3.example.com",
			KopiaImage:        "kopia:test",
			BlockArchiveImage: "block-archive:test",
			Format:            managerconfig.ArchiveFormatExt4Block,
		}
		kopiaTarget := storagearchive.Target{
			Bucket:     "service-links-bucket",
			Region:     testArchiveRegion,
			Prefix:     "cluster/ns/ws",
			SnapshotID: "c0cc6df9a8ef3019cfed509a04cf3bf9",
		}
		blockTarget := storagearchive.Target{
			Bucket:     "service-links-bucket",
			Region:     testArchiveRegion,
			Prefix:     "cluster/ns/ws",
			SnapshotID: "ext4-block:20261214T120000Z",
		}
		placement := rcplatform.Placement{}

		holdPod := storagearchive.BuildHoldPod(ws, "ws-home", false, cfg, placement)
		require.NotNil(t, holdPod.Spec.EnableServiceLinks)
		assert.False(t, *holdPod.Spec.EnableServiceLinks, "hold Pod disables service links")

		pushJob := storagearchive.BuildPushJob(ws, "ws-home", false, "rc-kube:test", cfg, kopiaTarget, placement)
		require.NotNil(t, pushJob.Spec.Template.Spec.EnableServiceLinks)
		assert.False(t, *pushJob.Spec.Template.Spec.EnableServiceLinks, "kopia push Job disables service links")

		blockPushJob := storagearchive.BuildPushJob(ws, "ws-home", true, "rc-kube:test", cfg, blockTarget, placement)
		require.Len(t, blockPushJob.Spec.Template.Spec.Containers, 1)
		assert.Equal(t, storagearchive.BlockPushContainerName, blockPushJob.Spec.Template.Spec.Containers[0].Name)
		require.NotNil(t, blockPushJob.Spec.Template.Spec.EnableServiceLinks)
		assert.False(t, *blockPushJob.Spec.Template.Spec.EnableServiceLinks, "block push Job disables service links")

		restoreJob := storagearchive.BuildRestoreJob(ws, "ws-home", false, "rc-kube:test", cfg, kopiaTarget, placement)
		require.NotNil(t, restoreJob.Spec.Template.Spec.EnableServiceLinks)
		assert.False(t, *restoreJob.Spec.Template.Spec.EnableServiceLinks, "kopia restore Job disables service links")

		blockRestoreJob := storagearchive.BuildRestoreJob(ws, "ws-home", true, "rc-kube:test", cfg, blockTarget, placement)
		require.Len(t, blockRestoreJob.Spec.Template.Spec.Containers, 1)
		assert.Equal(t, storagearchive.BlockRestoreContainerName, blockRestoreJob.Spec.Template.Spec.Containers[0].Name)
		require.NotNil(t, blockRestoreJob.Spec.Template.Spec.EnableServiceLinks)
		assert.False(t, *blockRestoreJob.Spec.Template.Spec.EnableServiceLinks, "block restore Job disables service links")
	})
}

func TestStorageArchiveKopiaResourcesConfig(t *testing.T) {
	t.Run("LoadsCustomResourcesAndParallelFromEnv", func(t *testing.T) {
		t.Setenv("RC_ARCHIVE_KOPIA_CPU_REQUEST", "500m")
		t.Setenv("RC_ARCHIVE_KOPIA_MEMORY_REQUEST", "1Gi")
		t.Setenv("RC_ARCHIVE_KOPIA_CPU_LIMIT", "4")
		t.Setenv("RC_ARCHIVE_KOPIA_MEMORY_LIMIT", "4Gi")
		t.Setenv("RC_ARCHIVE_RESTORE_PARALLEL", "12")

		cfg, err := storagearchive.LoadConfigFromEnv()
		require.NoError(t, err)
		require.NotNil(t, cfg.KopiaCPURequest)
		require.NotNil(t, cfg.KopiaMemoryRequest)
		require.NotNil(t, cfg.KopiaCPULimit)
		require.NotNil(t, cfg.KopiaMemoryLimit)
		assert.Equal(t, 12, cfg.RestoreParallel)

		ws := &workspacesv1alpha1.Workspace{
			Name:      "res-test-ws",
			Namespace: testNamespace,
		}
		target := storagearchive.Target{
			Bucket:     "res-test-bucket",
			Region:     testArchiveRegion,
			Prefix:     "cluster/ns/res-test-ws/",
			SnapshotID: "snap-1",
		}

		pod := &corev1.Pod{}
		storagearchive.InjectRestoreInitContainer(pod, &storagearchive.RestorePlan{
			Target:     target,
			SecretName: storagearchive.CredsSecretName(ws),
			KopiaImage: storagearchive.DefaultKopiaImage,
			Config:     cfg,
		})
		require.Len(t, pod.Spec.InitContainers, 1)
		initRes := pod.Spec.InitContainers[0].Resources
		assert.Equal(t, "500m", initRes.Requests.Cpu().String())
		assert.Equal(t, "1Gi", initRes.Requests.Memory().String())
		assert.Equal(t, "4", initRes.Limits.Cpu().String())
		assert.Equal(t, "4Gi", initRes.Limits.Memory().String())

		initEnv := make(map[string]string, len(pod.Spec.InitContainers[0].Env))
		for _, e := range pod.Spec.InitContainers[0].Env {
			initEnv[e.Name] = e.Value
		}

		assert.Equal(t, "3276MiB", initEnv["GOMEMLIMIT"])
		assert.Equal(t, "12", initEnv["ARCHIVE_RESTORE_PARALLEL"])

		job := storagearchive.BuildPushJob(ws, "workspace-res-test-ws-home", false, "", cfg, target, rcplatform.Placement{})
		require.Len(t, job.Spec.Template.Spec.Containers, 1)
		pushRes := job.Spec.Template.Spec.Containers[0].Resources
		assert.Equal(t, "4Gi", pushRes.Limits.Memory().String())

		pushEnv := make(map[string]string, len(job.Spec.Template.Spec.Containers[0].Env))
		for _, e := range job.Spec.Template.Spec.Containers[0].Env {
			pushEnv[e.Name] = e.Value
		}

		assert.Equal(t, "3276MiB", pushEnv["GOMEMLIMIT"])
		assert.Empty(t, pushEnv["ARCHIVE_RESTORE_PARALLEL"])
	})

	t.Run("RejectsInvalidParallel", func(t *testing.T) {
		t.Setenv("RC_ARCHIVE_RESTORE_PARALLEL", "0")

		_, err := storagearchive.LoadConfigFromEnv()
		require.Error(t, err)
	})
}

func TestStorageArchiveConfig(t *testing.T) {
	t.Parallel()

	t.Run("applies CRD overrides", func(t *testing.T) {
		t.Parallel()

		envMemLim := resource.MustParse("2Gi")
		cfg := storagearchive.Config{
			KopiaMemoryLimit: &envMemLim,
			RestoreParallel:  8,
		}
		parallel := int32(24)

		const (
			wsPullSecret      = "workspace-pull-secret"
			sharedPullSecret  = "shared-pull-secret"
			archivePullSecret = "archive-pull-secret"
		)

		expectedPullSecrets := []corev1.LocalObjectReference{
			{Name: wsPullSecret},
			{Name: sharedPullSecret},
			{Name: archivePullSecret},
		}

		override := &workspacesv1alpha1.StorageArchiveSpec{
			Enabled:         true,
			Image:           "registry.example.com/custom-kopia:0.23.0",
			ImagePullPolicy: corev1.PullAlways,
			ImagePullSecrets: []corev1.LocalObjectReference{
				{Name: sharedPullSecret},
				{Name: archivePullSecret},
			},
			Env: []corev1.EnvVar{
				{
					Name:  "GOMEMLIMIT",
					Value: "6000MiB",
				},
				{
					Name:  "GOGC",
					Value: "50",
				},
			},
			RestoreParallel: &parallel,
			Resources: &corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceMemory: resource.MustParse("2Gi"),
				},
				Limits: corev1.ResourceList{
					corev1.ResourceMemory: resource.MustParse("8Gi"),
				},
			},
		}
		wsObj := &workspacesv1alpha1.Workspace{
			Name:      "crd-override-ws",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				ImagePullSecrets: []corev1.LocalObjectReference{
					{Name: wsPullSecret},
					{Name: sharedPullSecret},
				},
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size:    resource.MustParse("80Gi"),
					Archive: override,
				},
			},
		}
		target := storagearchive.Target{
			Bucket:     "res-test-bucket",
			Region:     testArchiveRegion,
			Prefix:     "cluster/ns/crd-override-ws/",
			SnapshotID: "snap-override",
		}

		pod := &corev1.Pod{
			Spec: corev1.PodSpec{
				ImagePullSecrets: wsObj.Spec.ImagePullSecrets,
			},
		}
		storagearchive.InjectRestoreInitContainer(pod, &storagearchive.RestorePlan{
			Target:     target,
			SecretName: storagearchive.CredsSecretName(wsObj),
			KopiaImage: storagearchive.DefaultKopiaImage,
			Config:     cfg,
			Override:   override,
		})
		require.Len(t, pod.Spec.InitContainers, 1)
		initC := pod.Spec.InitContainers[0]
		assert.Equal(t, "registry.example.com/custom-kopia:0.23.0", initC.Image)
		assert.Equal(t, corev1.PullAlways, initC.ImagePullPolicy)
		assert.Equal(t, expectedPullSecrets, pod.Spec.ImagePullSecrets, "restore Pod inherits workspace pull secrets and dedupes archive secrets")

		initRes := initC.Resources
		assert.Equal(t, "100m", initRes.Requests.Cpu().String(), "omitted CPU request falls back to default")
		assert.Equal(t, "2Gi", initRes.Requests.Memory().String())
		assert.Equal(t, "8Gi", initRes.Limits.Memory().String())

		initEnv := make(map[string]string, len(initC.Env))
		for _, e := range initC.Env {
			initEnv[e.Name] = e.Value
		}

		assert.Equal(t, "6000MiB", initEnv["GOMEMLIMIT"], "explicit env overrides auto-derived GOMEMLIMIT")
		assert.Equal(t, "50", initEnv["GOGC"])
		assert.Equal(t, "24", initEnv["ARCHIVE_RESTORE_PARALLEL"])

		job := storagearchive.BuildPushJob(wsObj, "workspace-crd-override-ws-home", false, "", cfg, target, rcplatform.Placement{})
		require.Len(t, job.Spec.Template.Spec.Containers, 1)
		pushC := job.Spec.Template.Spec.Containers[0]
		assert.Equal(t, "registry.example.com/custom-kopia:0.23.0", pushC.Image)
		assert.Equal(t, corev1.PullAlways, pushC.ImagePullPolicy)
		assert.Equal(t, "8Gi", pushC.Resources.Limits.Memory().String())
		assert.Equal(t, expectedPullSecrets, job.Spec.Template.Spec.ImagePullSecrets)

		pushEnv := make(map[string]string, len(pushC.Env))
		for _, e := range pushC.Env {
			pushEnv[e.Name] = e.Value
		}

		assert.Equal(t, "6000MiB", pushEnv["GOMEMLIMIT"])
		assert.Equal(t, "50", pushEnv["GOGC"])

		holdPod := storagearchive.BuildHoldPod(wsObj, "workspace-crd-override-ws-home", false, cfg, rcplatform.Placement{})
		assert.Equal(t, expectedPullSecrets, holdPod.Spec.ImagePullSecrets)
	})

	// ROOT CAUSE:
	//
	// ensureArchiveHoldPod, startArchiveJob, and startArchiveRestoreJob called
	// effectiveArchivePlacement(workspace, mgrCfg.docker), which fell back to
	// legacy mergeDockerPlacement and ignored resolved.runtimeDef.Placement. On
	// clusters where a RuntimeDefinition supplies nodeSelector or tolerations for
	// tainted node pools, archive hold Pods and push/restore Jobs lacked those
	// placement rules and stayed permanently Pending.
	//
	// Use resolved.runtimeDef.Placement (with RuntimeClassName cleared to nil so
	// archive Jobs run on native runc) when building archive hold Pods, push Jobs,
	// and restore Jobs.
	t.Run("places helpers from the RuntimeDefinition", func(t *testing.T) {
		t.Parallel()

		t.Run("propagates RuntimeDefinition placement with nil RuntimeClassName to hold pod, push job, and restore job", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := newArchiveTestScheme(t)
			archivedAt := metav1.NewTime(time.Now().Add(-time.Hour).UTC().Truncate(time.Second))

			ws := &workspacesv1alpha1.Workspace{
				Name:       "rtdef-archive-ws",
				Namespace:  testNamespace,
				UID:        "rtdef-archive-ws-uid",
				Finalizers: []string{workspaceFinalizer},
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
					HomeVolumeClaimName: "workspace-rtdef-archive-ws-home",
					StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
						State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
						SnapshotID: "snap-rtdef-1",
						ArchivedAt: &archivedAt,
					},
				},
			}

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(ws, &batchv1.Job{}).
				WithObjects(ws).
				Build()

			archiveCfg := storagearchive.Config{
				ClusterName:        testArchiveCluster,
				DefaultBucket:      auditTestArchiveBucket,
				DefaultRegion:      testArchiveRegion,
				RepoPasswordSecret: testArchiveHMACSecret,
				RestoreMode:        auditTestRestoreModeJob,
			}

			reconciler := &WorkspaceReconciler{
				Client:               kubeClient,
				APIReader:            kubeClient,
				Scheme:               scheme,
				Config:               newTestManagerConfigStore(t, withTestStorageArchive(archiveCfg)),
				StorageArchive:       archiveCfg,
				StorageArchiveClient: &fakeStorageArchiveClient{},
			}

			kataRC := auditTestKataRuntimeClass
			taintTol := corev1.Toleration{
				Key:      "runtime-pool",
				Operator: corev1.TolerationOpEqual,
				Value:    "kata",
				Effect:   corev1.TaintEffectNoSchedule,
			}
			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime:       testRCPlatform(t),
				HomeClaimName: ws.Status.HomeVolumeClaimName,
				RCKubeImage:   testRunnerImage,
				ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
				RuntimeDef: &workspaceobj.PlannedRuntimeDefinition{
					RuntimeClassName: kataRC,
					Placement: rcplatform.Placement{
						RuntimeClassName: &kataRC,
						NodeSelector: map[string]string{
							"runtime-pool": "kata",
						},
						Tolerations: []corev1.Toleration{
							taintTol,
						},
					},
				},
			}

			// 1. Hold Pod (warm suspend window)
			ws.Status.StorageArchive = nil
			wsCtx := newTestWorkspaceContext(t, ctx, reconciler, ws)
			err := reconciler.archiver().SyncSuspended(wsCtx, &workspace.Workspace{Raw: ws, Plan: resolved}, nil)
			rej, ok := errors.AsType[*reconcilex.ConditionError](err)
			require.True(t, ok)
			assert.Equal(t, workspaceobj.ReasonSuspended, rej.Reason)

			holdPod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.HoldPodName(ws)}, holdPod))
			assert.Nil(t, holdPod.Spec.RuntimeClassName, "hold Pod must run on native runc")
			assert.Equal(t, "kata", holdPod.Spec.NodeSelector["runtime-pool"])
			assert.Contains(t, holdPod.Spec.Tolerations, taintTol)

			// 2. Push Job (after removing hold Pod and entering archive phase)
			require.NoError(t, kubeClient.Delete(ctx, holdPod))

			ws.Status.StorageArchive = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
				State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
			}
			err = reconciler.archiver().SyncSuspended(wsCtx, &workspace.Workspace{Raw: ws, Plan: resolved}, nil)
			rej, ok = errors.AsType[*reconcilex.ConditionError](err)
			require.True(t, ok)
			assert.Equal(t, "Archiving", rej.Reason)
			assert.Equal(t, workspaceDependencyRequeue, rej.RequeueAfter)

			pushJob := new(batchv1.Job)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.PushJobName(ws)}, pushJob))
			assert.Nil(t, pushJob.Spec.Template.Spec.RuntimeClassName, "push Job must run on native runc")
			assert.Equal(t, "kata", pushJob.Spec.Template.Spec.NodeSelector["runtime-pool"])
			assert.Contains(t, pushJob.Spec.Template.Spec.Tolerations, taintTol)

			// 3. Restore Job
			require.NoError(t, kubeClient.Delete(ctx, pushJob))

			ws.Status.StorageArchive = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
				State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
				SnapshotID: "snap-placement",
			}
			resolved.ManagerConfig.StorageArchive.RestoreMode = auditTestRestoreModeJob
			err = reconciler.archiver().PrepareWake(wsCtx, &workspace.Workspace{Raw: ws, Plan: resolved}, nil)
			rej, ok = errors.AsType[*reconcilex.ConditionError](err)
			require.True(t, ok)
			assert.Equal(t, "Restoring", rej.Reason)
			assert.Equal(t, workspaceDependencyRequeue, rej.RequeueAfter)

			restoreJob := new(batchv1.Job)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.RestoreJobName(ws)}, restoreJob))
			assert.Nil(t, restoreJob.Spec.Template.Spec.RuntimeClassName, "restore Job must run on native runc")
			assert.Equal(t, "kata", restoreJob.Spec.Template.Spec.NodeSelector["runtime-pool"])
			assert.Contains(t, restoreJob.Spec.Template.Spec.Tolerations, taintTol)
		})
	})
}

func TestStorageArchiveSessionDurationConfig(t *testing.T) {
	assert.Equal(t, time.Hour, (storagearchive.Config{}).SessionDurationOrDefault(), "default STS session duration is 1 hour")

	t.Setenv("RC_ARCHIVE_SESSION_DURATION", "2h")

	cfg, err := storagearchive.LoadConfigFromEnv()
	require.NoError(t, err)
	assert.Equal(t, 2*time.Hour, cfg.SessionDuration)
	assert.Equal(t, 2*time.Hour, cfg.SessionDurationOrDefault())

	t.Setenv("RC_ARCHIVE_SESSION_DURATION", "10m")

	_, err = storagearchive.LoadConfigFromEnv()
	require.Error(t, err)

	t.Setenv("RC_ARCHIVE_SESSION_DURATION", "13h")

	_, err = storagearchive.LoadConfigFromEnv()
	require.Error(t, err)

	t.Setenv("RC_ARCHIVE_SESSION_DURATION", "15m500ms")

	_, err = storagearchive.LoadConfigFromEnv()
	require.Error(t, err)
}

const (
	auditTestArchiveBucket    = "example-workspace-archives"
	auditTestRestoreModeJob   = "job"
	auditTestReadyReason      = "Ready"
	auditTestEnvironmentKind  = "WorkspaceEnvironment"
	auditTestStorageClass     = "fast-ssd"
	auditTestKataRuntimeClass = "kata-clh"
	auditTestNodeName         = "node-a"
	auditTestMountName        = "code"
	auditTestStatusSub        = "status"
)

// ROOT CAUSE:
//
// When a local CSI controller deleted a Workspace's home PVC during node
// disruption while an owned runtime Pod or hold Pod still referenced it,
// LoadHome returned a terminating VolumeClaimConflict and reconcileWorkspace
// returned Stop() before suspendWorkspace could run. Even after the Workspace
// was suspended, the stuck Pod held kubernetes.io/pvc-protection indefinitely.
//
// When LoadHome reports a terminating VolumeClaimConflict on a suspended
// Workspace with no active executions, the controller now deletes Workspace-
// owned runtime and archive helper Pods to unblock PVC termination.
func TestStorageArchiveTerminatingHomeDeadlock(t *testing.T) {
	t.Parallel()

	t.Run("deletes owned runtime and hold pods when suspended workspace has terminating home PVC", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

		ws := &workspacesv1alpha1.Workspace{
			Name:       "term-pvc-ws",
			Namespace:  testNamespace,
			UID:        types.UID("uid-term-pvc-ws"),
			Finalizers: []string{workspaceFinalizer},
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
				HomeVolumeClaimName: "workspace-term-pvc-ws-home",
				RuntimePodName:      "term-pvc-ws",
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State: workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
				},
			},
		}

		deletedAt := metav1.NewTime(now)
		homePVC := &corev1.PersistentVolumeClaim{
			Name:              "workspace-term-pvc-ws-home",
			Namespace:         testNamespace,
			DeletionTimestamp: &deletedAt,
			Finalizers: []string{
				testPVCProtectionFinalizer,
			},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{
					corev1.ReadWriteOnce,
				},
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
		require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

		runtimePod := &corev1.Pod{
			Name:      ws.Name,
			Namespace: testNamespace,
			UID:       types.UID("uid-term-runtime-pod"),
			Spec: corev1.PodSpec{
				NodeName: auditTestNodeName,
				Containers: []corev1.Container{
					{
						Name:  "runtime",
						Image: testRuntimeImage,
					},
				},
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, runtimePod, scheme))

		holdPod := &corev1.Pod{
			Name:      storagearchive.HoldPodName(ws),
			Namespace: testNamespace,
			UID:       types.UID("uid-term-hold-pod"),
			Spec: corev1.PodSpec{
				NodeName: auditTestNodeName,
				Containers: []corev1.Container{
					{
						Name:  "hold",
						Image: "registry.k8s.io/pause:3.10",
					},
				},
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, holdPod, scheme))

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, homePVC).
			WithObjects(ws, homePVC, runtimePod, holdPod).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.StorageArchive.ClusterName = testArchiveCluster
				cfg.StorageArchive.Bucket = auditTestArchiveBucket
				cfg.StorageArchive.Region = testArchiveRegion
			}),
		}

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
		require.NoError(t, err)

		err = kubeClient.Get(ctx, client.ObjectKeyFromObject(runtimePod), new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "owned runtime Pod must be deleted to unblock terminating home PVC")

		err = kubeClient.Get(ctx, client.ObjectKeyFromObject(holdPod), new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "owned archive hold Pod must be deleted to unblock terminating home PVC")

		updated := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(ws), updated))
		ready := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimConflict, ready.Reason)
	})

	// ROOT CAUSE:
	//
	// When a suspended Workspace was in State==Archiving with an owned succeeded
	// archive-push Job and its home PVC entered Terminating, LoadHome returned a
	// terminating VolumeClaimConflict and CleanupForTerminatingHome deleted the
	// push Job directly without checkpointing State==Archived first. Once the PVC
	// finished terminating, the succeeded push Job was gone and the Workspace
	// fell into VolumeClaimLost instead of Archived.
	//
	// CleanupForTerminatingHome now persists State==Archived via completePushJob
	// before deleting the push Job and remaining archive artifacts, and
	// reconcileWorkspace stops immediately without overwriting Archived with
	// VolumeClaimConflict.
	t.Run("checkpoints Archived before deleting succeeded push job when home PVC is terminating", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 20, 11, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

		ws := &workspacesv1alpha1.Workspace{
			Name:       "term-pvc-archiving-ws",
			Namespace:  testNamespace,
			UID:        types.UID("uid-term-pvc-archiving-ws"),
			Finalizers: []string{workspaceFinalizer},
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
				HomeVolumeClaimName: "workspace-term-pvc-archiving-ws-home",
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
				},
			},
		}

		deletedAt := metav1.NewTime(now)
		homePVC := &corev1.PersistentVolumeClaim{
			Name:              "workspace-term-pvc-archiving-ws-home",
			Namespace:         testNamespace,
			DeletionTimestamp: &deletedAt,
			Finalizers: []string{
				testPVCProtectionFinalizer,
			},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{
					corev1.ReadWriteOnce,
				},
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
		require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

		pushJob := &batchv1.Job{
			Name:      storagearchive.PushJobName(ws),
			Namespace: testNamespace,
			UID:       types.UID("uid-term-push-job"),
			Spec: batchv1.JobSpec{
				Template: corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{
							{
								Name:  storagearchive.BlockPushContainerName,
								Image: "example.com/block-archive:v1",
							},
						},
					},
				},
			},
			Status: batchv1.JobStatus{
				Succeeded: 1,
				Conditions: []batchv1.JobCondition{
					{
						Type:   batchv1.JobComplete,
						Status: corev1.ConditionTrue,
					},
				},
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, pushJob, scheme))

		credsSecret := &corev1.Secret{
			Name:      storagearchive.CredsSecretName(ws),
			Namespace: testNamespace,
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, credsSecret, scheme))

		holdPod := &corev1.Pod{
			Name:      storagearchive.HoldPodName(ws),
			Namespace: testNamespace,
			UID:       types.UID("uid-term-archiving-hold-pod"),
			Spec: corev1.PodSpec{
				NodeName: auditTestNodeName,
				Containers: []corev1.Container{
					{
						Name:  "archive-hold",
						Image: "registry.k8s.io/pause:3.10",
					},
				},
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, holdPod, scheme))

		baseClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, homePVC, pushJob).
			WithObjects(ws, homePVC, pushJob, credsSecret, holdPod).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		var events []string

		wrappedClient := interceptor.NewClient(baseClient, interceptor.Funcs{
			SubResourcePatch: func(
				ctx context.Context,
				c client.Client,
				subresource string,
				obj client.Object,
				patch client.Patch,
				opts ...client.SubResourcePatchOption,
			) error {
				err := c.SubResource(subresource).Patch(ctx, obj, patch, opts...)
				if err == nil && subresource == auditTestStatusSub {
					if patchedWS, ok := obj.(*workspacesv1alpha1.Workspace); ok &&
						patchedWS.Status.StorageArchive != nil &&
						patchedWS.Status.StorageArchive.State == workspacesv1alpha1.WorkspaceStorageArchiveStateArchived {
						events = append(events, "checkpoint-archived")
					}
				}

				return err
			},
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if job, ok := obj.(*batchv1.Job); ok && job.Name == pushJob.Name {
					events = append(events, "delete-push-job")
				}

				return c.Delete(ctx, obj, opts...)
			},
		})

		reconciler := &WorkspaceReconciler{
			Client:    wrappedClient,
			APIReader: wrappedClient,
			Scheme:    scheme,
			Clock:     clk,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.StorageArchive.ClusterName = testArchiveCluster
				cfg.StorageArchive.Bucket = auditTestArchiveBucket
				cfg.StorageArchive.Region = testArchiveRegion
			}),
		}

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
		require.NoError(t, err)

		assert.Equal(t, []string{"checkpoint-archived", "delete-push-job"}, events, "must checkpoint Archived before deleting the succeeded push Job")

		updated := new(workspacesv1alpha1.Workspace)
		require.NoError(t, baseClient.Get(ctx, client.ObjectKeyFromObject(ws), updated))
		require.NotNil(t, updated.Status.StorageArchive)
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchived, updated.Status.StorageArchive.State)
		assert.Equal(t, storagearchive.Ext4BlockSnapshotPrefix+"latest", updated.Status.StorageArchive.SnapshotID)

		storageCond := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionStorageReady)
		require.NotNil(t, storageCond)
		assert.Equal(t, metav1.ConditionTrue, storageCond.Status)
		assert.Equal(t, "Archived", storageCond.Reason)

		readyCond := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, readyCond)
		assert.Equal(t, workspaceobj.ReasonSuspended, readyCond.Reason, "must not overwrite Archived status with VolumeClaimConflict")

		err = baseClient.Get(ctx, client.ObjectKeyFromObject(pushJob), new(batchv1.Job))
		assert.True(t, apierrors.IsNotFound(err), "succeeded archive-push Job must be deleted after checkpointing Archived")

		err = baseClient.Get(ctx, client.ObjectKeyFromObject(credsSecret), new(corev1.Secret))
		assert.True(t, apierrors.IsNotFound(err), "archive creds Secret must be deleted")

		err = baseClient.Get(ctx, client.ObjectKeyFromObject(holdPod), new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "archive hold Pod must be deleted")
	})
}

// ROOT CAUSE:
//
// When a local CSI controller deleted a Workspace's home PVC right after an
// archive-push Job completed but before the controller persisted State==Archived,
// reconcileHomeVolume checked only RecoverableFromArchive (Archived/Restoring)
// and permanently bricked the Workspace in VolumeClaimLost, never reaching
// syncPushJob even though the succeeded archive-push Job was still present.
//
// reconcileHomeVolume now calls FinalizeSucceededPushWithMissingHome when
// ws.Home is nil in State==Archiving, persisting Archived (with ext4-block:latest
// fallback for block push Jobs if the terminated Job Pod was already GC'd) and
// cleaning up push artifacts.
func TestStorageArchiveFinalizesSucceededPushWithMissingHome(t *testing.T) {
	t.Parallel()

	t.Run("finalizes completed block archive-push job when home PVC was deleted externally", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

		ws := &workspacesv1alpha1.Workspace{
			Name:       "lost-home-archiving-ws",
			Namespace:  testNamespace,
			UID:        types.UID("uid-lost-home-archiving-ws"),
			Finalizers: []string{workspaceFinalizer},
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
				HomeVolumeClaimName: "workspace-lost-home-archiving-ws-home",
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
					SnapshotID: storagearchive.Ext4BlockSnapshotPrefix + "20261217T163457Z",
				},
			},
		}

		pushJob := &batchv1.Job{
			Name:      storagearchive.PushJobName(ws),
			Namespace: testNamespace,
			UID:       types.UID("uid-push-job"),
			Spec: batchv1.JobSpec{
				Template: corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{
							{
								Name:  storagearchive.BlockPushContainerName,
								Image: "example.com/block-archive:v1",
							},
						},
					},
				},
			},
			Status: batchv1.JobStatus{
				Succeeded: 1,
				Conditions: []batchv1.JobCondition{
					{
						Type:   batchv1.JobComplete,
						Status: corev1.ConditionTrue,
					},
				},
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, pushJob, scheme))

		credsSecret := &corev1.Secret{
			Name:      storagearchive.CredsSecretName(ws),
			Namespace: testNamespace,
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, credsSecret, scheme))

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, pushJob).
			WithObjects(ws, pushJob, credsSecret).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Clock:     clk,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.StorageArchive.ClusterName = testArchiveCluster
				cfg.StorageArchive.Bucket = auditTestArchiveBucket
				cfg.StorageArchive.Region = testArchiveRegion
			}),
		}

		key := client.ObjectKeyFromObject(ws)

		res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		assert.Greater(t, res.RequeueAfter, time.Duration(0), "returns NextLoop requeue after finalizing Archived state")

		updated := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, key, updated))
		require.NotNil(t, updated.Status.StorageArchive)
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchived, updated.Status.StorageArchive.State)
		assert.Equal(t, storagearchive.Ext4BlockSnapshotPrefix+"latest", updated.Status.StorageArchive.SnapshotID)

		err = kubeClient.Get(ctx, client.ObjectKeyFromObject(pushJob), new(batchv1.Job))
		assert.True(t, apierrors.IsNotFound(err), "succeeded archive-push Job must be cleaned up")

		err = kubeClient.Get(ctx, client.ObjectKeyFromObject(credsSecret), new(corev1.Secret))
		assert.True(t, apierrors.IsNotFound(err), "archive credentials Secret must be cleaned up")

		// Next reconcile converges cleanly to StorageReady=True(Archived), Ready=False(Suspended).
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		require.NoError(t, kubeClient.Get(ctx, key, updated))
		storageCond := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionStorageReady)
		require.NotNil(t, storageCond)
		assert.Equal(t, metav1.ConditionTrue, storageCond.Status)
		assert.Equal(t, "Archived", storageCond.Reason)
	})
}

// ROOT CAUSE:
//
// Every Workspace lifecycle transition (Running->WarmSuspended,
// WarmSuspended->Archiving->Archived, WarmSuspended->Running) deleted the
// previous do-not-disrupt Pod before creating the next one, leaving a gap where
// Karpenter could disrupt a drifted node and TopoLVM would delete the local
// home PVC.
//
// When the home PVC's node is known via volume.kubernetes.io/selected-node,
// archive-hold is pinned to that node without mounting the PVC so it overlaps
// safely across suspend, archive push + completion, and wake until the new
// runtime Pod is scheduled on the node.
func TestStorageArchiveNodePinnedHoldOverlap(t *testing.T) {
	t.Parallel()

	t.Run("creates node-pinned hold pod before deleting runtime pod on suspend and keeps it through push completion", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

		ws := &workspacesv1alpha1.Workspace{
			Name:       "overlap-suspend-ws",
			Namespace:  testNamespace,
			UID:        types.UID("uid-overlap-suspend-ws"),
			Finalizers: []string{workspaceFinalizer},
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
				HomeVolumeClaimName: "workspace-overlap-suspend-ws-home",
				RuntimePodName:      "overlap-suspend-ws",
			},
		}

		homePVC := &corev1.PersistentVolumeClaim{
			Name:      "workspace-overlap-suspend-ws-home",
			Namespace: testNamespace,
			UID:       types.UID("uid-overlap-home-pvc"),
			Annotations: map[string]string{
				testSelectedNodeAnnotation: auditTestNodeName,
			},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{
					corev1.ReadWriteOnce,
				},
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
		require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

		runtimePod := &corev1.Pod{
			Name:      ws.Name,
			Namespace: testNamespace,
			UID:       types.UID("uid-overlap-runtime-pod"),
			Spec: corev1.PodSpec{
				NodeName: auditTestNodeName,
				Containers: []corev1.Container{
					{
						Name:  "runtime",
						Image: testRuntimeImage,
					},
				},
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, runtimePod, scheme))

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, homePVC, &batchv1.Job{}).
			WithObjects(ws, homePVC, runtimePod).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		archiveClient := &fakeStorageArchiveClient{}
		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Clock:     clk,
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

		// 1a. Suspend while runtime Pod still exists: creates node-pinned hold Pod and keeps runtime Pod alive until hold Pod is scheduled.
		res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		assert.Greater(t, res.RequeueAfter, time.Duration(0), "requeues while waiting for hold Pod to schedule")

		holdPod := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.HoldPodName(ws)}, holdPod))
		assert.True(t, storagearchive.IsNodePinnedHoldPod(holdPod, homePVC.Name))
		assert.Equal(t, auditTestNodeName, holdPod.Annotations[storagearchive.HoldNodeAnnotation])
		assert.Equal(t, "true", holdPod.Annotations[storagearchive.KarpenterDoNotDisruptKey])

		liveRuntime := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(runtimePod), liveRuntime))
		assert.True(t, liveRuntime.DeletionTimestamp.IsZero(), "runtime Pod stays alive until node-pinned hold Pod is scheduled")

		// 1b. Once kube-scheduler binds hold Pod to the node, runtime Pod is deleted with zero disruption-protection gap.
		holdPod.Spec.NodeName = auditTestNodeName
		require.NoError(t, kubeClient.Update(ctx, holdPod))

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		err = kubeClient.Get(ctx, client.ObjectKeyFromObject(runtimePod), new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "runtime Pod deleted once node-pinned hold Pod is scheduled")

		// 2. Advance past archive delay: push Job is created WITHOUT deleting node-pinned hold Pod first.
		require.NoError(t, kubeClient.Get(ctx, key, ws))

		suspendedAt := metav1.NewTime(now)
		ws.Status.SuspendedAt = &suspendedAt
		require.NoError(t, kubeClient.Status().Update(ctx, ws))

		clk.Step(61 * time.Minute)

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(holdPod), holdPod))
		assert.True(t, holdPod.DeletionTimestamp.IsZero(), "node-pinned hold Pod stays alive while archive push Job runs")

		job := new(batchv1.Job)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.PushJobName(ws)}, job))

		// 3. Push Job completes: persists Archived, deletes home PVC, and deletes node-pinned hold Pod last.
		job.Status.Succeeded = 1
		job.Status.Conditions = []batchv1.JobCondition{
			{
				Type:   batchv1.JobComplete,
				Status: corev1.ConditionTrue,
			},
		}
		require.NoError(t, kubeClient.Status().Update(ctx, job))

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		err = kubeClient.Get(ctx, client.ObjectKeyFromObject(homePVC), new(corev1.PersistentVolumeClaim))
		assert.True(t, apierrors.IsNotFound(err), "home PVC deleted after Archived checkpoint")

		err = kubeClient.Get(ctx, client.ObjectKeyFromObject(holdPod), new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "node-pinned hold Pod deleted after Archived completion")
	})

	t.Run("keeps node-pinned hold pod alive on wake until runtime pod is scheduled", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := newWarmWakeTestScheme(t)

		ws := &workspacesv1alpha1.Workspace{
			Name:       "overlap-wake-ws",
			Namespace:  testNamespace,
			UID:        types.UID("uid-overlap-wake-ws"),
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled: true,
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-overlap-wake-ws-home",
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State: workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
				},
			},
		}

		homePVC := &corev1.PersistentVolumeClaim{
			Name:      "workspace-overlap-wake-ws-home",
			Namespace: testNamespace,
			Annotations: map[string]string{
				testSelectedNodeAnnotation: auditTestNodeName,
			},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{
					corev1.ReadWriteOnce,
				},
				VolumeMode: ptr.To(corev1.PersistentVolumeFilesystem),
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
		require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

		holdPod := storagearchive.BuildHoldPod(
			ws,
			homePVC.Name,
			false,
			storagearchive.Config{},
			rcplatform.Placement{},
			storagearchive.WithHoldNodeName(auditTestNodeName),
		)
		holdPod.UID = types.UID("uid-overlap-wake-hold")
		require.NoError(t, controllerutil.SetControllerReference(ws, holdPod, scheme))

		fc := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, homePVC).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			WithObjects(ws, homePVC, holdPod).
			Build()

		r := &WorkspaceReconciler{
			Client:    fc,
			APIReader: fc,
			Scheme:    scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.RunnerImage = testWarmWakeRunnerImage
				cfg.Runtime.RCKubeImage = testWarmWakeRCKubeImage
			}),
		}

		key := client.ObjectKeyFromObject(ws)

		// 1. Wake creates runtime Pod immediately while keeping node-pinned hold Pod alive.
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		require.NoError(t, err)

		runtimePod := new(corev1.Pod)
		require.NoError(t, fc.Get(ctx, key, runtimePod))

		gotHold := new(corev1.Pod)
		require.NoError(t, fc.Get(ctx, client.ObjectKeyFromObject(holdPod), gotHold))
		assert.True(t, gotHold.DeletionTimestamp.IsZero(), "node-pinned hold Pod stays alive until waking Pod is scheduled")

		// 2. Once runtime Pod is scheduled on a node, hold Pod is released.
		runtimePod.Spec.NodeName = auditTestNodeName
		require.NoError(t, fc.Update(ctx, runtimePod))

		_, err = r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		require.NoError(t, err)

		err = fc.Get(ctx, client.ObjectKeyFromObject(holdPod), new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "node-pinned hold Pod must be deleted once waking Pod is scheduled")
	})

	t.Run("proceeds with runtime deletion when warm-suspend hold pod is unschedulable or times out", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name   string
			mutate func(t *testing.T, ctx context.Context, kubeClient client.Client, clk *testingclock.FakeClock, hold *corev1.Pod)
		}{
			{
				name: "unschedulable hold pod",
				mutate: func(t *testing.T, ctx context.Context, kubeClient client.Client, _ *testingclock.FakeClock, hold *corev1.Pod) {
					t.Helper()

					hold.Status.Conditions = []corev1.PodCondition{
						{
							Type:    corev1.PodScheduled,
							Status:  corev1.ConditionFalse,
							Reason:  corev1.PodReasonUnschedulable,
							Message: "0/1 nodes are available: 1 Too many pods",
						},
					}
					require.NoError(t, kubeClient.Status().Update(ctx, hold))
				},
			},
			{
				name: "hold pod scheduling timeout",
				mutate: func(t *testing.T, ctx context.Context, kubeClient client.Client, clk *testingclock.FakeClock, hold *corev1.Pod) {
					t.Helper()

					hold.CreationTimestamp = metav1.NewTime(clk.Now())
					require.NoError(t, kubeClient.Update(ctx, hold))
					clk.Step(20 * time.Second)
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx := t.Context()
				scheme := newArchiveTestScheme(t)
				now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
				clk := testingclock.NewFakeClock(now)

				ws := &workspacesv1alpha1.Workspace{
					Name:       "suspend-fallback-ws",
					Namespace:  testNamespace,
					UID:        types.UID("uid-suspend-fallback"),
					Finalizers: []string{workspaceFinalizer},
					Spec: workspacesv1alpha1.WorkspaceSpec{
						Image:        testRuntimeImage,
						DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
						Storage: &workspacesv1alpha1.PersistentStorageSpec{
							StorageClassName: testArchiveStorageClass,
							Size:             resource.MustParse("10Gi"),
							Archive: &workspacesv1alpha1.StorageArchiveSpec{
								Enabled: true,
							},
						},
					},
					Status: workspacesv1alpha1.WorkspaceStatus{
						HomeVolumeClaimName: "workspace-suspend-fallback-ws-home",
						RuntimePodName:      "suspend-fallback-ws",
					},
				}

				homePVC := &corev1.PersistentVolumeClaim{
					Name:      "workspace-suspend-fallback-ws-home",
					Namespace: testNamespace,
					Annotations: map[string]string{
						testSelectedNodeAnnotation: auditTestNodeName,
					},
					Spec: corev1.PersistentVolumeClaimSpec{
						AccessModes: []corev1.PersistentVolumeAccessMode{
							corev1.ReadWriteOnce,
						},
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
				require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

				runtimePod := &corev1.Pod{
					Name:      ws.Name,
					Namespace: testNamespace,
					Spec: corev1.PodSpec{
						NodeName: auditTestNodeName,
						Containers: []corev1.Container{
							{
								Name:  "workspace",
								Image: testRuntimeImage,
							},
						},
					},
					Status: corev1.PodStatus{
						Phase: corev1.PodRunning,
					},
				}
				require.NoError(t, controllerutil.SetControllerReference(ws, runtimePod, scheme))

				kubeClient := fake.NewClientBuilder().
					WithScheme(scheme).
					WithStatusSubresource(ws, homePVC).
					WithObjects(ws, homePVC, runtimePod).
					WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
					Build()

				reconciler := &WorkspaceReconciler{
					Client:    kubeClient,
					APIReader: kubeClient,
					Scheme:    scheme,
					Clock:     clk,
					Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
						cfg.StorageArchive.ClusterName = testArchiveCluster
						cfg.StorageArchive.Bucket = auditTestArchiveBucket
						cfg.StorageArchive.Region = testArchiveRegion
					}),
					StorageArchive: storagearchive.Config{
						RepoPasswordSecret: testArchiveHMACSecret,
					},
					StorageArchiveClient: &fakeStorageArchiveClient{},
				}

				key := client.ObjectKeyFromObject(ws)

				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)

				holdPod := new(corev1.Pod)
				require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.HoldPodName(ws)}, holdPod))

				tc.mutate(t, ctx, kubeClient, clk, holdPod)

				_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)

				err = kubeClient.Get(ctx, client.ObjectKeyFromObject(runtimePod), new(corev1.Pod))
				assert.True(t, apierrors.IsNotFound(err), "runtime Pod must be deleted when hold Pod cannot schedule")
			})
		}
	})

	// ROOT CAUSE:
	// holdPodReadyForSuspend treated any hold Pod with a non-empty Spec.NodeName
	// as ready without checking whether the hold Pod is terminal (e.g. PodFailed
	// after eviction) or pinned to a different node than ws.HomeNode(). Likewise,
	// ensureHoldPod accepted any existing owned hold Pod without checking phase
	// or node, and ReleaseHoldOnScheduledPod skipped cleanup when archive was
	// disabled before Status.StorageArchive was populated.
	t.Run("replaces terminal or wrong-node hold pod before deleting runtime pod on suspend", func(t *testing.T) {
		t.Parallel()

		const staleNode = "node-stale-old"

		for _, tc := range []struct {
			name      string
			holdNode  string
			holdPhase corev1.PodPhase
		}{
			{
				name:      "evicted terminal hold pod on same node",
				holdNode:  auditTestNodeName,
				holdPhase: corev1.PodFailed,
			},
			{
				name:      "running hold pod pinned to stale node",
				holdNode:  staleNode,
				holdPhase: corev1.PodRunning,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx := t.Context()
				scheme := newArchiveTestScheme(t)
				now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
				clk := testingclock.NewFakeClock(now)

				ws := &workspacesv1alpha1.Workspace{
					Name:       "stale-hold-suspend-ws",
					Namespace:  testNamespace,
					UID:        types.UID("uid-stale-hold-suspend"),
					Finalizers: []string{workspaceFinalizer},
					Spec: workspacesv1alpha1.WorkspaceSpec{
						Image:        testRuntimeImage,
						DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
						Storage: &workspacesv1alpha1.PersistentStorageSpec{
							StorageClassName: testArchiveStorageClass,
							Size:             resource.MustParse("10Gi"),
							Archive: &workspacesv1alpha1.StorageArchiveSpec{
								Enabled: true,
							},
						},
					},
					Status: workspacesv1alpha1.WorkspaceStatus{
						HomeVolumeClaimName: "workspace-stale-hold-suspend-ws-home",
						RuntimePodName:      "stale-hold-suspend-ws",
					},
				}

				homePVC := &corev1.PersistentVolumeClaim{
					Name:      ws.Status.HomeVolumeClaimName,
					Namespace: testNamespace,
					Annotations: map[string]string{
						testSelectedNodeAnnotation: auditTestNodeName,
					},
					Spec: corev1.PersistentVolumeClaimSpec{
						AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
						Resources: corev1.VolumeResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
						},
					},
					Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
				}
				require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

				runtimePod := &corev1.Pod{
					Name:      ws.Name,
					Namespace: testNamespace,
					UID:       types.UID("uid-stale-hold-runtime"),
					Spec: corev1.PodSpec{
						NodeName:   auditTestNodeName,
						Containers: []corev1.Container{{Name: testRuntimeContainerName, Image: testRuntimeImage}},
					},
					Status: corev1.PodStatus{Phase: corev1.PodRunning},
				}
				require.NoError(t, controllerutil.SetControllerReference(ws, runtimePod, scheme))

				staleHold := storagearchive.BuildHoldPod(
					ws,
					homePVC.Name,
					false,
					storagearchive.Config{},
					rcplatform.Placement{},
					storagearchive.WithHoldNodeName(tc.holdNode),
				)
				staleHold.UID = types.UID("uid-stale-hold-pod")
				staleHold.Spec.NodeName = tc.holdNode
				staleHold.Status.Phase = tc.holdPhase
				require.NoError(t, controllerutil.SetControllerReference(ws, staleHold, scheme))

				kubeClient := fake.NewClientBuilder().
					WithScheme(scheme).
					WithStatusSubresource(ws, homePVC).
					WithObjects(ws, homePVC, runtimePod, staleHold).
					WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
					Build()

				reconciler := &WorkspaceReconciler{
					Client:    kubeClient,
					APIReader: kubeClient,
					Scheme:    scheme,
					Clock:     clk,
					Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
						cfg.StorageArchive.ClusterName = testArchiveCluster
						cfg.StorageArchive.Bucket = auditTestArchiveBucket
						cfg.StorageArchive.Region = testArchiveRegion
					}),
					StorageArchive: storagearchive.Config{
						RepoPasswordSecret: testArchiveHMACSecret,
					},
					StorageArchiveClient: &fakeStorageArchiveClient{},
				}

				key := client.ObjectKeyFromObject(ws)

				// First reconcile must delete the dead/wrong-node hold Pod and keep the runtime Pod alive.
				res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)
				assert.Greater(t, res.RequeueAfter, time.Duration(0), "must requeue after deleting stale hold Pod")

				liveRuntime := new(corev1.Pod)
				require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(runtimePod), liveRuntime))
				assert.True(t, liveRuntime.DeletionTimestamp.IsZero(), "runtime Pod must NOT be deleted while hold Pod is dead or on the wrong node")

				err = kubeClient.Get(ctx, client.ObjectKeyFromObject(staleHold), new(corev1.Pod))
				assert.True(t, apierrors.IsNotFound(err), "stale or terminal hold Pod must be deleted for replacement")
			})
		}
	})

	t.Run("replaces evicted terminal hold pod during warm-suspend", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)
		suspendedAt := metav1.NewTime(now.Add(-5 * time.Minute))

		ws := &workspacesv1alpha1.Workspace{
			Name:       "warm-evicted-hold-ws",
			Namespace:  testNamespace,
			UID:        types.UID("uid-warm-evicted-hold"),
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image:        testRuntimeImage,
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testArchiveStorageClass,
					Size:             resource.MustParse("10Gi"),
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled: true,
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-warm-evicted-hold-ws-home",
				SuspendedAt:         &suspendedAt,
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State: workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
				},
			},
		}

		homePVC := &corev1.PersistentVolumeClaim{
			Name:      ws.Status.HomeVolumeClaimName,
			Namespace: testNamespace,
			Annotations: map[string]string{
				testSelectedNodeAnnotation: auditTestNodeName,
			},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

		evictedHold := storagearchive.BuildHoldPod(
			ws,
			homePVC.Name,
			false,
			storagearchive.Config{},
			rcplatform.Placement{},
			storagearchive.WithHoldNodeName(auditTestNodeName),
		)
		evictedHold.UID = types.UID("uid-evicted-hold")
		evictedHold.Spec.NodeName = auditTestNodeName
		evictedHold.Status.Phase = corev1.PodFailed
		require.NoError(t, controllerutil.SetControllerReference(ws, evictedHold, scheme))

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, homePVC).
			WithObjects(ws, homePVC, evictedHold).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Clock:     clk,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.StorageArchive.ClusterName = testArchiveCluster
				cfg.StorageArchive.Bucket = auditTestArchiveBucket
				cfg.StorageArchive.Region = testArchiveRegion
			}),
			StorageArchive: storagearchive.Config{
				RepoPasswordSecret: testArchiveHMACSecret,
			},
			StorageArchiveClient: &fakeStorageArchiveClient{},
		}

		key := client.ObjectKeyFromObject(ws)

		// First reconcile deletes the failed hold Pod and requeues promptly (not after the full archive delay).
		res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		assert.Equal(t, workspaceobj.DefaultDependencyRequeue, res.RequeueAfter, "must requeue promptly to recreate replaced hold Pod")

		err = kubeClient.Get(ctx, client.ObjectKeyFromObject(evictedHold), new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "evicted terminal hold Pod must be deleted")

		// Next reconcile creates a fresh hold Pod pinned to the home node.
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		freshHold := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.HoldPodName(ws)}, freshHold))
		assert.Equal(t, auditTestNodeName, freshHold.Annotations[storagearchive.HoldNodeAnnotation])
		assert.Empty(t, freshHold.Status.Phase)
	})

	t.Run("releases orphaned hold pod when suspend is cancelled and archive disabled before Status.StorageArchive is set", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := newWarmWakeTestScheme(t)

		ws := &workspacesv1alpha1.Workspace{
			Name:       "orphan-hold-ws",
			Namespace:  testNamespace,
			UID:        types.UID("uid-orphan-hold"),
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("10Gi"),
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled: true,
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-orphan-hold-ws-home",
			},
		}

		homePVC := &corev1.PersistentVolumeClaim{
			Name:      ws.Status.HomeVolumeClaimName,
			Namespace: testNamespace,
			Annotations: map[string]string{
				testSelectedNodeAnnotation: auditTestNodeName,
			},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				VolumeMode:  ptr.To(corev1.PersistentVolumeFilesystem),
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, homePVC).
			WithObjects(ws, homePVC).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.RunnerImage = testWarmWakeRunnerImage
				cfg.Runtime.RCKubeImage = testWarmWakeRCKubeImage
			}),
		}

		key := client.ObjectKeyFromObject(ws)

		// 1. Start the Workspace and schedule its runtime Pod on auditTestNodeName.
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		runtimePod := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, key, runtimePod))
		runtimePod.Spec.NodeName = auditTestNodeName
		require.NoError(t, kubeClient.Update(ctx, runtimePod))

		// 2. Request suspend: EnsureHoldPodForSuspend creates the node-pinned hold Pod while Status.StorageArchive is still nil.
		require.NoError(t, kubeClient.Get(ctx, key, ws))
		ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
		require.NoError(t, kubeClient.Update(ctx, ws))

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		holdKey := client.ObjectKey{Namespace: testNamespace, Name: storagearchive.HoldPodName(ws)}
		require.NoError(t, kubeClient.Get(ctx, holdKey, new(corev1.Pod)), "suspend must create hold Pod")
		require.NoError(t, kubeClient.Get(ctx, key, ws))
		require.Nil(t, ws.Status.StorageArchive, "Status.StorageArchive is still nil before runtime Pod stops")

		// 3. Cancel suspend and disable archive simultaneously: syncRunningPod must still clean up the orphaned hold Pod.
		ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
		ws.Spec.Storage.Archive.Enabled = false
		require.NoError(t, kubeClient.Update(ctx, ws))

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		err = kubeClient.Get(ctx, holdKey, new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "orphaned hold Pod must be deleted even when archive was disabled before Status.StorageArchive was populated")
	})

	// ROOT CAUSE:
	// handleHomeLoadError only ran archive cleanup for a Terminating Home PVC
	// when ws.DesiredSuspended() was true. If a user wakes (DesiredState=Running)
	// an Archiving/WarmSuspended Workspace while its Home PVC is still
	// Terminating, archive Jobs and hold Pods holding pvc-protection are never
	// deleted and a succeeded push Job is never checkpointed into Archived,
	// causing a permanent VolumeClaimConflict deadlock.
	t.Run("waking an Archiving workspace with a Terminating home PVC checkpoints Archived and releases archive artifacts", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)
		delTime := metav1.NewTime(now.Add(-time.Minute))

		ws := &workspacesv1alpha1.Workspace{
			Name:       "wake-terminating-archiving-ws",
			Namespace:  testNamespace,
			UID:        types.UID("uid-wake-term-archiving"),
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image:        testRuntimeImage,
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("10Gi"),
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled: true,
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-wake-terminating-archiving-ws-home",
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
				},
			},
		}

		terminatingHome := &corev1.PersistentVolumeClaim{
			Name:              ws.Status.HomeVolumeClaimName,
			Namespace:         testNamespace,
			UID:               types.UID("uid-wake-term-home-pvc"),
			DeletionTimestamp: &delTime,
			Finalizers:        []string{testPVCProtectionFinalizer},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, terminatingHome, scheme))

		pushJob := &batchv1.Job{
			Name:      storagearchive.PushJobName(ws),
			Namespace: testNamespace,
			UID:       types.UID("uid-wake-term-push-job"),
			Spec: batchv1.JobSpec{
				Template: corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{
							{Name: storagearchive.BlockPushContainerName, Image: storagearchive.Config{}.BlockArchiveImageOrDefault()},
						},
					},
				},
			},
			Status: batchv1.JobStatus{
				Succeeded: 1,
				Conditions: []batchv1.JobCondition{
					{Type: batchv1.JobComplete, Status: corev1.ConditionTrue},
				},
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, pushJob, scheme))

		holdPod := storagearchive.BuildHoldPod(ws, terminatingHome.Name, false, storagearchive.Config{}, rcplatform.Placement{})
		holdPod.UID = types.UID("uid-wake-term-hold")
		require.NoError(t, controllerutil.SetControllerReference(ws, holdPod, scheme))

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, terminatingHome, pushJob).
			WithObjects(ws, terminatingHome, pushJob, holdPod).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Clock:     clk,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.StorageArchive.ClusterName = testArchiveCluster
				cfg.StorageArchive.Bucket = auditTestArchiveBucket
				cfg.StorageArchive.Region = testArchiveRegion
			}),
		}

		key := client.ObjectKeyFromObject(ws)
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		updated := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, key, updated))
		require.NotNil(t, updated.Status.StorageArchive)
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchived, updated.Status.StorageArchive.State, "succeeded push Job must be checkpointed into Archived even when waking")
		assert.Equal(t, storagearchive.Ext4BlockSnapshotPrefix+"latest", updated.Status.StorageArchive.SnapshotID)

		err = kubeClient.Get(ctx, client.ObjectKeyFromObject(pushJob), new(batchv1.Job))
		assert.True(t, apierrors.IsNotFound(err), "push Job holding terminating PVC must be deleted")

		err = kubeClient.Get(ctx, client.ObjectKeyFromObject(holdPod), new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "hold Pod holding terminating PVC must be deleted")
	})

	t.Run("waking a WarmSuspended workspace with a Terminating home PVC releases legacy hold pod without deleting any live runtime pod", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
		delTime := metav1.NewTime(now.Add(-time.Minute))

		ws := &workspacesv1alpha1.Workspace{
			Name:       "wake-terminating-warm-ws",
			Namespace:  testNamespace,
			UID:        types.UID("uid-wake-term-warm"),
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image:        testRuntimeImage,
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("10Gi"),
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled: true,
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-wake-terminating-warm-ws-home",
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State: workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
				},
			},
		}

		terminatingHome := &corev1.PersistentVolumeClaim{
			Name:              ws.Status.HomeVolumeClaimName,
			Namespace:         testNamespace,
			UID:               types.UID("uid-wake-term-warm-pvc"),
			DeletionTimestamp: &delTime,
			Finalizers:        []string{testPVCProtectionFinalizer},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, terminatingHome, scheme))

		legacyHold := storagearchive.BuildHoldPod(ws, terminatingHome.Name, false, storagearchive.Config{}, rcplatform.Placement{})
		legacyHold.UID = types.UID("uid-wake-term-warm-hold")
		require.NoError(t, controllerutil.SetControllerReference(ws, legacyHold, scheme))

		runtimePod := &corev1.Pod{
			Name:      ws.Name,
			Namespace: testNamespace,
			UID:       types.UID("uid-wake-term-warm-runtime"),
			Spec: corev1.PodSpec{
				NodeName:   auditTestNodeName,
				Containers: []corev1.Container{{Name: testRuntimeContainerName, Image: testRuntimeImage}},
			},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, runtimePod, scheme))

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, terminatingHome).
			WithObjects(ws, terminatingHome, legacyHold, runtimePod).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.StorageArchive.ClusterName = testArchiveCluster
				cfg.StorageArchive.Bucket = auditTestArchiveBucket
				cfg.StorageArchive.Region = testArchiveRegion
			}),
		}

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
		require.NoError(t, err)

		err = kubeClient.Get(ctx, client.ObjectKeyFromObject(legacyHold), new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "legacy PVC-mounting hold Pod holding terminating PVC must be deleted even when waking")

		liveRuntime := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(runtimePod), liveRuntime))
		assert.True(t, liveRuntime.DeletionTimestamp.IsZero(), "live runtime Pod must not be deleted when DesiredState is Running")
	})

	// ROOT CAUSE:
	// archiveartifacts.DeleteSecret deleted <workspace>-archive-creds by
	// namespace and name without checking controller ownership or pinning a UID
	// precondition. A Running archive-enabled Workspace encountering a
	// terminating Home PVC (or completing a push Job) could delete an unrelated
	// Secret occupying that name.
	t.Run("verifies archive creds Secret ownership and UID precondition during terminating-home wake cleanup", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name        string
			ownedSecret bool
		}{
			{
				name:        "does not delete unrelated Secret when archive creds were never created",
				ownedSecret: false,
			},
			{
				name:        "deletes owned Secret with UID precondition",
				ownedSecret: true,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx := t.Context()
				scheme := newArchiveTestScheme(t)
				now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
				delTime := metav1.NewTime(now.Add(-time.Minute))

				ws := &workspacesv1alpha1.Workspace{
					Name:       "wake-secret-owner-ws",
					Namespace:  testNamespace,
					UID:        types.UID("uid-wake-secret-owner"),
					Finalizers: []string{workspaceFinalizer},
					Spec: workspacesv1alpha1.WorkspaceSpec{
						Image:        testRuntimeImage,
						DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
						Storage: &workspacesv1alpha1.PersistentStorageSpec{
							Size: resource.MustParse("10Gi"),
							Archive: &workspacesv1alpha1.StorageArchiveSpec{
								Enabled: true,
							},
						},
					},
					Status: workspacesv1alpha1.WorkspaceStatus{
						HomeVolumeClaimName: "workspace-wake-secret-owner-ws-home",
					},
				}

				terminatingHome := &corev1.PersistentVolumeClaim{
					Name:              ws.Status.HomeVolumeClaimName,
					Namespace:         testNamespace,
					UID:               types.UID("uid-wake-secret-owner-pvc"),
					DeletionTimestamp: &delTime,
					Finalizers:        []string{testPVCProtectionFinalizer},
					Spec: corev1.PersistentVolumeClaimSpec{
						AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
						Resources: corev1.VolumeResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
						},
					},
					Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
				}
				require.NoError(t, controllerutil.SetControllerReference(ws, terminatingHome, scheme))

				credsSecret := &corev1.Secret{
					Name:      storagearchive.CredsSecretName(ws),
					Namespace: testNamespace,
					UID:       types.UID("uid-archive-creds-secret"),
					Data:      map[string][]byte{"key": []byte("unrelated-data")},
				}
				if tc.ownedSecret {
					require.NoError(t, controllerutil.SetControllerReference(ws, credsSecret, scheme))
				}

				var deletedSecretUID types.UID

				kubeClient := fake.NewClientBuilder().
					WithScheme(scheme).
					WithStatusSubresource(ws, terminatingHome).
					WithObjects(ws, terminatingHome, credsSecret).
					WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
					WithInterceptorFuncs(interceptor.Funcs{
						Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
							if _, ok := obj.(*corev1.Secret); ok && obj.GetName() == credsSecret.Name {
								delOpts := new(client.DeleteOptions).ApplyOptions(opts)
								if delOpts.Preconditions != nil && delOpts.Preconditions.UID != nil {
									deletedSecretUID = *delOpts.Preconditions.UID
								}
							}

							return c.Delete(ctx, obj, opts...)
						},
					}).
					Build()

				reconciler := &WorkspaceReconciler{
					Client:    kubeClient,
					APIReader: kubeClient,
					Scheme:    scheme,
					Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
						cfg.StorageArchive.ClusterName = testArchiveCluster
						cfg.StorageArchive.Bucket = auditTestArchiveBucket
						cfg.StorageArchive.Region = testArchiveRegion
					}),
				}

				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
				if tc.ownedSecret {
					require.NoError(t, err)
					assert.Equal(t, credsSecret.UID, deletedSecretUID, "owned creds Secret deletion must pass UID precondition")
					err = kubeClient.Get(ctx, client.ObjectKeyFromObject(credsSecret), new(corev1.Secret))
					assert.True(t, apierrors.IsNotFound(err), "owned archive creds Secret must be deleted")
				} else {
					require.ErrorContains(t, err, "not controlled by Workspace")

					got := new(corev1.Secret)
					require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(credsSecret), got), "unrelated Secret must never be deleted")
					assert.Equal(t, credsSecret.UID, got.UID)
				}
			})
		}
	})

	t.Run("verifies archive creds Secret ownership and UID precondition during succeeded-push cleanup", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name        string
			ownedSecret bool
		}{
			{
				name:        "does not delete unrelated Secret after succeeded push",
				ownedSecret: false,
			},
			{
				name:        "deletes owned Secret with UID precondition after succeeded push",
				ownedSecret: true,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx := t.Context()
				scheme := newArchiveTestScheme(t)
				now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
				clk := testingclock.NewFakeClock(now)
				delTime := metav1.NewTime(now.Add(-time.Minute))

				ws := &workspacesv1alpha1.Workspace{
					Name:       "push-secret-owner-ws",
					Namespace:  testNamespace,
					UID:        types.UID("uid-push-secret-owner"),
					Finalizers: []string{workspaceFinalizer},
					Spec: workspacesv1alpha1.WorkspaceSpec{
						Image:        testRuntimeImage,
						DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
						Storage: &workspacesv1alpha1.PersistentStorageSpec{
							Size: resource.MustParse("10Gi"),
							Archive: &workspacesv1alpha1.StorageArchiveSpec{
								Enabled: true,
							},
						},
					},
					Status: workspacesv1alpha1.WorkspaceStatus{
						HomeVolumeClaimName: "workspace-push-secret-owner-ws-home",
						StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
							State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
						},
					},
				}

				terminatingHome := &corev1.PersistentVolumeClaim{
					Name:              ws.Status.HomeVolumeClaimName,
					Namespace:         testNamespace,
					UID:               types.UID("uid-push-secret-owner-pvc"),
					DeletionTimestamp: &delTime,
					Finalizers:        []string{testPVCProtectionFinalizer},
					Spec: corev1.PersistentVolumeClaimSpec{
						AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
						Resources: corev1.VolumeResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
						},
					},
					Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
				}
				require.NoError(t, controllerutil.SetControllerReference(ws, terminatingHome, scheme))

				pushJob := &batchv1.Job{
					Name:      storagearchive.PushJobName(ws),
					Namespace: testNamespace,
					UID:       types.UID("uid-push-secret-owner-job"),
					Spec: batchv1.JobSpec{
						Template: corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{
									{Name: storagearchive.BlockPushContainerName, Image: storagearchive.Config{}.BlockArchiveImageOrDefault()},
								},
							},
						},
					},
					Status: batchv1.JobStatus{
						Succeeded: 1,
						Conditions: []batchv1.JobCondition{
							{Type: batchv1.JobComplete, Status: corev1.ConditionTrue},
						},
					},
				}
				require.NoError(t, controllerutil.SetControllerReference(ws, pushJob, scheme))

				credsSecret := &corev1.Secret{
					Name:      storagearchive.CredsSecretName(ws),
					Namespace: testNamespace,
					UID:       types.UID("uid-push-creds-secret"),
				}
				if tc.ownedSecret {
					require.NoError(t, controllerutil.SetControllerReference(ws, credsSecret, scheme))
				}

				var deletedSecretUID types.UID

				kubeClient := fake.NewClientBuilder().
					WithScheme(scheme).
					WithStatusSubresource(ws, terminatingHome, pushJob).
					WithObjects(ws, terminatingHome, pushJob, credsSecret).
					WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
					WithInterceptorFuncs(interceptor.Funcs{
						Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
							if _, ok := obj.(*corev1.Secret); ok && obj.GetName() == credsSecret.Name {
								delOpts := new(client.DeleteOptions).ApplyOptions(opts)
								if delOpts.Preconditions != nil && delOpts.Preconditions.UID != nil {
									deletedSecretUID = *delOpts.Preconditions.UID
								}
							}

							return c.Delete(ctx, obj, opts...)
						},
					}).
					Build()

				reconciler := &WorkspaceReconciler{
					Client:    kubeClient,
					APIReader: kubeClient,
					Scheme:    scheme,
					Clock:     clk,
					Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
						cfg.StorageArchive.ClusterName = testArchiveCluster
						cfg.StorageArchive.Bucket = auditTestArchiveBucket
						cfg.StorageArchive.Region = testArchiveRegion
					}),
				}

				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
				if tc.ownedSecret {
					require.NoError(t, err)
					assert.Equal(t, credsSecret.UID, deletedSecretUID, "owned creds Secret deletion must pass UID precondition")
					err = kubeClient.Get(ctx, client.ObjectKeyFromObject(credsSecret), new(corev1.Secret))
					assert.True(t, apierrors.IsNotFound(err), "owned archive creds Secret must be deleted")
				} else {
					require.ErrorContains(t, err, "not controlled by Workspace")

					got := new(corev1.Secret)
					require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(credsSecret), got), "unrelated Secret must never be deleted")
					assert.Equal(t, credsSecret.UID, got.UID)
				}
			})
		}
	})

	// ROOT CAUSE:
	// Removing the archive guard from ReleaseHoldOnScheduledPod made every
	// scheduled Linux Workspace call DeleteObservedOwned for its derived hold
	// Pod name. When archiving is disabled and Status.StorageArchive is nil, an
	// unrelated Pod occupying <workspace>-archive-hold (for example the runtime
	// Pod of another Workspace literally named <workspace>-archive-hold) caused
	// CheckOwner to error and blocked syncRunningPod from updating readiness.
	t.Run("ignores unrelated hold-name Pod when archiving is disabled and preserves strict ownership check when enabled", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name           string
			archiveEnabled bool
			expectConflict bool
		}{
			{
				name:           "archiving disabled with no archive status skips foreign hold-name Pod and marks Ready",
				archiveEnabled: false,
				expectConflict: false,
			},
			{
				name:           "archiving enabled keeps strict ownership conflict check",
				archiveEnabled: true,
				expectConflict: true,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx := t.Context()
				scheme := newWarmWakeTestScheme(t)

				ws := &workspacesv1alpha1.Workspace{
					Name:       "foreign-hold-name-ws",
					Namespace:  testNamespace,
					UID:        types.UID("uid-foreign-hold-name"),
					Finalizers: []string{workspaceFinalizer},
					Spec: workspacesv1alpha1.WorkspaceSpec{
						DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
						Storage: &workspacesv1alpha1.PersistentStorageSpec{
							Size: resource.MustParse("10Gi"),
						},
					},
					Status: workspacesv1alpha1.WorkspaceStatus{
						HomeVolumeClaimName: "workspace-foreign-hold-name-ws-home",
					},
				}
				if tc.archiveEnabled {
					ws.Spec.Storage.Archive = &workspacesv1alpha1.StorageArchiveSpec{Enabled: true}
				}

				homePVC := &corev1.PersistentVolumeClaim{
					Name:      ws.Status.HomeVolumeClaimName,
					Namespace: testNamespace,
					Spec: corev1.PersistentVolumeClaimSpec{
						AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
						VolumeMode:  ptr.To(corev1.PersistentVolumeFilesystem),
						Resources: corev1.VolumeResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
						},
					},
					Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
				}
				require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

				// Simulate another Workspace literally named "<ws>-archive-hold" whose runtime Pod has that name.
				otherWS := &workspacesv1alpha1.Workspace{
					Name:      storagearchive.HoldPodName(ws),
					Namespace: testNamespace,
					UID:       types.UID("uid-other-ws-hold-name"),
				}
				foreignPod := &corev1.Pod{
					Name:      storagearchive.HoldPodName(ws),
					Namespace: testNamespace,
					UID:       types.UID("uid-foreign-hold-name-pod"),
					Spec: corev1.PodSpec{
						NodeName:   auditTestNodeName,
						Containers: []corev1.Container{{Name: testRuntimeContainerName, Image: testRuntimeImage}},
					},
					Status: corev1.PodStatus{Phase: corev1.PodRunning},
				}
				require.NoError(t, controllerutil.SetControllerReference(otherWS, foreignPod, scheme))

				kubeClient := fake.NewClientBuilder().
					WithScheme(scheme).
					WithStatusSubresource(ws, homePVC).
					WithObjects(ws, homePVC, otherWS, foreignPod).
					WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
					Build()

				reconciler := &WorkspaceReconciler{
					Client:    kubeClient,
					APIReader: kubeClient,
					Scheme:    scheme,
					Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
						cfg.Runtime.RunnerImage = testWarmWakeRunnerImage
						cfg.Runtime.RCKubeImage = testWarmWakeRCKubeImage
					}),
				}

				key := client.ObjectKeyFromObject(ws)

				if tc.expectConflict {
					// Create an already-scheduled, Ready runtime Pod so we directly exercise ReleaseHoldOnScheduledPod.
					// First reconcile without the foreign Pod so the controller builds a topology-matching runtime Pod.
					require.NoError(t, kubeClient.Delete(ctx, foreignPod))
					_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
					require.NoError(t, err)

					runtimePod := new(corev1.Pod)
					require.NoError(t, kubeClient.Get(ctx, key, runtimePod))
					runtimePod.Spec.NodeName = auditTestNodeName
					require.NoError(t, kubeClient.Update(ctx, runtimePod))
					runtimePod.Status.Phase = corev1.PodRunning
					runtimePod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
					require.NoError(t, kubeClient.Status().Update(ctx, runtimePod))

					foreignPod.ResourceVersion = ""
					require.NoError(t, kubeClient.Create(ctx, foreignPod))

					_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
					require.ErrorContains(t, err, "not controlled by Workspace")

					gotForeign := new(corev1.Pod)
					require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(foreignPod), gotForeign), "foreign Pod must never be deleted")
					assert.Equal(t, foreignPod.UID, gotForeign.UID)

					return
				}

				// First reconcile creates the runtime Pod despite the unrelated Pod named <ws>-archive-hold.
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)

				runtimePod := new(corev1.Pod)
				require.NoError(t, kubeClient.Get(ctx, key, runtimePod))
				runtimePod.Spec.NodeName = auditTestNodeName
				require.NoError(t, kubeClient.Update(ctx, runtimePod))
				runtimePod.Status.Phase = corev1.PodRunning
				runtimePod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
				require.NoError(t, kubeClient.Status().Update(ctx, runtimePod))

				// Second reconcile runs syncRunningPod -> ReleaseHoldOnScheduledPod and must mark Workspace Ready.
				_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)

				updated := new(workspacesv1alpha1.Workspace)
				require.NoError(t, kubeClient.Get(ctx, key, updated))
				readyCond := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
				require.NotNil(t, readyCond)
				assert.Equal(t, metav1.ConditionTrue, readyCond.Status, "Workspace must become Ready when archiving is disabled")
				assert.Equal(t, workspaceobj.ReasonWorkspaceReady, readyCond.Reason)

				gotForeign := new(corev1.Pod)
				require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(foreignPod), gotForeign), "foreign Pod must remain untouched")
				assert.Equal(t, foreignPod.UID, gotForeign.UID)
			})
		}
	})
}
