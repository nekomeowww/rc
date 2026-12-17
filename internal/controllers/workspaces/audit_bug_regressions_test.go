package workspaces

import (
	"context"
	stderrors "errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/internal/worktrees"
)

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
// In WorkspaceReconciler.setWorkspaceStatus, the `reason == reasonStarting`
// branch unconditionally overwrote `current.Status.RuntimePodName = current.Name`.
// When a Workspace had adopted a WarmPool Pod (whose name differs from the
// Workspace name) and was still starting (for example waiting for readiness),
// setWorkspaceStatus clobbered Status.RuntimePodName, causing the next
// reconcile to miss the adopted Pod and create a second runtime Pod on the same
// Home PVC. In addition, pre-pod-creation wake paths (stopping a warm-suspend
// hold Pod or cancelling archive Jobs) passed reasonStarting and stamped
// Status.RuntimePodName before any runtime Pod existed.
//
// Guard reasonStarting with `if current.Status.RuntimePodName == ""` and use
// reasonProvisioning when waiting for hold Pods or archive Jobs to clear before
// creating the runtime Pod.
func TestSetWorkspaceStatus(t *testing.T) {
	t.Parallel()

	t.Run("preserves adopted warm pool runtime pod name while starting", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		adoptedPodName := "warm-pool-pod-abc12"

		fixture.workspace.Status.RuntimePodName = adoptedPodName
		require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.workspace))

		err := fixture.reconciler.setWorkspaceStatus(
			fixture.ctx,
			client.ObjectKeyFromObject(fixture.workspace),
			&resolvedWorkspace{
				image:         testRuntimeImage,
				homeClaimName: fixture.workspace.Status.HomeVolumeClaimName,
			},
			metav1.ConditionFalse,
			reasonStarting,
			"Workspace runtime Pod is starting",
		)
		require.NoError(t, err)

		updated := new(workspacesv1alpha1.Workspace)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), updated))
		assert.Equal(t, adoptedPodName, updated.Status.RuntimePodName)
	})

	t.Run("does not stamp runtime pod name while waiting for warm-suspend hold pod to stop", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))

		fixture.workspace.Status.RuntimePodName = ""
		require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.workspace))

		holdPod := &corev1.Pod{
			Name:       storagearchive.HoldPodName(fixture.workspace),
			Namespace:  fixture.workspace.Namespace,
			Finalizers: []string{"example.com/hold-test"},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       testArchiveKind,
					Name:       fixture.workspace.Name,
					UID:        fixture.workspace.UID,
					Controller: new(true),
				},
			},
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{
						Name:  "hold",
						Image: testRuntimeImage,
					},
				},
			},
		}
		require.NoError(t, fixture.client.Create(fixture.ctx, holdPod))

		_, err := fixture.reconciler.Reconcile(fixture.ctx, reconcile.Request{
			Namespace: fixture.workspace.Namespace,
			Name:      fixture.workspace.Name,
		})
		require.NoError(t, err)

		updated := new(workspacesv1alpha1.Workspace)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), updated))
		assert.Empty(t, updated.Status.RuntimePodName, "RuntimePodName must stay empty until a runtime Pod exists")
	})
}

