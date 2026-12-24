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

package warmpoolctrl

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/warmpods"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const testPoolName = "pool"

func TestController(t *testing.T) {
	t.Parallel()

	require.NoError(t, newController(new(WorkspaceWarmPoolReconciler)).Validate())
}

// poolHarness runs one WorkspaceWarmPool against a fake API server. The
// reconciler reads Pods through a cache that can lag (stale), and counts
// cached and uncached calls apart.
type poolHarness struct {
	t      *testing.T
	pool   *workspacesv1alpha1.WorkspaceWarmPool
	server client.WithWatch
	stale  *k8stest.StalePods
	cached *k8stest.CallCounter
	live   *k8stest.CallCounter
	r      *WorkspaceWarmPoolReconciler
}

func newPoolHarness(t *testing.T, replicas int32, objs ...client.Object) *poolHarness {
	t.Helper()

	pool := &workspacesv1alpha1.WorkspaceWarmPool{
		Name:       testPoolName,
		Namespace:  testNamespace,
		UID:        "pool-uid",
		Generation: 1,
		Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
			Replicas: replicas,
			Image:    testRunnerImage,
			Storage: workspacesv1alpha1.PersistentStorageSpec{
				Size: resource.MustParse("1Gi"),
			},
		},
	}

	server := k8stest.NewFakeClientBuilder(t, append([]client.Object{pool}, objs...)...).
		WithStatusSubresource(pool).
		Build()

	h := &poolHarness{
		t:      t,
		pool:   pool,
		server: server,
		stale:  k8stest.NewStalePods(server),
		cached: k8stest.NewCallCounter(),
		live:   k8stest.NewCallCounter(),
	}
	h.r = &WorkspaceWarmPoolReconciler{
		Client:    h.cached.Wrap(h.stale.Client()),
		APIReader: h.live.Wrap(server),
		Scheme:    server.Scheme(),
		Config: workspacetest.NewManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
			cfg.Runtime.RCKubeImage = testRCKubeImage
		}),
	}

	return h
}

func (h *poolHarness) reconcile() ctrl.Result {
	h.t.Helper()

	res, err := h.r.Reconcile(h.t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(h.pool)})
	require.NoError(h.t, err)

	return res
}

func (h *poolHarness) current() *workspacesv1alpha1.WorkspaceWarmPool {
	h.t.Helper()

	pool := new(workspacesv1alpha1.WorkspaceWarmPool)
	require.NoError(h.t, h.server.Get(h.t.Context(), client.ObjectKeyFromObject(h.pool), pool))

	return pool
}

func (h *poolHarness) condition(condType string) metav1.Condition {
	h.t.Helper()

	cond := meta.FindStatusCondition(h.current().Status.Conditions, condType)
	require.NotNil(h.t, cond, "condition %s", condType)

	return *cond
}

// availablePods returns the available warm Pods the server holds.
func (h *poolHarness) availablePods() []corev1.Pod {
	h.t.Helper()

	var list corev1.PodList
	require.NoError(h.t, h.server.List(h.t.Context(), &list, client.MatchingLabels{
		warmpods.PoolNameLabel: h.pool.Name,
		warmpods.StateLabel:    warmpods.StateAvailable,
	}))

	return list.Items
}

func (h *poolHarness) markReady() {
	h.t.Helper()

	for _, pod := range h.availablePods() {
		pod.Status.Phase = corev1.PodRunning
		pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		require.NoError(h.t, h.server.Status().Update(h.t.Context(), &pod))
	}
}

func (h *poolHarness) workspace(name string) *workspacesv1alpha1.Workspace {
	h.t.Helper()

	ws := &workspacesv1alpha1.Workspace{
		Name:      name,
		Namespace: testNamespace,
		UID:       types.UID("uid-" + name),
	}
	require.NoError(h.t, h.server.Create(h.t.Context(), ws))

	return ws
}

