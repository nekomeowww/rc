package workspacectrl

import (
	"context"
	stderrors "errors"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	testingclock "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/hotmountpods"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

func TestHotMount(t *testing.T) {
	t.Parallel()

	t.Run("keeps ready Worktree mounts out of the topology", func(t *testing.T) {
		t.Parallel()

		const (
			firstMount  = "code"
			secondMount = "second"
		)

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Mounts: []workspacesv1alpha1.WorkspaceMount{{Name: firstMount, Path: firstMount}},
			},
		}
		resolved := &workspaceobj.ResolvedWorkspace{Runtime: testRCPlatform(t), Image: testRunnerImage}
		baseHash, err := workspaceobj.ComputePlanFingerprint(ws, resolved)
		require.NoError(t, err)
		assert.NotEqual(t, "00a91221ed6ed3c1fa84ea61df8776d479c0b230f8c903495aed55a13bc0c386", baseHash, "controller upgrade changes the runtime topology")

		ws.Spec.Mounts = append(ws.Spec.Mounts, workspacesv1alpha1.WorkspaceMount{
			Name: secondMount, Path: secondMount, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: secondMount},
		})
		afterMountHash, err := workspaceobj.ComputePlanFingerprint(ws, resolved)
		require.NoError(t, err)
		assert.Equal(t, baseHash, afterMountHash)

		resolved.StaticWorktreeMounts = []workspacesv1alpha1.WorkspaceMount{ws.Spec.Mounts[1]}
		deferredHash, err := workspaceobj.ComputePlanFingerprint(ws, resolved)
		require.NoError(t, err)
		assert.NotEqual(t, baseHash, deferredHash)
	})

	t.Run("replaces an idle runtime after a controller upgrade", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newTestScheme(t)

		ws := &workspacesv1alpha1.Workspace{
			Name: "upgrade", Namespace: testNamespace, UID: types.UID("upgrade-uid"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image:   testRunnerImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{StorageClassName: testStorageClass, Size: resource.MustParse("20Gi")},
			},
		}
		home := &corev1.PersistentVolumeClaim{
			Name: ws.Name, Namespace: ws.Namespace, OwnerReferences: []metav1.OwnerReference{{UID: ws.UID, Controller: new(true)}},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		oldPod := &corev1.Pod{
			Name: ws.Name, Namespace: ws.Namespace, Annotations: map[string]string{workspaceobj.WorkspacePlanFingerprintAnnotation: "platform-v2"},
			OwnerReferences: []metav1.OwnerReference{{APIVersion: workspacesv1alpha1.GroupVersion.String(), Kind: testArchiveKind, Name: ws.Name, UID: ws.UID, Controller: new(true)}},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).
			WithStatusSubresource(ws, home, oldPod).WithObjects(ws, home, oldPod).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).Build()
		reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		key := client.ObjectKeyFromObject(ws)
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.Error(t, kubeClient.Get(ctx, key, new(corev1.Pod)), "replace the old runtime Pod")

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		newPod := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, key, newPod))
		assert.NotEmpty(t, newPod.Annotations[workspaceobj.WorkspacePlanFingerprintAnnotation])
		assert.NotEmpty(t, newPod.Spec.Volumes[1].HostPath, "new Linux runtime supports hot Worktree mounts")
	})

	t.Run("keeps the runtime and an active process", func(t *testing.T) {
		t.Parallel()

		const mountName = "new"

		ctx := context.Background()
		scheme := newTestScheme(t)

		ws := &workspacesv1alpha1.Workspace{
			Name: "hot-workspace", Namespace: testNamespace, UID: types.UID("workspace-uid"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image: testRunnerImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass, Size: resource.MustParse("20Gi"),
				},
			},
		}
		home := &corev1.PersistentVolumeClaim{
			Name: ws.Name, Namespace: ws.Namespace, OwnerReferences: []metav1.OwnerReference{{UID: ws.UID, Controller: new(true)}},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).
			WithStatusSubresource(ws, home, &corev1.Pod{}, &workspacesv1alpha1.WorkspaceExec{}, &repositoriesv1alpha1.Worktree{}).
			WithObjects(ws, home).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).Build()
		reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		key := client.ObjectKeyFromObject(ws)
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		runtimePod := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, key, runtimePod))
		assert.Empty(t, runtimePod.Spec.Volumes[0].HostPath, "home stays a PVC")

		runtimeUID := types.UID("runtime-uid")
		runtimePod.UID = runtimeUID
		runtimePod.Spec.NodeName = "node-a"
		require.NoError(t, kubeClient.Update(ctx, runtimePod))
		runtimePod.Status.Phase = corev1.PodRunning
		runtimePod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		require.NoError(t, kubeClient.Status().Update(ctx, runtimePod))

		process := &workspacesv1alpha1.WorkspaceExec{
			Name: "active", Namespace: ws.Namespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: ws.Name},
				Command:   []string{"sleep", "3600"},
			},
			Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning},
		}
		require.NoError(t, kubeClient.Create(ctx, process))
		require.NoError(t, kubeClient.Status().Update(ctx, process))
		worktree := &repositoriesv1alpha1.Worktree{
			Name: "new-worktree", Namespace: ws.Namespace, UID: types.UID("worktree-uid"),
			Status: repositoriesv1alpha1.WorktreeStatus{
				VolumeClaimName: "new-worktree", WorktreePath: repositoryRootMountPath,
				Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue, Reason: "Ready"}},
			},
		}
		require.NoError(t, kubeClient.Create(ctx, worktree))
		require.NoError(t, kubeClient.Status().Update(ctx, worktree))
		require.NoError(t, kubeClient.Get(ctx, key, ws))
		ws.Spec.Mounts = []workspacesv1alpha1.WorkspaceMount{{Name: mountName, Path: mountName, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name}}}
		require.NoError(t, kubeClient.Update(ctx, ws))

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.NoError(t, kubeClient.Get(ctx, key, runtimePod))
		assert.Equal(t, runtimeUID, runtimePod.UID, "adding a Worktree retains the runtime Pod")

		mount := workspaceobj.HotWorktreeMount{Name: mountName, Worktree: worktree.Name, Path: mountName, ClaimName: worktree.Name}
		helper := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Name: workspaceobj.HotMountHelperName(ws, mount), Namespace: ws.Namespace}, helper))
		assert.Equal(t, "node-a", helper.Spec.NodeName)
		assert.Equal(t, worktree.Name, helper.Spec.Volumes[0].PersistentVolumeClaim.ClaimName)
		assert.True(t, *helper.Spec.Containers[0].SecurityContext.Privileged)
		assert.Equal(t, corev1.MountPropagationBidirectional, *helper.Spec.Containers[0].VolumeMounts[1].MountPropagation)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
		state, err := worktreeobj.Decode(worktree)
		require.NoError(t, err)
		require.Len(t, state.Holders, 1)
		assert.Equal(t, ws.UID, state.Holders[0].UID)
		assert.Equal(t, worktreeobj.Write, state.Holders[0].Mode, "a writable hot mount holds the Worktree writer")
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(process), process))
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseRunning, process.Status.Phase)

		helper.Status.Phase = corev1.PodRunning
		helper.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		require.NoError(t, kubeClient.Status().Update(ctx, helper))
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.NoError(t, kubeClient.Get(ctx, key, ws))
		ready := meta.FindStatusCondition(ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionTrue, ready.Status)
		require.NoError(t, kubeClient.Get(ctx, key, runtimePod))
		assert.Equal(t, runtimeUID, runtimePod.UID)
	})

	t.Run("creates a cleanup Pod without the PVC after a failure", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newTestScheme(t)

		ws := &workspacesv1alpha1.Workspace{
			Name: "mount-workspace", Namespace: testNamespace, UID: types.UID("workspace-uid"),
		}
		mount := workspaceobj.HotWorktreeMount{Name: "code", Worktree: "worktree", Path: "code", ClaimName: "worktree"}
		helper := &corev1.Pod{
			Name: workspaceobj.HotMountHelperName(ws, mount), Namespace: testNamespace,
			UID: types.UID("helper-uid"),
			Labels: map[string]string{
				archiveobj.WorkspaceManagedByLabel: ws.Name,
				hotmountpods.HelperLabel:           hotmountpods.LabelValue,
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
			Spec: corev1.PodSpec{
				NodeName: "node-a",
				Containers: []corev1.Container{{Env: []corev1.EnvVar{
					{Name: workspaceobj.HotMountVisibleEnv, Value: "/publish-visible/code"},
					{Name: workspaceobj.HotMountRootEnv, Value: "/publish-roots/worktree"},
				}}},
			},
			Status: corev1.PodStatus{Phase: corev1.PodFailed},
		}
		runtimePod := &corev1.Pod{
			Name: ws.Name, Namespace: testNamespace, UID: types.UID("runtime-uid"),
			Status: corev1.PodStatus{
				Phase:      corev1.PodRunning,
				Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&corev1.Pod{}).WithObjects(ws, helper).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).Build()
		reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		reconciler.ensureCollaborators()

		err := reconciler.hotMounter.Sync(ctx, newTestChildAccess(t, reconciler, ws), reconciler.kube().LiveReader(), ws, runtimePod, []workspaceobj.HotWorktreeMount{mount}, false, testRunnerImage)
		rej, ok := asRejection(err)
		require.True(t, ok)
		assert.Equal(t, "HotMountCleanup", rej.Reason)
		assert.Equal(t, "Cleaning up failed hot Worktree mount", rej.Message)

		cleaner := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Name: helper.Name + "-clean", Namespace: testNamespace}, cleaner))
		assert.Equal(t, "node-a", cleaner.Spec.NodeName)
		assert.Len(t, cleaner.Spec.Volumes, 2, "cleanup does not require the failed Worktree PVC")

		for _, volume := range cleaner.Spec.Volumes {
			assert.NotNil(t, volume.HostPath)
		}

		cleaner.Status.Phase = corev1.PodSucceeded
		require.NoError(t, kubeClient.Status().Update(ctx, cleaner))
		err = reconciler.hotMounter.Sync(ctx, newTestChildAccess(t, reconciler, ws), reconciler.kube().LiveReader(), ws, runtimePod, []workspaceobj.HotWorktreeMount{mount}, false, testRunnerImage)
		rej, ok = asRejection(err)
		require.True(t, ok)
		assert.Equal(t, "HotMountFailed", rej.Reason)
		require.Error(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(helper), new(corev1.Pod)), "exited helper is deleted after cleanup succeeds")
	})

	// A node reboot restarts the runtime container in place (same Pod UID) but
	// terminates every hot mount helper, whose restart policy is Never. Once the
	// cleanup Pod has unmounted the old target, the helper must be replaced instead
	// of reporting HotMountFailed forever.
	t.Run("remounts an exited mount after cleanup", func(t *testing.T) {
		t.Parallel()
		fixture := newAdmissionFixture(t, true)
		runtimePod := &corev1.Pod{
			Name: fixture.workspace.Name, Namespace: fixture.workspace.Namespace, UID: types.UID("runtime-uid"),
			Spec: corev1.PodSpec{NodeName: "remount-node"},
			Status: corev1.PodStatus{
				Phase:      corev1.PodRunning,
				Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			},
		}

		const mountName = "code"

		mount := workspaceobj.HotWorktreeMount{Name: mountName, Worktree: mountName, Path: mountName, ClaimName: mountName}
		reconcileMounts := func() (bool, string, string) {
			t.Helper()
			// Active processes must not block restoring a mount that is already gone.
			err := fixture.reconciler.hotMounter.Sync(fixture.ctx, newTestChildAccess(t, fixture.reconciler, fixture.workspace), fixture.reconciler.kube().LiveReader(), fixture.workspace, runtimePod, []workspaceobj.HotWorktreeMount{mount}, true, testRunnerImage)
			if err == nil {
				return true, "", ""
			}

			rej, ok := asRejection(err)
			require.True(t, ok, "expected BlockedError, got %v", err)

			return false, rej.Reason, rej.Message
		}
		helperKey := client.ObjectKey{Name: workspaceobj.HotMountHelperName(fixture.workspace, mount), Namespace: fixture.workspace.Namespace}
		cleanerKey := client.ObjectKey{Name: helperKey.Name + "-clean", Namespace: helperKey.Namespace}
		setPhase := func(key client.ObjectKey, phase corev1.PodPhase, ready corev1.ConditionStatus) {
			t.Helper()

			pod := new(corev1.Pod)
			require.NoError(t, fixture.client.Get(fixture.ctx, key, pod))
			pod.Status.Phase = phase
			pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: ready}}
			require.NoError(t, fixture.client.Status().Update(fixture.ctx, pod))
		}

		_, reason, _ := reconcileMounts()
		require.Equal(t, "Mounting", reason)
		setPhase(helperKey, corev1.PodRunning, corev1.ConditionTrue)

		ready, _, _ := reconcileMounts()
		require.True(t, ready)

		setPhase(helperKey, corev1.PodSucceeded, corev1.ConditionFalse)

		_, reason, _ = reconcileMounts()
		require.Equal(t, "HotMountCleanup", reason)
		setPhase(cleanerKey, corev1.PodSucceeded, corev1.ConditionFalse)

		_, reason, message := reconcileMounts()
		assert.Equal(t, "HotMountFailed", reason)
		assert.Equal(t, "Hot Worktree mount code exited; remounting", message)
		require.Error(t, fixture.client.Get(fixture.ctx, helperKey, new(corev1.Pod)), "exited helper is deleted")

		_, reason, _ = reconcileMounts()
		assert.Equal(t, "Unmounting", reason)
		require.Error(t, fixture.client.Get(fixture.ctx, cleanerKey, new(corev1.Pod)), "cleanup Pod of the exited helper is deleted")

		_, reason, _ = reconcileMounts()
		assert.Equal(t, "Mounting", reason)

		helper := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(fixture.ctx, helperKey, helper))
		assert.Empty(t, helper.Status.Phase, "a new helper replaces the exited one")
		assert.Equal(t, string(runtimePod.UID), helper.Annotations[workspaceobj.HotMountRuntimeUIDAnnotation])
		setPhase(helperKey, corev1.PodRunning, corev1.ConditionTrue)

		ready, _, _ = reconcileMounts()
		assert.True(t, ready)
	})

	t.Run("backs off a crash loop and resets when ready", func(t *testing.T) {
		t.Parallel()
		fixture := newAdmissionFixture(t, true)

		runtimePod := &corev1.Pod{
			Name: fixture.workspace.Name, Namespace: fixture.workspace.Namespace, UID: types.UID("runtime-uid"),
			Spec: corev1.PodSpec{NodeName: "backoff-node"},
			Status: corev1.PodStatus{
				Phase:      corev1.PodRunning,
				Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			},
		}

		const brokenMountName = "broken"

		mount := workspaceobj.HotWorktreeMount{Name: brokenMountName, Worktree: brokenMountName, Path: brokenMountName, ClaimName: brokenMountName}
		helperKey := client.ObjectKey{Name: workspaceobj.HotMountHelperName(fixture.workspace, mount), Namespace: fixture.workspace.Namespace}
		cleanerKey := client.ObjectKey{Name: helperKey.Name + "-clean", Namespace: helperKey.Namespace}

		setPhase := func(key client.ObjectKey, phase corev1.PodPhase, ready corev1.ConditionStatus) {
			t.Helper()

			pod := new(corev1.Pod)
			require.NoError(t, fixture.client.Get(fixture.ctx, key, pod))
			pod.Status.Phase = phase
			pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: ready}}
			require.NoError(t, fixture.client.Status().Update(fixture.ctx, pod))
		}

		syncHotMounts := func() (bool, *conditions.BlockedError) {
			t.Helper()

			err := fixture.reconciler.hotMounter.Sync(fixture.ctx, newTestChildAccess(t, fixture.reconciler, fixture.workspace), fixture.reconciler.kube().LiveReader(), fixture.workspace, runtimePod, []workspaceobj.HotWorktreeMount{mount}, false, testRunnerImage)
			if err == nil {
				return true, nil
			}

			rej, ok := asRejection(err)
			require.True(t, ok, "expected BlockedError, got %v", err)

			return false, rej
		}

		failHelperOnce := func() {
			t.Helper()
			setPhase(helperKey, corev1.PodFailed, corev1.ConditionFalse)

			_, rej := syncHotMounts()
			require.Equal(t, "HotMountCleanup", rej.Reason)

			setPhase(cleanerKey, corev1.PodSucceeded, corev1.ConditionFalse)

			_, rej = syncHotMounts()
			require.Equal(t, "HotMountFailed", rej.Reason)

			_, rej = syncHotMounts()
			require.Equal(t, "Unmounting", rej.Reason)
		}

		// Start helper and fail once -> immediate remount (transient exit).
		_, rej := syncHotMounts()
		require.Equal(t, "Mounting", rej.Reason)

		failHelperOnce()

		_, rej = syncHotMounts()
		require.Equal(t, "Mounting", rej.Reason)
		require.Zero(t, rej.RetryAfter, "the helper Pod watch starts the next pass")

		// Fail a second consecutive time without becoming Ready -> enters backoff.
		failHelperOnce()

		ready, rej := syncHotMounts()
		assert.False(t, ready)
		assert.Equal(t, "HotMountFailed", rej.Reason)
		assert.Contains(t, rej.Message, "backing off")
		assert.Positive(t, rej.RetryAfter)
		require.Error(t, fixture.client.Get(fixture.ctx, helperKey, new(corev1.Pod)), "no replacement helper is created during backoff")

		// Advance clock past backoff -> replacement helper is created, becomes Ready, and clears backoff.
		fixture.clock.Step(rej.RetryAfter)

		_, rej = syncHotMounts()
		require.Equal(t, "Mounting", rej.Reason)
		require.Zero(t, rej.RetryAfter, "the helper Pod watch starts the next pass")

		setPhase(helperKey, corev1.PodRunning, corev1.ConditionTrue)

		ready, _ = syncHotMounts()
		assert.True(t, ready)
	})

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
	t.Run("backs off admission retries", func(t *testing.T) {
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
			fixture.reconciler = withClients(fixture.reconciler, wrapped, wrapped)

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
	})

	// ROOT CAUSE:
	//
	// HotMounter.Sync listed helper Pods from the cache and created a missing
	// one with the raw client, which records no expectation. The status write
	// at the end of the pass that created a helper starts another pass, and
	// that pass can run before the cache shows the helper. It found the helper
	// missing, created it again, and got AlreadyExists; the pass failed, so
	// Ready went Unknown with ReconcileError and the Workspace backed off.
	//
	// Sync now lists and creates helpers through the pass, whose List shows
	// the helpers this controller created before the cache does.
	t.Run("creates one helper Pod while the cache lags its create", func(t *testing.T) {
		t.Parallel()

		const laggingMount = "lagging"

		fixture := newRuntimeRecoveryFixture(t)
		fixture.setPodReady(t, "ready-runtime")
		fixture.pod.Spec.NodeName = auditTestNodeName
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.pod))

		wt := &repositoriesv1alpha1.Worktree{
			Name:      "lagging-wt",
			Namespace: fixture.workspace.Namespace,
			UID:       "lagging-wt-uid",
			Status: repositoriesv1alpha1.WorktreeStatus{
				VolumeClaimName: "lagging-wt-pvc",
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

		fixture.workspace.Spec.Mounts = []workspacesv1alpha1.WorkspaceMount{
			{
				Name:        laggingMount,
				Path:        laggingMount,
				WorktreeRef: &workspacesv1alpha1.LocalReference{Name: wt.Name},
			},
		}
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))

		// The cache never shows a helper Pod created in this test.
		created := make(map[client.ObjectKey]bool)
		helperCreates := 0
		lagging := interceptor.NewClient(fixture.client, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if obj.GetLabels()[hotmountpods.HelperLabel] == hotmountpods.LabelValue {
					helperCreates++
					created[client.ObjectKeyFromObject(obj)] = true
				}

				return c.Create(ctx, obj, opts...)
			},
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, isPod := obj.(*corev1.Pod); isPod && created[key] {
					return apierrors.NewNotFound(corev1.Resource("pods"), key.Name)
				}

				return c.Get(ctx, key, obj, opts...)
			},
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				err := c.List(ctx, list, opts...)
				if pods, isPodList := list.(*corev1.PodList); isPodList && err == nil {
					pods.Items = slices.DeleteFunc(pods.Items, func(pod corev1.Pod) bool {
						return created[client.ObjectKeyFromObject(&pod)]
					})
				}

				return err
			},
		})
		fixture.reconciler = withClients(fixture.reconciler, lagging, fixture.client)

		request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fixture.workspace)}

		for pass := range 2 {
			_, err := fixture.reconciler.Reconcile(fixture.ctx, request)
			require.NoError(t, err, "pass %d", pass+1)
		}

		assert.Equal(t, 1, helperCreates, "a lagging cache does not create the helper Pod twice")

		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), fixture.workspace))
		mounts := meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionMountsReady)
		require.NotNil(t, mounts)
		// The helper is created but not Ready: MountsReady waits, the pass does not fail.
		assert.Equal(t, metav1.ConditionFalse, mounts.Status)
		assert.Equal(t, workspaceobj.ReasonMounting, mounts.Reason)

		ready := meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.NotEqual(t, reconcilex.ReasonReconcileError, ready.Reason)
	})

	// ROOT CAUSE:
	//
	// hotMountsGone only listed hot-mount helper Pods (ListManyHelpersOf) and
	// ignored orphan cleanup Pods (ListManyCleanupsOf). In addition,
	// releaseClaims returned nil when removeHotMounts reported removed=false,
	// allowing finalizeWorkspace to skip releasing Worktree/Repository holders
	// and remove the Workspace finalizer while a cleanup Pod still existed.
	//
	// Check both helper and cleanup Pods in hotMountsGone, and make
	// releaseClaims report whether claim release completed so finalizeWorkspace
	// keeps the finalizer and requeues until cleanup Pods are gone.
	t.Run("blocks finalization when a hot-mount cleanup pod remains", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))

		cleanupPod := &corev1.Pod{
			Name:       "orphan-helper-clean",
			Namespace:  fixture.workspace.Namespace,
			UID:        "orphan-cleanup-uid",
			Finalizers: []string{"example.com/keep-cleanup"},
			Labels: map[string]string{
				archiveobj.WorkspaceManagedByLabel: fixture.workspace.Name,
				hotmountpods.CleanupLabel:          hotmountpods.LabelValue,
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
		}
		require.NoError(t, fixture.client.Create(fixture.ctx, cleanupPod))

		// Verify finalizeWorkspace keeps the finalizer and reports WaitingForHotMounts.
		fixture.workspace.Finalizers = []string{workspaceFinalizer}
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.workspace))

		req := reconcile.Request{
			NamespacedName: client.ObjectKeyFromObject(fixture.workspace),
		}
		res, err := fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter, "the cleanup Pod watch starts the next pass")

		persisted := new(workspacesv1alpha1.Workspace)
		require.NoError(t, fixture.client.Get(fixture.ctx, req.NamespacedName, persisted))
		assert.Contains(t, persisted.Finalizers, workspaceFinalizer)
		blocked := meta.FindStatusCondition(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDeletionBlocked)
		require.NotNil(t, blocked)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonWaitingForHotMounts, blocked.Reason)
	})

	// ROOT CAUSE:
	//
	// suspendWorkspace discarded the released boolean returned by
	// workspace.ReleaseAllClaims. If a hot-mount cleanup Pod appeared between
	// the initial hotMounter.RemoveAll check and ReleaseAllClaims,
	// ReleaseAllClaims returned (false, nil) without releasing Worktree claims,
	// yet suspendWorkspace fell straight through to archiver.SyncSuspended and
	// created a hold Pod or push Job while mounts were still stopping.
	//
	// Checking if !released in syncSuspended returns ReasonUnmounting before
	// SyncSuspended can create any archive hold Pod or push Job; the cleanup
	// Pod's watch event starts the next pass.
	t.Run("holds off suspend archive when ReleaseAllClaims reports hot mounts still stopping", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

		bindingMode := storagev1.VolumeBindingWaitForFirstConsumer
		sc := &storagev1.StorageClass{
			Name:              testArchiveStorageClass,
			Provisioner:       testArchiveProvisioner,
			VolumeBindingMode: &bindingMode,
		}

		wsObj := &workspacesv1alpha1.Workspace{
			Name:      "suspend-unreleased-ws",
			Namespace: testNamespace,
			UID:       types.UID("suspend-unreleased-uid"),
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
				HomeVolumeClaimName: "workspace-suspend-unreleased-ws-home",
				// The runtime Pod is gone, but its mounts are not released yet.
				PodName:     "suspend-unreleased-ws",
				SuspendedAt: &metav1.Time{Time: now},
			},
		}

		homePVC := &corev1.PersistentVolumeClaim{
			UID:       testArchiveHomeUID,
			Name:      wsObj.Status.HomeVolumeClaimName,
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

		cleanupPod := &corev1.Pod{
			Name:       "late-helper-clean",
			Namespace:  testNamespace,
			UID:        types.UID("late-cleanup-uid"),
			Finalizers: []string{"example.com/keep-cleanup"},
			Labels: map[string]string{
				archiveobj.WorkspaceManagedByLabel: wsObj.Name,
				hotmountpods.CleanupLabel:          hotmountpods.LabelValue,
			},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       testArchiveKind,
					Name:       wsObj.Name,
					UID:        wsObj.UID,
					Controller: new(true),
				},
			},
		}

		baseClient := fake.NewClientBuilder().WithScheme(scheme).
			WithStatusSubresource(wsObj, homePVC, &batchv1.Job{}).
			WithObjects(sc, wsObj, homePVC).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		// Simulate a hot-mount cleanup Pod appearing at the first live Pod
		// list of ReleaseAllClaims, so it returns released=false.
		cleanupInjected := false
		wrapped := interceptor.NewClient(baseClient, interceptor.Funcs{
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				if _, isPodList := list.(*corev1.PodList); isPodList {
					if !cleanupInjected {
						cleanupInjected = true

						require.NoError(t, c.Create(ctx, cleanupPod.DeepCopy()))
					}
				}

				return c.List(ctx, list, opts...)
			},
		})

		reconciler := &WorkspaceReconciler{
			Client:    wrapped,
			APIReader: wrapped,
			Scheme:    scheme,
			Clock:     clk,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.StorageArchive.ClusterName = testArchiveCluster
				cfg.StorageArchive.Bucket = testArchiveBucket
				cfg.StorageArchive.Region = testArchiveRegion
			}),
			StorageArchive: archiveobj.Config{
				RepoPasswordSecret: testArchiveHMACSecret,
			},
			StorageArchiveClient: &fakeStorageArchiveClient{},
		}

		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(wsObj)}
		res, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.True(t, cleanupInjected, "expected interceptor to inject cleanup Pod before ReleaseAllClaims")
		assert.Zero(t, res.RequeueAfter, "the cleanup Pod watch starts the next pass")

		persisted := new(workspacesv1alpha1.Workspace)
		require.NoError(t, baseClient.Get(ctx, req.NamespacedName, persisted))
		ready := meta.FindStatusCondition(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionUnknown, ready.Status, "the suspension is in progress")
		assert.Equal(t, workspaceobj.ReasonUnmounting, ready.Reason)
		assert.Nil(t, persisted.Status.StorageArchive, "SyncSuspended must not advance archive state before claims are released")

		err = baseClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.HoldPodName(wsObj)}, new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "SyncSuspended must not create an archive hold Pod while hot mounts are stopping")

		err = baseClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: archiveobj.PushJobName(wsObj)}, new(batchv1.Job))
		assert.True(t, apierrors.IsNotFound(err), "SyncSuspended must not create an archive push Job while hot mounts are stopping")
	})
}