// ROOT CAUSE:
//
// environmentVolumeClaimWithDefaults applies EnvDefaults.Storage.VolumeMode
// (for example Block) when environment.Spec.Storage.VolumeMode is nil, but
// environmentStorageShapeMatches compared claim.Spec.VolumeMode against
// storage.VolumeModeOrDefault() (which defaults to Filesystem). On every
// subsequent reconcile, the existing Block PVC failed the shape check and
// deadlocked the WorkspaceEnvironment in VolumeClaimSpecChanged.
//
// Only reject a VolumeMode mismatch when storage.VolumeMode is explicitly set.
func TestEnvironmentStorageShapeMatches(t *testing.T) {
	t.Parallel()

	t.Run("accepts block PVC created from env defaults when spec volumeMode is nil", func(t *testing.T) {
		t.Parallel()

		block := corev1.PersistentVolumeBlock
		claim := &corev1.PersistentVolumeClaim{
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{
					corev1.ReadWriteOnce,
				},
				VolumeMode: &block,
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceStorage: resource.MustParse("10Gi"),
					},
				},
			},
		}
		storage := workspacesv1alpha1.PersistentStorageSpec{
			Size: resource.MustParse("10Gi"),
		}

		assert.True(t, environmentStorageShapeMatches(claim, storage))
	})

	t.Run("rejects volumeMode mismatch when spec volumeMode is explicitly set", func(t *testing.T) {
		t.Parallel()

		block := corev1.PersistentVolumeBlock
		fs := corev1.PersistentVolumeFilesystem
		claim := &corev1.PersistentVolumeClaim{
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{
					corev1.ReadWriteOnce,
				},
				VolumeMode: &block,
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceStorage: resource.MustParse("10Gi"),
					},
				},
			},
		}
		storage := workspacesv1alpha1.PersistentStorageSpec{
			Size:       resource.MustParse("10Gi"),
			VolumeMode: &fs,
		}

		assert.False(t, environmentStorageShapeMatches(claim, storage))
	})
}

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
func TestCompleteArchiveRestoreJob(t *testing.T) {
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
			Client:      wrappedClient,
			APIReader:   wrappedClient,
			Scheme:      scheme,
			RunnerImage: testRunnerImage,
			StorageArchive: storagearchive.Config{
				ClusterName:        testArchiveCluster,
				DefaultBucket:      auditTestArchiveBucket,
				DefaultRegion:      testArchiveRegion,
				RepoPasswordSecret: testArchiveHMACSecret,
				RestoreMode:        auditTestRestoreModeJob,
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
}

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
func TestWorkspaceArchiveWakeLockOrdering(t *testing.T) {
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
			Client:      kubeClient,
			APIReader:   kubeClient,
			Scheme:      scheme,
			RunnerImage: testRunnerImage,
			StorageArchive: storagearchive.Config{
				ClusterName:        testArchiveCluster,
				DefaultBucket:      auditTestArchiveBucket,
				DefaultRegion:      testArchiveRegion,
				RepoPasswordSecret: testArchiveHMACSecret,
				RestoreMode:        auditTestRestoreModeJob,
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
			Client:      kubeClient,
			APIReader:   kubeClient,
			Scheme:      scheme,
			RunnerImage: testRunnerImage,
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
}

// ROOT CAUSE:
//
// In WorkspaceEnvironmentReconciler.reconcileEnvironmentCommit, the controller
// created the immutable revision ConfigMap without recording capturedImage,
// deleted the pending commit ConfigMap, and then called Status().Update. If
// Status().Update failed or the process crashed between deleting pending and
// persisting Status, the next reconcile entered resolveCommitContent, found
// existingRev, and returned capturedImage="" — permanently losing the captured
// image for that revision.
//
// Persist capturedImage in an annotation on the revision ConfigMap when
// creating the revision, and recover it from existingRev in
// resolveCommitContent.
func TestResolveCommitContent(t *testing.T) {
	t.Parallel()

	t.Run("preserves capturedImage across crash recovery when status update fails after revision creation", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

		const captured = "registry.example.com/captured:rev1"

		rev1CM := &corev1.ConfigMap{
			Name:      environmentRevisionConfigMapName("capture-env", 1),
			Namespace: testNamespace,
			Data: map[string]string{
				workspacesv1alpha1.EnvironmentEnvSpecKey: "schemaVersion: envspec/v1\nplatform:\n  arch: amd64\nbase:\n  image: ubuntu:24.04\n",
			},
		}

		env := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       "capture-env",
			Namespace:  testNamespace,
			UID:        "capture-env-uid",
			Generation: 2,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image:  testRuntimeImage,
				Commit: 1,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("10Gi"),
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				CurrentRevision:        1,
				CurrentVolumeClaimName: "capture-env-rev-1",
				DraftVolumeClaimName:   "capture-env-draft",
				Revisions: []workspacesv1alpha1.EnvironmentRevision{
					{
						Revision:        1,
						VolumeClaimName: "capture-env-rev-1",
						Image:           captured,
						EnvSpecRef: &workspacesv1alpha1.LocalReference{
							Name: rev1CM.Name,
						},
					},
				},
			},
		}

		draftPVC := &corev1.PersistentVolumeClaim{
			Name:      "capture-env-draft",
			Namespace: testNamespace,
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       auditTestEnvironmentKind,
					Name:       env.Name,
					UID:        env.UID,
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

		baseClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(env, draftPVC).
			WithObjects(env, rev1CM, draftPVC).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		statusPatchCalls := 0
		wrappedClient := interceptor.NewClient(baseClient, interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				if sub == auditTestStatusSub {
					statusPatchCalls++
					if statusPatchCalls == 1 {
						return stderrors.New("simulated crash before status update")
					}
				}

				return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
			},
		})

		reconciler := &WorkspaceEnvironmentReconciler{
			Client:    wrappedClient,
			APIReader: wrappedClient,
			Scheme:    scheme,
		}

		req := reconcile.Request{
			NamespacedName: client.ObjectKeyFromObject(env),
		}

		// First attempt creates rev-2 ConfigMap, then fails status patch.
		_, err := reconciler.Reconcile(ctx, req)
		require.Error(t, err)

		// Second attempt recovers from existing rev-2 ConfigMap and succeeds.
		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		updated := new(workspacesv1alpha1.WorkspaceEnvironment)
		require.NoError(t, baseClient.Get(ctx, client.ObjectKeyFromObject(env), updated))
		rev2 := findEnvironmentRevision(updated.Status, 2)
		require.NotNil(t, rev2)
		assert.Equal(t, captured, rev2.Image, "capturedImage must survive crash recovery from existing revision ConfigMap")
	})
}