func TestWorkspaceWarmPoolConditions(t *testing.T) {
	t.Parallel()

	t.Run("reports Warming until the warm Pods are Ready", func(t *testing.T) {
		t.Parallel()

		h := newPoolHarness(t, 2)
		h.reconcile()

		resolved := h.condition(workspacesv1alpha1.WorkspaceWarmPoolConditionRuntimeResolved)
		assert.Equal(t, metav1.ConditionTrue, resolved.Status)
		assert.Equal(t, reasonResolved, resolved.Reason)
		assert.Equal(t, "Warm Pods use the default runtime", resolved.Message)

		replicas := h.condition(workspacesv1alpha1.WorkspaceWarmPoolConditionReplicasReady)
		assert.Equal(t, metav1.ConditionFalse, replicas.Status)
		assert.Equal(t, reasonWarming, replicas.Reason)
		assert.Equal(t, "0/2 warm Pods ready", replicas.Message)

		ready := h.condition(workspacesv1alpha1.WorkspaceConditionReady)
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, reasonWarming, ready.Reason)

		h.markReady()
		h.reconcile()

		pool := h.current()
		assert.Equal(t, int32(2), pool.Status.TotalReplicas)
		assert.Equal(t, int32(2), pool.Status.ReadyReplicas)
		assert.Equal(t, int64(1), pool.Status.ObservedGeneration)
		assert.Equal(t, metav1.ConditionTrue, h.condition(workspacesv1alpha1.WorkspaceWarmPoolConditionReplicasReady).Status)
		assert.Equal(t, metav1.ConditionTrue, h.condition(workspacesv1alpha1.WorkspaceConditionReady).Status)
	})

	t.Run("blocks scale-up while the runtime is rejected", func(t *testing.T) {
		t.Parallel()

		h := newPoolHarness(t, 2)
		h.pool.Spec.RuntimeClassName = ptr.To(testSysboxRuntimeClass)
		h.pool.Spec.Storage.VolumeMode = ptr.To(corev1.PersistentVolumeBlock)
		require.NoError(t, h.server.Update(t.Context(), h.pool))

		h.reconcile()

		resolved := h.condition(workspacesv1alpha1.WorkspaceWarmPoolConditionRuntimeResolved)
		assert.Equal(t, metav1.ConditionFalse, resolved.Status)
		assert.Equal(t, "IncompatibleRuntimeCapabilities", resolved.Reason)

		replicas := h.condition(workspacesv1alpha1.WorkspaceWarmPoolConditionReplicasReady)
		assert.Equal(t, metav1.ConditionFalse, replicas.Status)
		assert.Equal(t, "Blocked", replicas.Reason)
		assert.Contains(t, replicas.Message, "Waiting for RuntimeResolved")

		assert.Equal(t, resolved.Reason, h.condition(workspacesv1alpha1.WorkspaceConditionReady).Reason)
		assert.Empty(t, h.availablePods())
	})

	t.Run("names the applied RuntimeDefinition", func(t *testing.T) {
		t.Parallel()

		h := newPoolHarness(t, 1, k8stest.AcceptRuntimeDefinition(&configsv1alpha1.RuntimeDefinition{
			Name: "pool-placement",
			Spec: configsv1alpha1.RuntimeDefinitionSpec{
				Match: configsv1alpha1.RuntimeDefinitionMatch{Namespaces: []string{testNamespace}},
				Pod:   &runtimedef.PodRequirements{NodeSelector: map[string]string{"pool": "warm"}},
			},
		}))
		h.reconcile()

		assert.Equal(t, `Warm Pods use RuntimeDefinition "pool-placement"`, h.condition(workspacesv1alpha1.WorkspaceWarmPoolConditionRuntimeResolved).Message)

		pods := h.availablePods()
		require.Len(t, pods, 1)
		assert.Equal(t, "warm", pods[0].Spec.NodeSelector["pool"])
	})
}

func TestWorkspaceWarmPoolCallBudget(t *testing.T) {
	t.Parallel()

	h := newPoolHarness(t, 2)
	h.reconcile()
	h.markReady()
	h.reconcile()
	require.Equal(t, metav1.ConditionTrue, h.condition(workspacesv1alpha1.WorkspaceConditionReady).Status)

	h.cached.Reset()
	h.live.Reset()

	res := h.reconcile()

	cached := h.cached.Snapshot()

	assert.Equal(t, ctrl.Result{}, res, "no requeue in the steady state")
	assert.Zero(t, cached.ObjectWrites(), "object writes")
	assert.Zero(t, cached.StatusWrites(), "status writes")
	assert.Equal(t, k8stest.CallCounts{}, h.live.Snapshot(), "uncached calls")
	// The pool, its available Pods, and the RuntimeDefinitions.
	assert.Equal(t, k8stest.CallCounts{Gets: 1, Lists: 2}, cached)
}

