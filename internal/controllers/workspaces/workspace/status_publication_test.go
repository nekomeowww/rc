package workspacectrl

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	environmentctrl "github.com/nekomeowww/rc/internal/controllers/workspaces/environment"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// countStatusWrites wraps base and counts status subresource writes.
func countStatusWrites(base client.WithWatch, writes *int) client.WithWatch {
	return interceptor.NewClient(base, interceptor.Funcs{
		SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
			*writes++
			return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
		},
		SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			*writes++
			return c.SubResource(sub).Update(ctx, obj, opts...)
		},
	})
}

func TestWorkspaceStatus(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// A Pod watch could requeue a Workspace before the informer observed the
	// previous Ready patch. Using that cached resourceVersion made the next
	// status patch conflict with the controller's own successful write.
	// Fetch the Workspace live so the second pass sees Ready already published.
	t.Run("handles a Pod event before the Workspace cache catches up", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		stale := fixture.workspace.DeepCopy()
		fixture.setPodReady(t, "ready-runtime")
		fixture.reconcile(t)
		require.NotEqual(t, stale.ResourceVersion, fixture.workspace.ResourceVersion)
		require.True(t, meta.IsStatusConditionTrue(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady))

		fixture.reconciler.Client = interceptor.NewClient(fixture.client, interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if ws, ok := obj.(*workspacesv1alpha1.Workspace); ok && key == client.ObjectKeyFromObject(stale) {
					stale.DeepCopyInto(ws)

					return nil
				}

				return c.Get(ctx, key, obj, opts...)
			},
		})
		version := fixture.workspace.ResourceVersion
		fixture.reconcile(t)
		assert.Equal(t, version, fixture.workspace.ResourceVersion, "Ready must remain unchanged")
	})

	t.Run("reports StorageReady as bound, lost, or conflicting", func(t *testing.T) {
		t.Parallel()
		fixture := newRuntimeRecoveryFixture(t)
		storage := meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionStorageReady)
		require.NotNil(t, storage)
		assert.Equal(t, metav1.ConditionTrue, storage.Status)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimBound, storage.Reason)

		home := new(corev1.PersistentVolumeClaim)
		homeKey := client.ObjectKey{Namespace: fixture.workspace.Namespace, Name: fixture.workspace.Status.HomeVolumeClaimName}
		require.NoError(t, fixture.client.Get(fixture.ctx, homeKey, home))
		home.OwnerReferences[0].UID = "previous-workspace"
		require.NoError(t, fixture.client.Update(fixture.ctx, home))
		fixture.reconcile(t)
		storage = meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionStorageReady)
		assert.Equal(t, metav1.ConditionFalse, storage.Status)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimConflict, storage.Reason)

		require.NoError(t, fixture.client.Delete(fixture.ctx, home))
		fixture.reconcile(t)
		storage = meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionStorageReady)
		assert.Equal(t, metav1.ConditionFalse, storage.Status)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimLost, storage.Reason)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimLost, meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady).Reason)
		assert.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, homeKey, new(corev1.PersistentVolumeClaim))), "never recreate a lost home")
	})

	t.Run("reports a missing runtime before replacement", func(t *testing.T) {
		t.Parallel()
		fixture := newRuntimeRecoveryFixture(t)
		fixture.setPodReady(t, "ready-runtime")
		fixture.reconcile(t)
		require.True(t, meta.IsStatusConditionTrue(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady))
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))
		fixture.reconcile(t)
		ready := meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonRuntimeMissing, ready.Reason)
		assert.Contains(t, ready.Message, fixture.pod.Name)
		fixture.reconcile(t)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), new(corev1.Pod)), "replace the missing runtime")
		assert.Equal(t, workspaceobj.ReasonStarting, meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady).Reason)
	})

	t.Run("names the blockers of a blocked deletion", func(t *testing.T) {
		t.Parallel()

		const foreignFinalizer = "example.com/keep"

		fixture := newRuntimeRecoveryFixture(t)
		execution := &workspacesv1alpha1.WorkspaceExec{
			Name: "still-running", Namespace: fixture.workspace.Namespace,
			Spec:   workspacesv1alpha1.WorkspaceExecSpec{TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: fixture.workspace.Name}, Command: []string{testTrueValue}},
			Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning},
		}
		require.NoError(t, fixture.client.Create(fixture.ctx, execution))
		fixture.workspace.Finalizers = append(fixture.workspace.Finalizers, foreignFinalizer)
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.workspace))

		fixture.reconcile(t)
		blocked := meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDeletionBlocked)
		require.NotNil(t, blocked)
		assert.Equal(t, metav1.ConditionTrue, blocked.Status)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonWaitingForExecutions, blocked.Reason)
		assert.Contains(t, blocked.Message, execution.Name)

		writes := 0
		fixture.reconciler.Client = countStatusWrites(fixture.client, &writes)
		fixture.reconcile(t)
		assert.Zero(t, writes, "no patch while the blocker is unchanged")

		require.NoError(t, fixture.client.Delete(fixture.ctx, execution))
		fixture.reconcile(t)
		blocked = meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDeletionBlocked)
		require.NotNil(t, blocked)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonWaitingForPods, blocked.Reason)
		assert.Equal(t, 1, writes, "a changed blocker is one status patch")
		assert.Contains(t, blocked.Message, fixture.pod.Name)

		fixture.reconcile(t)
		assert.Nil(t, meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDeletionBlocked), "clear the blocker when the finalizer is done")
		assert.Equal(t, []string{foreignFinalizer}, fixture.workspace.Finalizers)
	})

	// This case changes the spec while
	// a reconcile runs, as `rcctl workspace mount` does, and expects the status
	// to describe the generation the reconcile read: a client waiting for the new
	// generation must not take a status computed from the old spec as its own.
	t.Run("observes the generation it reconciled", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
		ws := lifecycleWorkspace(now)
		ws.Generation = 7
		ws.Spec.Environments = []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: "missing"}}
		scheme := newTestScheme(t)
		base := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&workspacesv1alpha1.Workspace{}).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			WithObjects(ws).Build()
		reads := 0
		kubeClient := interceptor.NewClient(base, interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			err := c.Get(ctx, key, obj, opts...)
			if err != nil {
				return err
			}

			if read, ok := obj.(*workspacesv1alpha1.Workspace); ok {
				reads++
				if reads == 1 {
					// The reconcile reads the spec before the mount was added.
					read.Generation = 6
				}
			}

			return nil
		}})
		reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Config: newTestManagerConfigStore(t)}

		_, err := reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
		require.NoError(t, err)

		persisted := new(workspacesv1alpha1.Workspace)
		require.NoError(t, base.Get(context.Background(), client.ObjectKeyFromObject(ws), persisted))
		assert.Equal(t, int64(6), persisted.Status.ObservedGeneration, "the status describes the spec the reconcile read")
		ready := meta.FindStatusCondition(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, int64(6), ready.ObservedGeneration)
		assert.False(t, conditions.ReadyAtGeneration(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady, 7, persisted.Status.ObservedGeneration),
			"a client waiting for generation 7 keeps waiting")
	})
}