func TestWorktreeAdmission(t *testing.T) {
	t.Parallel()

	t.Run("releases the parent before dependency checks", func(t *testing.T) {
		const missingEnvironmentReason = "EnvironmentNotFound"

		t.Parallel()

		for _, wantReason := range []string{missingEnvironmentReason, "WorktreeNotFound"} {
			t.Run(wantReason, func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()

				scheme := newTestScheme(t)

				parent := &repositoriesv1alpha1.Repository{
					Name: "mounted-parent", Namespace: testNamespace, UID: "parent-uid", Generation: 1,
					Status: repositoriesv1alpha1.RepositoryStatus{ObservedGeneration: 1, VolumeClaimName: "mounted-parent", Conditions: []metav1.Condition{{
						Type: repositoriesv1alpha1.RepositoryConditionStorageReady, Status: metav1.ConditionTrue, ObservedGeneration: 1,
					}}},
				}

				workspace := &workspacesv1alpha1.Workspace{
					Name: "dependency-blocked", Namespace: testNamespace, UID: "workspace",
					Spec: workspacesv1alpha1.WorkspaceSpec{
						Image:        testRuntimeImage,
						DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
						Storage:      &workspacesv1alpha1.PersistentStorageSpec{StorageClassName: testStorageClass, Size: resource.MustParse("1Gi")},
						Mounts:       []workspacesv1alpha1.WorkspaceMount{{Name: "parent-mount", Path: "parent", RepositoryRef: &workspacesv1alpha1.LocalReference{Name: parent.Name}}},
					},
					// The Workspace records the runtime Pod its reservation was
					// admitted for.
					Status: workspacesv1alpha1.WorkspaceStatus{PodName: "dependency-blocked"},
				}
				if wantReason == missingEnvironmentReason {
					workspace.Spec.Environments = []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: "missing-environment"}}
				} else {
					workspace.Spec.Mounts = append(workspace.Spec.Mounts, workspacesv1alpha1.WorkspaceMount{Name: "child-mount", Path: "child", WorktreeRef: &workspacesv1alpha1.LocalReference{Name: "missing-child"}})
				}

				home := &corev1.PersistentVolumeClaim{Name: workspace.Name, Namespace: workspace.Namespace, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}}
				require.NoError(t, controllerutil.SetControllerReference(workspace, home, scheme))
				pod := &corev1.Pod{Name: workspace.Name, Namespace: workspace.Namespace}
				c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithObjects(parent, workspace, home, pod).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).Build()
				gate := volumeaccess.Gate{Client: c, Reader: c}
				admission, err := gate.Acquire(ctx, parent, volumeaccess.Holder(volumeaccess.KindWorkspace, workspace, volumeaccess.Mount), true)
				require.NoError(t, err)
				require.Equal(t, volumeaccess.Admitted, admission)

				r := WorkspaceReconciler{Client: c, APIReader: c, Scheme: scheme, Config: newTestManagerConfigStore(t)}
				key := client.ObjectKeyFromObject(workspace)
				_, err = r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)
				busy, err := gate.Busy(ctx, parent, "sync")
				require.NoError(t, err)
				require.True(t, busy, "a present Pod must retain the parent reservation")
				require.NoError(t, c.Delete(ctx, pod))

				// The old dependency checks returned before reservation cleanup. A missing
				// dependency then blocked sync even after the runtime Pod disappeared.
				_, err = r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)
				require.NoError(t, c.Get(ctx, key, workspace))
				// Ready names the suspension; the condition of the missing
				// dependency names the dependency.
				require.True(t, slices.ContainsFunc(workspace.Status.Conditions, func(condition metav1.Condition) bool {
					return condition.Status == metav1.ConditionFalse && condition.Reason == wantReason
				}), "report %s on a condition", wantReason)

				busy, err = gate.Busy(ctx, parent, "sync")
				require.NoError(t, err)
				require.False(t, busy, "an absent Pod must release its reservation despite unavailable dependencies")

				admission, err = gate.Acquire(ctx, parent, holdset.Holder{Kind: volumeaccess.KindRepositorySync, Name: "sync", UID: "sync-uid", Mode: volumeaccess.Write}, true)
				require.NoError(t, err)
				require.Equal(t, volumeaccess.Admitted, admission, "sync can proceed without deleting the Workspace")
			})
		}
	})

	t.Run("admits current mounts of a ready Workspace without listing Worktrees", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()

		scheme := newTestScheme(t)

		workspace := &workspacesv1alpha1.Workspace{
			Name: "admission", Namespace: testNamespace, UID: "admission-uid", Generation: 1,
			Spec: workspacesv1alpha1.WorkspaceSpec{Image: testRunnerImage, AutomountServiceAccountToken: new(false), Storage: &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")}},
		}
		worktree := &repositoriesv1alpha1.Worktree{
			Name: "mounted", Namespace: workspace.Namespace, UID: "mounted-uid",
			Status: repositoriesv1alpha1.WorktreeStatus{VolumeClaimName: "mounted", Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue}}},
		}
		workspace.Spec.Mounts = []workspacesv1alpha1.WorkspaceMount{{Name: worktree.Name, Path: worktree.Name, ReadOnly: true, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name}}}
		home := &corev1.PersistentVolumeClaim{Name: workspace.Name, Namespace: workspace.Namespace, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}}
		require.NoError(t, controllerutil.SetControllerReference(workspace, home, scheme))

		lists, patches, reads := 0, 0, 0
		kube := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace, &corev1.Pod{}).WithObjects(workspace, worktree, home).WithInterceptorFuncs(interceptor.Funcs{
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				// The holder index lookup reads only the Worktrees ws holds
				// from the cache; count enumerations of the namespace.
				var listOpts client.ListOptions
				listOpts.ApplyOptions(opts)

				scoped := false
				if listOpts.FieldSelector != nil {
					_, scoped = listOpts.FieldSelector.RequiresExactMatch(worktreeHolderIndexName)
				}

				if _, ok := list.(*repositoriesv1alpha1.WorktreeList); ok && !scoped {
					lists++
				}

				return c.List(ctx, list, opts...)
			},
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*repositoriesv1alpha1.Worktree); ok {
					reads++
				}

				return c.Get(ctx, key, obj, opts...)
			},
			Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
				if _, ok := obj.(*repositoriesv1alpha1.Worktree); ok {
					patches++
				}

				return c.Patch(ctx, obj, patch, opts...)
			},
		}).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).Build()
		r := WorkspaceReconciler{Client: kube, APIReader: kube, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)}
		_, err := r.Reconcile(ctx, req)
		require.NoError(t, err)

		pod := new(corev1.Pod)
		require.NoError(t, kube.Get(ctx, req.NamespacedName, pod))
		pod.Spec.NodeName = "admission-node"
		require.NoError(t, kube.Update(ctx, pod))
		pod.Status.Phase = corev1.PodRunning
		pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		require.NoError(t, kube.Status().Update(ctx, pod))
		_, err = r.Reconcile(ctx, req)
		require.NoError(t, err)

		helper := new(corev1.Pod)
		require.NoError(t, kube.Get(ctx, client.ObjectKey{Namespace: workspace.Namespace, Name: workspaceobj.HotMountHelperName(workspace, workspaceobj.HotWorktreeMount{Name: worktree.Name})}, helper))
		helper.Status = pod.Status
		require.NoError(t, kube.Status().Update(ctx, helper))
		_, err = r.Reconcile(ctx, req)
		require.NoError(t, err)

		// ROOT CAUSE: every Ready reconciliation scanned all Worktrees to release old
		// mounts. Stable topology only needs idempotent admission of current mounts.
		lists, patches, reads = 0, 0, 0

		for range 3 {
			_, err = r.Reconcile(ctx, req)
			require.NoError(t, err)
		}

		assert.Zero(t, lists, "stable Ready must not enumerate namespace Worktrees")
		assert.Zero(t, patches, "existing admissions are idempotent")
		assert.Positive(t, reads, "current mounts still pass admission checks")

		// A removed mount remains reserved until its helper has actually disappeared.
		require.NoError(t, kube.Get(ctx, req.NamespacedName, workspace))
		workspace.Spec.Mounts = nil
		workspace.Generation++
		require.NoError(t, kube.Update(ctx, workspace))

		helper.Finalizers = []string{"test/hold"}
		require.NoError(t, kube.Update(ctx, helper))
		_, err = r.Reconcile(ctx, req)
		require.NoError(t, err)

		gate := worktreeobj.MountAccess{Client: kube, Reader: kube}
		remaining, err := gate.Close(ctx, worktree)
		require.NoError(t, err)
		assert.NotEmpty(t, remaining, "terminating helpers retain their admission")
		require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(helper), helper))
		helper.Finalizers = nil
		require.NoError(t, kube.Update(ctx, helper))
		r = WorkspaceReconciler{Client: kube, APIReader: kube, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		_, err = r.Reconcile(ctx, req)
		require.NoError(t, err)
		remaining, err = gate.Close(ctx, worktree)
		require.NoError(t, err)
		assert.Empty(t, remaining, "topology cleanup releases a removed Worktree")

		lists = 0
		_, err = r.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Zero(t, lists, "cleanup does not recur after topology converges")
	})

	// ROOT CAUSE:
	//
	// The suspended path skipped the release when the Workspace recorded no
	// runtime Pod and the cache showed no Worktree it held. A Repository mount
	// hold admitted for a Pod that was never created (a crash between the
	// admission and the create, or a suspend in that window) stayed held, and
	// blocked the Repository's writers, until the Workspace next stopped a Pod
	// or was deleted.
	//
	// Repository holds are now found in the cache through
	// RepositoryHolderIndex, and the suspended path releases them too.
	t.Run("releases a Repository hold of a suspended Workspace that records no Pod", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()

		scheme := newTestScheme(t)

		parent := &repositoriesv1alpha1.Repository{
			Name: "orphan-parent", Namespace: testNamespace, UID: "orphan-parent-uid", Generation: 1,
			Status: repositoriesv1alpha1.RepositoryStatus{ObservedGeneration: 1, VolumeClaimName: "orphan-parent", Conditions: []metav1.Condition{{
				Type: repositoriesv1alpha1.RepositoryConditionStorageReady, Status: metav1.ConditionTrue, ObservedGeneration: 1,
			}}},
		}
		workspace := &workspacesv1alpha1.Workspace{
			Name: "orphan-hold", Namespace: testNamespace, UID: "orphan-hold-uid",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image:        testRuntimeImage,
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
				Storage:      &workspacesv1alpha1.PersistentStorageSpec{StorageClassName: testStorageClass, Size: resource.MustParse("1Gi")},
				Mounts:       []workspacesv1alpha1.WorkspaceMount{{Name: "parent-mount", Path: "parent", RepositoryRef: &workspacesv1alpha1.LocalReference{Name: parent.Name}}},
			},
		}
		home := &corev1.PersistentVolumeClaim{Name: workspace.Name, Namespace: workspace.Namespace, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}}
		require.NoError(t, controllerutil.SetControllerReference(workspace, home, scheme))

		c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithObjects(parent, workspace, home).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).Build()
		gate := volumeaccess.Gate{Client: c, Reader: c}
		admission, err := gate.Acquire(ctx, parent, volumeaccess.Holder(volumeaccess.KindWorkspace, workspace, volumeaccess.Mount), true)
		require.NoError(t, err)
		require.Equal(t, volumeaccess.Admitted, admission)

		r := WorkspaceReconciler{Client: c, APIReader: c, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		_, err = r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		require.NoError(t, err)

		busy, err := gate.Busy(ctx, parent, "sync")
		require.NoError(t, err)
		assert.False(t, busy, "a suspended Workspace without a Pod must release its Repository hold")
	})

	t.Run("releases a closed mount while suspending", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()

		scheme := newTestScheme(t)

		worktree := &repositoriesv1alpha1.Worktree{Name: "closed", Namespace: testNamespace, UID: "closed-uid", Status: repositoriesv1alpha1.WorktreeStatus{VolumeClaimName: "closed", Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue}}}}
		workspace := &workspacesv1alpha1.Workspace{Name: "suspend-closed", Namespace: testNamespace, UID: "suspend-closed-uid", Spec: workspacesv1alpha1.WorkspaceSpec{Image: testRunnerImage, Storage: &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")}, DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended, Mounts: []workspacesv1alpha1.WorkspaceMount{{Name: worktree.Name, Path: worktree.Name, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name}, ReadOnly: true}}}}
		home := &corev1.PersistentVolumeClaim{Name: workspace.Name, Namespace: workspace.Namespace, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}}
		pod := &corev1.Pod{Name: workspace.Name, Namespace: workspace.Namespace}
		require.NoError(t, controllerutil.SetControllerReference(workspace, home, scheme))
		require.NoError(t, controllerutil.SetControllerReference(workspace, pod, scheme))
		kube := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(worktree, workspace, home).WithObjects(worktree, workspace, home, pod).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).Build()
		gate := worktreeobj.MountAccess{Client: kube, Reader: kube}
		admitted, err := gate.Admit(ctx, worktree, workspace, worktreeobj.WorkspaceHolder(workspace, worktreeobj.Read))
		require.NoError(t, err)
		require.True(t, admitted.Admitted)

		remaining, err := gate.Close(ctx, worktree)
		require.NoError(t, err)
		require.NotEmpty(t, remaining)

		r := WorkspaceReconciler{Client: kube, APIReader: kube, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		// ROOT CAUSE: dependency resolution rejected the deletion fence before the
		// suspend path could tear down its runtime and release the admitted mount.
		for range 3 {
			_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
			require.NoError(t, err)
		}

		assert.True(t, apierrors.IsNotFound(kube.Get(ctx, client.ObjectKeyFromObject(pod), new(corev1.Pod))))
		remaining, err = gate.Close(ctx, worktree)
		require.NoError(t, err)
		assert.Empty(t, remaining, "suspension must drain storage even after admission closes")
	})
}