// ROOT CAUSE:
//
// adoptedWarmDockerClaimName and deleteEphemeralDockerPVC derived the adopted
// warm Docker PVC name from workspace.Status.RuntimePodName + "-docker". When
// a Workspace suspended, setWorkspaceStatus cleared Status.RuntimePodName, so
// deleteEphemeralDockerPVC missed the adopted PVC (leaking it permanently) and
// a warm wake could not rediscover or reuse it.
//
// Label ephemeral/warm Docker PVCs with workspaceManagedByLabel and a
// dedicated ephemeral-docker role label on creation and WarmPool claim, and
// discover/delete them via label selector rather than Status.RuntimePodName.
func TestEphemeralDockerPVCTracking(t *testing.T) {
	t.Parallel()

	const (
		roleLabel = "workspaces.rc.ayaka.io/volume-role"
		roleValue = "ephemeral-docker"
	)

	t.Run("deletes adopted warm docker PVC after suspend clears RuntimePodName", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)

		ws := &workspacesv1alpha1.Workspace{
			Name:      "docker-leak-ws",
			Namespace: testNamespace,
			UID:       "docker-leak-ws-uid",
			Status: workspacesv1alpha1.WorkspaceStatus{
				// Cleared by suspend.
				RuntimePodName: "",
			},
		}

		warmDockerPVC := &corev1.PersistentVolumeClaim{
			Name:      "warmpool-xyz-docker",
			Namespace: testNamespace,
			Labels: map[string]string{
				workspaceManagedByLabel: ws.Name,
				roleLabel:               roleValue,
			},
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
			WithObjects(ws, warmDockerPVC).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
		}

		require.NoError(t, reconciler.deleteEphemeralDockerPVC(ctx, ws))

		err := kubeClient.Get(ctx, client.ObjectKeyFromObject(warmDockerPVC), new(corev1.PersistentVolumeClaim))
		assert.True(t, apierrors.IsNotFound(err), "adopted warm docker PVC must be deleted even after RuntimePodName is cleared")
	})

	t.Run("reuses adopted warm docker PVC on warm wake when RuntimePodName is empty", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)

		ws := &workspacesv1alpha1.Workspace{
			Name:      "docker-wake-ws",
			Namespace: testNamespace,
			UID:       "docker-wake-ws-uid",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
					Enabled: true,
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				RuntimePodName: "",
			},
		}

		warmDockerPVC := &corev1.PersistentVolumeClaim{
			Name:      "warmpool-abc-docker",
			Namespace: testNamespace,
			Labels: map[string]string{
				workspaceManagedByLabel: ws.Name,
				roleLabel:               roleValue,
			},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       testArchiveKind,
					Name:       ws.Name,
					UID:        ws.UID,
					Controller: new(true),
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{
				Phase: corev1.ClaimBound,
			},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(ws, warmDockerPVC).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Docker: DockerConfig{
				RuntimeClass: testResizeNonKataRuntimeClass,
				StorageClass: auditTestStorageClass,
			},
		}

		linuxRuntime, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
		require.NoError(t, err)

		resolved := &resolvedWorkspace{
			runtime:           linuxRuntime,
			runtimeDefPlanned: true,
		}
		reason, msg, err := reconciler.reconcileWorkspaceDocker(ctx, ws, resolved)
		require.NoError(t, err)
		assert.Empty(t, reason)
		assert.Empty(t, msg)
		require.NotNil(t, resolved.docker)
		assert.Equal(t, warmDockerPVC.Name, resolved.docker.DataClaimName, "warm wake must reuse adopted warm docker PVC by label")
	})

	t.Run("labels warm pool docker PVC with ephemeral-docker role on creation", func(t *testing.T) {
		t.Parallel()

		pool := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:      "pool-a",
			Namespace: testNamespace,
		}
		_, pvc := buildWarmPoolDockerResources(
			pool,
			"pool-a-001",
			DockerConfig{
				RuntimeClass: testResizeNonKataRuntimeClass,
				StorageClass: auditTestStorageClass,
			},
			true,
			&plannedRuntimeDefinition{},
		)
		require.NotNil(t, pvc)
		assert.Equal(t, roleValue, pvc.Labels[roleLabel])
	})
}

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
func TestArchivePlacementFromRuntimeDefinition(t *testing.T) {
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
			RunnerImage:          testRunnerImage,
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
		resolved := &resolvedWorkspace{
			homeClaimName:     ws.Status.HomeVolumeClaimName,
			rcKubeImage:       testRunnerImage,
			runtimeDefPlanned: true,
			runtimeDef: plannedRuntimeDefinition{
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

		// 1. Hold Pod
		require.NoError(t, reconciler.ensureArchiveHoldPod(ctx, ws, resolved))

		holdPod := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.HoldPodName(ws)}, holdPod))
		assert.Nil(t, holdPod.Spec.RuntimeClassName, "hold Pod must run on native runc")
		assert.Equal(t, "kata", holdPod.Spec.NodeSelector["runtime-pool"])
		assert.Contains(t, holdPod.Spec.Tolerations, taintTol)

		// 2. Push Job
		target := archiveCfg.ResolveTarget(ws)
		_, err := reconciler.startArchivePushJob(ctx, ws, resolved, target, "repo-pass")
		require.NoError(t, err)

		pushJob := new(batchv1.Job)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.PushJobName(ws)}, pushJob))
		assert.Nil(t, pushJob.Spec.Template.Spec.RuntimeClassName, "push Job must run on native runc")
		assert.Equal(t, "kata", pushJob.Spec.Template.Spec.NodeSelector["runtime-pool"])
		assert.Contains(t, pushJob.Spec.Template.Spec.Tolerations, taintTol)

		// 3. Restore Job
		_, err = reconciler.startArchiveRestoreJob(ctx, ws, resolved)
		require.NoError(t, err)

		restoreJob := new(batchv1.Job)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.RestoreJobName(ws)}, restoreJob))
		assert.Nil(t, restoreJob.Spec.Template.Spec.RuntimeClassName, "restore Job must run on native runc")
		assert.Equal(t, "kata", restoreJob.Spec.Template.Spec.NodeSelector["runtime-pool"])
		assert.Contains(t, restoreJob.Spec.Template.Spec.Tolerations, taintTol)
	})
}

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
func TestCleanupWorkspaceArchive(t *testing.T) {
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
			Client:      kubeClient,
			APIReader:   kubeClient,
			Scheme:      scheme,
			RunnerImage: testRunnerImage,
			StorageArchive: storagearchive.Config{
				ClusterName:        testArchiveCluster,
				DefaultBucket:      auditTestArchiveBucket,
				DefaultRegion:      testArchiveRegion,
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
}

// ROOT CAUSE:
//
// reconcileEditorLifecycle returned handled=true when waiting for
// EditorIdleTimeout to expire. Because WorkspaceEnvironmentReconciler.Reconcile
// returned immediately on handled=true, EnvSpec builds, storage expansion,
// current PVC reconciliation, and revision GC were starved for the entire idle
// timeout window.
//
// Return handled=false with RequeueAfter when waiting on EditorIdleTimeout, and
// merge the returned RequeueAfter into Reconcile's final ctrl.Result.
func TestReconcileEditorLifecycle(t *testing.T) {
	t.Parallel()

	t.Run("does not starve current volume reconciliation while waiting on EditorIdleTimeout", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)

		const editorName = "idle-starve-env-editor"

		env := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       "idle-starve-env",
			Namespace:  testNamespace,
			UID:        "idle-starve-env-uid",
			Generation: 1,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image: testRuntimeImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("10Gi"),
				},
				EditorIdleTimeout: &metav1.Duration{
					Duration: 10 * time.Minute,
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				ObservedGeneration: 1,
				EditorPodName:      editorName,
			},
		}

		editorPod := &corev1.Pod{
			Name:      editorName,
			Namespace: testNamespace,
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       auditTestEnvironmentKind,
					Name:       env.Name,
					UID:        env.UID,
					Controller: new(true),
				},
			},
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{
						Name:  runtimeContainerName,
						Image: testRuntimeImage,
					},
				},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
			},
		}

		completedAt := metav1.NewTime(time.Now().Add(-1 * time.Minute))
		execObj := &workspacesv1alpha1.WorkspaceExec{
			Name:      "idle-exec-1",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
					Name: env.Name,
				},
				Command: []string{testTrueValue},
			},
			Status: workspacesv1alpha1.WorkspaceExecStatus{
				Phase:       workspacesv1alpha1.WorkspaceExecPhaseSucceeded,
				CompletedAt: &completedAt,
			},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(env, editorPod, execObj, &corev1.PersistentVolumeClaim{}).
			WithObjects(env, editorPod, execObj).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		reconciler := &WorkspaceEnvironmentReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
		}

		res, err := reconciler.Reconcile(ctx, reconcile.Request{
			NamespacedName: client.ObjectKeyFromObject(env),
		})
		require.NoError(t, err)
		assert.Positive(t, res.RequeueAfter, "must preserve EditorIdleTimeout RequeueAfter")

		pvcs := new(corev1.PersistentVolumeClaimList)
		require.NoError(t, kubeClient.List(ctx, pvcs, client.InNamespace(testNamespace)))
		assert.NotEmpty(t, pvcs.Items, "current PVC reconciliation must not be starved while waiting on EditorIdleTimeout")
	})
}