func TestEnvironmentStatus(t *testing.T) {
	t.Parallel()

	t.Run("reports StorageReady as bound or lost", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name: "storage-env", Namespace: testNamespace, UID: "storage-env-uid",
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{Image: testRuntimeImage, Storage: workspacesv1alpha1.PersistentStorageSpec{StorageClassName: testStorageClass, Size: resource.MustParse("1Gi")}},
		}
		kube := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(environment, &corev1.PersistentVolumeClaim{}).WithObjects(environment).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
		reconciler := &environmentctrl.WorkspaceEnvironmentReconciler{Client: kube, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		key := client.ObjectKeyFromObject(environment)
		reconcileEnvironment := func() *metav1.Condition {
			t.Helper()
			_, err := reconciler.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			require.NoError(t, kube.Get(t.Context(), key, environment))

			return meta.FindStatusCondition(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionStorageReady)
		}
		storage := reconcileEnvironment()
		assert.Equal(t, "Provisioning", storage.Reason)

		claim := new(corev1.PersistentVolumeClaim)
		claimKey := client.ObjectKey{Namespace: testNamespace, Name: environment.Status.CurrentVolumeClaimName}
		require.NoError(t, kube.Get(t.Context(), claimKey, claim))
		claim.Status.Phase = corev1.ClaimBound
		require.NoError(t, kube.Status().Update(t.Context(), claim))

		storage = reconcileEnvironment()
		assert.Equal(t, metav1.ConditionTrue, storage.Status)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimBound, storage.Reason)

		require.NoError(t, kube.Delete(t.Context(), claim))

		storage = reconcileEnvironment()
		assert.Equal(t, metav1.ConditionFalse, storage.Status)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimLost, storage.Reason)
		assert.True(t, apierrors.IsNotFound(kube.Get(t.Context(), claimKey, new(corev1.PersistentVolumeClaim))), "never recreate committed content")
	})
}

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

		applyWorkspaceStatus(
			fixture.workspace,
			fixture.workspace.Generation,
			&workspaceobj.ResolvedWorkspace{
				Image:         testRuntimeImage,
				HomeClaimName: fixture.workspace.Status.HomeVolumeClaimName,
			},
			metav1.ConditionFalse,
			workspaceobj.ReasonStarting,
			"Workspace runtime Pod is starting",
			nil,
		)

		assert.Equal(t, adoptedPodName, fixture.workspace.Status.RuntimePodName)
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

	// ROOT CAUSE:
	//
	// In WorkspaceReconciler.setWorkspaceStatusAtGeneration, reason == "Replacing"
	// unconditionally cleared current.Status.RuntimePodName to "". When the
	// replaced runtime Pod was an adopted WarmPool Pod whose name differs from
	// workspace.Name and it remained Terminating (holding a finalizer / RWO PVC),
	// the next reconcile looked up workspace.Name instead of the adopted Pod name,
	// got NotFound, and created a second runtime Pod concurrently on the same PVC.
	//
	// Preserve Status.RuntimePodName while Replacing (like Stopping), and update
	// or clear it only after the old Pod is actually absent in
	// reconcileRuntimePodCreate.
	t.Run("keeps adopted warm pool runtime pod name while replacing until pod is gone", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))

		adoptedPodName := "warm-pool-pod-replace"
		adoptedPod := &corev1.Pod{
			Name:       adoptedPodName,
			Namespace:  fixture.workspace.Namespace,
			UID:        "adopted-replace-uid",
			Finalizers: []string{"example.com/hold-terminating"},
			Annotations: map[string]string{
				workspaceobj.WorkspaceTopologyAnnotation: "stale-topology",
			},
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
						Name:  workspaceobj.RuntimeContainerName,
						Image: testRuntimeImage,
					},
				},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{
					{
						Type:   corev1.PodReady,
						Status: corev1.ConditionTrue,
					},
				},
			},
		}
		require.NoError(t, fixture.client.Create(fixture.ctx, adoptedPod))

		fixture.workspace.Status.RuntimePodName = adoptedPodName
		require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.workspace))

		req := reconcile.Request{
			NamespacedName: client.ObjectKeyFromObject(fixture.workspace),
		}

		// First reconcile detects topology drift, deletes the adopted Pod, and publishes Replacing.
		_, err := fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)

		ws := new(workspacesv1alpha1.Workspace)
		require.NoError(t, fixture.client.Get(fixture.ctx, req.NamespacedName, ws))
		ready := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, "Replacing", ready.Reason)
		assert.Equal(t, adoptedPodName, ws.Status.RuntimePodName, "must keep tracking the adopted Pod while it is terminating")

		// Second reconcile while the adopted Pod is still Terminating must report Stopping
		// and must NOT create a second Pod named workspace.Name.
		_, err = fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)

		require.NoError(t, fixture.client.Get(fixture.ctx, req.NamespacedName, ws))
		ready = meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, "Stopping", ready.Reason)
		assert.Equal(t, adoptedPodName, ws.Status.RuntimePodName)

		err = fixture.client.Get(fixture.ctx, client.ObjectKey{Namespace: fixture.workspace.Namespace, Name: fixture.workspace.Name}, new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "must not create a replacement Pod while the adopted Pod is still terminating")

		// Once the adopted Pod finishes terminating, the next reconcile creates the
		// replacement Pod named workspace.Name and updates Status.RuntimePodName.
		terminating := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKey{Namespace: fixture.workspace.Namespace, Name: adoptedPodName}, terminating))
		terminating.Finalizers = nil
		require.NoError(t, fixture.client.Update(fixture.ctx, terminating))

		_, err = fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)

		require.NoError(t, fixture.client.Get(fixture.ctx, req.NamespacedName, ws))
		assert.Equal(t, fixture.workspace.Name, ws.Status.RuntimePodName, "must stamp the new replacement Pod name once created")
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKey{Namespace: fixture.workspace.Namespace, Name: fixture.workspace.Name}, new(corev1.Pod)))
	})
}

