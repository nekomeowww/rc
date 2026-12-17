package workspaces

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	testingclock "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/podvolume"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

const (
	testArchiveStorageClass = "topolvm-thin"
	testArchiveProvisioner  = "topolvm.io"
	testArchiveCluster      = "example-cluster"
	testArchiveRegion       = "us-east-2"
	testArchiveBucket       = "workspace-archives-bucket"
	testArchiveHMACSecret   = "test-hmac-secret"
	testArchiveKind         = "Workspace"
)

type fakeStorageArchiveClient struct {
	mintedPrefixes  []string
	mintedDurations []time.Duration
	deletedPrefixes []string
	mintFunc        func(prefix string, call int) (*ArchiveCredentials, error)
}

func (f *fakeStorageArchiveClient) MintScopedCredentials(_ context.Context, _, _, prefix string, sessionDuration time.Duration) (*ArchiveCredentials, error) {
	f.mintedPrefixes = append(f.mintedPrefixes, prefix)
	f.mintedDurations = append(f.mintedDurations, sessionDuration)

	if f.mintFunc != nil {
		return f.mintFunc(prefix, len(f.mintedPrefixes))
	}

	return &ArchiveCredentials{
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

	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		corev1.AddToScheme,
		batchv1.AddToScheme,
		coordinationv1.AddToScheme,
		rbacv1.AddToScheme,
		storagev1.AddToScheme,
		repositoriesv1alpha1.AddToScheme,
		workspacesv1alpha1.AddToScheme,
	} {
		require.NoError(t, add(scheme))
	}

	return scheme
}

func TestWorkspaceStorageArchiveLifecycle(t *testing.T) {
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

	workspace := &workspacesv1alpha1.Workspace{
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
		Name:      "workspace-arch-ws-home",
		Namespace: testNamespace,
		OwnerReferences: []metav1.OwnerReference{
			{
				APIVersion: workspacesv1alpha1.GroupVersion.String(),
				Kind:       testArchiveKind,
				Name:       workspace.Name,
				UID:        workspace.UID,
				Controller: boolPointer(true),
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
		WithStatusSubresource(workspace, homePVC, &batchv1.Job{}).
		WithObjects(sc, workspace, homePVC).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		Build()

	archiveClient := &fakeStorageArchiveClient{}
	reconciler := &WorkspaceReconciler{
		Client:      kubeClient,
		APIReader:   kubeClient,
		Scheme:      scheme,
		RunnerImage: testRunnerImage,
		Clock:       clk,
		StorageArchive: StorageArchiveConfig{
			ClusterName:        testArchiveCluster,
			DefaultBucket:      "example-workspace-archives",
			DefaultRegion:      "us-east-2",
			RepoPasswordSecret: testArchiveHMACSecret,
		},
		StorageArchiveClient: archiveClient,
	}
	key := client.ObjectKeyFromObject(workspace)

	// 1. Suspended within 1h: creates Hold Pod with do-not-disrupt and keeps PVC.
	{
		res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		assert.Greater(t, res.RequeueAfter, time.Duration(0), "requeues until archiveAfterSuspended elapses")

		holdPod := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveHoldPodName(workspace)}, holdPod))
		assert.Equal(t, "true", holdPod.Annotations[karpenterDoNotDisruptKey])

		require.NoError(t, kubeClient.Get(ctx, key, workspace))
		require.NotNil(t, workspace.Status.StorageArchive)
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended, workspace.Status.StorageArchive.State)
	}

	// 2. Advance clock past 1h: removes Hold Pod, then creates Archive Job + scoped STS Secret.
	{
		clk.Step(61 * time.Minute)

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		// Hold Pod deleted; next reconcile creates STS Secret + Archive Job.
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveHoldPodName(workspace)}, new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "warm-suspend hold Pod must be deleted before running archive Job")

		job := new(batchv1.Job)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveJobName(workspace)}, job))
		assert.Equal(t, "true", job.Spec.Template.Annotations[karpenterDoNotDisruptKey])
		assert.Contains(t, archiveClient.mintedPrefixes, testArchiveCluster+"/"+testNamespace+"/"+workspace.Name)

		secret := new(corev1.Secret)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveCredsSecretName(workspace)}, secret))

		// Mark Archive Job succeeded -> controller deletes Secret, Job, and local PVC.
		job.Status.Succeeded = 1
		job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
		require.NoError(t, kubeClient.Status().Update(ctx, job))

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: homePVC.Name}, new(corev1.PersistentVolumeClaim))
		assert.True(t, apierrors.IsNotFound(err), "local PVC is deleted after verified S3 archive")

		err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveCredsSecretName(workspace)}, new(corev1.Secret))
		assert.True(t, apierrors.IsNotFound(err), "temporary STS Secret is deleted after archive")

		require.NoError(t, kubeClient.Get(ctx, key, workspace))
		require.NotNil(t, workspace.Status.StorageArchive)
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchived, workspace.Status.StorageArchive.State)
	}

	// 3. Wake from Archived: recreates empty PVC and injects restore-home initContainer with STS Secret isolated from main container.
	{
		require.NoError(t, kubeClient.Get(ctx, key, workspace))
		workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
		require.NoError(t, kubeClient.Update(ctx, workspace))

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
		assert.Equal(t, archiveRestoreInitName, pod.Spec.InitContainers[0].Name)
		assert.NotEmpty(t, pod.Spec.InitContainers[0].EnvFrom, "restore initContainer mounts temporary STS Secret")
		require.NotEmpty(t, pod.Spec.Containers, "runtime Pod must have at least one main container")

		for _, c := range pod.Spec.Containers {
			for _, ef := range c.EnvFrom {
				if ef.SecretRef != nil {
					assert.NotEqual(t, archiveCredsSecretName(workspace), ef.SecretRef.Name, "main container must never see archive STS credentials")
				}
			}
		}
	}

	// 4. Delete Workspace: cleans up S3 archive prefix before removing finalizer.
	{
		require.NoError(t, kubeClient.Delete(ctx, workspace))

		for range 5 {
			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
		}

		assert.Contains(t, archiveClient.deletedPrefixes, testArchiveCluster+"/"+testNamespace+"/"+workspace.Name)
	}
}

func TestWorkspaceStorageArchiveRejectsEmptyRepoPasswordSecret(t *testing.T) {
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
	workspace := &workspacesv1alpha1.Workspace{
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
				Name:       workspace.Name,
				UID:        workspace.UID,
				Controller: boolPointer(true),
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
		WithStatusSubresource(workspace, homePVC, &batchv1.Job{}).
		WithObjects(sc, workspace, homePVC).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		Build()

	archiveClient := &fakeStorageArchiveClient{}
	reconciler := &WorkspaceReconciler{
		Client:    kubeClient,
		APIReader: kubeClient,
		Scheme:    scheme,
		Clock:     clk,
		StorageArchive: StorageArchiveConfig{
			ClusterName:        testArchiveCluster,
			DefaultBucket:      testArchiveBucket,
			DefaultRegion:      testArchiveRegion,
			RepoPasswordSecret: "",
		},
		StorageArchiveClient: archiveClient,
	}

	key := client.ObjectKeyFromObject(workspace)
	_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
	require.NoError(t, err)

	require.NoError(t, kubeClient.Get(ctx, key, workspace))
	require.NotNil(t, workspace.Status.StorageArchive)
	assert.Contains(t, workspace.Status.StorageArchive.LastError, "RC_ARCHIVE_REPO_PASSWORD_SECRET")

	err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveCredsSecretName(workspace)}, new(corev1.Secret))
	assert.True(t, apierrors.IsNotFound(err), "must not create credentials Secret when repo password secret is empty")
	assert.Empty(t, archiveClient.mintedPrefixes)
}