// ROOT CAUSE:
//
// WorkspaceReconciler.Reconcile recorded admission rejections for hot-mount
// helper Pods in r.admissionRetries via hotMountRequeueAfter, but never checked
// r.admissionRetries.pending(hotMountRetryKey) before calling reconcileHotMounts.
// Any unrelated watch event (for example status update or informer resync)
// immediately retried helper Pod creation in a tight loop, ignoring backoff.
//
// Check r.admissionRetries.pending(hotMountRetryKey) before calling
// reconcileHotMounts and return RequeueAfter while backoff is pending.
func TestHotMountAdmissionBackoff(t *testing.T) {
	t.Parallel()

	t.Run("skips hot-mount helper pod creation while admission retry backoff is pending", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		fixture.setPodReady(t, "ready-runtime")
		fixture.pod.Spec.NodeName = auditTestNodeName
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.pod))

		wt := &repositoriesv1alpha1.Worktree{
			Name:      "backoff-wt",
			Namespace: fixture.workspace.Namespace,
			UID:       "backoff-wt-uid",
			Status: repositoriesv1alpha1.WorktreeStatus{
				VolumeClaimName: "backoff-wt-pvc",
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
		require.NoError(t, fixture.client.Create(fixture.ctx, wt))

		fixture.workspace.Generation = 3
		fixture.workspace.Spec.Mounts = []workspacesv1alpha1.WorkspaceMount{
			{
				Name: "extra",
				Path: "extra",
				WorktreeRef: &workspacesv1alpha1.LocalReference{
					Name: wt.Name,
				},
			},
		}
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))

		createAttempts := 0
		wrapped := interceptor.NewClient(fixture.client, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*corev1.Pod); ok {
					createAttempts++
					return apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, obj.GetName(), stderrors.New("pod security admission rejected"))
				}

				return c.Create(ctx, obj, opts...)
			},
		})
		fixture.reconciler.Client = wrapped
		fixture.reconciler.APIReader = wrapped

		req := reconcile.Request{
			NamespacedName: client.ObjectKeyFromObject(fixture.workspace),
		}

		res1, err := fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)
		assert.Equal(t, 1, createAttempts, "first reconcile should attempt helper Pod creation once")
		assert.Positive(t, res1.RequeueAfter)

		res2, err := fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)
		assert.Equal(t, 1, createAttempts, "immediate retry during backoff must not re-attempt helper Pod creation")
		assert.Positive(t, res2.RequeueAfter)
	})
}

