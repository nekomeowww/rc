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

package workspacectrl

import (
	"context"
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
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	testingclock "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/volumesnapshots"
	"github.com/nekomeowww/rc/internal/storagearchive"
)

const (
	testSnapshotProvisionFailure = "ProvisioningFailed"
	testVolSnapClass             = "csi-snapclass"
	testVolSnapRestoreClass      = "fast-ssd"
	testVolSnapFallbackClass     = "standard-ssd"
	testVolSnapProvisioner       = "csi.example.com"
	testVolSnapNamespace         = "snap-tenant"
	testVolSnapImage             = "runner:snap-v1"
	testVolSnapNode              = "snap-node-a"
)

func newVolumeSnapshotTestStore(t *testing.T, afterSuspended time.Duration) *managerconfig.Store {
	t.Helper()

	cfg := managerconfig.DefaultConfig()
	cfg.StorageArchive.Format = managerconfig.ArchiveFormatVolumeSnapshot
	cfg.StorageArchive.AfterSuspended = &metav1.Duration{Duration: afterSuspended}
	cfg.StorageArchive.VolumeSnapshot = &managerconfig.VolumeSnapshotConfig{
		SnapshotClassName:        testVolSnapClass,
		KeepLatest:               ptr.To(2),
		RestoreStorageClassName:  testVolSnapRestoreClass,
		FallbackStorageClassName: testVolSnapFallbackClass,
	}

	store, err := managerconfig.NewStore(cfg, nil, "1")
	require.NoError(t, err)

	return store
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
		assert.Equal(t, storagearchive.VolumeSnapshotPrefix+snap.GetName(), current.Status.StorageArchive.SnapshotID)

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
		assert.False(t, storagearchive.PodHasRestoreInitContainer(wokenPod), "VolumeSnapshot wake must not inject Kopia restore-home initContainer")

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
		assert.Equal(t, storagearchive.VolumeSnapshotPrefix+snap.GetName(), current.Status.StorageArchive.SnapshotID)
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
					SnapshotID: storagearchive.VolumeSnapshotPrefix + "ws-bound-restoring-snap-prev",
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
					SnapshotID:       storagearchive.VolumeSnapshotPrefix + "ws-fallback-snap-1",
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
			StorageArchive:       storagearchive.Config{RepoPasswordSecret: testArchiveHMACSecret},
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
		assert.True(t, storagearchive.PodHasRestoreInitContainer(pod), "legacy S3 snapshot must still restore via Kopia")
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
					SnapshotID: storagearchive.VolumeSnapshotPrefix + "ws-lost-pvc-old",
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
					SnapshotID: storagearchive.VolumeSnapshotPrefix + "ws-del-snap-1",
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
					SnapshotID:       storagearchive.VolumeSnapshotPrefix + "ws-imm-snap-1",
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
