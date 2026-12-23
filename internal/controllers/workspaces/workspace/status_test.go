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

// TestApplyWorkspaceStatus pins how applyWorkspaceStatus maps one pass result
// (reason, Ready status, runtime Pod name override, and whether the pass
// resolved a plan) onto Workspace status. Every case starts from the same
// published status: runtime Pod "previous-pod" (or none), an allocation, a
// Degraded=True condition, and a StorageReady=Unknown condition.
func TestApplyWorkspaceStatus(t *testing.T) {
	t.Parallel()

	const (
		previousPod             = "previous-pod"
		previousDegradedReason  = "PreviousFailure"
		previousStorageReason   = "PreviousStorage"
		resolvedStorageReason   = workspacesv1alpha1.ReasonVolumeClaimBound
		currentOutdatedReason   = "Current"
		environmentAdvanced     = "EnvironmentAdvanced"
		reasonStorageRequired   = "StorageRequired"
		reasonPermanentRejected = "VolumeClaimConflict"
	)

	type condition struct {
		status metav1.ConditionStatus
		reason string
	}

	cases := []struct {
		name           string
		reason         string
		readyStatus    metav1.ConditionStatus
		runtimePodName *string
		resolved       bool
		initialPodName string
		// resolved plan modifiers, used only when resolved is true.
		outdated              bool
		managerConfigOutdated bool
		desiredImage          string

		wantPodName          string
		wantAllocatedCleared bool
		wantDegraded         condition
		wantStorageReason    string
		// wantOutdatedReason is empty when Outdated must stay absent.
		wantOutdatedReason string
	}{
		{
			name:                 "ready keeps a recorded runtime Pod name",
			reason:               workspaceobj.ReasonWorkspaceReady,
			readyStatus:          metav1.ConditionTrue,
			resolved:             true,
			initialPodName:       previousPod,
			wantPodName:          previousPod,
			wantAllocatedCleared: false,
			wantDegraded:         condition{status: metav1.ConditionFalse, reason: workspaceobj.ReasonWorkspaceReady},
			wantStorageReason:    resolvedStorageReason,
			wantOutdatedReason:   currentOutdatedReason,
		},
		{
			name:                 "ready stamps the Workspace name when no runtime Pod is recorded",
			reason:               workspaceobj.ReasonWorkspaceReady,
			readyStatus:          metav1.ConditionTrue,
			resolved:             true,
			wantPodName:          testWorkspaceName,
			wantAllocatedCleared: false,
			wantDegraded:         condition{status: metav1.ConditionFalse, reason: workspaceobj.ReasonWorkspaceReady},
			wantStorageReason:    resolvedStorageReason,
			wantOutdatedReason:   currentOutdatedReason,
		},
		{
			name:                 "starting stamps the Workspace name and keeps Degraded",
			reason:               workspaceobj.ReasonStarting,
			readyStatus:          metav1.ConditionFalse,
			resolved:             true,
			wantPodName:          testWorkspaceName,
			wantAllocatedCleared: false,
			wantDegraded:         condition{status: metav1.ConditionTrue, reason: previousDegradedReason},
			wantStorageReason:    resolvedStorageReason,
			wantOutdatedReason:   currentOutdatedReason,
		},
		{
			name:                 "not ready stamps the Workspace name",
			reason:               workspaceobj.ReasonNotReady,
			readyStatus:          metav1.ConditionFalse,
			resolved:             true,
			wantPodName:          testWorkspaceName,
			wantAllocatedCleared: false,
			wantDegraded:         condition{status: metav1.ConditionTrue, reason: previousDegradedReason},
			wantStorageReason:    resolvedStorageReason,
			wantOutdatedReason:   currentOutdatedReason,
		},
		{
			name:                 "unschedulable stamps the Workspace name",
			reason:               workspacesv1alpha1.WorkspaceReasonUnschedulable,
			readyStatus:          metav1.ConditionFalse,
			resolved:             true,
			wantPodName:          testWorkspaceName,
			wantAllocatedCleared: false,
			wantDegraded:         condition{status: metav1.ConditionTrue, reason: previousDegradedReason},
			wantStorageReason:    resolvedStorageReason,
			wantOutdatedReason:   currentOutdatedReason,
		},
		{
			name:                 "an explicit runtime Pod name replaces the recorded one",
			reason:               workspaceobj.ReasonStarting,
			readyStatus:          metav1.ConditionFalse,
			runtimePodName:       new("created-pod"),
			resolved:             true,
			initialPodName:       previousPod,
			wantPodName:          "created-pod",
			wantAllocatedCleared: false,
			wantDegraded:         condition{status: metav1.ConditionTrue, reason: previousDegradedReason},
			wantStorageReason:    resolvedStorageReason,
			wantOutdatedReason:   currentOutdatedReason,
		},
		{
			name:                 "an explicit empty runtime Pod name clears the Pod and the allocation",
			reason:               workspacesv1alpha1.WorkspaceReasonAdmissionRejected,
			readyStatus:          metav1.ConditionFalse,
			runtimePodName:       new(""),
			resolved:             true,
			initialPodName:       previousPod,
			wantPodName:          "",
			wantAllocatedCleared: true,
			wantDegraded:         condition{status: metav1.ConditionTrue, reason: previousDegradedReason},
			wantStorageReason:    resolvedStorageReason,
			wantOutdatedReason:   currentOutdatedReason,
		},
		{
			name:                 "suspended clears the Pod and the allocation and resets Degraded",
			reason:               workspaceobj.ReasonSuspended,
			readyStatus:          metav1.ConditionFalse,
			resolved:             true,
			initialPodName:       previousPod,
			wantPodName:          "",
			wantAllocatedCleared: true,
			wantDegraded:         condition{status: metav1.ConditionFalse, reason: workspaceobj.ReasonSuspended},
			wantStorageReason:    resolvedStorageReason,
			wantOutdatedReason:   currentOutdatedReason,
		},
		{
			name:                 "runtime missing clears the Pod and the allocation",
			reason:               workspacesv1alpha1.WorkspaceReasonRuntimeMissing,
			readyStatus:          metav1.ConditionFalse,
			resolved:             true,
			initialPodName:       previousPod,
			wantPodName:          "",
			wantAllocatedCleared: true,
			wantDegraded:         condition{status: metav1.ConditionTrue, reason: previousDegradedReason},
			wantStorageReason:    resolvedStorageReason,
			wantOutdatedReason:   currentOutdatedReason,
		},
		{
			name:                 "replacing keeps the Pod name and clears the allocation",
			reason:               workspaceobj.ReasonReplacing,
			readyStatus:          metav1.ConditionFalse,
			resolved:             true,
			initialPodName:       previousPod,
			wantPodName:          previousPod,
			wantAllocatedCleared: true,
			wantDegraded:         condition{status: metav1.ConditionTrue, reason: previousDegradedReason},
			wantStorageReason:    resolvedStorageReason,
			wantOutdatedReason:   currentOutdatedReason,
		},
		{
			name:                 "stopping keeps the Pod name and the allocation",
			reason:               workspaceobj.ReasonStopping,
			readyStatus:          metav1.ConditionFalse,
			resolved:             true,
			initialPodName:       previousPod,
			wantPodName:          previousPod,
			wantAllocatedCleared: false,
			wantDegraded:         condition{status: metav1.ConditionTrue, reason: previousDegradedReason},
			wantStorageReason:    resolvedStorageReason,
			wantOutdatedReason:   currentOutdatedReason,
		},
		{
			name:                 "a rejection without a runtime Pod does not stamp a Pod name",
			reason:               reasonStorageRequired,
			readyStatus:          metav1.ConditionFalse,
			resolved:             true,
			wantPodName:          "",
			wantAllocatedCleared: false,
			wantDegraded:         condition{status: metav1.ConditionTrue, reason: previousDegradedReason},
			wantStorageReason:    resolvedStorageReason,
			wantOutdatedReason:   currentOutdatedReason,
		},
		{
			name:                  "an advanced Environment marks the Workspace Outdated",
			reason:                workspaceobj.ReasonWorkspaceReady,
			readyStatus:           metav1.ConditionTrue,
			resolved:              true,
			initialPodName:        previousPod,
			outdated:              true,
			managerConfigOutdated: true,
			desiredImage:          "registry.example.com/rc/runner:next",
			wantPodName:           previousPod,
			wantAllocatedCleared:  false,
			wantDegraded:          condition{status: metav1.ConditionFalse, reason: workspaceobj.ReasonWorkspaceReady},
			wantStorageReason:     resolvedStorageReason,
			wantOutdatedReason:    environmentAdvanced,
		},
		{
			name:                  "a pending image change marks the Workspace Outdated before manager config",
			reason:                workspaceobj.ReasonWorkspaceReady,
			readyStatus:           metav1.ConditionTrue,
			resolved:              true,
			initialPodName:        previousPod,
			managerConfigOutdated: true,
			desiredImage:          "registry.example.com/rc/runner:next",
			wantPodName:           previousPod,
			wantAllocatedCleared:  false,
			wantDegraded:          condition{status: metav1.ConditionFalse, reason: workspaceobj.ReasonWorkspaceReady},
			wantStorageReason:     resolvedStorageReason,
			wantOutdatedReason:    workspacesv1alpha1.WorkspaceReasonImageChangePending,
		},
		{
			name:                  "changed manager config marks the Workspace Outdated",
			reason:                workspaceobj.ReasonWorkspaceReady,
			readyStatus:           metav1.ConditionTrue,
			resolved:              true,
			initialPodName:        previousPod,
			managerConfigOutdated: true,
			wantPodName:           previousPod,
			wantAllocatedCleared:  false,
			wantDegraded:          condition{status: metav1.ConditionFalse, reason: workspaceobj.ReasonWorkspaceReady},
			wantStorageReason:     resolvedStorageReason,
			wantOutdatedReason:    workspaceobj.ReasonManagerConfigChanged,
		},
		{
			name:                 "ready without a plan resets Degraded but leaves every other field",
			reason:               workspaceobj.ReasonWorkspaceReady,
			readyStatus:          metav1.ConditionTrue,
			resolved:             false,
			wantPodName:          "",
			wantAllocatedCleared: false,
			wantDegraded:         condition{status: metav1.ConditionFalse, reason: workspaceobj.ReasonWorkspaceReady},
			wantStorageReason:    previousStorageReason,
		},
		{
			name:                 "suspended without a plan keeps the Pod name and the allocation",
			reason:               workspaceobj.ReasonSuspended,
			readyStatus:          metav1.ConditionFalse,
			resolved:             false,
			initialPodName:       previousPod,
			wantPodName:          previousPod,
			wantAllocatedCleared: false,
			wantDegraded:         condition{status: metav1.ConditionFalse, reason: workspaceobj.ReasonSuspended},
			wantStorageReason:    previousStorageReason,
		},
		{
			name:                 "an explicit empty runtime Pod name without a plan is ignored",
			reason:               reasonPermanentRejected,
			readyStatus:          metav1.ConditionFalse,
			runtimePodName:       new(""),
			resolved:             false,
			initialPodName:       previousPod,
			wantPodName:          previousPod,
			wantAllocatedCleared: false,
			wantDegraded:         condition{status: metav1.ConditionTrue, reason: previousDegradedReason},
			wantStorageReason:    previousStorageReason,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			allocation := &corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU: resource.MustParse("1"),
				},
			}
			ws := &workspacesv1alpha1.Workspace{
				Name:       testWorkspaceName,
				Namespace:  testNamespace,
				Generation: 4,
				Status: workspacesv1alpha1.WorkspaceStatus{
					RuntimePodName:     testCase.initialPodName,
					RuntimeImage:       testRuntimeImage,
					AllocatedResources: allocation.DeepCopy(),
					Conditions: []metav1.Condition{
						{
							Type:   workspacesv1alpha1.WorkspaceConditionDegraded,
							Status: metav1.ConditionTrue,
							Reason: previousDegradedReason,
						},
						{
							Type:   workspacesv1alpha1.ConditionStorageReady,
							Status: metav1.ConditionUnknown,
							Reason: previousStorageReason,
						},
					},
				},
			}

			var resolved *workspaceobj.ResolvedWorkspace
			if testCase.resolved {
				resolved = &workspaceobj.ResolvedWorkspace{
					Image:                 testRuntimeImage,
					DesiredImage:          testCase.desiredImage,
					Outdated:              testCase.outdated,
					ManagerConfigOutdated: testCase.managerConfigOutdated,
					StorageReady:          workspaceobj.StorageReadyCondition(metav1.ConditionTrue, resolvedStorageReason, "Workspace home PVC is bound"),
				}
			}

			applyWorkspaceStatus(ws, ws.Generation, resolved, testCase.readyStatus, testCase.reason, "message", testCase.runtimePodName)

			assert.Equal(t, testCase.wantPodName, ws.Status.RuntimePodName, "RuntimePodName")
			if testCase.wantAllocatedCleared {
				assert.Nil(t, ws.Status.AllocatedResources, "AllocatedResources must be cleared")
			} else {
				assert.Equal(t, allocation, ws.Status.AllocatedResources, "AllocatedResources must be kept")
			}

			ready := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			require.NotNil(t, ready)
			assert.Equal(t, testCase.readyStatus, ready.Status, "Ready status")
			assert.Equal(t, testCase.reason, ready.Reason, "Ready reason")

			degraded := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDegraded)
			require.NotNil(t, degraded)
			assert.Equal(t, testCase.wantDegraded, condition{status: degraded.Status, reason: degraded.Reason}, "Degraded")

			storage := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.ConditionStorageReady)
			require.NotNil(t, storage)
			assert.Equal(t, testCase.wantStorageReason, storage.Reason, "StorageReady reason")

			outdated := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionOutdated)
			if testCase.wantOutdatedReason == "" {
				assert.Nil(t, outdated, "Outdated must stay absent without a plan")
			} else {
				require.NotNil(t, outdated)
				assert.Equal(t, testCase.wantOutdatedReason, outdated.Reason, "Outdated reason")
			}
		})
	}
}