func TestWorkspaceStorageArchiveWakeCancelsInFlightJob(t *testing.T) {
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

	workspace := &workspacesv1alpha1.Workspace{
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
				Name:       workspace.Name,
				UID:        workspace.UID,
				Controller: boolPointer(true),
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
		Name:      archiveJobName(workspace),
		Namespace: testNamespace,
		Status: batchv1.JobStatus{
			Succeeded: 1,
		},
	}

	credsSecret := &corev1.Secret{
		Name:      archiveCredsSecretName(workspace),
		Namespace: testNamespace,
	}

	kubeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(workspace, homePVC, &batchv1.Job{}).
		WithObjects(sc, workspace, homePVC, inFlightJob, credsSecret).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		Build()

	reconciler := &WorkspaceReconciler{
		Client:    kubeClient,
		APIReader: kubeClient,
		Scheme:    scheme,
		Clock:     clk,
		StorageArchive: StorageArchiveConfig{
			ClusterName:        testArchiveCluster,
			DefaultBucket:      testArchiveBucket,
			DefaultRegion:      testArchiveRegion,
			RepoPasswordSecret: testArchiveHMACSecret,
		},
		StorageArchiveClient: &fakeStorageArchiveClient{},
	}

	key := client.ObjectKeyFromObject(workspace)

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
	assert.Equal(t, workspace.Name, pod.Name)
}

func TestArchivePodBuildersPassTargetViaEnv(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{
		Name:      "env-ws",
		Namespace: testNamespace,
	}
	cfg := StorageArchiveConfig{
		Endpoint:   "http://s3.example.com:9000/",
		KopiaImage: "kopia/kopia:0.22.3",
	}

	target := archiveTarget{
		bucket:   "my-bucket",
		region:   testArchiveRegion,
		prefix:   "cluster/ns/env-ws",
		endpoint: "http://s3.example.com:9000/",
	}

	job := buildArchivePushJob(workspace, "workspace-env-ws-home", false, "rc-kube:latest", cfg, target, effectiveArchivePlacement(workspace, DockerConfig{}))
	require.NotNil(t, job.Spec.ActiveDeadlineSeconds)
	assert.Equal(t, archiveJobActiveDeadlineSeconds, *job.Spec.ActiveDeadlineSeconds)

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
	restoreTarget.snapshotID = "snap-abc123"

	pod := &corev1.Pod{}
	injectArchiveRestoreInitContainer(pod, &archiveRestorePlan{
		target:     restoreTarget,
		secretName: archiveCredsSecretName(workspace),
		kopiaImage: "kopia/kopia:0.22.3",
	})
	require.Len(t, pod.Spec.InitContainers, 1)

	initEnv := make(map[string]string, len(pod.Spec.InitContainers[0].Env))

	for _, e := range pod.Spec.InitContainers[0].Env {
		initEnv[e.Name] = e.Value
	}

	assert.Equal(t, "snap-abc123", initEnv["ARCHIVE_SNAPSHOT_ID"])
}

func TestArchiveHelperPodsKeepPVCRWAndMountRO(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{
		Name:      "ro-test-ws",
		Namespace: testNamespace,
	}
	homeClaim := "workspace-ro-test-ws-home"
	cfg := StorageArchiveConfig{}
	placement := effectiveArchivePlacement(workspace, DockerConfig{})

	t.Run("ArchiveHoldPod", func(t *testing.T) {
		t.Parallel()

		hold := buildArchiveHoldPod(workspace, homeClaim, false, cfg, placement)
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

		target := archiveTarget{
			bucket: "my-bucket",
			region: testArchiveRegion,
			prefix: "cluster/ns/ro-test-ws",
		}

		job := buildArchivePushJob(workspace, homeClaim, false, "rc-kube:latest", cfg, target, placement)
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
		assert.Equal(t, archiveKopiaTmpMountPath, podSpec.Containers[0].VolumeMounts[1].MountPath)
	})
}

func TestStorageArchiveSkipsUnboundPendingPVC(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	scheme := newArchiveTestScheme(t)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	clk := testingclock.NewFakeClock(now)

	wffc := storagev1.VolumeBindingWaitForFirstConsumer
	sc := &storagev1.StorageClass{
		Name:              testArchiveStorageClass,
		Provisioner:       testArchiveProvisioner,
		VolumeBindingMode: &wffc,
	}

	t.Run("NoPriorSnapshotLeavesPendingPVCUnbound", func(t *testing.T) {
		t.Parallel()

		suspendedAt := metav1.NewTime(now.Add(-2 * time.Hour))
		workspace := &workspacesv1alpha1.Workspace{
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
					Name:       workspace.Name,
					UID:        workspace.UID,
					Controller: boolPointer(true),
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
			WithStatusSubresource(workspace, homePVC, &batchv1.Job{}).
			WithObjects(sc.DeepCopy(), workspace, homePVC).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Clock:     clk,
			StorageArchive: StorageArchiveConfig{
				ClusterName:        testArchiveCluster,
				DefaultBucket:      "unbound-archives-bucket",
				DefaultRegion:      testArchiveRegion,
				RepoPasswordSecret: "unbound-hmac-secret",
			},
			StorageArchiveClient: &fakeStorageArchiveClient{},
		}

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		require.NoError(t, err)

		err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveHoldPodName(workspace)}, new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "must not create archive-hold Pod for unbound Pending PVC")

		err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveJobName(workspace)}, new(batchv1.Job))
		assert.True(t, apierrors.IsNotFound(err), "must not create archive-push Job for unbound Pending PVC")

		pvc := new(corev1.PersistentVolumeClaim)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(homePVC), pvc))
		assert.Equal(t, corev1.ClaimPending, pvc.Status.Phase)
	})

	t.Run("PriorSnapshotRestoresArchivedStateAndDeletesUnusedPendingPVC", func(t *testing.T) {
		t.Parallel()

		archivedAt := metav1.NewTime(now.Add(-24 * time.Hour))
		suspendedAt := metav1.NewTime(now.Add(-10 * time.Minute))
		workspace := &workspacesv1alpha1.Workspace{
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
			Name:      "workspace-unbound-snap-ws-home",
			Namespace: testNamespace,
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       testArchiveKind,
					Name:       workspace.Name,
					UID:        workspace.UID,
					Controller: boolPointer(true),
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
			WithStatusSubresource(workspace, homePVC, &batchv1.Job{}).
			WithObjects(sc.DeepCopy(), workspace, homePVC).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Clock:     clk,
			StorageArchive: StorageArchiveConfig{
				ClusterName:        testArchiveCluster,
				DefaultBucket:      "unbound-archives-bucket",
				DefaultRegion:      testArchiveRegion,
				RepoPasswordSecret: "unbound-hmac-secret",
			},
			StorageArchiveClient: &fakeStorageArchiveClient{},
		}

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		require.NoError(t, err)

		err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveHoldPodName(workspace)}, new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "must not create archive-hold Pod for unbound Pending PVC")

		err = kubeClient.Get(ctx, client.ObjectKeyFromObject(homePVC), new(corev1.PersistentVolumeClaim))
		assert.True(t, apierrors.IsNotFound(err), "unused Pending PVC must be deleted when restoring Archived state")

		updated := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), updated))
		require.NotNil(t, updated.Status.StorageArchive)
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchived, updated.Status.StorageArchive.State)
		assert.Equal(t, "snap-keep-me", updated.Status.StorageArchive.SnapshotID)
		require.NotNil(t, updated.Status.StorageArchive.ArchivedAt)
		assert.True(t, archivedAt.Equal(updated.Status.StorageArchive.ArchivedAt))
	})
}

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
func TestStorageArchiveSuspend(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	scheme := newArchiveTestScheme(t)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clk := testingclock.NewFakeClock(now)

	wffc := storagev1.VolumeBindingWaitForFirstConsumer
	sc := &storagev1.StorageClass{
		Name:              testArchiveStorageClass,
		Provisioner:       testArchiveProvisioner,
		VolumeBindingMode: &wffc,
	}

	t.Run("reverts restoring workspace with bound PVC to archived without creating hold pod or archive job", func(t *testing.T) {
		t.Parallel()

		archivedAt := metav1.NewTime(now.Add(-24 * time.Hour))
		suspendedAt := metav1.NewTime(now.Add(-2 * time.Hour))
		workspace := &workspacesv1alpha1.Workspace{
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
			Name:      "workspace-restoring-bound-ws-home",
			Namespace: testNamespace,
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       testArchiveKind,
					Name:       workspace.Name,
					UID:        workspace.UID,
					Controller: boolPointer(true),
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
			Name:      archiveCredsSecretName(workspace),
			Namespace: testNamespace,
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(workspace, homePVC, &batchv1.Job{}).
			WithObjects(sc.DeepCopy(), workspace, homePVC, credsSecret).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		archiveClient := &fakeStorageArchiveClient{}
		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Clock:     clk,
			StorageArchive: StorageArchiveConfig{
				ClusterName:        testArchiveCluster,
				DefaultBucket:      "restoring-archives-bucket",
				DefaultRegion:      testArchiveRegion,
				RepoPasswordSecret: "restoring-hmac-secret",
			},
			StorageArchiveClient: archiveClient,
		}

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		require.NoError(t, err)

		err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveHoldPodName(workspace)}, new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "must not create archive-hold Pod when suspending a Restoring Workspace")

		err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveJobName(workspace)}, new(batchv1.Job))
		assert.True(t, apierrors.IsNotFound(err), "must not create archive-push Job when suspending a Restoring Workspace")

		err = kubeClient.Get(ctx, client.ObjectKeyFromObject(credsSecret), new(corev1.Secret))
		assert.True(t, apierrors.IsNotFound(err), "archive creds Secret must be cleaned up")

		err = kubeClient.Get(ctx, client.ObjectKeyFromObject(homePVC), new(corev1.PersistentVolumeClaim))
		assert.True(t, apierrors.IsNotFound(err), "incomplete bound home PVC must be deleted when reverting to Archived")

		assert.Empty(t, archiveClient.mintedPrefixes, "must not mint credentials for an archive push")

		updated := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), updated))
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
		workspace := &workspacesv1alpha1.Workspace{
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
			Name:      archiveCredsSecretName(workspace),
			Namespace: testNamespace,
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(workspace, &batchv1.Job{}).
			WithObjects(sc.DeepCopy(), workspace, credsSecret).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Clock:     clk,
			StorageArchive: StorageArchiveConfig{
				ClusterName:        testArchiveCluster,
				DefaultBucket:      "restoring-archives-bucket",
				DefaultRegion:      testArchiveRegion,
				RepoPasswordSecret: "restoring-hmac-secret",
			},
			StorageArchiveClient: &fakeStorageArchiveClient{},
		}

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		require.NoError(t, err)

		updated := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), updated))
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

		workspace := &workspacesv1alpha1.Workspace{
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

		cfg := StorageArchiveConfig{
			ClusterName:   testArchiveCluster,
			DefaultBucket: "test-bucket",
			DefaultRegion: testArchiveRegion,
		}
		target := cfg.resolveTarget(workspace)
		job := buildArchivePushJob(workspace, "workspace-cordon-archive-ws-home", false, "rc-kube:latest", cfg, target, effectiveArchivePlacement(workspace, DockerConfig{}))

		assert.Contains(t, job.Spec.Template.Spec.Tolerations, corev1.Toleration{
			Key:      corev1.TaintNodeUnschedulable,
			Operator: corev1.TolerationOpExists,
			Effect:   corev1.TaintEffectNoSchedule,
		})
	})
}

