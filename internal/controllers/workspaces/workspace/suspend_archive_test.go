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
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	testingclock "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/blockmount"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/volumesnapshots"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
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
				PodName:             "term-pvc-ws",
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
				"kubernetes.io/pvc-protection",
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
			Name:      archiveobj.HoldPodName(ws),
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
				"kubernetes.io/pvc-protection",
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
			Name:      archiveobj.PushJobName(ws),
			Namespace: testNamespace,
			UID:       types.UID("uid-term-push-job"),
			Spec: batchv1.JobSpec{
				Template: corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{
							{
								Name:  archiveobj.BlockPushContainerName,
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
			Name:      archiveobj.CredsSecretName(ws),
			Namespace: testNamespace,
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, credsSecret, scheme))

		holdPod := &corev1.Pod{
			Name:      archiveobj.HoldPodName(ws),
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
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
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

		// One pass records Archived; the pass its status write starts deletes
		// the push Job.
		for range 2 {
			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
			require.NoError(t, err)
		}

		require.GreaterOrEqual(t, len(events), 2)
		assert.Equal(t, []string{"checkpoint-archived", "delete-push-job"}, events[:2], "must checkpoint Archived before deleting the succeeded push Job")

		updated := new(workspacesv1alpha1.Workspace)
		require.NoError(t, baseClient.Get(ctx, client.ObjectKeyFromObject(ws), updated))
		require.NotNil(t, updated.Status.StorageArchive)
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchived, updated.Status.StorageArchive.State)
		assert.Equal(t, archiveobj.Ext4BlockSnapshotPrefix+"latest", updated.Status.StorageArchive.SnapshotID)

		storageCond := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionStorageReady)
		require.NotNil(t, storageCond)
		assert.Equal(t, metav1.ConditionTrue, storageCond.Status)
		assert.Equal(t, "Archived", storageCond.Reason)

		readyCond := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, readyCond)
		assert.Equal(t, workspaceobj.ReasonSuspended, readyCond.Reason, "must not overwrite Archived status with VolumeClaimConflict")

		err := baseClient.Get(ctx, client.ObjectKeyFromObject(pushJob), new(batchv1.Job))
		assert.True(t, apierrors.IsNotFound(err), "succeeded archive-push Job must be deleted after checkpointing Archived")

		err = baseClient.Get(ctx, client.ObjectKeyFromObject(credsSecret), new(corev1.Secret))
		assert.True(t, apierrors.IsNotFound(err), "archive creds Secret must be deleted")

		err = baseClient.Get(ctx, client.ObjectKeyFromObject(holdPod), new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "archive hold Pod must be deleted")
	})
}