// ROOT CAUSE:
//
// reconcileWorkspaceDocker set podCfg.BlockVolume from the desired
// useBlockVolume flag even when reusing an existing ephemeral or adopted warm
// Docker PVC whose immutable Spec.VolumeMode differed (for example after a
// cluster config change from Filesystem to Block or vice versa). Mounting a
// Filesystem PVC as a raw block device (or vice versa) fails Pod startup.
//
// Return the actual blockVolume boolean from reconciled/adopted Docker PVCs
// based on claim.Spec.VolumeMode and assign it to podCfg.BlockVolume.
func TestReconcileWorkspaceDockerVolumeMode(t *testing.T) {
	t.Parallel()

	t.Run("uses actual VolumeMode of reused ephemeral docker PVC instead of desired config", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		fsMode := corev1.PersistentVolumeFilesystem

		ws := &workspacesv1alpha1.Workspace{
			Name:      "docker-mode-ephemeral-ws",
			Namespace: testNamespace,
			UID:       "docker-mode-ephemeral-ws-uid",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
					Enabled: true,
				},
			},
		}

		ephemeralPVC := &corev1.PersistentVolumeClaim{
			Name:      workspaceDockerEphemeralClaimName(ws.Name),
			Namespace: testNamespace,
			Labels: map[string]string{
				workspaceManagedByLabel:  ws.Name,
				workspaceVolumeRoleLabel: workspaceVolumeRoleEphemeralDocker,
			},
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
				VolumeMode: &fsMode,
			},
			Status: corev1.PersistentVolumeClaimStatus{
				Phase: corev1.ClaimBound,
			},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(ws, ephemeralPVC).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Docker: DockerConfig{
				RuntimeClass: testResizeNonKataRuntimeClass,
				StorageClass: auditTestStorageClass,
			},
		}

		linuxRuntime, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
		require.NoError(t, err)

		resolved := &resolvedWorkspace{
			runtime:           linuxRuntime,
			runtimeDefPlanned: true,
			runtimeDef: plannedRuntimeDefinition{
				UseBlockDocker: true,
			},
		}

		reason, msg, err := reconciler.reconcileWorkspaceDocker(ctx, ws, resolved)
		require.NoError(t, err)
		assert.Empty(t, reason)
		assert.Empty(t, msg)
		require.NotNil(t, resolved.docker)
		assert.False(t, resolved.docker.BlockVolume, "must match existing Filesystem PVC instead of desired Block mode")
	})

	t.Run("uses actual VolumeMode of adopted warm docker PVC instead of desired config", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		blockMode := corev1.PersistentVolumeBlock

		ws := &workspacesv1alpha1.Workspace{
			Name:      "docker-mode-warm-ws",
			Namespace: testNamespace,
			UID:       "docker-mode-warm-ws-uid",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
					Enabled: true,
				},
			},
		}

		warmPVC := &corev1.PersistentVolumeClaim{
			Name:      "warmpool-block-docker",
			Namespace: testNamespace,
			Labels: map[string]string{
				workspaceManagedByLabel:  ws.Name,
				workspaceVolumeRoleLabel: workspaceVolumeRoleEphemeralDocker,
			},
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
				VolumeMode: &blockMode,
			},
			Status: corev1.PersistentVolumeClaimStatus{
				Phase: corev1.ClaimBound,
			},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(ws, warmPVC).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Docker: DockerConfig{
				RuntimeClass: testResizeNonKataRuntimeClass,
				StorageClass: auditTestStorageClass,
			},
		}

		linuxRuntime, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
		require.NoError(t, err)

		resolved := &resolvedWorkspace{
			runtime:           linuxRuntime,
			runtimeDefPlanned: true,
			runtimeDef: plannedRuntimeDefinition{
				UseBlockDocker: false,
			},
		}

		reason, msg, err := reconciler.reconcileWorkspaceDocker(ctx, ws, resolved)
		require.NoError(t, err)
		assert.Empty(t, reason)
		assert.Empty(t, msg)
		require.NotNil(t, resolved.docker)
		assert.True(t, resolved.docker.BlockVolume, "must match existing Block PVC instead of desired Filesystem mode")
	})
}