func newTestWorkspaceContext(
	t *testing.T,
	ctx context.Context,
	r *WorkspaceReconciler,
	ws *workspacesv1alpha1.Workspace,
) *workspaceContext {
	t.Helper()

	scope, err := reconcilex.NewScope(ws, r.kube(), reconcilex.WithScopeOptimisticLock[*workspacesv1alpha1.Workspace]())
	require.NoError(t, err)

	return &workspaceContext{
		Context: ctx,
		Scope:   scope,
	}
}

func TestWorkspaceCallBudget(t *testing.T) {
	t.Parallel()

	t.Run("steady-state running workspace emits zero writes, one live Workspace read, and zero requeue", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		cachedCounter := k8stest.NewCallCounter()
		liveCounter := k8stest.NewCallCounter()
		fixture.reconciler.Client = cachedCounter.Wrap(fixture.client)
		fixture.reconciler.APIReader = liveCounter.Wrap(fixture.client)

		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fixture.workspace)}
		res, err := fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		snap := cachedCounter.Snapshot()
		assert.Zero(t, snap.ObjectWrites(), "steady-state running pass must not write objects")
		assert.Zero(t, snap.StatusWrites(), "steady-state running pass must skip no-op status writes")
		assert.Equal(t, int64(1), liveCounter.Snapshot().Reads(), "only the Workspace fetch bypasses the cache")
	})

	t.Run("steady-state suspended workspace emits zero writes and zero requeue", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		fixture.workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))

		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fixture.workspace)}
		// First pass deletes the Pod; second pass converges to Suspended.
		_, err := fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)
		_, err = fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)

		counter := k8stest.NewCallCounter()
		wrapped := counter.Wrap(fixture.client)
		fixture.reconciler.Client = wrapped
		fixture.reconciler.APIReader = wrapped

		res, err := fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		snap := counter.Snapshot()
		assert.Zero(t, snap.ObjectWrites(), "steady-state suspended pass must not write objects")
		assert.Zero(t, snap.StatusWrites(), "steady-state suspended pass must skip no-op status writes")
	})

	t.Run("domain rejection via ConditionError flushes status once via Patch without Status Update", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		fixture.workspace.Spec.OS = "plan9"
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))

		counter := k8stest.NewCallCounter()
		wrapped := counter.Wrap(fixture.client)
		fixture.reconciler.Client = wrapped
		fixture.reconciler.APIReader = wrapped

		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fixture.workspace)}
		res, err := fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		snap := counter.Snapshot()
		assert.Equal(t, int64(1), snap.StatusPatches, "domain rejection must flush status once via Scope.Flush Patch")
		assert.Zero(t, snap.StatusUpdates, "WorkspaceReconciler must not issue out-of-band Status().Update")
		assert.Zero(t, snap.ObjectWrites())

		got := new(workspacesv1alpha1.Workspace)
		require.NoError(t, fixture.client.Get(fixture.ctx, req.NamespacedName, got))
		ready := meta.FindStatusCondition(got.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, "UnsupportedOS", ready.Reason)
	})

	// ROOT CAUSE:
	//
	// failArchiveJob previously deleted the failed push Job before writing
	// ArchiveFailed and LastError to Workspace status. A status conflict or crash
	// between Delete(Job) and status write lost LastError and skipped the 30s
	// retry backoff on the next pass.
	//
	// Checkpoint ArchiveFailed and LastError through reconcilex.Scope before
	// deleting the failed push Job.
	t.Run("failArchiveJob checkpoints LastError before deleting failed push Job", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := newArchiveTestScheme(t)
		ws := &workspacesv1alpha1.Workspace{
			Name:      "archive-fail-order",
			Namespace: testNamespace,
			UID:       "archive-fail-order-uid",
			Status: workspacesv1alpha1.WorkspaceStatus{
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
				},
			},
		}
		job := &batchv1.Job{
			Name:      storagearchive.PushJobName(ws),
			Namespace: testNamespace,
			UID:       "archive-fail-job-uid",
			OwnerReferences: []metav1.OwnerReference{
				*metav1.NewControllerRef(ws, workspacesv1alpha1.GroupVersion.WithKind(testArchiveKind)),
			},
		}

		base := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, job).
			WithObjects(ws, job).
			Build()

		var sawPersistedFailureBeforeDelete bool

		intercepted := interceptor.NewClient(base, interceptor.Funcs{
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if deletedJob, ok := obj.(*batchv1.Job); ok && deletedJob.Name == job.Name {
					persisted := new(workspacesv1alpha1.Workspace)
					require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ws), persisted))
					ready := meta.FindStatusCondition(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
					require.NotNil(t, ready)
					assert.Equal(t, "ArchiveFailed", ready.Reason)
					require.NotNil(t, persisted.Status.StorageArchive)
					assert.NotEmpty(t, persisted.Status.StorageArchive.LastError)

					sawPersistedFailureBeforeDelete = true
				}

				return c.Delete(ctx, obj, opts...)
			},
		})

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

		require.NoError(t, base.Update(ctx, ws))
		require.NoError(t, base.Status().Update(ctx, job))

		archiveCfg := storagearchive.Config{
			DefaultBucket:      testArchiveBucket,
			RepoPasswordSecret: testArchiveHMACSecret,
		}
		reconciler := &WorkspaceReconciler{
			Client:         intercepted,
			APIReader:      intercepted,
			Scheme:         scheme,
			Config:         newTestManagerConfigStore(t, withTestStorageArchive(archiveCfg)),
			StorageArchive: archiveCfg,
		}

		wsCtx := newTestWorkspaceContext(t, ctx, reconciler, ws)
		resolved := &workspaceobj.ResolvedWorkspace{
			Runtime:       testRCPlatform(t),
			ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
		}
		checkpoint := func(reason, message string) error {
			applyWorkspaceStatus(wsCtx.Object(), wsCtx.Generation(), resolved, metav1.ConditionFalse, reason, message, nil)
			return wsCtx.Checkpoint()
		}
		err := reconciler.archiver().SyncSuspended(wsCtx, &workspace.Workspace{Raw: ws, Plan: resolved}, checkpoint)
		require.Equal(t, reconcilex.RequeueAfter(30*time.Second), err)
		assert.True(t, sawPersistedFailureBeforeDelete, "ArchiveFailed status must be checkpointed before Delete(Job)")
	})

	t.Run("home provisioning checkpoints once and waits on watch without polling", func(t *testing.T) {
		t.Parallel()

		scheme := newArchiveTestScheme(t)
		ws := &workspacesv1alpha1.Workspace{
			Name:       "home-budget-ws",
			Namespace:  testNamespace,
			UID:        "home-budget-ws-uid",
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image: testRuntimeImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("1Gi"),
				},
			},
		}
		base := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, &corev1.PersistentVolumeClaim{}).
			WithObjects(ws).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		counter := k8stest.NewCallCounter()
		wrapped := counter.Wrap(base)
		reconciler := &WorkspaceReconciler{
			Client:    wrapped,
			APIReader: wrapped,
			Scheme:    scheme,
			Config:    newTestManagerConfigStore(t),
		}

		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)}
		res, err := reconciler.Reconcile(t.Context(), req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter, "provisioning Home PVC must wait on Owned PVC watch without polling")

		first := counter.Snapshot()
		assert.Equal(t, int64(1), first.Creates, "must create only the Home PVC")
		assert.Equal(t, int64(1), first.StatusPatches, "must checkpoint Provisioning status once")
		assert.Zero(t, first.StatusUpdates, "must not issue out-of-band Status().Update")

		counter.Reset()

		res, err = reconciler.Reconcile(t.Context(), req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter, "pending Home PVC must continue waiting on watch")

		second := counter.Snapshot()
		assert.Zero(t, second.ObjectWrites(), "re-checking Pending Home PVC must not write objects")
		assert.Zero(t, second.StatusWrites(), "re-checking Pending Home PVC must skip no-op status write")
	})

	t.Run("steady-state running workspace with RBAC, DataPlane, and DRA emits zero writes and zero requeue", func(t *testing.T) {
		t.Parallel()

		scheme := newArchiveTestScheme(t)
		require.NoError(t, rbacv1.AddToScheme(scheme))
		require.NoError(t, resourcev1.AddToScheme(scheme))

		ws := &workspacesv1alpha1.Workspace{
			Name:       "full-budget-ws",
			Namespace:  testNamespace,
			UID:        "full-budget-ws-uid",
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image: testRuntimeImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("1Gi"),
				},
				AutomountServiceAccountToken: new(true),
				DataPlane: &workspacesv1alpha1.WorkspaceDataPlaneSpec{
					Enabled: true,
				},
				GPU: &workspacesv1alpha1.WorkspaceGPU{
					Count: 1,
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-full-budget-ws-home",
			},
		}
		home := &corev1.PersistentVolumeClaim{
			Name:      "workspace-full-budget-ws-home",
			Namespace: testNamespace,
			UID:       "home-pvc-uid",
			OwnerReferences: []metav1.OwnerReference{
				*metav1.NewControllerRef(ws, workspacesv1alpha1.GroupVersion.WithKind("Workspace")),
			},
			Status: corev1.PersistentVolumeClaimStatus{
				Phase: corev1.ClaimBound,
			},
		}

		base := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, home, &corev1.Pod{}).
			WithObjects(ws, home).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		cfgStore := newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
			cfg.DataPlane.GatewaySPIFFEID = "spiffe://cluster.example.com/ns/rc-system/sa/gateway"
			cfg.GPU.Mode = managerconfig.GPUModeDRA
			cfg.GPU.DRA = &managerconfig.GPUDRAConfig{
				DeviceClassName: "gpu.example.com",
			}
		})
		reconciler := &WorkspaceReconciler{
			Client:    base,
			APIReader: base,
			Scheme:    scheme,
			Config:    cfgStore,
		}

		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)}

		// Pass 1 creates RBAC, DataPlane Secret, DRA ResourceClaimTemplate, and runtime Pod in a single pass with zero requeue cascade.
		res, err := reconciler.Reconcile(t.Context(), req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter, "single-pass startup must wait on Owned Pod watch without polling")

		pod := new(corev1.Pod)
		require.NoError(t, base.Get(t.Context(), req.NamespacedName, pod))
		pod.Status.Phase = corev1.PodRunning
		pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		require.NoError(t, base.Status().Update(t.Context(), pod))

		// Pass 2 converges Ready=True with zero requeue.
		res, err = reconciler.Reconcile(t.Context(), req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter, "converging Ready=True must not requeue")

		// Pass 3 (steady-state) must emit zero object writes, zero status writes, one live Workspace read, and zero requeue.
		cachedCounter := k8stest.NewCallCounter()
		liveCounter := k8stest.NewCallCounter()
		reconciler.Client = cachedCounter.Wrap(base)
		reconciler.APIReader = liveCounter.Wrap(base)

		res, err = reconciler.Reconcile(t.Context(), req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		snap := cachedCounter.Snapshot()
		assert.Zero(t, snap.ObjectWrites(), "steady-state pass with RBAC, DataPlane, and DRA must not write objects")
		assert.Zero(t, snap.StatusWrites(), "steady-state pass must skip no-op status writes")
		assert.Equal(t, int64(1), liveCounter.Snapshot().Reads(), "only the Workspace fetch bypasses the cache")
	})

	t.Run("startup to steady-state convergence emits no spurious requeues", func(t *testing.T) {
		t.Parallel()

		scheme := newArchiveTestScheme(t)
		require.NoError(t, rbacv1.AddToScheme(scheme))

		ws := &workspacesv1alpha1.Workspace{
			Name:       "converge-ws",
			Namespace:  testNamespace,
			UID:        "converge-ws-uid",
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image: testRuntimeImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("1Gi"),
				},
			},
		}

		base := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, &corev1.PersistentVolumeClaim{}, &corev1.Pod{}).
			WithObjects(ws).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    base,
			APIReader: base,
			Scheme:    scheme,
			Config:    newTestManagerConfigStore(t),
		}

		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)}

		// Step 1: Home PVC provisioned -> waits on Owned PVC watch (no requeue).
		res, err := reconciler.Reconcile(t.Context(), req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		require.NoError(t, base.Get(t.Context(), req.NamespacedName, ws))
		require.NotEmpty(t, ws.Status.HomeVolumeClaimName)

		home := new(corev1.PersistentVolumeClaim)
		require.NoError(t, base.Get(t.Context(), client.ObjectKey{Namespace: testNamespace, Name: ws.Status.HomeVolumeClaimName}, home))
		home.Status.Phase = corev1.ClaimBound
		require.NoError(t, base.Status().Update(t.Context(), home))

		// Step 2: Home Bound -> runtime Pod created -> waits on Owned Pod watch (no requeue).
		res, err = reconciler.Reconcile(t.Context(), req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		pod := new(corev1.Pod)
		require.NoError(t, base.Get(t.Context(), req.NamespacedName, pod))
		pod.Status.Phase = corev1.PodRunning
		pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		require.NoError(t, base.Status().Update(t.Context(), pod))

		// Step 3: Pod Ready -> Ready=True published (no requeue).
		res, err = reconciler.Reconcile(t.Context(), req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		// Step 4: Steady-state -> zero writes, one live Workspace read, zero requeue.
		cachedCounter := k8stest.NewCallCounter()
		liveCounter := k8stest.NewCallCounter()
		reconciler.Client = cachedCounter.Wrap(base)
		reconciler.APIReader = liveCounter.Wrap(base)

		res, err = reconciler.Reconcile(t.Context(), req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)
		assert.Zero(t, cachedCounter.Snapshot().ObjectWrites())
		assert.Zero(t, cachedCounter.Snapshot().StatusWrites())
		assert.Equal(t, int64(1), liveCounter.Snapshot().Reads())
	})

	t.Run("falls back to live APIReader when stale cache is missing Home PVC and runtime Pod", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)

		staleCache := fake.NewClientBuilder().
			WithScheme(fixture.reconciler.Scheme).
			WithStatusSubresource(fixture.workspace, &corev1.PersistentVolumeClaim{}, &corev1.Pod{}).
			WithObjects(fixture.workspace.DeepCopy()).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		cachedCounter := k8stest.NewCallCounter()
		liveCounter := k8stest.NewCallCounter()
		fixture.reconciler.Client = cachedCounter.Wrap(staleCache)
		fixture.reconciler.APIReader = liveCounter.Wrap(fixture.client)

		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fixture.workspace)}
		_, err := fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)

		assert.GreaterOrEqual(t, liveCounter.Snapshot().Reads(), int64(3), "missing cached Home PVC and runtime Pod must verify via live APIReader")
		assert.Zero(t, cachedCounter.Snapshot().Creates, "live fallback must prevent duplicate PVC or Pod creation on stale cache")
	})

	t.Run("terminating runtime pod waits on Owned Pod watch without polling", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		fixture.pod.Finalizers = []string{"example.com/hold"}
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.pod))
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))

		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fixture.workspace)}
		res, err := fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter, "terminating runtime Pod must wait on Owned Pod watch without polling")

		got := new(workspacesv1alpha1.Workspace)
		require.NoError(t, fixture.client.Get(fixture.ctx, req.NamespacedName, got))
		ready := meta.FindStatusCondition(got.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, "Stopping", ready.Reason)
	})

	t.Run("steady-state running Linux workspace with Worktree and Repository mounts reads Worktrees live", func(t *testing.T) {
		t.Parallel()

		const (
			appWorktree = "app"
			libWorktree = "lib"
			docsRepo    = "docs"
		)

		ctx := t.Context()
		scheme := newTestScheme(t)

		ws := &workspacesv1alpha1.Workspace{
			Name:       "mounts-budget",
			Namespace:  testNamespace,
			UID:        "mounts-budget-uid",
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image: testRuntimeImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass,
					Size:             resource.MustParse("1Gi"),
				},
				Mounts: []workspacesv1alpha1.WorkspaceMount{
					{
						Name:        appWorktree,
						Path:        appWorktree,
						WorktreeRef: &workspacesv1alpha1.LocalReference{Name: appWorktree},
					},
					{
						Name:        libWorktree,
						Path:        libWorktree,
						WorktreeRef: &workspacesv1alpha1.LocalReference{Name: libWorktree},
					},
					{
						Name:          docsRepo,
						Path:          docsRepo,
						ReadOnly:      true,
						RepositoryRef: &workspacesv1alpha1.LocalReference{Name: docsRepo},
					},
				},
			},
		}
		home := &corev1.PersistentVolumeClaim{
			Name:      ws.Name,
			Namespace: ws.Namespace,
			OwnerReferences: []metav1.OwnerReference{
				{
					UID:        ws.UID,
					Controller: new(true),
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		readyWorktree := func(name string) *repositoriesv1alpha1.Worktree {
			return &repositoriesv1alpha1.Worktree{
				Name:      name,
				Namespace: testNamespace,
				UID:       types.UID(name + "-uid"),
				Status: repositoriesv1alpha1.WorktreeStatus{
					VolumeClaimName: name,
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
		}
		repository := &repositoriesv1alpha1.Repository{
			Name:      docsRepo,
			Namespace: testNamespace,
			UID:       "docs-uid",
			Status: repositoriesv1alpha1.RepositoryStatus{
				VolumeClaimName: docsRepo,
				Conditions: []metav1.Condition{
					{
						Type:   repositoriesv1alpha1.RepositoryConditionStorageReady,
						Status: metav1.ConditionTrue,
						Reason: auditTestReadyReason,
					},
				},
			},
		}

		base := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, home, &corev1.Pod{}, &repositoriesv1alpha1.Worktree{}, &repositoriesv1alpha1.Repository{}).
			WithObjects(ws, home, readyWorktree(appWorktree), readyWorktree(libWorktree), repository).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()
		reconciler := &WorkspaceReconciler{
			Client:    base,
			APIReader: base,
			Scheme:    scheme,
			Config:    newTestManagerConfigStore(t),
		}
		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)}

		// Pass 1 creates the runtime Pod, passes 2 and 3 each create one hot-mount
		// helper Pod, and pass 4 publishes Ready=True. Every Pod becomes Ready
		// on a node after each pass.
		for range 4 {
			_, err := reconciler.Reconcile(ctx, req)
			require.NoError(t, err)

			pods := new(corev1.PodList)
			require.NoError(t, base.List(ctx, pods, client.InNamespace(testNamespace)))

			for index := range pods.Items {
				pod := &pods.Items[index]
				pod.Spec.NodeName = auditTestNodeName
				pod.UID = types.UID(pod.Name + "-uid")
				require.NoError(t, base.Update(ctx, pod))
				pod.Status.Phase = corev1.PodRunning
				pod.Status.Conditions = []corev1.PodCondition{
					{
						Type:   corev1.PodReady,
						Status: corev1.ConditionTrue,
					},
				}
				require.NoError(t, base.Status().Update(ctx, pod))
			}
		}

		converged := new(workspacesv1alpha1.Workspace)
		require.NoError(t, base.Get(ctx, req.NamespacedName, converged))
		require.True(t, meta.IsStatusConditionTrue(converged.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady), "the Workspace must converge to Ready")

		cachedCounter := k8stest.NewCallCounter()
		liveCounter := k8stest.NewCallCounter()
		liveGetsByKind := map[string]int{}
		reconciler.Client = cachedCounter.Wrap(base)
		reconciler.APIReader = interceptor.NewClient(liveCounter.Wrap(base), interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				gvk, err := apiutil.GVKForObject(obj, scheme)
				require.NoError(t, err)

				liveGetsByKind[gvk.Kind]++

				return c.Get(ctx, key, obj, opts...)
			},
		})

		res, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		// NOTICE: these counts pin today's steady-state pass so a refactor can
		// measure its change. The refactor target is 0 live reads for mounts:
		// only the single live Workspace fetch of the Runner stays, as in the
		// mount-free budget above. Today each writable Worktree mount costs 4
		// live Worktree GETs (captureWorktreeMount uses GetOne, and
		// worktreeMountAccess reads through the live reader), and the pass makes
		// 4 live Workspace GETs beyond the Runner fetch. The read-only
		// Repository mount reads only the cache.
		cached := cachedCounter.Snapshot()
		assert.Zero(t, cached.ObjectWrites(), "steady-state pass with mounts must not write objects")
		assert.Zero(t, cached.StatusWrites(), "steady-state pass with mounts must skip no-op status writes")
		assert.Equal(t, int64(9), cached.Gets, "cached GETs per steady-state pass")
		assert.Equal(t, int64(4), cached.Lists, "cached LISTs per steady-state pass")

		live := liveCounter.Snapshot()
		assert.Equal(t, int64(13), live.Gets, "live GETs per steady-state pass")
		assert.Zero(t, live.Lists, "live LISTs per steady-state pass")
		assert.Equal(t, map[string]int{
			testArchiveKind: 5,
			"Worktree":      8,
		}, liveGetsByKind, "live GETs by kind per steady-state pass")
	})
}