func TestStorageArchivePushCompletion(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// FindJobTerminatedStatusLive returned nil when listing the push Job Pods
	// failed, which looked the same as "no termination message".
	// completePushJob then recorded the fallback snapshot ID "latest" as the
	// permanent Archived result and deleted the Home PVC, so a transient API
	// error lost the real snapshot ID.
	//
	// The List error now fails the pass, which retries before anything is
	// recorded or deleted.
	t.Run("retries a succeeded push Job when its Pods cannot be read", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := newArchiveTestScheme(t)
		clk := testingclock.NewFakeClock(time.Date(2026, 12, 20, 11, 0, 0, 0, time.UTC))

		ws := &workspacesv1alpha1.Workspace{
			Name:       "pod-list-error-ws",
			Namespace:  testNamespace,
			UID:        types.UID("uid-pod-list-error-ws"),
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
				HomeVolumeClaimName: "workspace-pod-list-error-ws-home",
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
				},
			},
		}

		homePVC := &corev1.PersistentVolumeClaim{
			Name:      "workspace-pod-list-error-ws-home",
			Namespace: testNamespace,
			UID:       types.UID("uid-pod-list-error-home"),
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
			Name:      archiveobj.PushJobName(ws),
			Namespace: testNamespace,
			UID:       types.UID("uid-pod-list-error-push-job"),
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

		baseClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, homePVC, pushJob).
			WithObjects(ws, homePVC, pushJob).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		errPodList := errors.New("pod list unavailable")
		live := interceptor.NewClient(baseClient, interceptor.Funcs{
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				listOptions := new(client.ListOptions).ApplyOptions(opts)
				if _, ok := list.(*corev1.PodList); ok && listOptions.LabelSelector != nil && listOptions.LabelSelector.Matches(labels.Set{"job-name": pushJob.Name}) {
					return errPodList
				}

				return c.List(ctx, list, opts...)
			},
		})

		reconciler := &WorkspaceReconciler{
			Client:    baseClient,
			APIReader: live,
			Scheme:    scheme,
			Clock:     clk,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.StorageArchive.ClusterName = testArchiveCluster
				cfg.StorageArchive.Bucket = auditTestArchiveBucket
				cfg.StorageArchive.Region = testArchiveRegion
			}),
			StorageArchive: archiveobj.Config{
				RepoPasswordSecret: testArchiveHMACSecret,
			},
			StorageArchiveClient: &fakeStorageArchiveClient{},
		}

		for range 2 {
			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
			require.ErrorIs(t, err, errPodList)
		}

		updated := new(workspacesv1alpha1.Workspace)
		require.NoError(t, baseClient.Get(ctx, client.ObjectKeyFromObject(ws), updated))
		require.NotNil(t, updated.Status.StorageArchive)
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving, updated.Status.StorageArchive.State)
		assert.Empty(t, updated.Status.StorageArchive.SnapshotID, "no fallback snapshot ID is recorded")

		current := new(corev1.PersistentVolumeClaim)
		require.NoError(t, baseClient.Get(ctx, client.ObjectKeyFromObject(homePVC), current), "the Home PVC is kept")
		assert.True(t, current.DeletionTimestamp.IsZero(), "the Home PVC is not deleted")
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
		cfg := archiveobj.Config{
			Endpoint:   "http://s3.example.com:9000/",
			KopiaImage: "kopia/kopia:0.22.3",
		}

		target := archiveobj.Target{
			Bucket:   "my-bucket",
			Region:   testArchiveRegion,
			Prefix:   "cluster/ns/env-ws",
			Endpoint: "http://s3.example.com:9000/",
		}

		job := archiveobj.BuildPushJob(archiveobj.JobSpec{
			Workspace:     ws,
			HomeClaimName: "workspace-env-ws-home",
			RCKubeImage:   testWarmWakeRCKubeImage,
			Config:        cfg,
			Target:        target,
		})
		require.NotNil(t, job.Spec.ActiveDeadlineSeconds)
		assert.Equal(t, archiveobj.JobActiveDeadlineSeconds, *job.Spec.ActiveDeadlineSeconds)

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
		archiveobj.InjectRestoreInitContainer(pod, &archiveobj.RestorePlan{
			Target:     restoreTarget,
			SecretName: archiveobj.CredsSecretName(ws),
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
		cfg := archiveobj.Config{}
		placement := podspec.Placement{}

		t.Run("ArchiveHoldPod", func(t *testing.T) {
			t.Parallel()

			hold := archiveobj.BuildHoldPod(archiveobj.HoldPodSpec{
				Workspace:     ws,
				HomeClaimName: homeClaim,
				Config:        cfg,
				Placement:     placement,
			})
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

			target := archiveobj.Target{
				Bucket: "my-bucket",
				Region: testArchiveRegion,
				Prefix: "cluster/ns/ro-test-ws",
			}

			job := archiveobj.BuildPushJob(archiveobj.JobSpec{
				Workspace:     ws,
				HomeClaimName: homeClaim,
				RCKubeImage:   testWarmWakeRCKubeImage,
				Config:        cfg,
				Target:        target,
				Placement:     placement,
			})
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
			assert.Equal(t, archiveobj.KopiaTmpMountPath, podSpec.Containers[0].VolumeMounts[1].MountPath)
		})
	})

	t.Run("support the block volume mode", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "block-ws",
			Namespace: testNamespace,
		}
		homeClaim := "workspace-block-ws-home"
		cfg := archiveobj.Config{}
		placement := podspec.Placement{}
		target := archiveobj.Target{
			Bucket:     "block-bucket",
			Region:     testArchiveRegion,
			Prefix:     "cluster/ns/block-ws",
			SnapshotID: "snap-block-1",
		}

		expectedBlock := blockmount.BlockMount{Name: archiveobj.HomeVolumeName, PVCVolumeName: archiveobj.HomeVolumeName}

		t.Run("ArchiveHoldPodUsesBlockDevice", func(t *testing.T) {
			t.Parallel()

			hold := archiveobj.BuildHoldPod(archiveobj.HoldPodSpec{
				Workspace:       ws,
				HomeClaimName:   homeClaim,
				HomeBlockVolume: true,
				Config:          cfg,
				Placement:       placement,
			})
			require.Len(t, hold.Spec.Containers, 1)
			assert.Empty(t, hold.Spec.Containers[0].VolumeMounts)
			require.Len(t, hold.Spec.Containers[0].VolumeDevices, 1)
			assert.Equal(t, archiveobj.HomeVolumeName, hold.Spec.Containers[0].VolumeDevices[0].Name)
			assert.Equal(t, expectedBlock.DevicePath(), hold.Spec.Containers[0].VolumeDevices[0].DevicePath)
		})

		t.Run("ArchivePushJobUsesMountHomeReadOnly", func(t *testing.T) {
			t.Parallel()

			job := archiveobj.BuildPushJob(archiveobj.JobSpec{
				Workspace:       ws,
				HomeClaimName:   homeClaim,
				HomeBlockVolume: true,
				RCKubeImage:     testWarmWakeRCKubeImage,
				Config:          cfg,
				Target:          target,
				Placement:       placement,
			})
			spec := job.Spec.Template.Spec
			require.Len(t, spec.InitContainers, 1)
			assert.Equal(t, expectedBlock.ContainerName(), spec.InitContainers[0].Name)
			assert.Contains(t, spec.InitContainers[0].Args, "--read-only")
			require.Len(t, spec.Containers, 1)
			require.Len(t, spec.Containers[0].VolumeMounts, 2)
			assert.Equal(t, expectedBlock.BridgeVolumeName(), spec.Containers[0].VolumeMounts[0].Name)
			assert.True(t, spec.Containers[0].VolumeMounts[0].ReadOnly)
			assert.Equal(t, archiveobj.KopiaTmpMountPath, spec.Containers[0].VolumeMounts[1].MountPath)
		})

		t.Run("ArchiveRestoreInitContainerFollowsMountHome", func(t *testing.T) {
			t.Parallel()

			pod := &corev1.Pod{
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{
						{Name: expectedBlock.ContainerName()},
						{Name: podspec.SeedHomeContainerName},
					},
				},
			}

			archiveobj.InjectRestoreInitContainer(pod, &archiveobj.RestorePlan{
				Target:          target,
				SecretName:      archiveobj.CredsSecretName(ws),
				KopiaImage:      archiveobj.DefaultKopiaImage,
				HomeBlockVolume: true,
			})

			require.Len(t, pod.Spec.InitContainers, 3)
			assert.Equal(t, expectedBlock.ContainerName(), pod.Spec.InitContainers[0].Name)
			assert.Equal(t, archiveobj.RestoreInitName, pod.Spec.InitContainers[1].Name)
			assert.Equal(t, podspec.SeedHomeContainerName, pod.Spec.InitContainers[2].Name)

			restore := pod.Spec.InitContainers[1]
			require.Len(t, restore.VolumeMounts, 2)
			assert.Equal(t, expectedBlock.BridgeVolumeName(), restore.VolumeMounts[0].Name)
			assert.Equal(t, archiveobj.HomeMountPath, restore.VolumeMounts[0].MountPath)
			require.NotNil(t, restore.VolumeMounts[0].MountPropagation)
			assert.Equal(t, corev1.MountPropagationHostToContainer, *restore.VolumeMounts[0].MountPropagation)
			assert.Equal(t, archiveobj.KopiaTmpMountPath, restore.VolumeMounts[1].MountPath)
		})
	})

	t.Run("tune the kopia script and tmpfs", func(t *testing.T) {
		t.Parallel()

		t.Run("ConfigurableKopiaCacheAndTmpfsSize", func(t *testing.T) {
			t.Parallel()

			customTmpfs := resource.MustParse("2Gi")
			cfg := archiveobj.Config{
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
			target := archiveobj.Target{
				Bucket:     "custom-cache-bucket",
				Region:     testArchiveRegion,
				Prefix:     "example-cluster/default/ws-custom-cache",
				SnapshotID: "snap-456",
			}
			placement := podspec.Placement{
				NodeSelector: map[string]string{"archive-pool": "workers"},
			}

			restoreJob := archiveobj.BuildRestoreJob(archiveobj.JobSpec{
				Workspace:     ws,
				HomeClaimName: "ws-custom-cache-home",
				RCKubeImage:   testWarmWakeRCKubeImage,
				Config:        cfg,
				Target:        target,
				Placement:     placement,
			})

			var foundVol *corev1.Volume

			for i := range restoreJob.Spec.Template.Spec.Volumes {
				if restoreJob.Spec.Template.Spec.Volumes[i].Name == archiveobj.KopiaTmpVolumeName {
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
			target := archiveobj.Target{
				Bucket:     "example-bucket",
				Region:     testArchiveRegion,
				Prefix:     "example-cluster/default/ws-tuning",
				SnapshotID: "snap-123",
			}
			cfg := archiveobj.Config{DefaultBucket: "example-bucket", DefaultRegion: testArchiveRegion}
			placement := podspec.Placement{
				NodeSelector: map[string]string{"pool": "devices"},
			}
			expectedLimit := resource.MustParse(archiveobj.DefaultKopiaTmpfsSize)

			assertKopiaTmpfs := func(t *testing.T, volumes []corev1.Volume, mounts []corev1.VolumeMount) {
				t.Helper()

				var foundVol *corev1.Volume

				for i := range volumes {
					if volumes[i].Name == archiveobj.KopiaTmpVolumeName {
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
					if mounts[i].Name == archiveobj.KopiaTmpVolumeName {
						foundMount = &mounts[i]
						break
					}
				}

				require.NotNil(t, foundMount, "kopia-tmp mount must be present")
				assert.Equal(t, archiveobj.KopiaTmpMountPath, foundMount.MountPath)
			}

			pushJob := archiveobj.BuildPushJob(archiveobj.JobSpec{
				Workspace:     ws,
				HomeClaimName: "ws-tuning-home",
				RCKubeImage:   testWarmWakeRCKubeImage,
				Config:        cfg,
				Target:        target,
				Placement:     placement,
			})
			assertKopiaTmpfs(t, pushJob.Spec.Template.Spec.Volumes, pushJob.Spec.Template.Spec.Containers[0].VolumeMounts)

			restoreJob := archiveobj.BuildRestoreJob(archiveobj.JobSpec{
				Workspace:     ws,
				HomeClaimName: "ws-tuning-home",
				RCKubeImage:   testWarmWakeRCKubeImage,
				Config:        cfg,
				Target:        target,
				Placement:     placement,
			})
			assertKopiaTmpfs(t, restoreJob.Spec.Template.Spec.Volumes, restoreJob.Spec.Template.Spec.Containers[0].VolumeMounts)

			pod := &corev1.Pod{}
			archiveobj.InjectRestoreInitContainer(pod, &archiveobj.RestorePlan{
				Target:     target,
				SecretName: archiveobj.CredsSecretName(ws),
				KopiaImage: archiveobj.DefaultKopiaImage,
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
		cfg := archiveobj.Config{
			Endpoint:          "https://s3.example.com",
			KopiaImage:        "kopia:test",
			BlockArchiveImage: "block-archive:test",
			Format:            managerconfig.ArchiveFormatExt4Block,
		}
		kopiaTarget := archiveobj.Target{
			Bucket:     "service-links-bucket",
			Region:     testArchiveRegion,
			Prefix:     "cluster/ns/ws",
			SnapshotID: "c0cc6df9a8ef3019cfed509a04cf3bf9",
		}
		blockTarget := archiveobj.Target{
			Bucket:     "service-links-bucket",
			Region:     testArchiveRegion,
			Prefix:     "cluster/ns/ws",
			SnapshotID: "ext4-block:20261214T120000Z",
		}
		placement := podspec.Placement{}

		const (
			homeClaim   = "ws-home"
			rcKubeImage = "rc-kube:test"
		)

		holdPod := archiveobj.BuildHoldPod(archiveobj.HoldPodSpec{
			Workspace:     ws,
			HomeClaimName: homeClaim,
			Config:        cfg,
			Placement:     placement,
		})
		require.NotNil(t, holdPod.Spec.EnableServiceLinks)
		assert.False(t, *holdPod.Spec.EnableServiceLinks, "hold Pod disables service links")

		pushJob := archiveobj.BuildPushJob(archiveobj.JobSpec{
			Workspace:     ws,
			HomeClaimName: homeClaim,
			RCKubeImage:   rcKubeImage,
			Config:        cfg,
			Target:        kopiaTarget,
			Placement:     placement,
		})
		require.NotNil(t, pushJob.Spec.Template.Spec.EnableServiceLinks)
		assert.False(t, *pushJob.Spec.Template.Spec.EnableServiceLinks, "kopia push Job disables service links")

		blockPushJob := archiveobj.BuildPushJob(archiveobj.JobSpec{
			Workspace:       ws,
			HomeClaimName:   homeClaim,
			HomeBlockVolume: true,
			RCKubeImage:     rcKubeImage,
			Config:          cfg,
			Target:          blockTarget,
			Placement:       placement,
		})
		require.Len(t, blockPushJob.Spec.Template.Spec.Containers, 1)
		assert.Equal(t, archiveobj.BlockPushContainerName, blockPushJob.Spec.Template.Spec.Containers[0].Name)
		require.NotNil(t, blockPushJob.Spec.Template.Spec.EnableServiceLinks)
		assert.False(t, *blockPushJob.Spec.Template.Spec.EnableServiceLinks, "block push Job disables service links")

		restoreJob := archiveobj.BuildRestoreJob(archiveobj.JobSpec{
			Workspace:     ws,
			HomeClaimName: homeClaim,
			RCKubeImage:   rcKubeImage,
			Config:        cfg,
			Target:        kopiaTarget,
			Placement:     placement,
		})
		require.NotNil(t, restoreJob.Spec.Template.Spec.EnableServiceLinks)
		assert.False(t, *restoreJob.Spec.Template.Spec.EnableServiceLinks, "kopia restore Job disables service links")

		blockRestoreJob := archiveobj.BuildRestoreJob(archiveobj.JobSpec{
			Workspace:       ws,
			HomeClaimName:   homeClaim,
			HomeBlockVolume: true,
			RCKubeImage:     rcKubeImage,
			Config:          cfg,
			Target:          blockTarget,
			Placement:       placement,
		})
		require.Len(t, blockRestoreJob.Spec.Template.Spec.Containers, 1)
		assert.Equal(t, archiveobj.BlockRestoreContainerName, blockRestoreJob.Spec.Template.Spec.Containers[0].Name)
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

		cfg, err := archiveobj.LoadConfigFromEnv()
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
		target := archiveobj.Target{
			Bucket:     "res-test-bucket",
			Region:     testArchiveRegion,
			Prefix:     "cluster/ns/res-test-ws/",
			SnapshotID: "snap-1",
		}

		pod := &corev1.Pod{}
		archiveobj.InjectRestoreInitContainer(pod, &archiveobj.RestorePlan{
			Target:     target,
			SecretName: archiveobj.CredsSecretName(ws),
			KopiaImage: archiveobj.DefaultKopiaImage,
			Config:     *cfg,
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

		job := archiveobj.BuildPushJob(archiveobj.JobSpec{
			Workspace:     ws,
			HomeClaimName: "workspace-res-test-ws-home",
			Config:        *cfg,
			Target:        target,
		})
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

		_, err := archiveobj.LoadConfigFromEnv()
		require.Error(t, err)
	})
}

func TestStorageArchiveConfig(t *testing.T) {
	t.Parallel()

	t.Run("applies CRD overrides", func(t *testing.T) {
		t.Parallel()

		envMemLim := resource.MustParse("2Gi")
		cfg := archiveobj.Config{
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
		target := archiveobj.Target{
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
		archiveobj.InjectRestoreInitContainer(pod, &archiveobj.RestorePlan{
			Target:     target,
			SecretName: archiveobj.CredsSecretName(wsObj),
			KopiaImage: archiveobj.DefaultKopiaImage,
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

		job := archiveobj.BuildPushJob(archiveobj.JobSpec{
			Workspace:     wsObj,
			HomeClaimName: "workspace-crd-override-ws-home",
			Config:        cfg,
			Target:        target,
		})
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

		holdPod := archiveobj.BuildHoldPod(archiveobj.HoldPodSpec{
			Workspace:     wsObj,
			HomeClaimName: "workspace-crd-override-ws-home",
			Config:        cfg,
		})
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

			archiveCfg := archiveobj.Config{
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
					Placement: podspec.Placement{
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
			err := reconciler.archiver().SyncSuspended(ctx, reconciler.kube().Client(), reconciler.kube().LiveReader(), newTestDomainWorkspace(ws, resolved))
			rej, ok := conditions.AsBlockedError(err)
			require.True(t, ok, "got %v", err)
			assert.Equal(t, workspaceobj.ReasonSuspended, rej.Reason)

			holdPod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.HoldPodName(ws)}, holdPod))
			assert.Nil(t, holdPod.Spec.RuntimeClassName, "hold Pod must run on native runc")
			assert.Equal(t, "kata", holdPod.Spec.NodeSelector["runtime-pool"])
			assert.Contains(t, holdPod.Spec.Tolerations, taintTol)

			// 2. Push Job (after removing hold Pod and entering archive phase)
			require.NoError(t, kubeClient.Delete(ctx, holdPod))

			ws.Status.StorageArchive = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
				State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
			}
			err = reconciler.archiver().SyncSuspended(ctx, reconciler.kube().Client(), reconciler.kube().LiveReader(), newTestDomainWorkspace(ws, resolved))
			rej, ok = conditions.AsBlockedError(err)
			require.True(t, ok, "got %v", err)
			assert.Equal(t, "Archiving", rej.Reason)
			assert.Zero(t, rej.RetryAfter, "the Owns watch on the push Job wakes the Workspace")

			pushJob := new(batchv1.Job)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.PushJobName(ws)}, pushJob))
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
			err = reconciler.archiver().PrepareWake(ctx, reconciler.kube().Client(), reconciler.kube().LiveReader(), newTestDomainWorkspace(ws, resolved))
			rej, ok = conditions.AsBlockedError(err)
			require.True(t, ok, "got %v", err)
			assert.Equal(t, "Restoring", rej.Reason)
			assert.Zero(t, rej.RetryAfter, "the Owns watch on the restore Job wakes the Workspace")

			restoreJob := new(batchv1.Job)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.RestoreJobName(ws)}, restoreJob))
			assert.Nil(t, restoreJob.Spec.Template.Spec.RuntimeClassName, "restore Job must run on native runc")
			assert.Equal(t, "kata", restoreJob.Spec.Template.Spec.NodeSelector["runtime-pool"])
			assert.Contains(t, restoreJob.Spec.Template.Spec.Tolerations, taintTol)
		})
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

	// ROOT CAUSE:
	//
	// holdPodReadyForSuspend lets the suspension go on 15 seconds after the
	// hold Pod was created, but the pass that waited for the hold Pod asked
	// for no requeue. A hold Pod that stayed Pending without a
	// PodScheduled condition made no further event, so the deadline was
	// never checked again and the runtime Pod kept running.
	//
	// The fix requeues the pass at the scheduling deadline.
	t.Run("requeues at the hold Pod scheduling deadline", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := newArchiveTestScheme(t)
		clk := testingclock.NewFakeClock(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))

		ws := &workspacesv1alpha1.Workspace{
			Name:       "hold-deadline-ws",
			Namespace:  testNamespace,
			UID:        types.UID("uid-hold-deadline-ws"),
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
				HomeVolumeClaimName: "workspace-hold-deadline-ws-home",
				PodName:             "hold-deadline-ws",
			},
		}
		homePVC := &corev1.PersistentVolumeClaim{
			Name:      "workspace-hold-deadline-ws-home",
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
						Name:  testRuntimeContainerName,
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
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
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
			StorageArchive: archiveobj.Config{
				RepoPasswordSecret: testArchiveHMACSecret,
			},
			StorageArchiveClient: &fakeStorageArchiveClient{},
		}
		key := client.ObjectKeyFromObject(ws)

		// The first pass creates the hold Pod, and the second sees it Pending.
		for pass := range 2 {
			res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Equal(t, 15*time.Second, res.RequeueAfter, "the scheduling deadline needs a requeue")

			if pass == 0 {
				// The fake client does not set creationTimestamp; the API server does.
				hold := new(corev1.Pod)
				require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.HoldPodName(ws)}, hold))
				hold.CreationTimestamp = metav1.NewTime(clk.Now())
				require.NoError(t, kubeClient.Update(ctx, hold))
			}
		}

		// No hold Pod event arrives; the pass at the deadline stops the runtime.
		clk.Step(15 * time.Second)

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		live := new(corev1.Pod)
		err = kubeClient.Get(ctx, client.ObjectKeyFromObject(runtimePod), live)
		assert.True(t, apierrors.IsNotFound(err) || !live.DeletionTimestamp.IsZero(), "the runtime Pod stops after the scheduling deadline")
	})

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
				PodName:             "overlap-suspend-ws",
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
				cfg.StorageArchive.Bucket = auditTestArchiveBucket
				cfg.StorageArchive.Region = testArchiveRegion
			}),
			StorageArchive: archiveobj.Config{
				RepoPasswordSecret: testArchiveHMACSecret,
			},
			StorageArchiveClient: archiveClient,
		}

		key := client.ObjectKeyFromObject(ws)

		// 1a. Suspend while runtime Pod still exists: creates node-pinned hold Pod and keeps runtime Pod alive until hold Pod is scheduled.
		res, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		assert.Equal(t, 15*time.Second, res.RequeueAfter, "the hold Pod watch starts the next pass once it schedules, at the latest at the scheduling deadline")

		holdPod := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.HoldPodName(ws)}, holdPod))
		assert.True(t, archiveobj.IsNodePinnedHoldPod(holdPod, homePVC.Name))
		assert.Equal(t, auditTestNodeName, holdPod.Annotations[archiveobj.HoldNodeAnnotation])
		assert.Equal(t, "true", holdPod.Annotations[archiveobj.KarpenterDoNotDisruptKey])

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
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.PushJobName(ws)}, job))

		// 3. Push Job completes: persists Archived, deletes home PVC, and deletes node-pinned hold Pod last.
		job.Status.Succeeded = 1
		job.Status.Conditions = []batchv1.JobCondition{
			{
				Type:   batchv1.JobComplete,
				Status: corev1.ConditionTrue,
			},
		}
		require.NoError(t, kubeClient.Status().Update(ctx, job))

		// One pass records Archived; the pass its status write starts
		// deletes the home PVC and the hold Pod.
		for range 2 {
			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
		}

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

		holdPod := archiveobj.BuildHoldPod(archiveobj.HoldPodSpec{
			Workspace:     ws,
			HomeClaimName: homePVC.Name,
			NodeName:      auditTestNodeName,
		})
		holdPod.UID = types.UID("uid-overlap-wake-hold")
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
						PodName:             "suspend-fallback-ws",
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
					WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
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
					StorageArchive: archiveobj.Config{
						RepoPasswordSecret: testArchiveHMACSecret,
					},
					StorageArchiveClient: &fakeStorageArchiveClient{},
				}

				key := client.ObjectKeyFromObject(ws)

				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)

				holdPod := new(corev1.Pod)
				require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.HoldPodName(ws)}, holdPod))

				tc.mutate(t, ctx, kubeClient, clk, holdPod)

				_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)

				err = kubeClient.Get(ctx, client.ObjectKeyFromObject(runtimePod), new(corev1.Pod))
				assert.True(t, apierrors.IsNotFound(err), "runtime Pod must be deleted when hold Pod cannot schedule")
			})
		}
	})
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
			StorageArchive: archiveobj.Config{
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
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.HoldPodName(wsObj)}, holdPod))
			assert.Equal(t, "true", holdPod.Annotations[archiveobj.KarpenterDoNotDisruptKey])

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

			err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.HoldPodName(wsObj)}, new(corev1.Pod))
			assert.True(t, apierrors.IsNotFound(err), "warm-suspend hold Pod must be deleted before running archive Job")

			job := new(batchv1.Job)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.PushJobName(wsObj)}, job))
			assert.Equal(t, "true", job.Spec.Template.Annotations[archiveobj.KarpenterDoNotDisruptKey])
			assert.Contains(t, archiveClient.mintedPrefixes, testArchiveCluster+"/"+testNamespace+"/"+wsObj.Name)

			secret := new(corev1.Secret)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.CredsSecretName(wsObj)}, secret))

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

			err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.CredsSecretName(wsObj)}, new(corev1.Secret))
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
			assert.Equal(t, archiveobj.RestoreInitName, pod.Spec.InitContainers[0].Name)
			assert.NotEmpty(t, pod.Spec.InitContainers[0].EnvFrom, "restore initContainer mounts temporary STS Secret")
			require.NotEmpty(t, pod.Spec.Containers, "runtime Pod must have at least one main container")

			for _, c := range pod.Spec.Containers {
				for _, ef := range c.EnvFrom {
					if ef.SecretRef != nil {
						assert.NotEqual(t, archiveobj.CredsSecretName(wsObj), ef.SecretRef.Name, "main container must never see archive STS credentials")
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
			StorageArchive: archiveobj.Config{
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

		err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.CredsSecretName(wsObj)}, new(corev1.Secret))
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
				StorageArchive: archiveobj.Config{
					RepoPasswordSecret: "unbound-hmac-secret",
				},
				StorageArchiveClient: &fakeStorageArchiveClient{},
			}

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(wsObj)})
			require.NoError(t, err)

			err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.HoldPodName(wsObj)}, new(corev1.Pod))
			assert.True(t, apierrors.IsNotFound(err), "must not create archive-hold Pod for unbound Pending PVC")

			err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.PushJobName(wsObj)}, new(batchv1.Job))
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
				StorageArchive: archiveobj.Config{
					RepoPasswordSecret: "unbound-hmac-secret",
				},
				StorageArchiveClient: &fakeStorageArchiveClient{},
			}

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(wsObj)})
			require.NoError(t, err)

			err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.HoldPodName(wsObj)}, new(corev1.Pod))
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
				Name:      archiveobj.CredsSecretName(wsObj),
				Namespace: testNamespace,
			}
			require.NoError(t, controllerutil.SetControllerReference(wsObj, credsSecret, scheme))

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
				StorageArchive: archiveobj.Config{
					RepoPasswordSecret: "restoring-hmac-secret",
				},
				StorageArchiveClient: archiveClient,
			}

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(wsObj)})
			require.NoError(t, err)

			err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.HoldPodName(wsObj)}, new(corev1.Pod))
			assert.True(t, apierrors.IsNotFound(err), "must not create archive-hold Pod when suspending a Restoring Workspace")

			err = kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.PushJobName(wsObj)}, new(batchv1.Job))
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
				Name:      archiveobj.CredsSecretName(wsObj),
				Namespace: testNamespace,
			}
			require.NoError(t, controllerutil.SetControllerReference(wsObj, credsSecret, scheme))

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
				StorageArchive: archiveobj.Config{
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

			cfg := archiveobj.Config{
				ClusterName:   testArchiveCluster,
				DefaultBucket: "test-bucket",
				DefaultRegion: testArchiveRegion,
			}
			target := cfg.ResolveTarget(wsObj)
			job := archiveobj.BuildPushJob(archiveobj.JobSpec{
				Workspace:     wsObj,
				HomeClaimName: "workspace-cordon-archive-ws-home",
				RCKubeImage:   testWarmWakeRCKubeImage,
				Config:        cfg,
				Target:        target,
			})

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
				mintFunc: func(_ string, attempt int) (*archiveobj.Credentials, error) {
					return &archiveobj.Credentials{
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
				StorageArchive:       archiveobj.Config{RepoPasswordSecret: "test-repo-pass"},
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
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.PushJobName(wsObj)}, job))
			assert.Nil(t, job.Spec.Template.Spec.RuntimeClassName, "ext4-block push Job must run on native runc")
			assert.Empty(t, job.Spec.Template.Spec.InitContainers, "ext4-block push Job must not attach mount-home sidecar")
			require.Len(t, job.Spec.Template.Spec.Volumes, 1, "ext4-block push Job must only attach home PVC volume")
			assert.Equal(t, archiveobj.HomeVolumeName, job.Spec.Template.Spec.Volumes[0].Name)

			require.Len(t, job.Spec.Template.Spec.Containers, 1)
			c := job.Spec.Template.Spec.Containers[0]
			assert.Equal(t, archiveobj.BlockPushContainerName, c.Name)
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
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.PushJobName(wsObj)}, job))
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
			jobKey := client.ObjectKey{Namespace: testNamespace, Name: archiveobj.RestoreJobName(wsObj)}
			require.NoError(t, kubeClient.Get(ctx, jobKey, job))
			assert.Nil(t, job.Spec.Template.Spec.RuntimeClassName)
			assert.Nil(t, job.Spec.Template.Spec.SecurityContext, "block restore Job must not inherit non-root AgentPodSecurityContext")
			assert.Empty(t, job.Spec.Template.Spec.InitContainers, "block restore Job must not attach mount-home sidecar")
			require.Len(t, job.Spec.Template.Spec.Volumes, 1)

			require.Len(t, job.Spec.Template.Spec.Containers, 1)
			c := job.Spec.Template.Spec.Containers[0]
			assert.Equal(t, archiveobj.BlockRestoreContainerName, c.Name)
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
			assert.False(t, archiveobj.PodHasRestoreInitContainer(pod))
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
			assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.RestoreJobName(wsObj)}, new(batchv1.Job))))

			pod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, key, pod))
			assert.True(t, archiveobj.PodHasRestoreInitContainer(pod), "legacy Kopia snapshot must restore via Kopia even when format=ext4-block")
		})

		t.Run("ValidatesSnapshotIDFormat", func(t *testing.T) {
			t.Parallel()

			assert.True(t, archiveobj.SnapshotID("ext4-block:20261214T120000Z").IsValidS3())
			assert.True(t, archiveobj.SnapshotID("c0cc6df9a8ef3019cfed509a04cf3bf9").IsValidS3())
			assert.False(t, archiveobj.SnapshotID("").IsValidS3())
			assert.False(t, archiveobj.SnapshotID("ext4-block:").IsValidS3())
			assert.False(t, archiveobj.SnapshotID("AWS_SECRET_ACCESS_KEY=leaked").IsValidS3())
			assert.False(t, archiveobj.SnapshotID("snap with spaces").IsValidS3())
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
				Name:      archiveobj.PushJobName(ws),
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

			archiveCfg := archiveobj.Config{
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
				Name:       archiveobj.PushJobName(ws),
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
				StorageArchive: archiveobj.Config{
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
						Name:      archiveobj.PushJobName(ws),
						Namespace: ws.Namespace,
						UID:       "foreign-job",
						Status:    batchv1.JobStatus{Succeeded: 1},
					}
					if tc.foreignJob == "restore" {
						ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
						job.Name = archiveobj.RestoreJobName(ws)
					}

					require.NoError(t, controllerutil.SetControllerReference(other, job, scheme))
					objects = append(objects, job)
					target = job
				case tc.hold:
					target = &corev1.Pod{
						Name:      archiveobj.HoldPodName(ws),
						Namespace: ws.Namespace,
						UID:       "hold-uid",
					}
					require.NoError(t, controllerutil.SetControllerReference(ws, target, scheme))
					objects = append(objects, target)
				case tc.state == workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving:
					job := &batchv1.Job{
						Name:      archiveobj.PushJobName(ws),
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
					StorageArchive: archiveobj.Config{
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

func TestVolumeSnapshotArchive(t *testing.T) {
	t.Parallel()

	t.Run("archives with zero hold Pods and restores via PVC DataSource", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

		wffc := storagev1.VolumeBindingWaitForFirstConsumer
		sc := &storagev1.StorageClass{
			Name:              testVolSnapRestoreClass,
			Provisioner:       testVolSnapProvisioner,
			VolumeBindingMode: &wffc,
		}
		fallbackSC := &storagev1.StorageClass{
			Name:              testVolSnapFallbackClass,
			Provisioner:       testVolSnapProvisioner,
			VolumeBindingMode: &wffc,
		}

		ws := &workspacesv1alpha1.Workspace{
			Name:       "ws-snap",
			Namespace:  testVolSnapNamespace,
			UID:        types.UID("ws-snap-uid"),
			Generation: 1,
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
				Image:        testVolSnapImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size:             resource.MustParse("20Gi"),
					StorageClassName: testVolSnapFallbackClass,
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled: true,
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-ws-snap-home",
				SuspendedAt:         ptr.To(metav1.NewTime(now)),
			},
		}

		homePVC := &corev1.PersistentVolumeClaim{
			Name:      "workspace-ws-snap-home",
			Namespace: testVolSnapNamespace,
			UID:       types.UID("home-pvc-uid-1"),
			Spec: corev1.PersistentVolumeClaimSpec{
				VolumeMode:       ptr.To(corev1.PersistentVolumeBlock),
				StorageClassName: ptr.To(testVolSnapRestoreClass),
			},
			Status: corev1.PersistentVolumeClaimStatus{
				Phase: corev1.ClaimBound,
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

		runtimePod := &corev1.Pod{
			Name:      ws.Name,
			Namespace: ws.Namespace,
			Spec: corev1.PodSpec{
				NodeName: testVolSnapNode,
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, runtimePod, scheme))

		cli := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, &corev1.PersistentVolumeClaim{}).
			WithObjects(sc, fallbackSC, ws, homePVC, runtimePod).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    cli,
			APIReader: cli,
			Scheme:    scheme,
			Clock:     clk,
			Config:    newVolumeSnapshotTestStore(t, 15*time.Minute),
		}
		req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)}

		// Pass 1: Suspending with running Pod deletes runtime Pod directly with ZERO hold Pod.
		_, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		pods := new(corev1.PodList)
		require.NoError(t, cli.List(ctx, pods, client.InNamespace(ws.Namespace)))
		assert.Empty(t, pods.Items, "runtime Pod must be deleted without creating any hold Pod")

		// Pass 2: Within 15m grace window -> WarmSuspended, still 0 Pods and 0 VolumeSnapshots.
		res, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, 15*time.Minute, res.RequeueAfter)

		current := new(workspacesv1alpha1.Workspace)
		require.NoError(t, cli.Get(ctx, req.NamespacedName, current))
		require.NotNil(t, current.Status.StorageArchive)
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended, current.Status.StorageArchive.State)

		pods = new(corev1.PodList)
		require.NoError(t, cli.List(ctx, pods, client.InNamespace(ws.Namespace)))
		assert.Empty(t, pods.Items, "WarmSuspended must keep 0 Pods for VolumeSnapshot")

		// Pass 3: Advance past 15m -> creates owned VolumeSnapshot and enters Archiving.
		clk.Step(16 * time.Minute)

		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		require.NoError(t, cli.Get(ctx, req.NamespacedName, current))
		require.NotNil(t, current.Status.StorageArchive)
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving, current.Status.StorageArchive.State)

		snapList := &unstructured.UnstructuredList{}
		snapList.SetGroupVersionKind(volumesnapshots.ListGVK)
		require.NoError(t, cli.List(ctx, snapList, client.InNamespace(ws.Namespace)))
		require.Len(t, snapList.Items, 1)

		snap := snapList.Items[0]
		snapClass, _, _ := unstructured.NestedString(snap.Object, "spec", "volumeSnapshotClassName")
		sourcePVC, _, _ := unstructured.NestedString(snap.Object, "spec", "source", "persistentVolumeClaimName")

		assert.Equal(t, testVolSnapClass, snapClass)
		assert.Equal(t, "workspace-ws-snap-home", sourcePVC)

		// ROOT CAUSE:
		// A VolumeSnapshot that was not ready yet requeued the pass every
		// 30 seconds with a live snapshot list, although the owned
		// VolumeSnapshot watch starts the pass when its status changes
		// (ADR 0017: no dependency polls). The wait now returns no requeue.
		res, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter, "the VolumeSnapshot watch starts the pass once the snapshot is ready")

		// Pass 4: Mark VolumeSnapshot readyToUse=true -> transitions to Archived and deletes Home PVC.
		require.NoError(t, unstructured.SetNestedField(snap.Object, true, "status", "readyToUse"))
		require.NoError(t, cli.Update(ctx, &snap))

		// One pass records Archived; the pass its status write starts
		// deletes the Home PVC.
		for range 2 {
			_, err = reconciler.Reconcile(ctx, req)
			require.NoError(t, err)
		}

		require.NoError(t, cli.Get(ctx, req.NamespacedName, current))
		require.NotNil(t, current.Status.StorageArchive)
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchived, current.Status.StorageArchive.State)
		assert.Equal(t, archiveobj.VolumeSnapshotPrefix+snap.GetName(), current.Status.StorageArchive.SnapshotID)

		err = cli.Get(ctx, client.ObjectKeyFromObject(homePVC), new(corev1.PersistentVolumeClaim))
		assert.True(t, apierrors.IsNotFound(err), "Home PVC must be deleted once VolumeSnapshot is ready")

		assert.Equal(t, corev1.PersistentVolumeBlock, current.Status.StorageArchive.SourceVolumeMode)

		// Pass 5: Wake Workspace -> provisions Home PVC with DataSource=VolumeSnapshot, NO restore Job or initContainer.
		current.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
		require.NoError(t, cli.Update(ctx, current))

		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		restoredPVC := new(corev1.PersistentVolumeClaim)
		require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(homePVC), restoredPVC))
		// ROOT CAUSE:
		// Restores used the current default after deleting the source PVC.
		// A Block snapshot must constrain the new claim even under a Filesystem default.
		require.NotNil(t, restoredPVC.Spec.VolumeMode)
		assert.Equal(t, corev1.PersistentVolumeBlock, *restoredPVC.Spec.VolumeMode)
		require.NotNil(t, restoredPVC.Spec.DataSource)
		assert.Equal(t, "snapshot.storage.k8s.io", ptr.Deref(restoredPVC.Spec.DataSource.APIGroup, ""))
		assert.Equal(t, "VolumeSnapshot", restoredPVC.Spec.DataSource.Kind)
		assert.Equal(t, snap.GetName(), restoredPVC.Spec.DataSource.Name)
		assert.Equal(t, testVolSnapRestoreClass, ptr.Deref(restoredPVC.Spec.StorageClassName, ""))

		restoredPVC.Status.Phase = corev1.ClaimPending
		require.NoError(t, cli.Status().Update(ctx, restoredPVC))

		// Pass 6: WaitForFirstConsumer creates runtime Pod directly with zero restore initContainer/Job/creds Secret.
		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		wokenPod := new(corev1.Pod)
		require.NoError(t, cli.Get(ctx, client.ObjectKey{Namespace: ws.Namespace, Name: ws.Name}, wokenPod))
		assert.False(t, archiveobj.PodHasRestoreInitContainer(wokenPod), "VolumeSnapshot wake must not inject Kopia restore-home initContainer")

		jobs := new(batchv1.JobList)
		require.NoError(t, cli.List(ctx, jobs, client.InNamespace(ws.Namespace)))
		assert.Empty(t, jobs.Items, "VolumeSnapshot wake must not create any restore Job")

		secrets := new(corev1.SecretList)
		require.NoError(t, cli.List(ctx, secrets, client.InNamespace(ws.Namespace)))
		assert.Empty(t, secrets.Items, "VolumeSnapshot wake must not mint any S3 STS credentials Secret")

		// Pass 7: While runtime Pod is not ready and WFFC VolumeSnapshot PVC is still unbound with fallback configured,
		// the pass does not poll: the ProvisioningFailed Event watch starts the fallback pass.
		res, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		// ROOT CAUSE:
		// Provisioning warnings stopped reconciliation before Suspend could
		// remove the waiting Pod and cancel the unbound snapshot restore.
		// A cancelled restore must return to the original ready snapshot.
		require.NoError(t, cli.Get(ctx, req.NamespacedName, current))
		current.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
		current.Spec.Storage.Archive.VolumeSnapshot = &workspacesv1alpha1.VolumeSnapshotArchiveTarget{FallbackStorageClassName: testVolSnapRestoreClass}
		require.NoError(t, cli.Update(ctx, current))
		require.NoError(t, cli.Create(ctx, &corev1.Event{
			Name:      "restore-failed",
			Namespace: ws.Namespace,
			InvolvedObject: corev1.ObjectReference{
				Kind:      "PersistentVolumeClaim",
				Name:      restoredPVC.Name,
				Namespace: ws.Namespace,
				UID:       restoredPVC.UID,
			},
			Type:          corev1.EventTypeWarning,
			Reason:        testSnapshotProvisionFailure,
			Message:       "restore rejected",
			LastTimestamp: metav1.NewTime(clk.Now()),
		}))

		for range 3 {
			_, err = reconciler.Reconcile(ctx, req)
			require.NoError(t, err)
		}

		require.NoError(t, cli.Get(ctx, req.NamespacedName, current))
		require.NotNil(t, current.Status.StorageArchive)
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchived, current.Status.StorageArchive.State)
		assert.Equal(t, archiveobj.VolumeSnapshotPrefix+snap.GetName(), current.Status.StorageArchive.SnapshotID)
		assert.True(t, apierrors.IsNotFound(cli.Get(ctx, client.ObjectKeyFromObject(wokenPod), new(corev1.Pod))))
		assert.True(t, apierrors.IsNotFound(cli.Get(ctx, client.ObjectKeyFromObject(restoredPVC), new(corev1.PersistentVolumeClaim))))

		// Pass 8: Deleting the Workspace cleans up owned VolumeSnapshots before removing the finalizer.
		require.NoError(t, cli.Get(ctx, req.NamespacedName, current))
		require.NoError(t, cli.Delete(ctx, current))

		for range 5 {
			_, err = reconciler.Reconcile(ctx, req)
			require.NoError(t, err)
		}

		snapListAfterDelete := &unstructured.UnstructuredList{}
		snapListAfterDelete.SetGroupVersionKind(volumesnapshots.ListGVK)
		require.NoError(t, cli.List(ctx, snapListAfterDelete, client.InNamespace(ws.Namespace)))
		assert.Empty(t, snapListAfterDelete.Items, "Workspace deletion must remove owned VolumeSnapshots")
	})

	t.Run("honors 0s afterSuspended in ManagerConfig to snapshot immediately without duplicates", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

		// Start with SuspendedAt == nil to exercise the race before
		// WorkspaceRetentionReconciler stamps Status.SuspendedAt.
		ws := &workspacesv1alpha1.Workspace{
			Name:       "ws-zero",
			Namespace:  testVolSnapNamespace,
			UID:        types.UID("ws-zero-uid"),
			Generation: 1,
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
				Image:        testVolSnapImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("20Gi"),
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled: true,
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-ws-zero-home",
			},
		}

		homePVC := &corev1.PersistentVolumeClaim{
			Name:      "workspace-ws-zero-home",
			Namespace: testVolSnapNamespace,
			UID:       types.UID("home-zero-uid"),
			Status:    corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

		cli := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws).
			WithObjects(ws, homePVC).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    cli,
			APIReader: cli,
			Scheme:    scheme,
			Clock:     clk,
			Config:    newVolumeSnapshotTestStore(t, 0),
		}

		req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)}
		_, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		current := new(workspacesv1alpha1.Workspace)
		require.NoError(t, cli.Get(ctx, req.NamespacedName, current))
		require.NotNil(t, current.Status.StorageArchive)
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving, current.Status.StorageArchive.State, "0s afterSuspended must skip WarmSuspended and immediately create VolumeSnapshot")

		snapList := &unstructured.UnstructuredList{}
		snapList.SetGroupVersionKind(volumesnapshots.ListGVK)
		require.NoError(t, cli.List(ctx, snapList, client.InNamespace(ws.Namespace)))
		require.Len(t, snapList.Items, 1, "0s afterSuspended must create exactly one VolumeSnapshot")

		// Stamp Status.SuspendedAt asynchronously and re-reconcile: must reuse
		// the in-flight snapshot rather than creating a duplicate.
		current.Status.SuspendedAt = ptr.To(metav1.NewTime(now.Add(time.Second)))
		require.NoError(t, cli.Status().Update(ctx, current))

		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		snapList = &unstructured.UnstructuredList{}
		snapList.SetGroupVersionKind(volumesnapshots.ListGVK)
		require.NoError(t, cli.List(ctx, snapList, client.InNamespace(ws.Namespace)))
		assert.Len(t, snapList.Items, 1, "stamping SuspendedAt after 0s snapshot creation must not create a duplicate VolumeSnapshot")
	})

	t.Run("backs off exponentially and deletes errored VolumeSnapshot before retry", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

		ws := &workspacesv1alpha1.Workspace{
			Name:       "ws-snap-backoff",
			Namespace:  testVolSnapNamespace,
			UID:        types.UID("ws-snap-backoff-uid"),
			Generation: 1,
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
				Image:        testVolSnapImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("20Gi"),
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled: true,
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-ws-snap-backoff-home",
				SuspendedAt:         ptr.To(metav1.NewTime(now)),
			},
		}

		homePVC := &corev1.PersistentVolumeClaim{
			Name:      "workspace-ws-snap-backoff-home",
			Namespace: testVolSnapNamespace,
			UID:       types.UID("home-backoff-uid"),
			Status:    corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

		cli := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws).
			WithObjects(ws, homePVC).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    cli,
			APIReader: cli,
			Scheme:    scheme,
			Clock:     clk,
			Config:    newVolumeSnapshotTestStore(t, 0),
		}
		req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)}

		expectedDelays := []time.Duration{
			30 * time.Second,
			time.Minute,
			2 * time.Minute,
		}
		for i, wantDelay := range expectedDelays {
			// Create VolumeSnapshot.
			_, err := reconciler.Reconcile(ctx, req)
			require.NoError(t, err)

			snapList := &unstructured.UnstructuredList{}
			snapList.SetGroupVersionKind(volumesnapshots.ListGVK)
			require.NoError(t, cli.List(ctx, snapList, client.InNamespace(ws.Namespace)))
			require.Len(t, snapList.Items, 1, "attempt %d must create one VolumeSnapshot", i+1)

			// Inject CSI snapshot error.
			failed := snapList.Items[0]
			require.NoError(t, unstructured.SetNestedField(failed.Object, "snapshot class invalid", "status", "error", "message"))
			require.NoError(t, cli.Update(ctx, &failed))

			// One pass records ArchiveFailed; the pass its status write
			// starts deletes the errored VolumeSnapshot and backs off.
			_, err = reconciler.Reconcile(ctx, req)
			require.NoError(t, err)
			res, err := reconciler.Reconcile(ctx, req)
			require.NoError(t, err)
			assert.Equal(t, wantDelay, res.RequeueAfter, "attempt %d backoff must follow exponential schedule", i+1)

			snapList = &unstructured.UnstructuredList{}
			snapList.SetGroupVersionKind(volumesnapshots.ListGVK)
			require.NoError(t, cli.List(ctx, snapList, client.InNamespace(ws.Namespace)))
			assert.Empty(t, snapList.Items, "errored VolumeSnapshot must be deleted before retry")

			// Home PVC must remain intact.
			require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(homePVC), new(corev1.PersistentVolumeClaim)))

			// Immediate watch event during backoff must not recreate the VolumeSnapshot.
			res, err = reconciler.Reconcile(ctx, req)
			require.NoError(t, err)
			assert.Equal(t, wantDelay, res.RequeueAfter)

			snapList = &unstructured.UnstructuredList{}
			snapList.SetGroupVersionKind(volumesnapshots.ListGVK)
			require.NoError(t, cli.List(ctx, snapList, client.InNamespace(ws.Namespace)))
			assert.Empty(t, snapList.Items, "must not recreate VolumeSnapshot before backoff elapses")

			clk.Step(wantDelay)
		}
	})

	t.Run("preserves bound VolumeSnapshot-restored PVC if suspended before Ready", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

		ws := &workspacesv1alpha1.Workspace{
			Name:       "ws-bound-restoring",
			Namespace:  testVolSnapNamespace,
			UID:        types.UID("ws-bound-restoring-uid"),
			Generation: 1,
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
				Image:        testVolSnapImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("20Gi"),
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled: true,
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-ws-bound-restoring-home",
				SuspendedAt:         ptr.To(metav1.NewTime(now)),
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State:      workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
					SnapshotID: archiveobj.VolumeSnapshotPrefix + "ws-bound-restoring-snap-prev",
				},
			},
		}

		homePVC := &corev1.PersistentVolumeClaim{
			Name:      "workspace-ws-bound-restoring-home",
			Namespace: testVolSnapNamespace,
			UID:       types.UID("home-bound-restoring-uid"),
			Status:    corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

		cli := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws).
			WithObjects(ws, homePVC).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    cli,
			APIReader: cli,
			Scheme:    scheme,
			Clock:     clk,
			Config:    newVolumeSnapshotTestStore(t, 15*time.Minute),
		}

		req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)}
		_, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(homePVC), new(corev1.PersistentVolumeClaim)), "bound CSI VolumeSnapshot PVC must not be discarded on suspend")

		current := new(workspacesv1alpha1.Workspace)
		require.NoError(t, cli.Get(ctx, req.NamespacedName, current))
		require.NotNil(t, current.Status.StorageArchive)
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended, current.Status.StorageArchive.State)
	})

	t.Run("falls back to fallbackStorageClassName when primary VolumeSnapshot restore fails provisioning", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

		wffc := storagev1.VolumeBindingWaitForFirstConsumer
		primarySC := &storagev1.StorageClass{
			Name:              testVolSnapRestoreClass,
			Provisioner:       testVolSnapProvisioner,
			VolumeBindingMode: &wffc,
		}
		plainSC := &storagev1.StorageClass{
			Name:              testVolSnapFallbackClass,
			Provisioner:       testVolSnapProvisioner,
			VolumeBindingMode: &wffc,
		}

		ws := &workspacesv1alpha1.Workspace{
			Name:       "ws-fallback",
			Namespace:  testVolSnapNamespace,
			UID:        types.UID("ws-fallback-uid"),
			Generation: 1,
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
				Image:        testVolSnapImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size:             resource.MustParse("20Gi"),
					StorageClassName: testVolSnapFallbackClass,
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled: true,
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-ws-fallback-home",
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State:            workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
					SnapshotID:       archiveobj.VolumeSnapshotPrefix + "ws-fallback-snap-1",
					SourceVolumeMode: corev1.PersistentVolumeFilesystem,
				},
			},
		}

		apiGroup := volumesnapshots.GVK.Group
		failedPVC := &corev1.PersistentVolumeClaim{
			Name:      "workspace-ws-fallback-home",
			Namespace: testVolSnapNamespace,
			UID:       types.UID("failed-primary-pvc-uid"),
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: ptr.To(testVolSnapRestoreClass),
				DataSource: &corev1.TypedLocalObjectReference{
					APIGroup: &apiGroup,
					Kind:     volumesnapshots.GVK.Kind,
					Name:     "ws-fallback-snap-1",
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, failedPVC, scheme))

		failEvent := &corev1.Event{
			Name:      "pvc-primary-fail",
			Namespace: testVolSnapNamespace,
			InvolvedObject: corev1.ObjectReference{
				Kind:      "PersistentVolumeClaim",
				Namespace: testVolSnapNamespace,
				Name:      failedPVC.Name,
				UID:       failedPVC.UID,
			},
			Type:          corev1.EventTypeWarning,
			Reason:        testSnapshotProvisionFailure,
			Message:       "VolumeInitializationRate quota exceeded",
			LastTimestamp: metav1.NewTime(now),
		}

		cli := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws).
			WithObjects(primarySC, plainSC, ws, failedPVC, failEvent).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    cli,
			APIReader: cli,
			Scheme:    scheme,
			Clock:     clk,
			Config:    newVolumeSnapshotTestStore(t, 15*time.Minute),
		}
		req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)}

		// Pass 1: Detects ProvisioningFailed on primary PVC -> deletes failed PVC and records fallback.
		_, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		pvcs := new(corev1.PersistentVolumeClaimList)
		require.NoError(t, cli.List(ctx, pvcs, client.InNamespace(ws.Namespace)))
		assert.Empty(t, pvcs.Items, "failed primary PVC must be deleted without leaving any replacement before retry")

		// Pass 2: Recreates PVC with fallback StorageClass and same VolumeSnapshot DataSource.
		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		retriedPVC := new(corev1.PersistentVolumeClaim)
		require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(failedPVC), retriedPVC))
		assert.Equal(t, testVolSnapFallbackClass, ptr.Deref(retriedPVC.Spec.StorageClassName, ""), "fallback retry must use fallbackStorageClassName")
		require.NotNil(t, retriedPVC.Spec.DataSource)
		assert.Equal(t, "ws-fallback-snap-1", retriedPVC.Spec.DataSource.Name)
	})

	t.Run("restores legacy S3 archived Workspace even when VolumeSnapshot format is enabled", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

		wffc := storagev1.VolumeBindingWaitForFirstConsumer
		sc := &storagev1.StorageClass{
			Name:              testVolSnapFallbackClass,
			Provisioner:       testVolSnapProvisioner,
			VolumeBindingMode: &wffc,
		}

		ws := &workspacesv1alpha1.Workspace{
			Name:       "ws-legacy",
			Namespace:  testVolSnapNamespace,
			UID:        types.UID("ws-legacy-uid"),
			Generation: 1,
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
				Image:        testVolSnapImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size:             resource.MustParse("20Gi"),
					StorageClassName: testVolSnapFallbackClass,
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled: true,
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-ws-legacy-home",
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
					SnapshotID: "klegacykopia1234",
				},
			},
		}

		cfg := managerconfig.DefaultConfig()
		cfg.StorageArchive.Bucket = testArchiveBucket
		cfg.StorageArchive.Region = testArchiveRegion
		cfg.StorageArchive.Format = managerconfig.ArchiveFormatVolumeSnapshot
		cfg.StorageArchive.VolumeSnapshot = &managerconfig.VolumeSnapshotConfig{
			SnapshotClassName: testVolSnapClass,
		}

		cli := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, &corev1.PersistentVolumeClaim{}).
			WithObjects(sc, ws).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		store, err := managerconfig.NewStore(cfg, nil, "1")
		require.NoError(t, err)

		fakeClient := &fakeStorageArchiveClient{}
		reconciler := &WorkspaceReconciler{
			Client:               cli,
			APIReader:            cli,
			Scheme:               scheme,
			Clock:                clk,
			StorageArchive:       archiveobj.Config{RepoPasswordSecret: testArchiveHMACSecret},
			StorageArchiveClient: fakeClient,
			Config:               store,
		}
		req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)}

		// Pass 1: Creates empty Home PVC (no VolumeSnapshot DataSource because snapshotID is legacy Kopia).
		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		pvc := new(corev1.PersistentVolumeClaim)
		require.NoError(t, cli.Get(ctx, client.ObjectKey{Namespace: ws.Namespace, Name: "workspace-ws-legacy-home"}, pvc))
		assert.Nil(t, pvc.Spec.DataSource, "legacy S3 archive must provision an empty PVC for Kopia restore")

		pvc.Status.Phase = corev1.ClaimPending
		require.NoError(t, cli.Status().Update(ctx, pvc))

		// Pass 2: Creates runtime Pod WITH Kopia restore-home initContainer.
		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		pod := new(corev1.Pod)
		require.NoError(t, cli.Get(ctx, client.ObjectKey{Namespace: ws.Namespace, Name: ws.Name}, pod))
		assert.True(t, archiveobj.PodHasRestoreInitContainer(pod), "legacy S3 snapshot must still restore via Kopia")
		assert.Len(t, fakeClient.mintedPrefixes, 1)
	})

	// ROOT CAUSE:
	//
	// On 0s afterSuspended, a VolumeSnapshot can be created before
	// WorkspaceRetentionReconciler stamps Status.SuspendedAt. If that snapshot
	// becomes ready just before a wake, cancelUnreadyVolumeSnapshots preserves
	// it while the Workspace keeps using the same Home PVC. Previously,
	// FindForArchiveCycle accepted an empty ArchiveSuspendedAtAnnotation on
	// any subsequent suspend, reusing the stale snapshot and deleting the PVC
	// containing newer data.
	//
	// FindForArchiveCycle now requires matching ArchiveGenerationAnnotation
	// whenever either SuspendedAt is absent, so a new suspend cycle after wake
	// creates a fresh VolumeSnapshot instead of reusing the earlier cycle's.
	t.Run("does not reuse stale empty-SuspendedAt snapshot after wake and re-suspend", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

		ws := &workspacesv1alpha1.Workspace{
			Name:       "ws-stale-snap",
			Namespace:  testVolSnapNamespace,
			UID:        types.UID("ws-stale-snap-uid"),
			Generation: 3,
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
				Image:        testVolSnapImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("20Gi"),
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled: true,
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-ws-stale-snap-home",
			},
		}

		homePVC := &corev1.PersistentVolumeClaim{
			Name:      "workspace-ws-stale-snap-home",
			Namespace: testVolSnapNamespace,
			UID:       types.UID("home-stale-uid"),
			Status:    corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

		// Ready snapshot from an earlier suspend cycle (generation 1, SuspendedAt unset).
		staleSnap := volumesnapshots.New(
			ws,
			volumesnapshots.BuildName(ws.Name, now.Add(-10*time.Minute), 0),
			homePVC.Name,
			volumesnapshots.WithHomeUID(homePVC.UID),
			volumesnapshots.WithGeneration(1),
			volumesnapshots.WithSnapshotClassName(testVolSnapClass),
		)
		require.NoError(t, controllerutil.SetControllerReference(ws, staleSnap, scheme))
		require.NoError(t, unstructured.SetNestedField(staleSnap.Object, true, "status", "readyToUse"))

		cli := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws).
			WithObjects(ws, homePVC, staleSnap).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    cli,
			APIReader: cli,
			Scheme:    scheme,
			Clock:     clk,
			Config:    newVolumeSnapshotTestStore(t, 0),
		}

		req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)}
		_, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		// Must keep the Home PVC intact and create a second fresh VolumeSnapshot for generation 3.
		require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(homePVC), new(corev1.PersistentVolumeClaim)), "Home PVC must not be deleted using a stale snapshot from an earlier suspend cycle")

		snapList := &unstructured.UnstructuredList{}
		snapList.SetGroupVersionKind(volumesnapshots.ListGVK)
		require.NoError(t, cli.List(ctx, snapList, client.InNamespace(ws.Namespace)))
		assert.Len(t, snapList.Items, 2, "must create a fresh VolumeSnapshot for the new suspend generation")
	})

	// ROOT CAUSE:
	//
	// When the Home PVC disappears while State == Archiving, ApplyObservedHome
	// cannot populate HomeClaimUID. Previously, FinalizeSucceededPushWithMissingHome
	// passed an empty HomeClaimUID to FindForArchiveCycle and could match an
	// older retained ready snapshot, promoting stale data to Archived instead
	// of reporting VolumeClaimLost.
	//
	// FinalizeSucceededPushWithMissingHome now requires matching the current
	// suspend cycle generation/SuspendedAt and never promotes the previous
	// cycle's SnapshotID.
	t.Run("reports VolumeClaimLost instead of promoting an older snapshot when Home PVC disappears", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

		ws := &workspacesv1alpha1.Workspace{
			Name:       "ws-lost-pvc",
			Namespace:  testVolSnapNamespace,
			UID:        types.UID("ws-lost-pvc-uid"),
			Generation: 4,
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
				Image:        testVolSnapImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("20Gi"),
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled: true,
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-ws-lost-pvc-home",
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
					SnapshotID: archiveobj.VolumeSnapshotPrefix + "ws-lost-pvc-old",
				},
			},
		}

		oldSnap := volumesnapshots.New(
			ws,
			"ws-lost-pvc-old",
			"workspace-ws-lost-pvc-home",
			volumesnapshots.WithHomeUID(types.UID("old-pvc-uid")),
			volumesnapshots.WithGeneration(2),
			volumesnapshots.WithSnapshotClassName(testVolSnapClass),
		)
		require.NoError(t, controllerutil.SetControllerReference(ws, oldSnap, scheme))
		require.NoError(t, unstructured.SetNestedField(oldSnap.Object, true, "status", "readyToUse"))

		cli := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws).
			WithObjects(ws, oldSnap).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    cli,
			APIReader: cli,
			Scheme:    scheme,
			Clock:     clk,
			Config:    newVolumeSnapshotTestStore(t, 0),
		}

		req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)}
		_, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		current := new(workspacesv1alpha1.Workspace)
		require.NoError(t, cli.Get(ctx, req.NamespacedName, current))
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving, current.Status.StorageArchive.State, "must not promote older retained snapshot to Archived")

		var foundLost bool
		for _, cond := range current.Status.Conditions {
			if cond.Type == workspacesv1alpha1.WorkspaceConditionStorageReady && cond.Reason == workspacesv1alpha1.ReasonVolumeClaimLost {
				foundLost = true
			}
		}

		assert.True(t, foundLost, "missing Home PVC without a ready current-cycle snapshot must report VolumeClaimLost")
	})

	// ROOT CAUSE:
	//
	// Deleting a Workspace while a Pending VolumeSnapshot-restoring PVC still
	// references an owned VolumeSnapshot can deadlock finalization because the
	// CSI snapshot controller protects the VolumeSnapshot until the PVC is gone.
	//
	// CleanupForDeletion now explicitly deletes any pending snapshot-sourced
	// Home PVC and waits for its removal before deleting owned VolumeSnapshots.
	t.Run("deletes pending VolumeSnapshot restore PVC before deleting owned VolumeSnapshots on finalize", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

		ws := &workspacesv1alpha1.Workspace{
			Name:       "ws-del-pending",
			Namespace:  testVolSnapNamespace,
			UID:        types.UID("ws-del-pending-uid"),
			Generation: 2,
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
				Image:        testVolSnapImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("20Gi"),
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled: true,
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-ws-del-pending-home",
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State:      workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
					SnapshotID: archiveobj.VolumeSnapshotPrefix + "ws-del-snap-1",
				},
			},
		}

		apiGroup := volumesnapshots.GVK.Group
		pendingPVC := &corev1.PersistentVolumeClaim{
			Name:      "workspace-ws-del-pending-home",
			Namespace: testVolSnapNamespace,
			UID:       types.UID("pending-restore-pvc-uid"),
			Spec: corev1.PersistentVolumeClaimSpec{
				DataSource: &corev1.TypedLocalObjectReference{
					APIGroup: &apiGroup,
					Kind:     volumesnapshots.GVK.Kind,
					Name:     "ws-del-snap-1",
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, pendingPVC, scheme))

		snap := volumesnapshots.New(
			ws,
			"ws-del-snap-1",
			pendingPVC.Name,
			volumesnapshots.WithHomeUID(types.UID("prev-pvc-uid")),
			volumesnapshots.WithGeneration(1),
		)
		require.NoError(t, controllerutil.SetControllerReference(ws, snap, scheme))
		require.NoError(t, unstructured.SetNestedField(snap.Object, true, "status", "readyToUse"))

		cli := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws).
			WithObjects(ws, pendingPVC, snap).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    cli,
			APIReader: cli,
			Scheme:    scheme,
			Clock:     clk,
			Config:    newVolumeSnapshotTestStore(t, 15*time.Minute),
		}

		req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)}
		require.NoError(t, cli.Delete(ctx, ws))

		// Pass 1: Deletes the pending restore PVC BEFORE touching the VolumeSnapshot.
		_, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		pvcs := new(corev1.PersistentVolumeClaimList)
		require.NoError(t, cli.List(ctx, pvcs, client.InNamespace(ws.Namespace)))
		assert.Empty(t, pvcs.Items, "pending snapshot restore PVC must be deleted first")

		snaps := &unstructured.UnstructuredList{}
		snaps.SetGroupVersionKind(volumesnapshots.ListGVK)
		require.NoError(t, cli.List(ctx, snaps, client.InNamespace(ws.Namespace)))
		assert.Len(t, snaps.Items, 1, "VolumeSnapshot must wait until pending restore PVC is removed")

		// Pass 2-3: Deletes the VolumeSnapshot and completes Workspace finalization.
		for range 3 {
			_, err = reconciler.Reconcile(ctx, req)
			require.NoError(t, err)
		}

		snaps = &unstructured.UnstructuredList{}
		snaps.SetGroupVersionKind(volumesnapshots.ListGVK)
		require.NoError(t, cli.List(ctx, snaps, client.InNamespace(ws.Namespace)))
		assert.Empty(t, snaps.Items, "owned VolumeSnapshot must be deleted once pending PVC is gone")
	})

	t.Run("waits on Events for an immediate-binding VolumeSnapshot restore PVC when fallbackStorageClassName is configured", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

		immediate := storagev1.VolumeBindingImmediate
		primarySC := &storagev1.StorageClass{
			Name:              testVolSnapRestoreClass,
			Provisioner:       testVolSnapProvisioner,
			VolumeBindingMode: &immediate,
		}

		ws := &workspacesv1alpha1.Workspace{
			Name:       "ws-imm-poll",
			Namespace:  testVolSnapNamespace,
			UID:        types.UID("ws-imm-poll-uid"),
			Generation: 1,
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
				Image:        testVolSnapImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size:             resource.MustParse("20Gi"),
					StorageClassName: testVolSnapFallbackClass,
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled: true,
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-ws-imm-poll-home",
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State:            workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
					SnapshotID:       archiveobj.VolumeSnapshotPrefix + "ws-imm-snap-1",
					SourceVolumeMode: corev1.PersistentVolumeFilesystem,
				},
			},
		}

		apiGroup := volumesnapshots.GVK.Group
		pendingPVC := &corev1.PersistentVolumeClaim{
			Name:      "workspace-ws-imm-poll-home",
			Namespace: testVolSnapNamespace,
			UID:       types.UID("imm-pvc-uid"),
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: ptr.To(testVolSnapRestoreClass),
				DataSource: &corev1.TypedLocalObjectReference{
					APIGroup: &apiGroup,
					Kind:     volumesnapshots.GVK.Kind,
					Name:     "ws-imm-snap-1",
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, pendingPVC, scheme))

		cli := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws).
			WithObjects(primarySC, ws, pendingPVC).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    cli,
			APIReader: cli,
			Scheme:    scheme,
			Clock:     clk,
			Config:    newVolumeSnapshotTestStore(t, 15*time.Minute),
		}

		res, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter, "the ProvisioningFailed Event watch starts the fallback pass instead of a poll")
	})
}