// ROOT CAUSE:
//
// failArchiveJob and setArchiveConfigInvalid constructed a fresh
// WorkspaceStorageArchiveStatus without copying SnapshotID and ArchivedAt from
// workspace.Status.StorageArchive, wiping previously recorded archive metadata
// whenever an archive Job failed or archive configuration became invalid.
//
// Preserve SnapshotID and ArchivedAt when workspace.Status.StorageArchive is
// non-nil in both failArchiveJob and setArchiveConfigInvalid.
func TestArchiveFailurePreservesMetadata(t *testing.T) {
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

		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
		}

		_, err := reconciler.setArchiveConfigInvalid(ctx, ws, &resolvedWorkspace{}, "missing bucket")
		require.NoError(t, err)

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
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, job).
			WithObjects(ws, job).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
		}

		_, err := reconciler.failArchiveJob(ctx, ws, &resolvedWorkspace{}, job)
		require.NoError(t, err)

		updated := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(ws), updated))
		require.NotNil(t, updated.Status.StorageArchive)
		assert.Equal(t, "snap-keep-fail", updated.Status.StorageArchive.SnapshotID)
		require.NotNil(t, updated.Status.StorageArchive.ArchivedAt)
		assert.True(t, archivedAt.Equal(updated.Status.StorageArchive.ArchivedAt))
	})
}