func TestArchivePushScript(t *testing.T) {
	t.Parallel()

	assert.Contains(t, kopiaPushScript, "--keep-latest=5")

	if goruntime.GOOS == "windows" {
		t.Skip("POSIX /bin/sh archive script runs in Linux containers only")
	}

	runPushScript := func(t *testing.T, homeDir string, existingSnapshotsJSON string) (string, string, error) {
		t.Helper()

		binDir := t.TempDir()
		logFile := filepath.Join(binDir, "kopia.log")
		stubPath := filepath.Join(binDir, "kopia")
		stubScript := `#!/bin/sh
printf '%s\n' "$*" >> "` + logFile + `"
if [ "$1" = "snapshot" ] && [ "$2" = "list" ]; then
  printf '%s\n' '` + existingSnapshotsJSON + `'
  exit 0
fi
if [ "$1" = "snapshot" ] && [ "$2" = "create" ]; then
  printf '{}\n'
  exit 0
fi
exit 0
`
		require.NoError(t, os.WriteFile(stubPath, []byte(stubScript), 0o755))

		cmd := exec.Command("/bin/sh", "-c", archivePushCommand())
		cmd.Env = []string{
			"PATH=" + binDir + ":" + os.Getenv("PATH"),
			"ARCHIVE_BUCKET=test-bucket",
			"ARCHIVE_REGION=us-east-2",
			"ARCHIVE_PREFIX=cluster/ns/ws/",
			"ARCHIVE_HOME_DIR=" + homeDir,
		}

		out, err := cmd.CombinedOutput()
		logBytes, _ := os.ReadFile(logFile)

		return string(out), string(logBytes), err
	}

	t.Run("refuses to archive empty home over existing snapshot", func(t *testing.T) {
		t.Parallel()

		homeDir := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(homeDir, "lost+found"), 0o755))

		out, kopiaLog, err := runPushScript(t, homeDir, `[{"id":"snap-existing-1"}]`)
		require.Error(t, err)
		assert.Contains(t, out, "refusing to archive empty")
		assert.Contains(t, out, "snap-existing-1")
		assert.NotContains(t, kopiaLog, "snapshot create")
	})

	t.Run("allows initial snapshot of empty home when repo has no snapshots", func(t *testing.T) {
		t.Parallel()

		homeDir := t.TempDir()
		_, kopiaLog, err := runPushScript(t, homeDir, `[]`)
		require.NoError(t, err)
		assert.Contains(t, kopiaLog, "snapshot create")
	})

	t.Run("archives home containing dotfiles over existing snapshot", func(t *testing.T) {
		t.Parallel()

		homeDir := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(homeDir, "lost+found"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(homeDir, ".bashrc"), []byte("# bashrc\n"), 0o600))

		_, kopiaLog, err := runPushScript(t, homeDir, `[{"id":"snap-existing-1"}]`)
		require.NoError(t, err)
		assert.Contains(t, kopiaLog, "snapshot create")
		assert.NotContains(t, kopiaLog, "snapshot list")
	})
}

func TestArchiveHelpersBlockVolumeMode(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{
		Name:      "block-ws",
		Namespace: testNamespace,
	}
	homeClaim := "workspace-block-ws-home"
	cfg := StorageArchiveConfig{}
	placement := effectiveArchivePlacement(workspace, DockerConfig{})
	target := archiveTarget{
		bucket:     "block-bucket",
		region:     testArchiveRegion,
		prefix:     "cluster/ns/block-ws",
		snapshotID: "snap-block-1",
	}

	expectedBlock := podvolume.BlockMount{Name: archiveHomeVolumeName, PVCVolumeName: archiveHomeVolumeName}

	t.Run("ArchiveHoldPodUsesBlockDevice", func(t *testing.T) {
		t.Parallel()

		hold := buildArchiveHoldPod(workspace, homeClaim, true, cfg, placement)
		require.Len(t, hold.Spec.Containers, 1)
		assert.Empty(t, hold.Spec.Containers[0].VolumeMounts)
		require.Len(t, hold.Spec.Containers[0].VolumeDevices, 1)
		assert.Equal(t, archiveHomeVolumeName, hold.Spec.Containers[0].VolumeDevices[0].Name)
		assert.Equal(t, expectedBlock.DevicePath(), hold.Spec.Containers[0].VolumeDevices[0].DevicePath)
	})

	t.Run("ArchivePushJobUsesMountHomeReadOnly", func(t *testing.T) {
		t.Parallel()

		job := buildArchivePushJob(workspace, homeClaim, true, "rc-kube:latest", cfg, target, placement)
		spec := job.Spec.Template.Spec
		require.Len(t, spec.InitContainers, 1)
		assert.Equal(t, expectedBlock.ContainerName(), spec.InitContainers[0].Name)
		assert.Contains(t, spec.InitContainers[0].Args, "--read-only")
		require.Len(t, spec.Containers, 1)
		require.Len(t, spec.Containers[0].VolumeMounts, 2)
		assert.Equal(t, expectedBlock.BridgeVolumeName(), spec.Containers[0].VolumeMounts[0].Name)
		assert.True(t, spec.Containers[0].VolumeMounts[0].ReadOnly)
		assert.Equal(t, archiveKopiaTmpMountPath, spec.Containers[0].VolumeMounts[1].MountPath)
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

		injectArchiveRestoreInitContainer(pod, &archiveRestorePlan{
			target:          target,
			secretName:      archiveCredsSecretName(workspace),
			kopiaImage:      defaultArchiveKopiaImage,
			homeBlockVolume: true,
		})

		require.Len(t, pod.Spec.InitContainers, 3)
		assert.Equal(t, expectedBlock.ContainerName(), pod.Spec.InitContainers[0].Name)
		assert.Equal(t, archiveRestoreInitName, pod.Spec.InitContainers[1].Name)
		assert.Equal(t, rcplatform.SeedHomeContainerName, pod.Spec.InitContainers[2].Name)

		restore := pod.Spec.InitContainers[1]
		require.Len(t, restore.VolumeMounts, 2)
		assert.Equal(t, expectedBlock.BridgeVolumeName(), restore.VolumeMounts[0].Name)
		assert.Equal(t, runtimeBlockHomeParentPath, restore.VolumeMounts[0].MountPath)
		require.NotNil(t, restore.VolumeMounts[0].MountPropagation)
		assert.Equal(t, corev1.MountPropagationHostToContainer, *restore.VolumeMounts[0].MountPropagation)
		assert.Equal(t, archiveKopiaTmpMountPath, restore.VolumeMounts[1].MountPath)
	})
}

