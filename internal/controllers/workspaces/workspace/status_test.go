package workspacectrl

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	testingclock "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/volumesnapshots"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/storagearchive"
)

// TestStorageReadyHomeConflict covers how a Home PVC that the Workspace
// cannot use yet is published.
func TestStorageReadyHomeConflict(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// The old reconcileWorkspace called handleHomeLoadError before it assigned
	// pass.resolved = ws.Plan. While the failed VolumeSnapshot Home PVC was
	// still terminating during a fallback retry, handleHomeLoadError wrote
	// StorageReady=False/VolumeSnapshotFallback onto ws.Plan and returned a
	// RetryableRejection. The OnConditionError hook then published status with
	// the nil pass.resolved, so the StorageReady write was dropped: Ready showed
	// the "Waiting ... to finish terminating" message while StorageReady kept
	// the message of the previous pass, and the pass polled every 2 seconds.
	//
	// StorageReady is now an observed condition: its Blocked hook reports the
	// conflict without a plan, Ready copies it, and the Owns watch on the PVC
	// wakes the Workspace when the PVC is gone instead of a poll.
	t.Run("publishes the VolumeSnapshotFallback wait while the failed Home PVC terminates", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

		wffc := storagev1.VolumeBindingWaitForFirstConsumer
		primarySC := &storagev1.StorageClass{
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
			Name:       "ws-fallback-terminating",
			Namespace:  testVolSnapNamespace,
			UID:        types.UID("ws-fallback-terminating-uid"),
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
				HomeVolumeClaimName: "workspace-ws-fallback-terminating-home",
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State:            workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
					SnapshotID:       storagearchive.VolumeSnapshotPrefix + "ws-fallback-snap-1",
					SourceVolumeMode: corev1.PersistentVolumeFilesystem,
				},
			},
		}

		apiGroup := volumesnapshots.GVK.Group
		failedPVC := &corev1.PersistentVolumeClaim{
			Name:      "workspace-ws-fallback-terminating-home",
			Namespace: testVolSnapNamespace,
			UID:       types.UID("failed-primary-pvc-uid"),
			// A test finalizer keeps the deleted PVC Terminating like pvc-protection.
			Finalizers: []string{"example.com/hold-home"},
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
				Kind:      workspaceobj.PersistentVolumeClaimKind,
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
			WithObjects(primarySC, fallbackSC, ws, failedPVC, failEvent).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    cli,
			APIReader: cli,
			Scheme:    scheme,
			Clock:     testingclock.NewFakeClock(now),
			Config:    newVolumeSnapshotTestStore(t, 15*time.Minute),
		}
		req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)}

		// Pass 1 records the fallback, deletes the failed PVC, and publishes
		// StorageReady from a pass that has a resolved plan.
		_, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		terminating := new(corev1.PersistentVolumeClaim)
		require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(failedPVC), terminating))
		require.False(t, terminating.DeletionTimestamp.IsZero(), "the failed PVC must stay Terminating")

		afterFirst := new(workspacesv1alpha1.Workspace)
		require.NoError(t, cli.Get(ctx, req.NamespacedName, afterFirst))
		firstStorage := meta.FindStatusCondition(afterFirst.Status.Conditions, workspacesv1alpha1.ConditionStorageReady)
		require.NotNil(t, firstStorage)
		assert.Equal(t, "VolumeSnapshotFallback", firstStorage.Reason)
		assert.Equal(t, "Retrying VolumeSnapshot restore with fallback StorageClass "+testVolSnapFallbackClass, firstStorage.Message)

		// Pass 2 observes the Terminating Home PVC as a conflict.
		res, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter, "the Owns watch on the PVC wakes the Workspace")

		afterSecond := new(workspacesv1alpha1.Workspace)
		require.NoError(t, cli.Get(ctx, req.NamespacedName, afterSecond))

		ready := meta.FindStatusCondition(afterSecond.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, "VolumeSnapshotFallback", ready.Reason)
		assert.Equal(t, "Waiting for failed VolumeSnapshot home PVC to finish terminating before fallback retry", ready.Message)

		storage := meta.FindStatusCondition(afterSecond.Status.Conditions, workspacesv1alpha1.ConditionStorageReady)
		require.NotNil(t, storage)
		assert.Equal(t, metav1.ConditionFalse, storage.Status)
		assert.Equal(t, "VolumeSnapshotFallback", storage.Reason)
		assert.Equal(t, ready.Message, storage.Message, "StorageReady publishes the same wait as Ready")
	})
}