// ROOT CAUSE:
//
// reconcileDockerPVC previously stamped workspaceVolumeRoleEphemeralDocker on
// explicit persistent spec.docker.volume PVCs. Because deleteEphemeralDockerPVC
// deletes every Workspace-owned PVC with that label on suspend/archive,
// suspending a Workspace destroyed persistent Docker data.
//
// Only ephemeral and WarmPool Docker PVCs carry the ephemeral-docker role
// label, so persistent spec.docker.volume PVCs survive suspension.
func TestPersistentDockerPVCSurvivesSuspend(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	scheme := newArchiveTestScheme(t)

	ws := &workspacesv1alpha1.Workspace{
		Name:      "ws-persist-docker",
		Namespace: testNamespace,
		UID:       "ws-persist-docker-uid",
		Spec: workspacesv1alpha1.WorkspaceSpec{
			Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
				Enabled: true,
				Volume: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("5Gi"),
				},
			},
		},
	}

	kubeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(ws).
		Build()

	reconciler := &WorkspaceReconciler{
		Client:    kubeClient,
		APIReader: kubeClient,
		Scheme:    scheme,
	}

	claimName, reason, message, err := reconciler.reconcileDockerPVC(ctx, ws, *ws.Spec.Docker.Volume, DockerConfig{})
	require.NoError(t, err)
	assert.Equal(t, workspaceDockerClaimName(ws.Name), claimName)
	assert.NotEmpty(t, reason)
	assert.NotEmpty(t, message)

	require.NoError(t, reconciler.deleteEphemeralDockerPVC(ctx, ws))

	claim := new(corev1.PersistentVolumeClaim)
	require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{
		Namespace: ws.Namespace,
		Name:      claimName,
	}, claim))
	assert.NotEqual(t, workspaceVolumeRoleEphemeralDocker, claim.Labels[workspaceVolumeRoleLabel])
}