func TestStorageArchiveKopiaResourcesConfig(t *testing.T) {
	t.Run("LoadsCustomResourcesAndParallelFromEnv", func(t *testing.T) {
		t.Setenv("RC_ARCHIVE_KOPIA_CPU_REQUEST", "500m")
		t.Setenv("RC_ARCHIVE_KOPIA_MEMORY_REQUEST", "1Gi")
		t.Setenv("RC_ARCHIVE_KOPIA_CPU_LIMIT", "4")
		t.Setenv("RC_ARCHIVE_KOPIA_MEMORY_LIMIT", "4Gi")
		t.Setenv("RC_ARCHIVE_RESTORE_PARALLEL", "12")

		cfg, err := LoadStorageArchiveConfigFromEnv()
		require.NoError(t, err)
		require.NotNil(t, cfg.KopiaCPURequest)
		require.NotNil(t, cfg.KopiaMemoryRequest)
		require.NotNil(t, cfg.KopiaCPULimit)
		require.NotNil(t, cfg.KopiaMemoryLimit)
		assert.Equal(t, 12, cfg.RestoreParallel)

		workspace := &workspacesv1alpha1.Workspace{
			Name:      "res-test-ws",
			Namespace: testNamespace,
		}
		target := archiveTarget{
			bucket:     "res-test-bucket",
			region:     testArchiveRegion,
			prefix:     "cluster/ns/res-test-ws/",
			snapshotID: "snap-1",
		}

		pod := &corev1.Pod{}
		injectArchiveRestoreInitContainer(pod, &archiveRestorePlan{
			target:     target,
			secretName: archiveCredsSecretName(workspace),
			kopiaImage: defaultArchiveKopiaImage,
			config:     cfg,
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

		job := buildArchivePushJob(workspace, "workspace-res-test-ws-home", false, "", cfg, target, effectiveArchivePlacement(workspace, DockerConfig{}))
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

		_, err := LoadStorageArchiveConfigFromEnv()
		require.Error(t, err)
	})
}

func TestStorageArchiveCRDOverrides(t *testing.T) {
	t.Parallel()

	envMemLim := resource.MustParse("2Gi")
	cfg := StorageArchiveConfig{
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
	workspace := &workspacesv1alpha1.Workspace{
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
	target := archiveTarget{
		bucket:     "res-test-bucket",
		region:     testArchiveRegion,
		prefix:     "cluster/ns/crd-override-ws/",
		snapshotID: "snap-override",
	}

	pod := &corev1.Pod{
		Spec: corev1.PodSpec{
			ImagePullSecrets: workspace.Spec.ImagePullSecrets,
		},
	}
	injectArchiveRestoreInitContainer(pod, &archiveRestorePlan{
		target:     target,
		secretName: archiveCredsSecretName(workspace),
		kopiaImage: defaultArchiveKopiaImage,
		config:     cfg,
		override:   override,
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

	job := buildArchivePushJob(workspace, "workspace-crd-override-ws-home", false, "", cfg, target, effectiveArchivePlacement(workspace, DockerConfig{}))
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

	holdPod := buildArchiveHoldPod(workspace, "workspace-crd-override-ws-home", false, cfg, effectiveArchivePlacement(workspace, DockerConfig{}))
	assert.Equal(t, expectedPullSecrets, holdPod.Spec.ImagePullSecrets)
}

func TestWorkspaceImagePullOptions(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{
		Name:      "pull-options-ws",
		Namespace: testNamespace,
		UID:       types.UID("uid-pull-options"),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			Image:           "registry.example.com/workspace:v1",
			ImagePullPolicy: corev1.PullIfNotPresent,
			ImagePullSecrets: []corev1.LocalObjectReference{
				{Name: "regcred"},
			},
		},
	}
	resolved := &resolvedWorkspace{
		image:         workspace.Spec.Image,
		homeClaimName: "workspace-pull-options-ws-home",
		rcKubeImage:   "registry.example.com/rc-kube:v1",
	}

	pod, err := workspaceRuntimePod(workspace, resolved)
	require.NoError(t, err)
	require.Len(t, pod.Spec.Containers, 1)
	assert.Equal(t, corev1.PullIfNotPresent, pod.Spec.Containers[0].ImagePullPolicy)
	assert.Equal(t, []corev1.LocalObjectReference{{Name: "regcred"}}, pod.Spec.ImagePullSecrets)

	hashWithPullOpts := pod.Annotations[workspaceTopologyAnnotation]
	require.NotEmpty(t, hashWithPullOpts)

	workspaceDefault := workspace.DeepCopy()
	workspaceDefault.Spec.ImagePullPolicy = ""
	workspaceDefault.Spec.ImagePullSecrets = nil

	defaultPod, err := workspaceRuntimePod(workspaceDefault, resolved)
	require.NoError(t, err)
	assert.Empty(t, defaultPod.Spec.Containers[0].ImagePullPolicy)
	assert.Empty(t, defaultPod.Spec.ImagePullSecrets)
	assert.NotEqual(t, hashWithPullOpts, defaultPod.Annotations[workspaceTopologyAnnotation], "topology hash should reflect pull policy/secret changes")
}

func TestStorageArchiveSessionDurationConfig(t *testing.T) {
	assert.Equal(t, time.Hour, (StorageArchiveConfig{}).sessionDuration(), "default STS session duration is 1 hour")

	t.Setenv("RC_ARCHIVE_SESSION_DURATION", "2h")

	cfg, err := LoadStorageArchiveConfigFromEnv()
	require.NoError(t, err)
	assert.Equal(t, 2*time.Hour, cfg.SessionDuration)
	assert.Equal(t, 2*time.Hour, cfg.sessionDuration())

	t.Setenv("RC_ARCHIVE_SESSION_DURATION", "10m")

	_, err = LoadStorageArchiveConfigFromEnv()
	require.Error(t, err)

	t.Setenv("RC_ARCHIVE_SESSION_DURATION", "13h")

	_, err = LoadStorageArchiveConfigFromEnv()
	require.Error(t, err)

	t.Setenv("RC_ARCHIVE_SESSION_DURATION", "15m500ms")

	_, err = LoadStorageArchiveConfigFromEnv()
	require.Error(t, err)
}

func TestWorkspaceStorageArchiveRestoreCredsRefresh(t *testing.T) {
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

		workspace := &workspacesv1alpha1.Workspace{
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
					Name:       workspace.Name,
					UID:        workspace.UID,
					Controller: boolPointer(true),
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
			WithStatusSubresource(workspace, homePVC, &batchv1.Job{}).
			WithObjects(sc, workspace, homePVC).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		archiveClient := &fakeStorageArchiveClient{
			mintFunc: func(_ string, call int) (*ArchiveCredentials, error) {
				return &ArchiveCredentials{
					AccessKeyID:     fmt.Sprintf("ASIATEST%d", call),
					SecretAccessKey: fmt.Sprintf("secret-%d", call),
					SessionToken:    fmt.Sprintf("token-%d", call),
					Expiration:      clk.Now().UTC().Add(time.Hour),
				}, nil
			},
		}

		reconciler := &WorkspaceReconciler{
			Client:      kubeClient,
			APIReader:   kubeClient,
			Scheme:      scheme,
			RunnerImage: testRunnerImage,
			Clock:       clk,
			StorageArchive: StorageArchiveConfig{
				ClusterName:        testArchiveCluster,
				DefaultBucket:      testArchiveBucket,
				DefaultRegion:      testArchiveRegion,
				RepoPasswordSecret: testArchiveHMACSecret,
			},
			StorageArchiveClient: archiveClient,
		}

		return clk, workspace, archiveClient, kubeClient, reconciler
	}

	t.Run("RefreshesWhenExpiringWithinMarginAndOnCrashLoopBackOff", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
		clk, workspace, archiveClient, kubeClient, reconciler := newRestoreFixture(t, start)
		key := client.ObjectKeyFromObject(workspace)

		// Initial reconcile creates the runtime Pod with restore-home and mints STS token #1 (expires 13:00).
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.Len(t, archiveClient.mintedPrefixes, 1)

		secret := new(corev1.Secret)
		secretKey := client.ObjectKey{Namespace: testNamespace, Name: archiveCredsSecretName(workspace)}
		require.NoError(t, kubeClient.Get(ctx, secretKey, secret))
		assert.Equal(t, "token-1", string(secret.Data[archiveSecretKeySessionTok]))
		assert.Equal(t, start.Add(time.Hour).Format(time.RFC3339), secret.Annotations[archiveCredsExpiresAtAnnotation])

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
				Name: archiveRestoreInitName,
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
		assert.Equal(t, "token-2", string(secret.Data[archiveSecretKeySessionTok]))
		assert.Equal(t, clk.Now().UTC().Add(time.Hour).Format(time.RFC3339), secret.Annotations[archiveCredsExpiresAtAnnotation])

		// Advance past token #2 expiry and put restore-home into CrashLoopBackOff (exit code 1).
		clk.Step(65 * time.Minute)

		require.NoError(t, kubeClient.Get(ctx, key, pod))
		pod.Status.InitContainerStatuses = []corev1.ContainerStatus{
			{
				Name: archiveRestoreInitName,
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
		assert.Equal(t, "token-3", string(secret.Data[archiveSecretKeySessionTok]))
	})

	t.Run("RecreatesMissingCredsSecretWhileRestoring", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
		_, workspace, archiveClient, kubeClient, reconciler := newRestoreFixture(t, start)
		key := client.ObjectKeyFromObject(workspace)

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.Len(t, archiveClient.mintedPrefixes, 1)

		secretKey := client.ObjectKey{Namespace: testNamespace, Name: archiveCredsSecretName(workspace)}
		secret := new(corev1.Secret)
		require.NoError(t, kubeClient.Get(ctx, secretKey, secret))
		require.NoError(t, kubeClient.Delete(ctx, secret))

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.Len(t, archiveClient.mintedPrefixes, 2)

		recreated := new(corev1.Secret)
		require.NoError(t, kubeClient.Get(ctx, secretKey, recreated))
		assert.Equal(t, "token-2", string(recreated.Data[archiveSecretKeySessionTok]))
	})

	t.Run("SkipsRefreshAfterRestoreInitSucceeded", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
		clk, workspace, archiveClient, kubeClient, reconciler := newRestoreFixture(t, start)
		key := client.ObjectKeyFromObject(workspace)

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.Len(t, archiveClient.mintedPrefixes, 1)

		clk.Step(2 * time.Hour)

		pod := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, key, pod))
		pod.Status.InitContainerStatuses = []corev1.ContainerStatus{
			{
				Name: archiveRestoreInitName,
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
		clk, workspace, archiveClient, kubeClient, reconciler := newRestoreFixture(t, start)
		archiveClient.mintFunc = func(_ string, _ int) (*ArchiveCredentials, error) {
			return &ArchiveCredentials{
				AccessKeyID:     "AKIASTATIC",
				SecretAccessKey: "static-secret",
			}, nil
		}

		key := client.ObjectKeyFromObject(workspace)

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.Len(t, archiveClient.mintedPrefixes, 1)

		secret := new(corev1.Secret)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveCredsSecretName(workspace)}, secret))
		assert.Empty(t, secret.Annotations[archiveCredsExpiresAtAnnotation])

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
		clk, workspace, archiveClient, kubeClient, reconciler := newRestoreFixture(t, start)

		initialYAML := "storageArchive:\n  clusterName: example-cluster\n  bucket: workspace-archives-bucket\n  region: us-east-2\n"
		store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte(initialYAML), "rv-1")
		require.NoError(t, err)

		reconciler.Config = store
		key := client.ObjectKeyFromObject(workspace)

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
}

func TestArchiveKopiaScriptAndTmpfsTuning(t *testing.T) {
	t.Parallel()

	t.Run("RestoreScriptBoundsContentAndMetadataCachesAndDisablesFileLogging", func(t *testing.T) {
		t.Parallel()

		cmd := archiveRestoreCommand()
		assert.Contains(t, cmd, "--disable-file-logging")
		assert.Contains(t, cmd, `--content-cache-size-mb="${ARCHIVE_KOPIA_CONTENT_CACHE_MB:-64}"`)
		assert.Contains(t, cmd, `--content-cache-size-limit-mb="${ARCHIVE_KOPIA_CONTENT_CACHE_MB:-64}"`)
		assert.Contains(t, cmd, `--metadata-cache-size-mb="${ARCHIVE_KOPIA_METADATA_CACHE_MB:-128}"`)
		assert.Contains(t, cmd, `--metadata-cache-size-limit-mb="${ARCHIVE_KOPIA_METADATA_CACHE_MB:-128}"`)
		assert.Contains(t, cmd, `kopia repository connect s3 "$@"`)
		assert.Contains(t, cmd, `kopia snapshot restore --disable-file-logging`)
	})

	t.Run("ConfigurableKopiaCacheAndTmpfsSize", func(t *testing.T) {
		t.Parallel()

		customTmpfs := resource.MustParse("2Gi")
		cfg := StorageArchiveConfig{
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
		workspace := &workspacesv1alpha1.Workspace{
			Name:      "ws-custom-cache",
			Namespace: testNamespace,
		}
		target := archiveTarget{
			bucket:     "custom-cache-bucket",
			region:     testArchiveRegion,
			prefix:     "example-cluster/default/ws-custom-cache",
			snapshotID: "snap-456",
		}
		placement := rcplatform.Placement{
			NodeSelector: map[string]string{"archive-pool": "workers"},
		}

		restoreJob := buildArchiveRestoreJob(workspace, "ws-custom-cache-home", false, "rc-kube:latest", cfg, target, placement)

		var foundVol *corev1.Volume

		for i := range restoreJob.Spec.Template.Spec.Volumes {
			if restoreJob.Spec.Template.Spec.Volumes[i].Name == archiveKopiaTmpVolumeName {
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

	t.Run("PushScriptSetsPolicyOnlyOnCreateAndIgnoresCacheDirs", func(t *testing.T) {
		t.Parallel()

		cmd := archivePushCommand()
		assert.Contains(t, cmd, "if ! kopia repository connect s3 \"$@\"; then")
		assert.Contains(t, cmd, "kopia repository create s3 \"$@\"")
		assert.Contains(t, cmd, "--ignore-cache-dirs=true")
	})

	t.Run("MemoryEmptyDirMountedOnPushRestoreInitAndRestoreJob", func(t *testing.T) {
		t.Parallel()

		workspace := &workspacesv1alpha1.Workspace{
			Name:      "ws-tuning",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Archive: &workspacesv1alpha1.StorageArchiveSpec{Enabled: true},
				},
			},
		}
		target := archiveTarget{
			bucket:     "example-bucket",
			region:     testArchiveRegion,
			prefix:     "example-cluster/default/ws-tuning",
			snapshotID: "snap-123",
		}
		cfg := StorageArchiveConfig{DefaultBucket: "example-bucket", DefaultRegion: testArchiveRegion}
		placement := rcplatform.Placement{
			NodeSelector: map[string]string{"pool": "devices"},
		}
		expectedLimit := resource.MustParse(archiveKopiaTmpSizeLimit)

		assertKopiaTmpfs := func(t *testing.T, volumes []corev1.Volume, mounts []corev1.VolumeMount) {
			t.Helper()

			var foundVol *corev1.Volume

			for i := range volumes {
				if volumes[i].Name == archiveKopiaTmpVolumeName {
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
				if mounts[i].Name == archiveKopiaTmpVolumeName {
					foundMount = &mounts[i]
					break
				}
			}

			require.NotNil(t, foundMount, "kopia-tmp mount must be present")
			assert.Equal(t, archiveKopiaTmpMountPath, foundMount.MountPath)
		}

		pushJob := buildArchivePushJob(workspace, "ws-tuning-home", false, "rc-kube:latest", cfg, target, placement)
		assertKopiaTmpfs(t, pushJob.Spec.Template.Spec.Volumes, pushJob.Spec.Template.Spec.Containers[0].VolumeMounts)

		restoreJob := buildArchiveRestoreJob(workspace, "ws-tuning-home", false, "rc-kube:latest", cfg, target, placement)
		assertKopiaTmpfs(t, restoreJob.Spec.Template.Spec.Volumes, restoreJob.Spec.Template.Spec.Containers[0].VolumeMounts)

		pod := &corev1.Pod{}
		injectArchiveRestoreInitContainer(pod, &archiveRestorePlan{
			target:     target,
			secretName: archiveCredsSecretName(workspace),
			kopiaImage: defaultArchiveKopiaImage,
			config:     cfg,
		})
		assertKopiaTmpfs(t, pod.Spec.Volumes, pod.Spec.InitContainers[0].VolumeMounts)
	})
}

func TestStandaloneRuncArchiveRestoreJobLifecycle(t *testing.T) {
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

		workspace := &workspacesv1alpha1.Workspace{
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
		require.NoError(t, controllerutil.SetControllerReference(workspace, pvc, scheme))

		archiveClient := &fakeStorageArchiveClient{
			mintFunc: func(_ string, attempt int) (*ArchiveCredentials, error) {
				return &ArchiveCredentials{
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
			WithObjects(workspace, pvc).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte(configYAML), "rv-1")
		require.NoError(t, err)

		reconciler := &WorkspaceReconciler{
			Client:               kubeClient,
			APIReader:            kubeClient,
			Scheme:               scheme,
			RunnerImage:          "example.com/rc-runner:latest",
			RCKubeImage:          "example.com/rc-kube-archive:latest",
			Clock:                clk,
			Config:               store,
			StorageArchive:       StorageArchiveConfig{RepoPasswordSecret: "test-repo-pass"},
			StorageArchiveClient: archiveClient,
		}

		return clk, workspace, archiveClient, kubeClient, reconciler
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
		clk, workspace, archiveClient, kubeClient, reconciler := newArchivedWorkspaceFixture(
			t,
			"ws-job-fs",
			"gvisor",
			corev1.PersistentVolumeFilesystem,
			gvisorJobRolloutYAML,
		)
		key := client.ObjectKeyFromObject(workspace)

		// 1. Wake from Archived -> creates standalone runc Job, no runtime Pod yet.
		res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		assert.Equal(t, workspaceDependencyRequeue, res.RequeueAfter)

		job := new(batchv1.Job)
		jobKey := client.ObjectKey{Namespace: testNamespace, Name: archiveRestoreJobName(workspace)}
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
		assert.Equal(t, archiveRestoreInitName, job.Spec.Template.Spec.Containers[0].Name)

		pod := new(corev1.Pod)
		err = kubeClient.Get(ctx, key, pod)
		assert.True(t, apierrors.IsNotFound(err), "runtime Pod must not be created while restore Job is running")

		secret := new(corev1.Secret)
		secretKey := client.ObjectKey{Namespace: testNamespace, Name: archiveCredsSecretName(workspace)}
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
		assert.False(t, podHasRestoreInitContainer(pod), "runtime Pod must NOT have restore-home initContainer after restore Job completed")

		updatedWS := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, key, updatedWS))
		require.NotNil(t, updatedWS.Status.StorageArchive)
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateActive, updatedWS.Status.StorageArchive.State)
		assert.Equal(t, "snap-abc123", updatedWS.Status.StorageArchive.SnapshotID)
	})

	t.Run("BlockHomePVCFullLifecycle", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		_, workspace, _, kubeClient, reconciler := newArchivedWorkspaceFixture(
			t,
			"ws-job-block",
			"gvisor",
			corev1.PersistentVolumeBlock,
			gvisorJobRolloutYAML,
		)
		key := client.ObjectKeyFromObject(workspace)

		// 1. Wake creates standalone runc Job with RW mount-home sidecar.
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		job := new(batchv1.Job)
		jobKey := client.ObjectKey{Namespace: testNamespace, Name: archiveRestoreJobName(workspace)}
		require.NoError(t, kubeClient.Get(ctx, jobKey, job))
		assert.Nil(t, job.Spec.Template.Spec.RuntimeClassName)
		require.Len(t, job.Spec.Template.Spec.InitContainers, 1)
		assert.Equal(t, "mount-home", job.Spec.Template.Spec.InitContainers[0].Name)
		assert.NotContains(t, job.Spec.Template.Spec.InitContainers[0].Args, "--read-only", "restore Job mount-home sidecar must mount RW")

		require.Len(t, job.Spec.Template.Spec.Containers, 1)
		restoreContainer := job.Spec.Template.Spec.Containers[0]
		assert.Equal(t, archiveRestoreInitName, restoreContainer.Name)
		require.Len(t, restoreContainer.VolumeMounts, 2)
		assert.False(t, restoreContainer.VolumeMounts[0].ReadOnly)
		assert.Equal(t, archiveKopiaTmpMountPath, restoreContainer.VolumeMounts[1].MountPath)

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
		assert.False(t, podHasRestoreInitContainer(pod))
	})

	t.Run("SuspendMidRestoreCancelsJobDeletesPartialPVCAndReturnsToArchived", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		_, workspace, _, kubeClient, reconciler := newArchivedWorkspaceFixture(
			t,
			"ws-job-suspend",
			"gvisor",
			corev1.PersistentVolumeFilesystem,
			gvisorJobRolloutYAML,
		)
		key := client.ObjectKeyFromObject(workspace)

		// Start restore Job.
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		jobKey := client.ObjectKey{Namespace: testNamespace, Name: archiveRestoreJobName(workspace)}
		require.NoError(t, kubeClient.Get(ctx, jobKey, new(batchv1.Job)))

		// Suspend mid-restore.
		require.NoError(t, kubeClient.Get(ctx, key, workspace))
		workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
		require.NoError(t, kubeClient.Update(ctx, workspace))

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, jobKey, new(batchv1.Job))), "restore Job must be deleted on suspend")
		assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveCredsSecretName(workspace)}, new(corev1.Secret))), "creds Secret must be deleted on suspend")
		assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: workspace.Name + "-home"}, new(corev1.PersistentVolumeClaim))), "partial PVC must be deleted on suspend")

		require.NoError(t, kubeClient.Get(ctx, key, workspace))
		require.NotNil(t, workspace.Status.StorageArchive)
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchived, workspace.Status.StorageArchive.State)
		assert.Equal(t, "snap-abc123", workspace.Status.StorageArchive.SnapshotID)
	})

	t.Run("RestoreJobFailureReportsDegradedAndRecreatesOnRetry", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		_, workspace, _, kubeClient, reconciler := newArchivedWorkspaceFixture(
			t,
			"ws-job-fail",
			"gvisor",
			corev1.PersistentVolumeFilesystem,
			gvisorJobRolloutYAML,
		)
		key := client.ObjectKeyFromObject(workspace)

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		job := new(batchv1.Job)
		jobKey := client.ObjectKey{Namespace: testNamespace, Name: archiveRestoreJobName(workspace)}
		require.NoError(t, kubeClient.Get(ctx, jobKey, job))
		job.Status.Conditions = []batchv1.JobCondition{
			{Type: batchv1.JobFailed, Status: corev1.ConditionTrue},
		}
		require.NoError(t, kubeClient.Status().Update(ctx, job))

		res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		assert.Equal(t, 30*time.Second, res.RequeueAfter)
		assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, jobKey, new(batchv1.Job))), "failed restore Job must be deleted for retry")

		require.NoError(t, kubeClient.Get(ctx, key, workspace))
		require.NotNil(t, workspace.Status.StorageArchive)
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring, workspace.Status.StorageArchive.State)
		assert.Contains(t, workspace.Status.StorageArchive.LastError, "archive restore Job failed")

		// Next reconcile recreates the restore Job.
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.NoError(t, kubeClient.Get(ctx, jobKey, new(batchv1.Job)))
	})

	t.Run("DefaultPodModeRemainsUnchanged", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		_, workspace, _, kubeClient, reconciler := newArchivedWorkspaceFixture(
			t,
			"ws-pod-mode",
			"kata-clh",
			corev1.PersistentVolumeFilesystem,
			gvisorJobRolloutYAML,
		)
		key := client.ObjectKeyFromObject(workspace)

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveRestoreJobName(workspace)}, new(batchv1.Job))), "pod mode must not create restore Job")

		pod := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, key, pod))
		assert.True(t, podHasRestoreInitContainer(pod), "pod mode must inject restore-home initContainer")
	})
}