func TestSuspendedPhase(t *testing.T) {
	t.Parallel()

	newPhase := func(t *testing.T) *SuspendedPhase {
		t.Helper()

		archiver, mounter, _ := newPhaseTestCollaborators(t)
		phase, err := NewSuspendedPhase()(NewSuspendedPhaseParams{Archiver: archiver, HotMounter: mounter})
		require.NoError(t, err)

		return phase
	}

	t.Run("needs an archiver and a hot mounter", func(t *testing.T) {
		t.Parallel()

		archiver, mounter, _ := newPhaseTestCollaborators(t)

		_, err := NewSuspendedPhase()(NewSuspendedPhaseParams{HotMounter: mounter})
		require.ErrorContains(t, err, "needs Archiver")

		_, err = NewSuspendedPhase()(NewSuspendedPhaseParams{Archiver: archiver})
		require.ErrorContains(t, err, "needs HotMounter")
	})

	t.Run("reports a running Workspace and leaves it alone", func(t *testing.T) {
		t.Parallel()

		phase := newPhase(t)
		state := newPhaseTestState(t, newPhaseTestWorkspace())

		observed, err := phase.Observe(state)
		require.NoError(t, err)
		assert.True(t, observed.IsHealthy())
		assert.Equal(t, reasonRunning, observed.Reason())

		observed, err = phase.Act(state)
		require.NoError(t, err)
		assert.True(t, observed.IsZero())
	})

	t.Run("reports a suspending Workspace as stopping", func(t *testing.T) {
		t.Parallel()

		ws := newPhaseTestWorkspace()
		ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended

		observed, err := newPhase(t).Observe(newPhaseTestState(t, ws))
		require.NoError(t, err)
		assert.False(t, observed.IsHealthy())
		assert.Equal(t, workspaceobj.ReasonStopping, observed.Reason())
	})
}
