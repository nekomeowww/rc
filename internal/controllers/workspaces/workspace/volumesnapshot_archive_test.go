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
	testVolSnapClass         = "ebs-csi-snapclass"
	testVolSnapPRVIClass     = "gp3-wffc-prvi"
	testVolSnapFallbackClass = "gp3-wffc"
	testVolSnapProvisioner   = "ebs.csi.aws.com"
	testVolSnapNamespace     = "snap-tenant"
	testVolSnapImage         = "runner:snap-v1"
	testVolSnapNode          = "snap-node-a"
)

func newVolumeSnapshotTestStore(t *testing.T, afterSuspended time.Duration) *managerconfig.Store {
	t.Helper()

	cfg := managerconfig.DefaultConfig()
	cfg.StorageArchive.Format = managerconfig.ArchiveFormatVolumeSnapshot
	cfg.StorageArchive.AfterSuspended = &metav1.Duration{Duration: afterSuspended}
	cfg.StorageArchive.VolumeSnapshot = &managerconfig.VolumeSnapshotConfig{
		SnapshotClassName:        testVolSnapClass,
		KeepLatest:               ptr.To(2),
		RestoreStorageClassName:  testVolSnapPRVIClass,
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
			Name:              testVolSnapPRVIClass,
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
				StorageClassName: ptr.To(testVolSnapPRVIClass),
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
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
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

		err = cli.Get(ctx, client.ObjectKey{Namespace: ws.Namespace, Name: ws.Name}, new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "runtime Pod must be deleted without waiting for a hold Pod")

		err = cli.Get(ctx, client.ObjectKey{Namespace: ws.Namespace, Name: storagearchive.HoldPodName(ws)}, new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "VolumeSnapshot archive must never create a hold Pod")

		// Pass 2: Within 15m grace window -> WarmSuspended, still 0 hold Pods, 0 VolumeSnapshots.
		res, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, 15*time.Minute, res.RequeueAfter)

		current := new(workspacesv1alpha1.Workspace)
		require.NoError(t, cli.Get(ctx, req.NamespacedName, current))
		require.NotNil(t, current.Status.StorageArchive)
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended, current.Status.StorageArchive.State)

		err = cli.Get(ctx, client.ObjectKey{Namespace: ws.Namespace, Name: storagearchive.HoldPodName(ws)}, new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "WarmSuspended must keep 0 hold Pods for VolumeSnapshot")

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

		// Pass 4: Mark VolumeSnapshot readyToUse=true -> transitions to Archived and deletes Home PVC.
		require.NoError(t, unstructured.SetNestedField(snap.Object, true, "status", "readyToUse"))
		require.NoError(t, cli.Update(ctx, &snap))

		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		require.NoError(t, cli.Get(ctx, req.NamespacedName, current))
		require.NotNil(t, current.Status.StorageArchive)
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchived, current.Status.StorageArchive.State)
		assert.Equal(t, storagearchive.VolumeSnapshotPrefix+snap.GetName(), current.Status.StorageArchive.SnapshotID)

		err = cli.Get(ctx, client.ObjectKeyFromObject(homePVC), new(corev1.PersistentVolumeClaim))
		assert.True(t, apierrors.IsNotFound(err), "Home PVC must be deleted once VolumeSnapshot is ready")

		// Pass 5: Wake Workspace -> provisions Home PVC with DataSource=VolumeSnapshot, NO restore Job or initContainer.
		current.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
		require.NoError(t, cli.Update(ctx, current))

		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		restoredPVC := new(corev1.PersistentVolumeClaim)
		require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(homePVC), restoredPVC))
		require.NotNil(t, restoredPVC.Spec.DataSource)
		assert.Equal(t, "snapshot.storage.k8s.io", ptr.Deref(restoredPVC.Spec.DataSource.APIGroup, ""))
		assert.Equal(t, "VolumeSnapshot", restoredPVC.Spec.DataSource.Kind)
		assert.Equal(t, snap.GetName(), restoredPVC.Spec.DataSource.Name)
		assert.Equal(t, testVolSnapPRVIClass, ptr.Deref(restoredPVC.Spec.StorageClassName, ""))

		restoredPVC.Status.Phase = corev1.ClaimPending
		require.NoError(t, cli.Status().Update(ctx, restoredPVC))

		// Pass 6: WaitForFirstConsumer creates runtime Pod directly with zero restore initContainer/Job/creds Secret.
		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		wokenPod := new(corev1.Pod)
		require.NoError(t, cli.Get(ctx, client.ObjectKey{Namespace: ws.Namespace, Name: ws.Name}, wokenPod))
		assert.False(t, storagearchive.PodHasRestoreInitContainer(wokenPod), "VolumeSnapshot wake must not inject Kopia restore-home initContainer")

		err = cli.Get(ctx, client.ObjectKey{Namespace: ws.Namespace, Name: storagearchive.RestoreJobName(ws)}, new(batchv1.Job))
		assert.True(t, apierrors.IsNotFound(err), "VolumeSnapshot wake must not create a restore Job")

		err = cli.Get(ctx, client.ObjectKey{Namespace: ws.Namespace, Name: storagearchive.CredsSecretName(ws)}, new(corev1.Secret))
		assert.True(t, apierrors.IsNotFound(err), "VolumeSnapshot wake must not mint S3 STS credentials")
	})

	t.Run("honors 0s afterSuspended in ManagerConfig to snapshot immediately", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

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
				SuspendedAt:         ptr.To(metav1.NewTime(now)),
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
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    cli,
			APIReader: cli,
			Scheme:    scheme,
			Clock:     clk,
			Config:    newVolumeSnapshotTestStore(t, 0),
		}

		_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
		require.NoError(t, err)

		current := new(workspacesv1alpha1.Workspace)
		require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(ws), current))
		require.NotNil(t, current.Status.StorageArchive)
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving, current.Status.StorageArchive.State, "0s afterSuspended must skip WarmSuspended and immediately create VolumeSnapshot")
	})

	t.Run("falls back to fallbackStorageClassName when PRVI VolumeSnapshot restore fails provisioning", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

		wffc := storagev1.VolumeBindingWaitForFirstConsumer
		prviSC := &storagev1.StorageClass{
			Name:              testVolSnapPRVIClass,
			Provisioner:       testVolSnapProvisioner,
			VolumeBindingMode: &wffc,
		}
		plainSC := &storagev1.StorageClass{
			Name:              testVolSnapFallbackClass,
			Provisioner:       testVolSnapProvisioner,
			VolumeBindingMode: &wffc,
		}

		ws := &workspacesv1alpha1.Workspace{
			Name:       "ws-prvi",
			Namespace:  testVolSnapNamespace,
			UID:        types.UID("ws-prvi-uid"),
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
				HomeVolumeClaimName: "workspace-ws-prvi-home",
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State:      workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
					SnapshotID: storagearchive.VolumeSnapshotPrefix + "ws-prvi-snap-1",
				},
			},
		}

		apiGroup := "snapshot.storage.k8s.io"
		failedPVC := &corev1.PersistentVolumeClaim{
			Name:      "workspace-ws-prvi-home",
			Namespace: testVolSnapNamespace,
			UID:       types.UID("failed-prvi-pvc-uid"),
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: ptr.To(testVolSnapPRVIClass),
				DataSource: &corev1.TypedLocalObjectReference{
					APIGroup: &apiGroup,
					Kind:     "VolumeSnapshot",
					Name:     "ws-prvi-snap-1",
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, failedPVC, scheme))

		failEvent := &corev1.Event{
			Name:      "pvc-prvi-fail",
			Namespace: testVolSnapNamespace,
			InvolvedObject: corev1.ObjectReference{
				Kind:      "PersistentVolumeClaim",
				Namespace: testVolSnapNamespace,
				Name:      failedPVC.Name,
				UID:       failedPVC.UID,
			},
			Type:          corev1.EventTypeWarning,
			Reason:        "ProvisioningFailed",
			Message:       "VolumeInitializationRate quota exceeded",
			LastTimestamp: metav1.NewTime(now),
		}

		cli := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws).
			WithObjects(prviSC, plainSC, ws, failedPVC, failEvent).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    cli,
			APIReader: cli,
			Scheme:    scheme,
			Clock:     clk,
			Config:    newVolumeSnapshotTestStore(t, 15*time.Minute),
		}
		req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)}

		// Pass 1: Detects ProvisioningFailed on PRVI PVC -> deletes failed PVC and records fallback.
		_, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		err = cli.Get(ctx, client.ObjectKeyFromObject(failedPVC), new(corev1.PersistentVolumeClaim))
		assert.True(t, apierrors.IsNotFound(err), "failed PRVI PVC must be deleted for fallback retry")

		// Pass 2: Recreates PVC with fallback StorageClass gp3-wffc and same VolumeSnapshot DataSource.
		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		retriedPVC := new(corev1.PersistentVolumeClaim)
		require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(failedPVC), retriedPVC))
		assert.Equal(t, testVolSnapFallbackClass, ptr.Deref(retriedPVC.Spec.StorageClassName, ""), "fallback retry must use fallbackStorageClassName")
		require.NotNil(t, retriedPVC.Spec.DataSource)
		assert.Equal(t, "ws-prvi-snap-1", retriedPVC.Spec.DataSource.Name)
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
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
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
}
