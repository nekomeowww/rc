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
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	testingclock "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/storagearchive"
)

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
			StorageArchive: storagearchive.Config{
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
				require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.HoldPodName(ws)}, hold))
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
			StorageArchive: storagearchive.Config{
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
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.HoldPodName(ws)}, holdPod))
		assert.True(t, storagearchive.IsNodePinnedHoldPod(holdPod, homePVC.Name))
		assert.Equal(t, auditTestNodeName, holdPod.Annotations[storagearchive.HoldNodeAnnotation])
		assert.Equal(t, "true", holdPod.Annotations[storagearchive.KarpenterDoNotDisruptKey])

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
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.PushJobName(ws)}, job))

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

		holdPod := storagearchive.BuildHoldPod(
			ws,
			homePVC.Name,
			false,
			storagearchive.Config{},
			rcplatform.Placement{},
			storagearchive.WithHoldNodeName(auditTestNodeName),
		)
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
					StorageArchive: storagearchive.Config{
						RepoPasswordSecret: testArchiveHMACSecret,
					},
					StorageArchiveClient: &fakeStorageArchiveClient{},
				}

				key := client.ObjectKeyFromObject(ws)

				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)

				holdPod := new(corev1.Pod)
				require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.HoldPodName(ws)}, holdPod))

				tc.mutate(t, ctx, kubeClient, clk, holdPod)

				_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)

				err = kubeClient.Get(ctx, client.ObjectKeyFromObject(runtimePod), new(corev1.Pod))
				assert.True(t, apierrors.IsNotFound(err), "runtime Pod must be deleted when hold Pod cannot schedule")
			})
		}
	})
}