func TestExt4BlockArchivePushAndRestore(t *testing.T) {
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

		workspace := &workspacesv1alpha1.Workspace{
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
			workspace.Status.SuspendedAt = &suspendedAt
		}

		pvc := &corev1.PersistentVolumeClaim{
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
		require.NoError(t, controllerutil.SetControllerReference(workspace, pvc, scheme))

		archiveClient := &fakeStorageArchiveClient{
			mintFunc: func(_ string, attempt int) (*ArchiveCredentials, error) {
				return &ArchiveCredentials{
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
			WithObjects(workspace, pvc).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte(configYAML), "rv-1")
		require.NoError(t, err)

		reconciler := &WorkspaceReconciler{
			Client:               kubeClient,
			APIReader:            kubeClient,
			Scheme:               scheme,
			RunnerImage:          "example.com/rc-runner:latest",
			RCKubeImage:          "example.com/rc-kube-archive:latest",
			Clock:                clk,
			Config:               store,
			StorageArchive:       StorageArchiveConfig{RepoPasswordSecret: "test-repo-pass"},
			StorageArchiveClient: archiveClient,
		}

		return workspace, kubeClient, reconciler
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
		workspace, kubeClient, reconciler := newBlockFixture(
			t,
			"ws-block-push",
			workspacesv1alpha1.WorkspaceDesiredStateSuspended,
			corev1.PersistentVolumeBlock,
			nil,
			blockFormatRolloutYAML,
		)
		key := client.ObjectKeyFromObject(workspace)

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		job := new(batchv1.Job)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveJobName(workspace)}, job))
		assert.Nil(t, job.Spec.Template.Spec.RuntimeClassName, "ext4-block push Job must run on native runc")
		assert.Empty(t, job.Spec.Template.Spec.InitContainers, "ext4-block push Job must not attach mount-home sidecar")
		require.Len(t, job.Spec.Template.Spec.Volumes, 1, "ext4-block push Job must only attach home PVC volume")
		assert.Equal(t, archiveHomeVolumeName, job.Spec.Template.Spec.Volumes[0].Name)

		require.Len(t, job.Spec.Template.Spec.Containers, 1)
		c := job.Spec.Template.Spec.Containers[0]
		assert.Equal(t, archiveBlockPushContainerName, c.Name)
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
		assert.Equal(t, blockArchiveSecurityContext().Capabilities.Drop, c.SecurityContext.Capabilities.Drop)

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
		workspace, kubeClient, reconciler := newBlockFixture(
			t,
			"ws-fs-fallback",
			workspacesv1alpha1.WorkspaceDesiredStateSuspended,
			corev1.PersistentVolumeFilesystem,
			nil,
			blockFormatRolloutYAML,
		)
		key := client.ObjectKeyFromObject(workspace)

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		job := new(batchv1.Job)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveJobName(workspace)}, job))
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
		workspace, kubeClient, reconciler := newBlockFixture(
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
		key := client.ObjectKeyFromObject(workspace)

		// 1. Wake creates standalone runc block-restore Job even though restoreMode is "pod".
		res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		assert.Equal(t, workspaceDependencyRequeue, res.RequeueAfter)

		job := new(batchv1.Job)
		jobKey := client.ObjectKey{Namespace: testNamespace, Name: archiveRestoreJobName(workspace)}
		require.NoError(t, kubeClient.Get(ctx, jobKey, job))
		assert.Nil(t, job.Spec.Template.Spec.RuntimeClassName)
		assert.Nil(t, job.Spec.Template.Spec.SecurityContext, "block restore Job must not inherit non-root AgentPodSecurityContext")
		assert.Empty(t, job.Spec.Template.Spec.InitContainers, "block restore Job must not attach mount-home sidecar")
		require.Len(t, job.Spec.Template.Spec.Volumes, 1)

		require.Len(t, job.Spec.Template.Spec.Containers, 1)
		c := job.Spec.Template.Spec.Containers[0]
		assert.Equal(t, archiveBlockRestoreContainerName, c.Name)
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
		assert.False(t, podHasRestoreInitContainer(pod))
	})

	t.Run("LegacyKopiaSnapshotRestoresViaKopiaWhenFormatIsExt4Block", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		archivedAt := metav1.NewTime(time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC))
		workspace, kubeClient, reconciler := newBlockFixture(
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
		key := client.ObjectKeyFromObject(workspace)

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		// restoreMode is "pod" and snapshot is legacy kopia -> must restore via kopia initContainer (zero data loss).
		assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveRestoreJobName(workspace)}, new(batchv1.Job))))

		pod := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, key, pod))
		assert.True(t, podHasRestoreInitContainer(pod), "legacy Kopia snapshot must restore via Kopia even when format=ext4-block")
	})

	t.Run("BlockPushAndRestoreScriptsExecuteWithStubs", func(t *testing.T) {
		t.Parallel()

		if goruntime.GOOS == string(corev1.Windows) {
			t.Skip("POSIX shell script test requires Unix /bin/sh")
		}

		writeStub := func(t *testing.T, dir, name, body string) {
			t.Helper()
			require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755))
		}

		t.Run("PushSuccessWithRepairedFsckAndCustomEndpoint", func(t *testing.T) {
			t.Parallel()

			tmpDir := t.TempDir()
			binDir := filepath.Join(tmpDir, "bin")
			require.NoError(t, os.MkdirAll(binDir, 0o755))

			s3Out := filepath.Join(tmpDir, "uploaded.pcl.zst")
			awsArgsFile := filepath.Join(tmpDir, "aws.args")
			termLog := filepath.Join(tmpDir, "termination-log")

			// e2fsck exits 1 (errors repaired) -> must succeed.
			writeStub(t, binDir, "e2fsck", "exit 1")
			writeStub(t, binDir, "partclone.ext4", `printf 'PARTCLONE-EXT4-PAYLOAD'`)
			writeStub(t, binDir, "zstd", `cat`)
			writeStub(t, binDir, "aws", fmt.Sprintf(`if [ "$2" = "cp" ]; then printf '%%s\n' "$*" > %q; cat > %q; fi`, awsArgsFile, s3Out))

			cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", blockPushScript)

			cmd.Env = append(os.Environ(),
				"PATH="+binDir+":"+os.Getenv("PATH"),
				"ARCHIVE_BUCKET=example-bucket",
				"ARCHIVE_REGION=us-east-2",
				"ARCHIVE_PREFIX=cluster/ns/ws/",
				"ARCHIVE_BLOCK_DEVICE=/dev/rc-block-home",
				"ARCHIVE_SNAPSHOT_ID=20261214T120000Z",
				"ARCHIVE_ENDPOINT_URL=http://s3.example.com:9000",
				"ARCHIVE_DISABLE_TLS=true",
				"ARCHIVE_TERMINATION_LOG="+termLog,
			)
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "block_push.sh output: %s", string(out))

			uploaded, err := os.ReadFile(s3Out)
			require.NoError(t, err)
			assert.Equal(t, "PARTCLONE-EXT4-PAYLOAD", string(uploaded))

			awsArgs, err := os.ReadFile(awsArgsFile)
			require.NoError(t, err)
			assert.Contains(t, string(awsArgs), "s3 cp - s3://example-bucket/cluster/ns/ws/ext4-block/20261214T120000Z.pcl.zst")
			assert.Contains(t, string(awsArgs), "--endpoint-url http://s3.example.com:9000")
			assert.Contains(t, string(awsArgs), "--no-verify-ssl")

			termData, err := os.ReadFile(termLog)
			require.NoError(t, err)
			assert.Equal(t, "ext4-block:20261214T120000Z", string(termData))
		})

		t.Run("PushFailsWhenFsckExitCodeAtLeast4", func(t *testing.T) {
			t.Parallel()

			tmpDir := t.TempDir()
			binDir := filepath.Join(tmpDir, "bin")
			require.NoError(t, os.MkdirAll(binDir, 0o755))

			termLog := filepath.Join(tmpDir, "termination-log")

			writeStub(t, binDir, "e2fsck", "exit 4")
			writeStub(t, binDir, "partclone.ext4", "exit 0")
			writeStub(t, binDir, "zstd", "cat")
			writeStub(t, binDir, "aws", "cat >/dev/null")

			cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", blockPushScript)

			cmd.Env = append(os.Environ(),
				"PATH="+binDir+":"+os.Getenv("PATH"),
				"ARCHIVE_BUCKET=example-bucket",
				"ARCHIVE_REGION=us-east-2",
				"ARCHIVE_PREFIX=cluster/ns/ws",
				"ARCHIVE_SNAPSHOT_ID=20261214T120000Z",
				"ARCHIVE_TERMINATION_LOG="+termLog,
			)
			err := cmd.Run()
			require.Error(t, err)

			_, statErr := os.Stat(termLog)
			assert.True(t, os.IsNotExist(statErr), "termination log must not be written on e2fsck failure")
		})

		t.Run("PushFailsWhenPartcloneFailsMidPipeline", func(t *testing.T) {
			t.Parallel()

			tmpDir := t.TempDir()
			binDir := filepath.Join(tmpDir, "bin")
			require.NoError(t, os.MkdirAll(binDir, 0o755))

			termLog := filepath.Join(tmpDir, "termination-log")

			writeStub(t, binDir, "e2fsck", "exit 0")
			writeStub(t, binDir, "partclone.ext4", "exit 1")
			writeStub(t, binDir, "zstd", "cat")
			writeStub(t, binDir, "aws", "cat >/dev/null")

			cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", blockPushScript)

			cmd.Env = append(os.Environ(),
				"PATH="+binDir+":"+os.Getenv("PATH"),
				"ARCHIVE_BUCKET=example-bucket",
				"ARCHIVE_REGION=us-east-2",
				"ARCHIVE_PREFIX=cluster/ns/ws",
				"ARCHIVE_SNAPSHOT_ID=20261214T120000Z",
				"ARCHIVE_TERMINATION_LOG="+termLog,
			)
			err := cmd.Run()
			require.Error(t, err)

			_, statErr := os.Stat(termLog)
			assert.True(t, os.IsNotExist(statErr), "termination log must not be written when partclone fails")
		})

		t.Run("RestoreSuccessAndPipelineFailureDetection", func(t *testing.T) {
			t.Parallel()

			tmpDir := t.TempDir()
			binDir := filepath.Join(tmpDir, "bin")
			require.NoError(t, os.MkdirAll(binDir, 0o755))

			restoredOut := filepath.Join(tmpDir, "restored.img")
			awsArgsFile := filepath.Join(tmpDir, "aws-restore.args")

			writeStub(t, binDir, "aws", fmt.Sprintf(`printf '%%s\n' "$*" > %q; printf 'RESTORED-BLOCK-DATA'`, awsArgsFile))
			writeStub(t, binDir, "zstd", "cat")
			writeStub(t, binDir, "partclone.ext4", fmt.Sprintf(`cat > %q`, restoredOut))

			cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", blockRestoreScript)

			cmd.Env = append(os.Environ(),
				"PATH="+binDir+":"+os.Getenv("PATH"),
				"ARCHIVE_BUCKET=example-bucket",
				"ARCHIVE_REGION=us-east-2",
				"ARCHIVE_PREFIX=cluster/ns/ws",
				"ARCHIVE_BLOCK_DEVICE=/dev/rc-block-home",
				"ARCHIVE_SNAPSHOT_ID=ext4-block:20261214T120000Z",
				"ARCHIVE_ENDPOINT_URL=https://s3.example.com",
			)
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "block_restore.sh output: %s", string(out))

			restored, err := os.ReadFile(restoredOut)
			require.NoError(t, err)
			assert.Equal(t, "RESTORED-BLOCK-DATA", string(restored))

			awsArgs, err := os.ReadFile(awsArgsFile)
			require.NoError(t, err)
			assert.Contains(t, string(awsArgs), "s3 cp s3://example-bucket/cluster/ns/ws/ext4-block/20261214T120000Z.pcl.zst -")
			assert.Contains(t, string(awsArgs), "--endpoint-url https://s3.example.com")

			// Fail aws s3 cp mid-pipeline -> must fail restore.
			writeStub(t, binDir, "aws", "exit 1")
			failCmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", blockRestoreScript)
			failCmd.Env = cmd.Env
			require.Error(t, failCmd.Run())
		})
	})

	t.Run("ValidatesSnapshotIDFormat", func(t *testing.T) {
		t.Parallel()

		assert.True(t, isValidArchiveSnapshotID("ext4-block:20261214T120000Z"))
		assert.True(t, isValidArchiveSnapshotID("c0cc6df9a8ef3019cfed509a04cf3bf9"))
		assert.False(t, isValidArchiveSnapshotID(""))
		assert.False(t, isValidArchiveSnapshotID("ext4-block:"))
		assert.False(t, isValidArchiveSnapshotID("AWS_SECRET_ACCESS_KEY=leaked"))
		assert.False(t, isValidArchiveSnapshotID("snap with spaces"))
	})
}