func TestMountsPhase(t *testing.T) {
	t.Parallel()

	t.Run("needs a hot mounter", func(t *testing.T) {
		t.Parallel()

		_, err := NewMountsPhase()(NewMountsPhaseParams{})
		require.ErrorContains(t, err, "needs HotMounter")
	})

	t.Run("reports no hot mounts on a held Workspace that mounts no Worktree", func(t *testing.T) {
		t.Parallel()

		_, mounter, _ := newPhaseTestCollaborators(t)
		phase, err := NewMountsPhase()(NewMountsPhaseParams{HotMounter: mounter})
		require.NoError(t, err)

		state := newPhaseTestState(t, newPhaseTestWorkspace())
		state.homeObserved = true

		observed, err := phase.Observe(state)
		require.NoError(t, err)
		assert.True(t, observed.IsHealthy())
		assert.Equal(t, reasonMounted, observed.Reason())
	})

	t.Run("waits for the plan before the Home is observed", func(t *testing.T) {
		t.Parallel()

		_, mounter, _ := newPhaseTestCollaborators(t)
		phase, err := NewMountsPhase()(NewMountsPhaseParams{HotMounter: mounter})
		require.NoError(t, err)

		observed, err := phase.Observe(newPhaseTestState(t, newPhaseTestWorkspace()))
		require.NoError(t, err)
		assert.Equal(t, reconcilex.ReasonBlocked, observed.Reason())
	})
}