// TestHandleHomeLoadError pins how a Home PVC load conflict is published.
func TestHandleHomeLoadError(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// reconcileWorkspace calls handleHomeLoadError before it assigns
	// pass.resolved = ws.Plan. When the failed VolumeSnapshot Home PVC is still
	// terminating during a fallback retry, handleHomeLoadError writes
	// StorageReady=False/VolumeSnapshotFallback onto ws.Plan and returns a
	// RetryableRejection. The OnConditionError hook then calls
	// applyWorkspaceStatus with the nil pass.resolved, so the StorageReady write
	// is never published: Ready shows the "Waiting ... to finish terminating"
	// message, and StorageReady keeps the message of the previous pass.
	//
	// This test pins that bug as today's behavior. A fix publishes the
	// "Waiting" message on StorageReady too, and this test must change with it.
	t.Run("pins bug: drops the VolumeSnapshotFallback StorageReady write while the failed Home PVC terminates", func(t *testing.T) {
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
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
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

		// Pass 2 loads the Terminating Home PVC and reaches handleHomeLoadError.
		res, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, workspaceobj.DefaultDependencyRequeue, res.RequeueAfter)

		afterSecond := new(workspacesv1alpha1.Workspace)
		require.NoError(t, cli.Get(ctx, req.NamespacedName, afterSecond))

		ready := meta.FindStatusCondition(afterSecond.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, "VolumeSnapshotFallback", ready.Reason)
		assert.Equal(t, "Waiting for failed VolumeSnapshot home PVC to finish terminating before fallback retry", ready.Message)

		storage := meta.FindStatusCondition(afterSecond.Status.Conditions, workspacesv1alpha1.ConditionStorageReady)
		require.NotNil(t, storage)
		assert.Equal(t, firstStorage.Message, storage.Message, "today the StorageReady write of handleHomeLoadError is never published")
	})
}
