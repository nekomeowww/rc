package workspacectrl

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/internal/worktrees"
)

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
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(wsObj, homePVC, &batchv1.Job{}).
			WithObjects(sc, wsObj, homePVC, inFlightJob, credsSecret).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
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
		assert.Zero(t, res.RequeueAfter, "the Job watch starts the next pass")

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
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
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

		// ROOT CAUSE:
		//
		// ensureCredsSecret read the creds Secret by its deterministic name and
		// updated it with freshly minted STS credentials and the repository
		// password without checking who controlled it. A Secret of that name
		// owned by another controller received the credentials, so its
		// consumers could read them.
		//
		// The fix checks the controller owner before the update and fails the
		// pass, leaving the foreign Secret unchanged.
		t.Run("does not write credentials into a foreign Secret", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
			_, wsObj, _, kubeClient, reconciler := newRestoreFixture(t, start)
			key := client.ObjectKeyFromObject(wsObj)

			foreign := &corev1.Secret{
				Name:      storagearchive.CredsSecretName(wsObj),
				Namespace: testNamespace,
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: testForeignOwnerAPIVersion,
						Kind:       "Deployment",
						Name:       testForeignOwnerName,
						UID:        types.UID("other-app-uid"),
						Controller: new(true),
					},
				},
				Data: map[string][]byte{
					"config": []byte("foreign"),
				},
			}
			require.NoError(t, kubeClient.Create(ctx, foreign))

			_, _ = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})

			got := new(corev1.Secret)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(foreign), got))
			assert.Equal(t, map[string][]byte{"config": []byte("foreign")}, got.Data, "a foreign Secret must not receive archive credentials")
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

			return clk, wsObj, archiveClient, kubeClient, reconciler
		}

		const standaloneJobRolloutYAML = `
apiVersion: config.rc.ayaka.io/v1alpha1
storageArchive:
  clusterName: example-cluster
  bucket: example-bucket
  region: us-east-2
  restoreMode: pod
rollouts:
  archiveRestoreMode:
    rules:
      - name: standalone-restore
        matchRuntimeClasses: ["gvisor", "kata-block-job"]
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
				standaloneJobRolloutYAML,
			)
			key := client.ObjectKeyFromObject(wsObj)

			// 1. Wake from Archived -> creates standalone runc Job, no runtime Pod yet.
			res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Zero(t, res.RequeueAfter, "the Job watch starts the next pass")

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

			// One pass records State=Active; the pass its status write starts
			// deletes the restore Job.
			for range 2 {
				_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)
			}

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
				"kata-block-job",
				corev1.PersistentVolumeBlock,
				standaloneJobRolloutYAML,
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

		t.Run("SuspendMidRestoreCancelsJobDeletesPartialPVCAndReturnsToArchived", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			_, wsObj, _, kubeClient, reconciler := newArchivedWorkspaceFixture(
				t,
				"ws-job-suspend",
				"gvisor",
				corev1.PersistentVolumeFilesystem,
				standaloneJobRolloutYAML,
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
				standaloneJobRolloutYAML,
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

			// One pass records LastError; the pass its status write starts
			// deletes the failed Job and backs off.
			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.NoError(t, kubeClient.Get(ctx, jobKey, new(batchv1.Job)), "keep the failed restore Job until LastError is persisted")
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

			for range 2 {
				res, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)
			}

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
				standaloneJobRolloutYAML,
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
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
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
			// One pass records State=Active; the pass its status write starts
			// deletes the restore Job.
			res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Zero(t, res.RequeueAfter, "the status write starts the next pass")
			assert.Empty(t, stateAtJobDelete, "the restore Job is not deleted before State=Active is persisted")

			res, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Zero(t, res.RequeueAfter, "the Job watch starts the next pass while the restore Job terminates")
			assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateActive, stateAtJobDelete, "State=Active must be persisted before deleting restore Job")
			assert.True(t, apierrors.IsNotFound(baseClient.Get(ctx, key, new(corev1.Pod))), "runtime Pod must not be created while restore Job still exists")

			// Another reconcile while the restore Job is still terminating (now with State=Active)
			// must still wait for the restore Job to be absent before creating the runtime Pod.
			res, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Zero(t, res.RequeueAfter)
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
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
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
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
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
					WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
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
					assert.Zero(t, res.RequeueAfter, "the hold Pod watch starts the next pass")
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

				secretDeletes := 0
				baseClient := fake.NewClientBuilder().
					WithScheme(scheme).
					WithStatusSubresource(ws, homePVC).
					WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
					WithObjects(ws, homePVC).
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
