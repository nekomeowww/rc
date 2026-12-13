package workspaces

import (
	"context"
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
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

const (
	testArchiveStorageClass = "topolvm-thin"
	testArchiveProvisioner  = "topolvm.io"
	testArchiveCluster      = "example-cluster"
	testArchiveRegion       = "us-east-2"
	testArchiveKind         = "Workspace"
)

type fakeStorageArchiveClient struct {
	mintedPrefixes  []string
	deletedPrefixes []string
}

func (f *fakeStorageArchiveClient) MintScopedCredentials(_ context.Context, _, _, prefix string) (*ArchiveCredentials, error) {
	f.mintedPrefixes = append(f.mintedPrefixes, prefix)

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
			RepoPasswordSecret: "test-hmac-secret",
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

	// 3. Wake from Archived: recreates empty PVC, runs standalone non-Kata restore Job, then creates runtime Pod without STS creds.
	{
		require.NoError(t, kubeClient.Get(ctx, key, workspace))
		workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
		require.NoError(t, kubeClient.Update(ctx, workspace))

		// First reconcile recreates empty home PVC; second creates standalone runc restore Job.
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		recreatedPVC := new(corev1.PersistentVolumeClaim)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: homePVC.Name}, recreatedPVC))
		recreatedPVC.Status.Phase = corev1.ClaimPending
		require.NoError(t, kubeClient.Status().Update(ctx, recreatedPVC))

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		restoreJob := new(batchv1.Job)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveRestoreJobName(workspace)}, restoreJob))
		assert.Nil(t, restoreJob.Spec.Template.Spec.RuntimeClassName, "restore Job runs as plain runc without Kata RuntimeClass")
		require.Len(t, restoreJob.Spec.Template.Spec.Containers, 1)
		assert.Equal(t, archiveRestoreInitName, restoreJob.Spec.Template.Spec.Containers[0].Name)
		assert.NotEmpty(t, restoreJob.Spec.Template.Spec.Containers[0].EnvFrom, "restore Job mounts temporary STS Secret")

		// Runtime Pod must not exist while restore Job is running.
		err = kubeClient.Get(ctx, key, new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "runtime Pod waits for standalone restore Job to complete")

		// Mark restore Job succeeded -> controller transitions Active, cleans up Job & Secret, and creates runtime Pod on next turn.
		restoreJob.Status.Succeeded = 1
		restoreJob.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
		require.NoError(t, kubeClient.Status().Update(ctx, restoreJob))

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveRestoreJobName(workspace)}, new(batchv1.Job))
		assert.True(t, apierrors.IsNotFound(err), "restore Job is deleted after completion")

		err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveCredsSecretName(workspace)}, new(corev1.Secret))
		assert.True(t, apierrors.IsNotFound(err), "temporary STS Secret is deleted after restore")

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		pod := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, key, pod))
		require.NotEmpty(t, pod.Spec.Containers, "runtime Pod must have at least one main container")

		for _, c := range pod.Spec.InitContainers {
			assert.NotEqual(t, archiveRestoreInitName, c.Name, "runtime Pod must not inject restore-home initContainer")
		}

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
			DefaultBucket:      "workspace-archives-bucket",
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
			DefaultBucket:      "workspace-archives-bucket",
			DefaultRegion:      testArchiveRegion,
			RepoPasswordSecret: "test-hmac-secret",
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

	restoreJob := buildArchiveRestoreJob(workspace, "workspace-env-ws-home", false, "rc-kube:latest", cfg, restoreTarget, effectiveArchivePlacement(workspace, DockerConfig{}))
	require.NotNil(t, restoreJob.Spec.ActiveDeadlineSeconds)
	assert.Equal(t, archiveRestoreJobActiveDeadlineSeconds, *restoreJob.Spec.ActiveDeadlineSeconds)
	require.Len(t, restoreJob.Spec.Template.Spec.Containers, 1)

	initEnv := make(map[string]string, len(restoreJob.Spec.Template.Spec.Containers[0].Env))

	for _, e := range restoreJob.Spec.Template.Spec.Containers[0].Env {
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
		require.Len(t, podSpec.Volumes, 1)
		require.NotNil(t, podSpec.Volumes[0].PersistentVolumeClaim)
		assert.Equal(t, homeClaim, podSpec.Volumes[0].PersistentVolumeClaim.ClaimName)
		assert.False(t, podSpec.Volumes[0].PersistentVolumeClaim.ReadOnly, "PVC source must stay RW to avoid XFS RO superblock reuse on fast wake")

		require.Len(t, podSpec.Containers, 1)
		require.Len(t, podSpec.Containers[0].VolumeMounts, 1)
		assert.True(t, podSpec.Containers[0].VolumeMounts[0].ReadOnly, "container VolumeMount must stay RO")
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
		job := buildArchivePushJob(workspace, "workspace-cordon-archive-ws-home", cfg, target, effectiveArchivePlacement(workspace, DockerConfig{}))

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

	t.Run("ArchiveHoldPodUsesBlockDevice", func(t *testing.T) {
		t.Parallel()

		hold := buildArchiveHoldPod(workspace, homeClaim, true, cfg, placement)
		require.Len(t, hold.Spec.Containers, 1)
		assert.Empty(t, hold.Spec.Containers[0].VolumeMounts)
		require.Len(t, hold.Spec.Containers[0].VolumeDevices, 1)
		assert.Equal(t, archiveHomeVolumeName, hold.Spec.Containers[0].VolumeDevices[0].Name)
		assert.Equal(t, rcplatform.HomeBlockDevicePath, hold.Spec.Containers[0].VolumeDevices[0].DevicePath)
	})

	t.Run("ArchivePushJobUsesMountHomeReadOnly", func(t *testing.T) {
		t.Parallel()

		job := buildArchivePushJob(workspace, homeClaim, true, "rc-kube:latest", cfg, target, placement)
		spec := job.Spec.Template.Spec
		assert.Nil(t, spec.RuntimeClassName)
		require.Len(t, spec.InitContainers, 1)
		assert.Equal(t, rcplatform.MountHomeContainerName, spec.InitContainers[0].Name)
		assert.Contains(t, spec.InitContainers[0].Args, "--read-only")
		require.Len(t, spec.Containers, 1)
		require.Len(t, spec.Containers[0].VolumeMounts, 1)
		assert.Equal(t, rcplatform.HomeMountVolumeName, spec.Containers[0].VolumeMounts[0].Name)
		assert.True(t, spec.Containers[0].VolumeMounts[0].ReadOnly)
	})

	t.Run("ArchiveRestoreJobUsesMountHomeReadWrite", func(t *testing.T) {
		t.Parallel()

		job := buildArchiveRestoreJob(workspace, homeClaim, true, "rc-kube:latest", cfg, target, placement)
		spec := job.Spec.Template.Spec
		assert.Nil(t, spec.RuntimeClassName)
		require.Len(t, spec.InitContainers, 1)
		assert.Equal(t, rcplatform.MountHomeContainerName, spec.InitContainers[0].Name)
		assert.NotContains(t, spec.InitContainers[0].Args, "--read-only")
		require.Len(t, spec.Containers, 1)
		require.Len(t, spec.Containers[0].VolumeMounts, 1)
		assert.Equal(t, rcplatform.HomeMountVolumeName, spec.Containers[0].VolumeMounts[0].Name)
		assert.False(t, spec.Containers[0].VolumeMounts[0].ReadOnly)
	})
}

func TestIdleDeadlinePausedWhileRestoringFromS3(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC)
	lastActivity := metav1.NewTime(now.Add(-20 * time.Minute))
	workspace := &workspacesv1alpha1.Workspace{
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			IdleTimeout:  &metav1.Duration{Duration: 5 * time.Minute},
		},
		Status: workspacesv1alpha1.WorkspaceStatus{
			LastActivityTime: &lastActivity,
			StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
				State:      workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
				SnapshotID: "snap-1",
			},
		},
	}

	deadlines := idleAndDeleteDeadlines(workspace, workspaceProcesses{})
	assert.Nil(t, deadlines.idleSuspendAt, "must not idle-suspend while restoring from S3")
}