func TestWorkspaceWarmPoolStaleCache(t *testing.T) {
	t.Parallel()

	t.Run("creates each missing warm Pod once while the cache lags", func(t *testing.T) {
		t.Parallel()

		h := newPoolHarness(t, 2)
		h.stale.Freeze(t)

		for range 3 {
			h.reconcile()
		}

		assert.Len(t, h.availablePods(), 2)

		var pvcs corev1.PersistentVolumeClaimList
		require.NoError(t, h.server.List(t.Context(), &pvcs))
		assert.Len(t, pvcs.Items, 2, "one Home PVC per warm Pod")
	})

	// ROOT CAUSE:
	//
	// The pool lists available warm Pods from the cache, which can still
	// show a Pod that a Workspace claimed a moment ago. A delete without a
	// resourceVersion precondition would remove the claimed Pod under the
	// Workspace.
	//
	// DeleteUnchanged locks the delete on the resourceVersion the pass read,
	// so the claim wins and the Pod keeps running.
	t.Run("does not delete a warm Pod that a Workspace claimed after the read", func(t *testing.T) {
		t.Parallel()

		h := newPoolHarness(t, 1)
		h.reconcile()

		pods := h.availablePods()
		require.Len(t, pods, 1)

		h.stale.Freeze(t)

		ws := h.workspace("claimer")
		simulateWarmPodClaim(t, h.server, ws, &pods[0])

		scaled := h.current()
		scaled.Spec.Replicas = 0
		require.NoError(t, h.server.Update(t.Context(), scaled))

		h.reconcile()

		var pod corev1.Pod
		require.NoError(t, h.server.Get(t.Context(), client.ObjectKeyFromObject(&pods[0]), &pod))
		assert.Nil(t, pod.DeletionTimestamp)
		assert.True(t, metav1.IsControlledBy(&pod, ws))

		var home corev1.PersistentVolumeClaim
		require.NoError(t, h.server.Get(t.Context(), client.ObjectKey{Namespace: testNamespace, Name: warmpods.HomeClaimName(&pod)}, &home))
		assert.True(t, metav1.IsControlledBy(&home, ws))
	})
}

func TestWorkspaceWarmPoolRecycle(t *testing.T) {
	t.Parallel()

	for _, policy := range []configsv1alpha1.RuntimeDefinitionUpdatePolicy{
		configsv1alpha1.RuntimeDefinitionUpdatePolicyPin,
		configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle,
	} {
		t.Run("replaces idle warm Pods of an older plan and keeps claimed Pods under "+string(policy), func(t *testing.T) {
			t.Parallel()

			h := newPoolHarness(t, 1)
			h.reconcile()
			h.markReady()

			claimed := h.availablePods()
			require.Len(t, claimed, 1)

			ws := h.workspace("runner")
			simulateWarmPodClaim(t, h.server, ws, &claimed[0])

			h.reconcile()

			idle := h.availablePods()
			require.Len(t, idle, 1, "the pool replenishes after the claim")

			require.NoError(t, h.server.Create(t.Context(), k8stest.AcceptRuntimeDefinition(&configsv1alpha1.RuntimeDefinition{
				Name: "new-placement",
				Spec: configsv1alpha1.RuntimeDefinitionSpec{
					Match:        configsv1alpha1.RuntimeDefinitionMatch{Namespaces: []string{testNamespace}},
					UpdatePolicy: policy,
					Pod:          &runtimedef.PodRequirements{NodeSelector: map[string]string{"pool": "new"}},
				},
			})))

			h.reconcile()

			replaced := h.availablePods()
			require.Len(t, replaced, 1)
			assert.NotEqual(t, idle[0].Name, replaced[0].Name, "the idle warm Pod of the older plan is replaced")
			assert.Equal(t, "new", replaced[0].Spec.NodeSelector["pool"])

			err := h.server.Get(t.Context(), client.ObjectKeyFromObject(&idle[0]), new(corev1.Pod))
			assert.True(t, apierrors.IsNotFound(err))

			var running corev1.Pod
			require.NoError(t, h.server.Get(t.Context(), client.ObjectKeyFromObject(&claimed[0]), &running))
			assert.Nil(t, running.DeletionTimestamp, "the claimed Pod is the Workspace's")
			assert.True(t, metav1.IsControlledBy(&running, ws))
		})
	}
}
