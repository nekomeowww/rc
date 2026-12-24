package workspacectrl

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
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
	"github.com/nekomeowww/rc/internal/storagearchive"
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
		assert.Equal(t, storagearchive.Ext4BlockSnapshotPrefix+"latest", updated.Status.StorageArchive.SnapshotID)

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