func TestArchiveHelperPodsAndJobsDisableServiceLinks(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{
		Name:      "ws-service-links",
		Namespace: testNamespace,
	}
	cfg := StorageArchiveConfig{
		Endpoint:          "https://s3.example.com",
		KopiaImage:        "kopia:test",
		BlockArchiveImage: "block-archive:test",
		Format:            managerconfig.ArchiveFormatExt4Block,
	}
	kopiaTarget := archiveTarget{
		bucket:     "service-links-bucket",
		region:     testArchiveRegion,
		prefix:     "cluster/ns/ws",
		snapshotID: "c0cc6df9a8ef3019cfed509a04cf3bf9",
	}
	blockTarget := archiveTarget{
		bucket:     "service-links-bucket",
		region:     testArchiveRegion,
		prefix:     "cluster/ns/ws",
		snapshotID: "ext4-block:20261214T120000Z",
	}
	placement := rcplatform.Placement{}

	holdPod := buildArchiveHoldPod(workspace, "ws-home", false, cfg, placement)
	require.NotNil(t, holdPod.Spec.EnableServiceLinks)
	assert.False(t, *holdPod.Spec.EnableServiceLinks, "hold Pod disables service links")

	pushJob := buildArchivePushJob(workspace, "ws-home", false, "rc-kube:test", cfg, kopiaTarget, placement)
	require.NotNil(t, pushJob.Spec.Template.Spec.EnableServiceLinks)
	assert.False(t, *pushJob.Spec.Template.Spec.EnableServiceLinks, "kopia push Job disables service links")

	blockPushJob := buildArchivePushJob(workspace, "ws-home", true, "rc-kube:test", cfg, blockTarget, placement)
	require.Len(t, blockPushJob.Spec.Template.Spec.Containers, 1)
	assert.Equal(t, archiveBlockPushContainerName, blockPushJob.Spec.Template.Spec.Containers[0].Name)
	require.NotNil(t, blockPushJob.Spec.Template.Spec.EnableServiceLinks)
	assert.False(t, *blockPushJob.Spec.Template.Spec.EnableServiceLinks, "block push Job disables service links")

	restoreJob := buildArchiveRestoreJob(workspace, "ws-home", false, "rc-kube:test", cfg, kopiaTarget, placement)
	require.NotNil(t, restoreJob.Spec.Template.Spec.EnableServiceLinks)
	assert.False(t, *restoreJob.Spec.Template.Spec.EnableServiceLinks, "kopia restore Job disables service links")

	blockRestoreJob := buildArchiveRestoreJob(workspace, "ws-home", true, "rc-kube:test", cfg, blockTarget, placement)
	require.Len(t, blockRestoreJob.Spec.Template.Spec.Containers, 1)
	assert.Equal(t, archiveBlockRestoreContainerName, blockRestoreJob.Spec.Template.Spec.Containers[0].Name)
	require.NotNil(t, blockRestoreJob.Spec.Template.Spec.EnableServiceLinks)
	assert.False(t, *blockRestoreJob.Spec.Template.Spec.EnableServiceLinks, "block restore Job disables service links")
}
