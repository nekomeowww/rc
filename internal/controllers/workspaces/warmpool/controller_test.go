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
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	runtimedefinitionctrl "github.com/nekomeowww/rc/internal/controllers/configs/runtimedefinition"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/blockmount"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/warmpods"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const testPoolName = "pool"

func TestController(t *testing.T) {
	t.Parallel()

	ctl, err := newController(new(WorkspaceWarmPoolReconciler))
	require.NoError(t, err)
	require.NoError(t, ctl.Validate())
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

func newTestWorkspaceManagerConfig(
	tb testing.TB,
	ws *workspacesv1alpha1.Workspace,
	mutate ...func(*managerconfig.ManagerConfig),
) workspaceobj.ReconciledManagerConfig {
	tb.Helper()

	store := workspacetest.NewManagerConfigStore(tb, mutate...)

	return workspaceobj.ReconcileHomeConfig(store.Current().Resolved().ForWorkspace(ws), archiveobj.Config{})
}

func resolveWorkspaceConfigFromStore(
	store *managerconfig.Store,
	ws *workspacesv1alpha1.Workspace,
) workspaceobj.ReconciledManagerConfig {
	return workspaceobj.ReconcileHomeConfig(store.Current().Resolved().ForWorkspace(ws), archiveobj.Config{})
}

func plannedWarmWorkspace(
	tb testing.TB,
	ws *workspacesv1alpha1.Workspace,
	platform podspec.Runtime,
	image string,
	cfg workspaceobj.ReconciledManagerConfig,
) *workspaceobj.ResolvedWorkspace {
	tb.Helper()

	resolved := &workspaceobj.ResolvedWorkspace{
		Runtime:       platform,
		Image:         image,
		ManagerConfig: cfg,
	}
	if ws.Spec.Storage != nil {
		resolved.Storage = *ws.Spec.Storage.DeepCopy()
	}

	resolved.HomeVolume.Requested = cfg.HomeVolumeMode()

	plan, err := cfg.PlanRuntimeDefinitionForWorkspace(ws, resolved, nil, false)
	require.NoError(tb, err)
	require.NotNil(tb, plan)

	resolved.RuntimeDef = plan
	resolved.Storage.VolumeMode = new(plan.HomeVolume.Effective)

	return resolved
}

func podHasLXCFSMounts(pod *corev1.Pod) bool {
	for _, vol := range pod.Spec.Volumes {
		if strings.HasPrefix(vol.Name, "lxcfs-") {
			return true
		}

		if vol.HostPath != nil && strings.Contains(vol.HostPath.Path, "lxcfs") {
			return true
		}
	}

	return false
}

func simulateWarmPodClaim(
	t *testing.T,
	cli client.Client,
	ws *workspacesv1alpha1.Workspace,
	pod *corev1.Pod,
) {
	t.Helper()

	ctx := t.Context()

	adopted := pod.DeepCopy()
	adopted.OwnerReferences = nil
	require.NoError(t, controllerutil.SetControllerReference(ws, adopted, cli.Scheme()))

	if adopted.Labels == nil {
		adopted.Labels = map[string]string{}
	}

	adopted.Labels[archiveobj.WorkspaceManagedByLabel] = ws.Name
	adopted.Labels[warmpods.StateLabel] = warmpods.StateClaimed
	require.NoError(t, cli.Update(ctx, adopted))

	for _, claimName := range []string{
		warmpods.HomeClaimName(adopted),
		warmpods.DockerClaimName(adopted),
	} {
		if claimName == "" {
			continue
		}

		pvc := new(corev1.PersistentVolumeClaim)
		require.NoError(t, cli.Get(ctx, types.NamespacedName{
			Namespace: adopted.Namespace,
			Name:      claimName,
		}, pvc))

		pvc.OwnerReferences = nil
		require.NoError(t, controllerutil.SetControllerReference(ws, pvc, cli.Scheme()))

		if pvc.Labels == nil {
			pvc.Labels = map[string]string{}
		}

		pvc.Labels[archiveobj.WorkspaceManagedByLabel] = ws.Name
		pvc.Labels[warmpods.StateLabel] = warmpods.StateClaimed
		require.NoError(t, cli.Update(ctx, pvc))
	}
}

func availableLabels(pool *workspacesv1alpha1.WorkspaceWarmPool) map[string]string {
	return map[string]string{
		warmpods.PoolNameLabel: pool.Name,
		warmpods.StateLabel:    warmpods.StateAvailable,
	}
}

func poolOwnerReferences(pool *workspacesv1alpha1.WorkspaceWarmPool) []metav1.OwnerReference {
	return []metav1.OwnerReference{
		{
			APIVersion: workspacesv1alpha1.GroupVersion.String(),
			Kind:       "WorkspaceWarmPool",
			Name:       pool.Name,
			UID:        pool.UID,
			Controller: ptr.To(true),
		},
	}
}

func TestWorkspaceWarmPool(t *testing.T) {
	t.Parallel()

	t.Run("rolls out LXCFS", func(t *testing.T) {
		t.Parallel()

		rawCfg := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
runtime:
  runnerImage: example.com/rc-runner:v1
  rcKubeImage: example.com/rc-kube:v1
  lxcfsDir: /var/lib/lxcfs
rollouts:
  lxcfsDir:
    rules:
      - name: skip-sandboxed-runtimes
        matchRuntimeClasses: ["kata-*", "gvisor"]
        value: ""
`)

		store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, rawCfg, "rv-1")
		require.NoError(t, err)

		t.Run("GVisorSkipsLXCFS", func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			scheme := workspacetest.NewScheme(t)

			pool := &workspacesv1alpha1.WorkspaceWarmPool{
				Name:       "pool-gvisor",
				Namespace:  testNamespace,
				UID:        "pool-gvisor-uid",
				Generation: 1,
				Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
					Replicas:         1,
					RuntimeClassName: ptr.To("gvisor"),
					Storage: workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("1Gi"),
					},
				},
			}

			cli := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(pool).
				WithObjects(pool).
				Build()

			reconciler := &WorkspaceWarmPoolReconciler{
				Client:    cli,
				APIReader: cli,
				Scheme:    scheme,
				Config:    store,
			}

			_, err := reconciler.Reconcile(ctx, ctrl.Request{
				Namespace: testNamespace,
				Name:      pool.Name,
			})
			require.NoError(t, err)

			pods := new(corev1.PodList)
			require.NoError(t, cli.List(ctx, pods, client.InNamespace(testNamespace), client.MatchingLabels{
				warmpods.PoolNameLabel: pool.Name,
				warmpods.StateLabel:    warmpods.StateAvailable,
			}))
			require.Len(t, pods.Items, 1)

			warmPod := &pods.Items[0]
			require.NotNil(t, warmPod.Spec.RuntimeClassName)
			assert.Equal(t, "gvisor", *warmPod.Spec.RuntimeClassName)
			assert.False(t, podHasLXCFSMounts(warmPod), "gvisor warm Pod must skip lxcfs mounts when rollouts.lxcfsDir disables it")

			var decoded map[string]string
			require.NoError(t, json.Unmarshal([]byte(warmPod.Annotations[workspaceobj.WorkspaceRolloutsAnnotation]), &decoded))
			assert.Equal(t, "skip-sandboxed-runtimes=disabled", decoded[string(managerconfig.RolloutFlagLXCFSDir)])
		})

		t.Run("DefaultRuntimeKeepsLXCFS", func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			scheme := workspacetest.NewScheme(t)

			pool := &workspacesv1alpha1.WorkspaceWarmPool{
				Name:       "pool-runc",
				Namespace:  testNamespace,
				UID:        "pool-runc-uid",
				Generation: 1,
				Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
					Replicas: 1,
					Storage: workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("1Gi"),
					},
				},
			}

			cli := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(pool).
				WithObjects(pool).
				Build()

			reconciler := &WorkspaceWarmPoolReconciler{
				Client:    cli,
				APIReader: cli,
				Scheme:    scheme,
				Config:    store,
			}

			_, err := reconciler.Reconcile(ctx, ctrl.Request{
				Namespace: testNamespace,
				Name:      pool.Name,
			})
			require.NoError(t, err)

			pods := new(corev1.PodList)
			require.NoError(t, cli.List(ctx, pods, client.InNamespace(testNamespace), client.MatchingLabels{
				warmpods.PoolNameLabel: pool.Name,
				warmpods.StateLabel:    warmpods.StateAvailable,
			}))
			require.Len(t, pods.Items, 1)
			assert.True(t, podHasLXCFSMounts(&pods.Items[0]), "non-matching runtimeClass warm Pod keeps lxcfs mounts")
		})
	})

	t.Run("provisions a block home and claims it", func(t *testing.T) {
		t.Parallel()

		const (
			kataRC            = "kata-clh-runtime-rs"
			rolloutTestRunner = "example.com/rc-runner:v1"
		)

		bridgeVolName := blockmount.BlockMount{Name: podspec.HomeVolumeName}.BridgeVolumeName()

		rawCfg := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
runtime:
  runnerImage: example.com/rc-runner:v1
  rcKubeImage: example.com/rc-kube:v1
  lxcfsDir: /var/lib/lxcfs
rollouts:
  lxcfsDir:
    rules:
      - name: skip-sandboxed-runtimes
        matchRuntimeClasses: ["kata-*", "gvisor"]
        value: ""
  homeVolumeMode:
    default: Filesystem
    rules:
      - name: kata-block
        matchRuntimeClasses: ["kata-*"]
        value: Block
`)

		store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, rawCfg, "rv-1")
		require.NoError(t, err)

		scheme := workspacetest.NewScheme(t)

		res := corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("2"),
				corev1.ResourceMemory: resource.MustParse("2Gi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("2"),
				corev1.ResourceMemory: resource.MustParse("2Gi"),
			},
		}

		platform, err := podspec.Resolve(podspec.Target{
			OS:        corev1.Linux,
			Placement: podspec.Placement{RuntimeClassName: ptr.To(kataRC)},
		})
		require.NoError(t, err)

		newPool := func() *workspacesv1alpha1.WorkspaceWarmPool {
			return &workspacesv1alpha1.WorkspaceWarmPool{
				Name:       "pool-kata-block",
				Namespace:  testNamespace,
				UID:        "pool-kata-block-uid",
				Generation: 1,
				Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
					Replicas:         1,
					RuntimeClassName: ptr.To(kataRC),
					Storage: workspacesv1alpha1.PersistentStorageSpec{
						StorageClassName: testBlockStorageClass,
						Size:             resource.MustParse("1Gi"),
					},
					Resources: res,
				},
			}
		}

		t.Run("WarmPoolCreatesBlockHomePodAndPVC", func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			pool := newPool()
			cli := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(pool).
				WithObjects(pool).
				Build()

			poolReconciler := &WorkspaceWarmPoolReconciler{
				Client:    cli,
				APIReader: cli,
				Scheme:    scheme,
				Config:    store,
			}

			_, err := poolReconciler.Reconcile(ctx, ctrl.Request{
				Namespace: testNamespace,
				Name:      pool.Name,
			})
			require.NoError(t, err)

			pods := new(corev1.PodList)
			require.NoError(t, cli.List(ctx, pods, client.InNamespace(testNamespace), client.MatchingLabels{
				warmpods.PoolNameLabel: pool.Name,
				warmpods.StateLabel:    warmpods.StateAvailable,
			}))
			require.Len(t, pods.Items, 1)

			warmPod := pods.Items[0].DeepCopy()
			require.NotNil(t, warmPod.Spec.RuntimeClassName)
			assert.Equal(t, kataRC, *warmPod.Spec.RuntimeClassName)
			assert.False(t, podHasLXCFSMounts(warmPod), "kata warm Pod must skip lxcfs mounts")
			assert.True(t, podspec.PodUsesBlockHomeVolume(warmPod), "kata warm Pod must include mount-home initContainer for Block home PVC")

			hasBridgeVol := false

			for _, vol := range warmPod.Spec.Volumes {
				if vol.Name == bridgeVolName {
					hasBridgeVol = true
				}
			}

			assert.True(t, hasBridgeVol, "warm Pod must have rc-mount-home bridge volume")

			homePVCName := workspaceobj.PodHomeClaimName(warmPod)
			require.NotEmpty(t, homePVCName)

			homePVC := new(corev1.PersistentVolumeClaim)
			require.NoError(t, cli.Get(ctx, types.NamespacedName{
				Namespace: testNamespace,
				Name:      homePVCName,
			}, homePVC))
			require.NotNil(t, homePVC.Spec.VolumeMode)
			assert.Equal(t, corev1.PersistentVolumeBlock, *homePVC.Spec.VolumeMode, "warm home PVC must use Block VolumeMode")
		})

		t.Run("FilesystemWorkspaceSkipsBlockWarmPod", func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			pool := newPool()
			wsFS := &workspacesv1alpha1.Workspace{
				Name:      "ws-kata-fs",
				Namespace: testNamespace,
				UID:       "ws-kata-fs-uid",
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image:            rolloutTestRunner,
					RuntimeClassName: ptr.To(kataRC),
					WarmPoolRef:      &workspacesv1alpha1.LocalReference{Name: pool.Name},
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size:       resource.MustParse("1Gi"),
						VolumeMode: ptr.To(corev1.PersistentVolumeFilesystem),
					},
					Resources: res,
				},
			}

			cli := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(pool, wsFS).
				WithObjects(pool, wsFS).
				Build()

			poolReconciler := &WorkspaceWarmPoolReconciler{
				Client:    cli,
				APIReader: cli,
				Scheme:    scheme,
				Config:    store,
			}

			_, err := poolReconciler.Reconcile(ctx, ctrl.Request{
				Namespace: testNamespace,
				Name:      pool.Name,
			})
			require.NoError(t, err)

			pods := new(corev1.PodList)
			require.NoError(t, cli.List(ctx, pods, client.InNamespace(testNamespace), client.MatchingLabels{
				warmpods.PoolNameLabel: pool.Name,
				warmpods.StateLabel:    warmpods.StateAvailable,
			}))
			require.Len(t, pods.Items, 1)

			warmPod := pods.Items[0].DeepCopy()
			fsCfg := resolveWorkspaceConfigFromStore(store, wsFS)
			fsResolved := plannedWarmWorkspace(t, wsFS, platform, rolloutTestRunner, fsCfg)

			assert.False(t, workspaceobj.WarmPodMatchesWorkspace(warmPod, fsResolved, res), "Filesystem Workspace must not match a Block warm Pod")
		})

		t.Run("MatchingBlockWorkspaceClaimsBlockWarmPod", func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			pool := newPool()
			wsBlock := &workspacesv1alpha1.Workspace{
				Name:      "ws-kata-block",
				Namespace: testNamespace,
				UID:       "ws-kata-block-uid",
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image:            rolloutTestRunner,
					RuntimeClassName: ptr.To(kataRC),
					WarmPoolRef:      &workspacesv1alpha1.LocalReference{Name: pool.Name},
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("1Gi"),
					},
					Resources: res,
				},
			}

			cli := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(pool, wsBlock).
				WithObjects(pool, wsBlock).
				Build()

			poolReconciler := &WorkspaceWarmPoolReconciler{
				Client:    cli,
				APIReader: cli,
				Scheme:    scheme,
				Config:    store,
			}

			_, err := poolReconciler.Reconcile(ctx, ctrl.Request{
				Namespace: testNamespace,
				Name:      pool.Name,
			})
			require.NoError(t, err)

			pods := new(corev1.PodList)
			require.NoError(t, cli.List(ctx, pods, client.InNamespace(testNamespace), client.MatchingLabels{
				warmpods.PoolNameLabel: pool.Name,
				warmpods.StateLabel:    warmpods.StateAvailable,
			}))
			require.Len(t, pods.Items, 1)

			warmPod := pods.Items[0].DeepCopy()
			homePVCName := workspaceobj.PodHomeClaimName(warmPod)
			require.NotEmpty(t, homePVCName)

			blockCfg := resolveWorkspaceConfigFromStore(store, wsBlock)
			blockResolved := plannedWarmWorkspace(t, wsBlock, platform, rolloutTestRunner, blockCfg)

			runtimeHash, hashErr := blockCfg.WarmRuntimeHash(blockResolved.RuntimeDef)
			require.NoError(t, hashErr)
			assert.True(
				t,
				strings.HasPrefix(warmPod.Annotations[workspaceobj.WarmPoolTemplateHashAnnotation], runtimeHash+":"),
				"matching Block Workspace runtime hash prefix must match warm Pod template hash",
			)
			assert.True(t, workspaceobj.WarmPodMatchesWorkspace(warmPod, blockResolved, res), "matching Block Workspace must match the Block warm Pod")

			homePVC := new(corev1.PersistentVolumeClaim)
			require.NoError(t, cli.Get(ctx, types.NamespacedName{
				Namespace: testNamespace,
				Name:      homePVCName,
			}, homePVC))
			assert.True(t, metav1.IsControlledBy(homePVC, pool))
			require.NotNil(t, homePVC.Spec.VolumeMode)
			assert.Equal(t, corev1.PersistentVolumeBlock, *homePVC.Spec.VolumeMode)
		})
	})

	t.Run("rolls over explicit block storage", func(t *testing.T) {
		t.Parallel()

		scheme := workspacetest.NewScheme(t)

		t.Run("ExplicitSpecVolumeModeBlockWithoutConfig", func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			pool := &workspacesv1alpha1.WorkspaceWarmPool{
				Name:       "pool-explicit-block",
				Namespace:  testNamespace,
				UID:        "pool-explicit-block-uid",
				Generation: 1,
				Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
					Replicas: 1,
					Image:    testRunnerImage,
					Storage: workspacesv1alpha1.PersistentStorageSpec{
						Size:       resource.MustParse("1Gi"),
						VolumeMode: ptr.To(corev1.PersistentVolumeBlock),
					},
				},
			}

			cli := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(pool).
				WithObjects(pool).
				Build()

			reconciler := &WorkspaceWarmPoolReconciler{
				Client:    cli,
				APIReader: cli,
				Scheme:    scheme,
				Config: workspacetest.NewManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.Runtime.RCKubeImage = testRCKubeImage
				}),
			}

			_, err := reconciler.Reconcile(ctx, ctrl.Request{
				Namespace: testNamespace,
				Name:      pool.Name,
			})
			require.NoError(t, err)

			pods := new(corev1.PodList)
			require.NoError(t, cli.List(ctx, pods, client.InNamespace(testNamespace), client.MatchingLabels{
				warmpods.PoolNameLabel: pool.Name,
				warmpods.StateLabel:    warmpods.StateAvailable,
			}))
			require.Len(t, pods.Items, 1)
			assert.True(t, podspec.PodUsesBlockHomeVolume(&pods.Items[0]))

			homePVC := new(corev1.PersistentVolumeClaim)
			require.NoError(t, cli.Get(ctx, types.NamespacedName{
				Namespace: testNamespace,
				Name:      workspaceobj.PodHomeClaimName(&pods.Items[0]),
			}, homePVC))
			require.NotNil(t, homePVC.Spec.VolumeMode)
			assert.Equal(t, corev1.PersistentVolumeBlock, *homePVC.Spec.VolumeMode)
		})

		t.Run("HomeVolumeModeRolloutChangeRecyclesIdlePods", func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()

			fsCfg := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
runtime:
  runnerImage: example.com/rc-runner:v1
  rcKubeImage: example.com/rc-kube:v1
rollouts:
  homeVolumeMode:
    default: Filesystem
`)
			blockCfg := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
runtime:
  runnerImage: example.com/rc-runner:v1
  rcKubeImage: example.com/rc-kube:v1
rollouts:
  homeVolumeMode:
    default: Block
`)

			store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, fsCfg, "rv-1")
			require.NoError(t, err)

			pool := &workspacesv1alpha1.WorkspaceWarmPool{
				Name:       "pool-rollover",
				Namespace:  testNamespace,
				UID:        "pool-rollover-uid",
				Generation: 1,
				Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
					Replicas: 1,
					Storage: workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("1Gi"),
					},
				},
			}

			cli := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(pool).
				WithObjects(pool).
				Build()

			reconciler := &WorkspaceWarmPoolReconciler{
				Client:    cli,
				APIReader: cli,
				Scheme:    scheme,
				Config:    store,
			}

			_, err = reconciler.Reconcile(ctx, ctrl.Request{
				Namespace: testNamespace,
				Name:      pool.Name,
			})
			require.NoError(t, err)

			pods := new(corev1.PodList)
			require.NoError(t, cli.List(ctx, pods, client.InNamespace(testNamespace), client.MatchingLabels{
				warmpods.PoolNameLabel: pool.Name,
				warmpods.StateLabel:    warmpods.StateAvailable,
			}))
			require.Len(t, pods.Items, 1)
			oldPodName := pods.Items[0].Name
			assert.False(t, podspec.PodUsesBlockHomeVolume(&pods.Items[0]))

			// Flip rollouts.homeVolumeMode from Filesystem to Block and reconcile.
			_, err = store.ReloadFromYAML(blockCfg, "rv-2")
			require.NoError(t, err)

			_, err = reconciler.Reconcile(ctx, ctrl.Request{
				Namespace: testNamespace,
				Name:      pool.Name,
			})
			require.NoError(t, err)

			podsAfter := new(corev1.PodList)
			require.NoError(t, cli.List(ctx, podsAfter, client.InNamespace(testNamespace), client.MatchingLabels{
				warmpods.PoolNameLabel: pool.Name,
				warmpods.StateLabel:    warmpods.StateAvailable,
			}))
			require.Len(t, podsAfter.Items, 1)
			assert.NotEqual(t, oldPodName, podsAfter.Items[0].Name, "stale Filesystem warm Pod must be recycled")
			assert.True(t, podspec.PodUsesBlockHomeVolume(&podsAfter.Items[0]), "replacement warm Pod must use Block home volume")
		})
	})

	t.Run("scales and replenishes after claim", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)

		pool := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:       "pool-dind",
			Namespace:  testNamespace,
			UID:        "pool-uid-1",
			Generation: 1,
			Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
				Replicas: 2,
				Image:    testRunnerImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("1Gi"),
				},
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("1"),
						corev1.ResourceMemory: resource.MustParse("2Gi"),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("1"),
						corev1.ResourceMemory: resource.MustParse("2Gi"),
					},
				},
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
			},
		}

		ws := &workspacesv1alpha1.Workspace{
			Name:      "ws-fast",
			Namespace: testNamespace,
			UID:       "ws-uid-1",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image:       testRunnerImage,
				WarmPoolRef: &workspacesv1alpha1.LocalReference{Name: pool.Name},
				Storage:     &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
				Docker:      &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("2"),
						corev1.ResourceMemory: resource.MustParse("4Gi"),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("2"),
						corev1.ResourceMemory: resource.MustParse("4Gi"),
					},
				},
			},
		}

		cli := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(pool, ws).
			WithObjects(pool, ws).
			Build()

		store := workspacetest.NewManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
			cfg.Runtime.RCKubeImage = testRCKubeImage
			cfg.Runtime.PodLevelResources = new(true)
			cfg.Docker.AllowUnsafeDefaultRuntime = new(true)
			cfg.Docker.DinDImage = testWarmPoolDinDImage
			cfg.Docker.Lazy = new(true)
		})

		poolReconciler := &WorkspaceWarmPoolReconciler{
			Client:    cli,
			APIReader: cli,
			Scheme:    scheme,
			Config:    store,
		}

		// 1. Reconcile pool -> creates 2 warm Pods + 2 Home PVCs with PodLevelResources.
		_, err := poolReconciler.Reconcile(ctx, ctrl.Request{
			Namespace: testNamespace,
			Name:      pool.Name,
		})
		require.NoError(t, err)

		pods := new(corev1.PodList)
		require.NoError(t, cli.List(ctx, pods, client.InNamespace(testNamespace), client.MatchingLabels{
			warmpods.PoolNameLabel: pool.Name,
			warmpods.StateLabel:    warmpods.StateAvailable,
		}))
		require.Len(t, pods.Items, 2)
		require.NotNil(t, pods.Items[0].Spec.Resources, "warm Pod uses PodLevelResources")

		// 2. Verify ws-fast compatibility and simulate claim of one Ready warm Pod.
		readyPod := pods.Items[0].DeepCopy()
		readyPod.Status.Phase = corev1.PodRunning
		readyPod.Status.Conditions = []corev1.PodCondition{
			{
				Type:   corev1.PodReady,
				Status: corev1.ConditionTrue,
			},
		}
		require.NoError(t, cli.Status().Update(ctx, readyPod))

		platform, err := podspec.Resolve(podspec.Target{OS: corev1.Linux})
		require.NoError(t, err)

		wsResolved := plannedWarmWorkspace(t, ws, platform, testRunnerImage, resolveWorkspaceConfigFromStore(store, ws))
		assert.True(t, workspaceobj.WarmPodMatchesWorkspace(readyPod, wsResolved, ws.Spec.Resources))

		simulateWarmPodClaim(t, cli, ws, readyPod)

		// 3. Reconcile pool again -> replenishes back to 2 available warm Pods without touching claimed Pod.
		_, err = poolReconciler.Reconcile(ctx, ctrl.Request{
			Namespace: testNamespace,
			Name:      pool.Name,
		})
		require.NoError(t, err)

		availableAfter := new(corev1.PodList)
		require.NoError(t, cli.List(ctx, availableAfter, client.InNamespace(testNamespace), client.MatchingLabels{
			warmpods.PoolNameLabel: pool.Name,
			warmpods.StateLabel:    warmpods.StateAvailable,
		}))
		assert.Len(t, availableAfter.Items, 2)

		claimedPod := new(corev1.Pod)
		require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(readyPod), claimedPod))
		assert.True(t, metav1.IsControlledBy(claimedPod, ws))
		assert.Equal(t, warmpods.StateClaimed, claimedPod.Labels[warmpods.StateLabel])
	})

	t.Run("rolls over the Kata block template", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)

		kataRC := "kata-clh-runtime-rs"
		pool := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:       "pool-kata",
			Namespace:  testNamespace,
			UID:        "pool-kata-uid",
			Generation: 1,
			Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
				Replicas: 1,
				Image:    testRunnerImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("1Gi"),
				},
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("2"),
						corev1.ResourceMemory: resource.MustParse("2Gi"),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("2"),
						corev1.ResourceMemory: resource.MustParse("2Gi"),
					},
				},
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
			},
		}

		wsMismatch := &workspacesv1alpha1.Workspace{
			Name:      "ws-kata-4c",
			Namespace: testNamespace,
			UID:       "ws-4c-uid",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Docker:      &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
				Image:       testRunnerImage,
				WarmPoolRef: &workspacesv1alpha1.LocalReference{Name: pool.Name},
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("1Gi"),
				},
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("4"),
						corev1.ResourceMemory: resource.MustParse("4Gi"),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("4"),
						corev1.ResourceMemory: resource.MustParse("4Gi"),
					},
				},
			},
		}

		wsMatch := &workspacesv1alpha1.Workspace{
			Name:      "ws-kata-2c",
			Namespace: testNamespace,
			UID:       "ws-2c-uid",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image:       testRunnerImage,
				WarmPoolRef: &workspacesv1alpha1.LocalReference{Name: pool.Name},
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("1Gi"),
				},
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("2"),
						corev1.ResourceMemory: resource.MustParse("2Gi"),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("2"),
						corev1.ResourceMemory: resource.MustParse("2Gi"),
					},
				},
			},
		}

		cli := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(pool, wsMismatch, wsMatch).
			WithObjects(pool, wsMismatch, wsMatch).
			Build()

		store := workspacetest.NewManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
			cfg.Runtime.RCKubeImage = testRCKubeImage
			cfg.Runtime.PodLevelResources = new(true)
			cfg.Docker.RuntimeClass = kataRC
			cfg.Docker.StorageClass = testBlockStorageClass
			cfg.Docker.StorageVolumeMode = "block"
			cfg.Docker.DinDImage = "docker:27-dind"
		})

		poolReconciler := &WorkspaceWarmPoolReconciler{
			Client:    cli,
			APIReader: cli,
			Scheme:    scheme,
			Config:    store,
		}

		_, err := poolReconciler.Reconcile(ctx, ctrl.Request{
			Namespace: testNamespace,
			Name:      pool.Name,
		})
		require.NoError(t, err)

		pods := new(corev1.PodList)
		require.NoError(t, cli.List(ctx, pods, client.InNamespace(testNamespace), client.MatchingLabels{
			warmpods.PoolNameLabel: pool.Name,
		}))
		require.Len(t, pods.Items, 1)

		warmPod := pods.Items[0].DeepCopy()
		require.NotNil(t, warmPod.Spec.RuntimeClassName)
		assert.Equal(t, kataRC, *warmPod.Spec.RuntimeClassName)

		dockerPVCName := workspaceobj.PodDockerClaimName(warmPod)
		require.NotEmpty(t, dockerPVCName, "Kata warm Pod pre-creates Block Docker PVC")

		dockerPVC := new(corev1.PersistentVolumeClaim)
		require.NoError(t, cli.Get(ctx, types.NamespacedName{
			Namespace: testNamespace,
			Name:      dockerPVCName,
		}, dockerPVC))
		require.NotNil(t, dockerPVC.Spec.VolumeMode)
		assert.Equal(t, corev1.PersistentVolumeBlock, *dockerPVC.Spec.VolumeMode)

		platform, err := podspec.Resolve(podspec.Target{OS: corev1.Linux})
		require.NoError(t, err)

		// Mismatched 4C Workspace must NOT match the 2C Kata warm Pod.
		mismatchResolved := plannedWarmWorkspace(t, wsMismatch, platform, testRunnerImage, resolveWorkspaceConfigFromStore(store, wsMismatch))
		assert.False(t, workspaceobj.WarmPodMatchesWorkspace(warmPod, mismatchResolved, wsMismatch.Spec.Resources), "Kata warm Pod with mismatched resources must not match")

		// Matching 2C Workspace matches the Kata warm Pod.
		matchResolved := plannedWarmWorkspace(t, wsMatch, platform, testRunnerImage, resolveWorkspaceConfigFromStore(store, wsMatch))
		assert.True(t, workspaceobj.WarmPodMatchesWorkspace(warmPod, matchResolved, wsMatch.Spec.Resources))

		simulateWarmPodClaim(t, cli, wsMatch, warmPod)

		// Replenish + update pool image -> stale idle Pod is recycled and replaced.
		_, err = poolReconciler.Reconcile(ctx, ctrl.Request{
			Namespace: testNamespace,
			Name:      pool.Name,
		})
		require.NoError(t, err)

		freshPool := new(workspacesv1alpha1.WorkspaceWarmPool)
		require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(pool), freshPool))
		freshPool.Spec.Image = "example.com/rc-runner:v2"
		require.NoError(t, cli.Update(ctx, freshPool))

		_, err = poolReconciler.Reconcile(ctx, ctrl.Request{
			Namespace: testNamespace,
			Name:      pool.Name,
		})
		require.NoError(t, err)

		available := new(corev1.PodList)
		require.NoError(t, cli.List(ctx, available, client.InNamespace(testNamespace), client.MatchingLabels{
			warmpods.PoolNameLabel: pool.Name,
			warmpods.StateLabel:    warmpods.StateAvailable,
		}))
		require.Len(t, available.Items, 1)
		assert.Equal(t, "example.com/rc-runner:v2", available.Items[0].Spec.Containers[0].Image)

		// Claimed Pod and its Docker Block PVC remain untouched by template rollover.
		claimedDockerPVC := new(corev1.PersistentVolumeClaim)
		require.NoError(t, cli.Get(ctx, types.NamespacedName{
			Namespace: testNamespace,
			Name:      dockerPVCName,
		}, claimedDockerPVC))
		assert.True(t, metav1.IsControlledBy(claimedDockerPVC, wsMatch))
	})

	t.Run("scales down non-ready Pods first and publishes Ready condition", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		pool := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:       "pool-scaledown",
			Namespace:  testNamespace,
			UID:        "pool-scaledown-uid",
			Generation: 2,
			Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
				Replicas: 2,
				Image:    testRunnerImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("1Gi"),
				},
			},
		}

		kube := k8stest.NewFakeClientBuilder(t, pool).
			WithStatusSubresource(pool).
			Build()

		reconciler := &WorkspaceWarmPoolReconciler{
			Client:    kube,
			APIReader: kube,
			Scheme:    kube.Scheme(),
			Config: workspacetest.NewManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.RCKubeImage = testRCKubeImage
			}),
		}

		// Create 2 warm Pods; none are Ready yet -> Warming condition.
		_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pool)})
		require.NoError(t, err)

		updated := new(workspacesv1alpha1.WorkspaceWarmPool)
		require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(pool), updated))
		assert.Equal(t, int32(2), updated.Status.TotalReplicas)
		assert.Equal(t, int32(0), updated.Status.ReadyReplicas)

		readyCond := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, readyCond)
		assert.Equal(t, metav1.ConditionFalse, readyCond.Status)
		assert.Equal(t, "Warming", readyCond.Reason)

		// Mark only one Pod Ready, then scale down to 1 -> must keep the Ready Pod.
		pods := new(corev1.PodList)
		require.NoError(t, kube.List(ctx, pods, client.InNamespace(testNamespace)))
		require.Len(t, pods.Items, 2)

		readyPod := pods.Items[1].DeepCopy()
		readyPod.Status.Phase = corev1.PodRunning
		readyPod.Status.Conditions = []corev1.PodCondition{
			{
				Type:   corev1.PodReady,
				Status: corev1.ConditionTrue,
			},
		}
		require.NoError(t, kube.Status().Update(ctx, readyPod))

		updated.Spec.Replicas = 1
		require.NoError(t, kube.Update(ctx, updated))

		_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pool)})
		require.NoError(t, err)

		remainingPods := new(corev1.PodList)
		require.NoError(t, kube.List(ctx, remainingPods, client.InNamespace(testNamespace)))
		require.Len(t, remainingPods.Items, 1)
		assert.Equal(t, readyPod.Name, remainingPods.Items[0].Name, "scale-down must preserve the Ready Pod")

		require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(pool), updated))
		assert.Equal(t, int32(1), updated.Status.TotalReplicas)
		assert.Equal(t, int32(1), updated.Status.ReadyReplicas)

		readyCond = meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, readyCond)
		assert.Equal(t, metav1.ConditionTrue, readyCond.Status)
		assert.Equal(t, workspacesv1alpha1.WorkspaceConditionReady, readyCond.Reason)
	})

	t.Run("reports a RuntimeDefinition rejection", func(t *testing.T) {
		t.Parallel()

		// ROOT CAUSE:
		//
		// WorkspaceWarmPoolReconciler.Reconcile previously called planRuntimeDefinition
		// inside createWarmPod per replica and returned an error on capability
		// rejections, leaving pool.Status stuck with stale Ready=True while
		// error-looping.
		//
		// Planning once at the top of Reconcile publishes Ready=False with the
		// rejection reason and returns nil error.
		t.Run("publishes Ready=False on RuntimeDefinition rejection without error-looping", func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			pool := &workspacesv1alpha1.WorkspaceWarmPool{
				Name:       "pool-sysbox-block",
				Namespace:  testNamespace,
				UID:        "pool-sysbox-block-uid",
				Generation: 2,
				Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
					Replicas:         2,
					Image:            testRunnerImage,
					RuntimeClassName: ptr.To(testSysboxRuntimeClass),
					Storage: workspacesv1alpha1.PersistentStorageSpec{
						Size:       resource.MustParse("1Gi"),
						VolumeMode: ptr.To(corev1.PersistentVolumeBlock),
					},
				},
				Status: workspacesv1alpha1.WorkspaceWarmPoolStatus{
					ObservedGeneration: 1,
					TotalReplicas:      2,
					ReadyReplicas:      2,
					Conditions: []metav1.Condition{
						{
							Type:               workspacesv1alpha1.WorkspaceConditionReady,
							Status:             metav1.ConditionTrue,
							Reason:             workspacesv1alpha1.WorkspaceConditionReady,
							Message:            "2/2 warm Pods ready",
							ObservedGeneration: 1,
						},
					},
				},
			}

			kube := k8stest.NewFakeClientBuilder(t, pool).
				WithStatusSubresource(pool).
				Build()

			reconciler := &WorkspaceWarmPoolReconciler{
				Client:    kube,
				APIReader: kube,
				Scheme:    kube.Scheme(),
				Config: workspacetest.NewManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.Runtime.RCKubeImage = testRCKubeImage
				}),
			}

			res, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pool)})
			require.NoError(t, err)
			assert.Equal(t, ctrl.Result{}, res)

			updated := new(workspacesv1alpha1.WorkspaceWarmPool)
			require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(pool), updated))
			assert.Equal(t, int64(2), updated.Status.ObservedGeneration)
			assert.Equal(t, int32(0), updated.Status.TotalReplicas)
			assert.Equal(t, int32(0), updated.Status.ReadyReplicas)

			ready := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			require.NotNil(t, ready)
			assert.Equal(t, metav1.ConditionFalse, ready.Status)
			assert.Equal(t, workspaceobj.ReasonIncompatibleRuntimeCapabilities, ready.Reason)
			assert.Contains(t, ready.Message, "volumeMode=Block")

			pods := new(corev1.PodList)
			require.NoError(t, kube.List(ctx, pods, client.InNamespace(testNamespace)))
			assert.Empty(t, pods.Items)
		})

		t.Run("scales down existing idle Pods and PVCs even when planning is rejected", func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			pool := &workspacesv1alpha1.WorkspaceWarmPool{
				Name:       "pool-rejected-scaledown",
				Namespace:  testNamespace,
				UID:        "pool-rejected-scaledown-uid",
				Generation: 3,
				Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
					Replicas:         0,
					Image:            testRunnerImage,
					RuntimeClassName: ptr.To(testSysboxRuntimeClass),
					Storage: workspacesv1alpha1.PersistentStorageSpec{
						Size:       resource.MustParse("1Gi"),
						VolumeMode: ptr.To(corev1.PersistentVolumeBlock),
					},
				},
			}
			idlePVC := &corev1.PersistentVolumeClaim{
				Name:      "pool-rejected-scaledown-home-1",
				Namespace: testNamespace,
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       "WorkspaceWarmPool",
						Name:       pool.Name,
						UID:        pool.UID,
						Controller: ptr.To(true),
					},
				},
			}
			idlePod := &corev1.Pod{
				Name:            "pool-rejected-scaledown-pod-1",
				Namespace:       testNamespace,
				OwnerReferences: poolOwnerReferences(pool),
				Labels: map[string]string{
					warmpods.PoolNameLabel: pool.Name,
					warmpods.StateLabel:    warmpods.StateAvailable,
				},
				Spec: corev1.PodSpec{
					Volumes: []corev1.Volume{
						{
							Name: podspec.HomeVolumeName,
							PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
								ClaimName: idlePVC.Name,
							},
						},
					},
					Containers: []corev1.Container{
						{
							Name:  workspaceobj.RuntimeContainerName,
							Image: testRunnerImage,
						},
					},
				},
			}

			kube := k8stest.NewFakeClientBuilder(t, pool, idlePod, idlePVC).
				WithStatusSubresource(pool).
				Build()

			reconciler := &WorkspaceWarmPoolReconciler{
				Client:    kube,
				APIReader: kube,
				Scheme:    kube.Scheme(),
				Config: workspacetest.NewManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.Runtime.RCKubeImage = testRCKubeImage
				}),
			}

			res, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pool)})
			require.NoError(t, err)
			assert.Equal(t, ctrl.Result{}, res)

			pods := new(corev1.PodList)
			require.NoError(t, kube.List(ctx, pods, client.InNamespace(testNamespace)))
			assert.Empty(t, pods.Items, "scale-down must still delete idle Pods on planning rejection")

			pvcs := new(corev1.PersistentVolumeClaimList)
			require.NoError(t, kube.List(ctx, pvcs, client.InNamespace(testNamespace)))
			assert.Empty(t, pvcs.Items, "scale-down must still delete idle PVCs on planning rejection")

			updated := new(workspacesv1alpha1.WorkspaceWarmPool)
			require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(pool), updated))
			ready := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			require.NotNil(t, ready)
			assert.Equal(t, metav1.ConditionFalse, ready.Status)
			assert.Equal(t, workspaceobj.ReasonIncompatibleRuntimeCapabilities, ready.Reason)
		})

		t.Run("allows custom privileged Docker RuntimeDefinition when --docker-runtime-class is empty", func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			customRC := "custom-vm"
			rd := k8stest.AcceptRuntimeDefinition(&configsv1alpha1.RuntimeDefinition{
				Name: "custom-vm-dind",
				Spec: configsv1alpha1.RuntimeDefinitionSpec{
					Match: configsv1alpha1.RuntimeDefinitionMatch{
						RuntimeClasses: []string{customRC},
					},
					Capabilities: &runtimedef.Capabilities{
						Docker: &runtimedef.DockerCapability{
							Privileged: &runtimedef.DockerCapabilityPrivileged{},
						},
					},
				},
			})
			pool := &workspacesv1alpha1.WorkspaceWarmPool{
				Name:       "pool-custom-dind",
				Namespace:  testNamespace,
				UID:        "pool-custom-dind-uid",
				Generation: 1,
				Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
					Replicas:         1,
					Image:            testRunnerImage,
					RuntimeClassName: ptr.To(customRC),
					Docker:           &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
					Storage: workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("1Gi"),
					},
				},
			}

			kube := k8stest.NewFakeClientBuilder(t, rd, pool).
				WithStatusSubresource(pool).
				Build()

			reconciler := &WorkspaceWarmPoolReconciler{
				Client:    kube,
				APIReader: kube,
				Scheme:    kube.Scheme(),
				Config: workspacetest.NewManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.Runtime.RCKubeImage = testRCKubeImage
				}),
			}

			_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pool)})
			require.NoError(t, err)

			pods := new(corev1.PodList)
			require.NoError(t, kube.List(ctx, pods, client.InNamespace(testNamespace)))
			require.Len(t, pods.Items, 1)
			require.NotNil(t, pods.Items[0].Spec.RuntimeClassName)
			assert.Equal(t, customRC, *pods.Items[0].Spec.RuntimeClassName)
		})
	})

	t.Run("builds Pods that match a Workspace runtime", func(t *testing.T) {
		t.Parallel()

		baseResources := corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("2"),
				corev1.ResourceMemory: resource.MustParse("4Gi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("2"),
				corev1.ResourceMemory: resource.MustParse("4Gi"),
			},
		}

		biggerResources := corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("4"),
				corev1.ResourceMemory: resource.MustParse("8Gi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("4"),
				corev1.ResourceMemory: resource.MustParse("8Gi"),
			},
		}

		newResolved := func(t *testing.T, ws *workspacesv1alpha1.Workspace, cfg workspaceobj.ReconciledManagerConfig) *workspaceobj.ResolvedWorkspace {
			t.Helper()

			rt, err := podspec.Resolve(podspec.Target{OS: corev1.Linux})
			require.NoError(t, err)

			res := &workspaceobj.ResolvedWorkspace{
				Runtime: rt,
				Image:   testRunnerImage,
			}
			cfg = newTestWorkspaceManagerConfig(t, ws, func(c *managerconfig.ManagerConfig) {
				c.Docker.RuntimeClass = cfg.Docker.RuntimeClass
				if cfg.Docker.AllowUnsafeDefaultRuntime {
					c.Docker.AllowUnsafeDefaultRuntime = new(true)
				}
			})
			res.ManagerConfig = cfg

			plan, err := cfg.PlanRuntimeDefinitionForWorkspace(ws, res, nil, false)
			require.NoError(t, err)
			require.NotNil(t, plan)

			res.RuntimeDef = plan

			return res
		}

		// newWarmPod returns a warm Pod whose Pod Manifest records the plan of
		// resolved, as the pool renders it for a Workspace that resolves the
		// same plan.
		newWarmPod := func(resolved *workspaceobj.ResolvedWorkspace, rcName string, hostUsers *bool, withDocker bool, dockerPrivileged bool, res corev1.ResourceRequirements) *corev1.Pod {
			// The default runtime decides UnsafePrivileged and Sysbox
			// decides Unprivileged.
			mode := runtimedef.DockerModeUnset
			if withDocker {
				mode = lo.Ternary(dockerPrivileged, runtimedef.DockerModeUnsafePrivileged, runtimedef.DockerModeUnprivileged)
			}

			args := warmManifestArgs(t, resolved.RuntimeDef.RuntimeFingerprint(), mode)
			pod := &corev1.Pod{
				Spec: corev1.PodSpec{
					HostUsers: hostUsers,
					Containers: []corev1.Container{
						{
							Name:      workspaceobj.RuntimeContainerName,
							Image:     testRunnerImage,
							Resources: res,
							Args:      args,
						},
					},
				},
			}
			if rcName != "" {
				pod.Spec.RuntimeClassName = ptr.To(rcName)
			}

			if withDocker {
				sc := &corev1.SecurityContext{
					RunAsNonRoot: ptr.To(false),
				}
				if dockerPrivileged {
					sc.Privileged = ptr.To(true)
				}

				runtimeRes, dockerRes := podspec.SplitDockerResources(res)
				pod.Spec.Containers[0].Resources = runtimeRes
				pod.Spec.InitContainers = []corev1.Container{
					{
						Name:            podspec.DockerContainerName,
						SecurityContext: sc,
						Resources:       dockerRes,
						Args:            append(slices.Clone(args), "--", "dockerd"),
					},
				}
			}

			return pod
		}

		// ROOT CAUSE:
		//
		// warmPodMatchesWorkspace previously gated its RuntimeClass check on
		// workspace.Spec.RuntimeClassName != nil || mgrCfg.defaultRuntimeClassName != ""
		// and skipped checks when wantRC == "". As a result, Docker-supplied
		// RuntimeClasses bypassed the check and default-runtime Workspaces could
		// adopt Kata or Sysbox warm Pods. It also omitted HostUsers and DinD
		// Privileged parity checks and hardcoded the Kata resize heuristic instead
		// of reading RuntimeDefinition.SupportsInPlaceResize().
		//
		// Unconditionally comparing RuntimeClassName, HostUsers, DinD Privileged,
		// and RuntimeDefinition.SupportsInPlaceResize() rejects all mismatches.
		t.Run("rejects Docker-supplied RuntimeClass mismatch", func(t *testing.T) {
			t.Parallel()

			cfg := workspaceobj.ReconciledManagerConfig{
				Docker: workspaceobj.DockerConfig{RuntimeClass: testKataRuntimeClass},
			}
			ws := &workspacesv1alpha1.Workspace{
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image:  testRunnerImage,
					Docker: &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
				},
			}
			resolved := newResolved(t, ws, cfg)
			candidate := newWarmPod(resolved, "", nil, true, true, baseResources)

			assert.False(t, workspaceobj.WarmPodMatchesWorkspace(candidate, resolved, baseResources))
		})

		t.Run("treats omitted HostUsers and explicit hostUsers=true as compatible", func(t *testing.T) {
			t.Parallel()

			cfg := workspaceobj.ReconciledManagerConfig{}
			ws := &workspacesv1alpha1.Workspace{
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image: testRunnerImage,
				},
			}
			resolved := newResolved(t, ws, cfg)
			candidate := newWarmPod(resolved, "", ptr.To(true), false, false, baseResources)

			assert.True(t, workspaceobj.WarmPodMatchesWorkspace(candidate, resolved, baseResources))
		})

		t.Run("rejects default-runtime Workspace adopting Sysbox or Kata warm Pod", func(t *testing.T) {
			t.Parallel()

			cfg := workspaceobj.ReconciledManagerConfig{}
			ws := &workspacesv1alpha1.Workspace{
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image: testRunnerImage,
				},
			}
			resolved := newResolved(t, ws, cfg)

			kataCandidate := newWarmPod(resolved, testKataRuntimeClass, nil, false, false, baseResources)
			assert.False(t, workspaceobj.WarmPodMatchesWorkspace(kataCandidate, resolved, baseResources))

			sysboxCandidate := newWarmPod(resolved, testSysboxRuntimeClass, ptr.To(false), false, false, baseResources)
			assert.False(t, workspaceobj.WarmPodMatchesWorkspace(sysboxCandidate, resolved, baseResources))
		})

		t.Run("rejects mismatched HostUsers", func(t *testing.T) {
			t.Parallel()

			cfg := workspaceobj.ReconciledManagerConfig{}
			ws := &workspacesv1alpha1.Workspace{
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image:            testRunnerImage,
					RuntimeClassName: ptr.To(testSysboxRuntimeClass),
				},
			}
			resolved := newResolved(t, ws, cfg)

			// Sysbox expects hostUsers=false; a Pod with hostUsers=nil must not match.
			candidate := newWarmPod(resolved, testSysboxRuntimeClass, nil, false, false, baseResources)
			assert.False(t, workspaceobj.WarmPodMatchesWorkspace(candidate, resolved, baseResources))
		})

		t.Run("rejects mismatched DinD Privileged", func(t *testing.T) {
			t.Parallel()

			cfg := workspaceobj.ReconciledManagerConfig{}
			ws := &workspacesv1alpha1.Workspace{
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image:            testRunnerImage,
					RuntimeClassName: ptr.To(testSysboxRuntimeClass),
					Docker:           &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
				},
			}
			resolved := newResolved(t, ws, cfg)

			// Sysbox requires unprivileged DinD; a privileged docker sidecar must not match.
			privilegedCandidate := newWarmPod(resolved, testSysboxRuntimeClass, ptr.To(false), true, true, baseResources)
			assert.False(t, workspaceobj.WarmPodMatchesWorkspace(privilegedCandidate, resolved, baseResources))
		})

		t.Run("rejects mismatched CPU and memory on Sysbox whose resize behavior is Rebuild", func(t *testing.T) {
			t.Parallel()

			cfg := workspaceobj.ReconciledManagerConfig{}
			ws := &workspacesv1alpha1.Workspace{
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image:            testRunnerImage,
					RuntimeClassName: ptr.To(testSysboxRuntimeClass),
					Docker:           &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
				},
			}
			resolved := newResolved(t, ws, cfg)

			candidate := newWarmPod(resolved, testSysboxRuntimeClass, ptr.To(false), true, false, baseResources)
			assert.True(t, workspaceobj.WarmPodMatchesWorkspace(candidate, resolved, baseResources))
			assert.False(t, workspaceobj.WarmPodMatchesWorkspace(candidate, resolved, biggerResources))
		})
	})

	t.Run("enqueues previously matched namespaces when RuntimeDefinition narrows", func(t *testing.T) {
		t.Parallel()

		const (
			nsAlpha = "ns-alpha"
			nsBeta  = "ns-beta"
			nsGamma = "ns-gamma"
		)

		poolA := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:      "pool-a",
			Namespace: nsAlpha,
		}
		poolB := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:      "pool-b",
			Namespace: nsBeta,
		}
		poolC := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:      "pool-c",
			Namespace: nsGamma,
		}

		kube := k8stest.NewFakeClientBuilder(t, poolA, poolB, poolC).Build()
		reconciler := &WorkspaceWarmPoolReconciler{
			Client: kube,
		}

		oldDef := &configsv1alpha1.RuntimeDefinition{
			Name: "sysbox-override",
			Spec: configsv1alpha1.RuntimeDefinitionSpec{
				Match: configsv1alpha1.RuntimeDefinitionMatch{
					Namespaces: []string{
						nsAlpha,
						nsBeta,
					},
				},
			},
		}
		newDef := &configsv1alpha1.RuntimeDefinition{
			Name: "sysbox-override",
			Spec: configsv1alpha1.RuntimeDefinitionSpec{
				Match: configsv1alpha1.RuntimeDefinitionMatch{
					Namespaces: []string{
						nsAlpha,
					},
				},
			},
		}

		queue := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
		defer queue.ShutDown()

		watchHandler := reconcilex.NewWatchHandler(runtimedefinitionctrl.NamespaceMapper[workspacesv1alpha1.WorkspaceWarmPoolList](reconciler.Client))
		watchHandler.Update(t.Context(), event.UpdateEvent{
			ObjectOld: oldDef,
			ObjectNew: newDef,
		}, queue)

		var requests []reconcile.Request

		for queue.Len() > 0 {
			item, shutdown := queue.Get()
			if shutdown {
				break
			}

			requests = append(requests, item)
			queue.Done(item)
		}

		assert.ElementsMatch(t, []reconcile.Request{
			{NamespacedName: client.ObjectKeyFromObject(poolA)},
			{NamespacedName: client.ObjectKeyFromObject(poolB)},
		}, requests)
	})

	t.Run("rolls back created PVCs when warm Pod creation fails", func(t *testing.T) {
		t.Parallel()

		pool := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:       "pool-rollback",
			Namespace:  testNamespace,
			UID:        "pool-rollback-uid",
			Generation: 1,
			Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
				Replicas: 1,
				Image:    testRunnerImage,
				Docker:   &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("1Gi"),
				},
			},
		}

		cli := k8stest.NewFakeClientBuilder(t, pool).
			WithStatusSubresource(pool).
			WithInterceptorFuncs(interceptor.Funcs{
				Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
					if _, isPod := obj.(*corev1.Pod); isPod {
						return errors.New("injected pod create failure")
					}

					return c.Create(ctx, obj, opts...)
				},
			}).
			Build()

		reconciler := &WorkspaceWarmPoolReconciler{
			Client:    cli,
			APIReader: cli,
			Scheme:    cli.Scheme(),
			Config: workspacetest.NewManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.RCKubeImage = testRCKubeImage
				cfg.Docker.RuntimeClass = testKataRuntimeClass
				cfg.Docker.StorageClass = testBlockStorageClass
				cfg.Docker.StorageVolumeMode = "block"
				cfg.Docker.DinDImage = testWarmPoolDinDImage
			}),
		}

		_, err := reconciler.Reconcile(t.Context(), ctrl.Request{
			NamespacedName: client.ObjectKeyFromObject(pool),
		})
		require.ErrorContains(t, err, "injected pod create failure")

		pvcs := new(corev1.PersistentVolumeClaimList)
		require.NoError(t, cli.List(t.Context(), pvcs, client.InNamespace(pool.Namespace)))
		assert.Empty(t, pvcs.Items, "home and docker PVCs must be rolled back when warm Pod creation fails")
	})

	t.Run("preserves PVCs owned by another controller when deleting a warm Pod", func(t *testing.T) {
		t.Parallel()

		pool := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:       "pool-guard",
			Namespace:  testNamespace,
			UID:        "pool-guard-uid",
			Generation: 1,
			Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
				Replicas: 0,
				Image:    testRunnerImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("1Gi"),
				},
			},
		}
		foreignPVC := &corev1.PersistentVolumeClaim{
			Name:      "foreign-home",
			Namespace: testNamespace,
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       "Workspace",
					Name:       "ws-owner",
					UID:        "ws-owner-uid",
					Controller: ptr.To(true),
				},
			},
		}
		pod := &corev1.Pod{
			Name:            "pool-guard-pod-1",
			Namespace:       testNamespace,
			Labels:          availableLabels(pool),
			OwnerReferences: poolOwnerReferences(pool),
			Spec: corev1.PodSpec{
				Volumes: []corev1.Volume{
					{
						Name: podspec.HomeVolumeName,
						PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
							ClaimName: foreignPVC.Name,
						},
					},
				},
			},
		}

		cli := k8stest.NewFakeClientBuilder(t, pool, foreignPVC, pod).
			WithStatusSubresource(pool).
			Build()
		reconciler := &WorkspaceWarmPoolReconciler{
			Client: cli,
			Scheme: cli.Scheme(),
			Config: workspacetest.NewManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.RCKubeImage = testRCKubeImage
			}),
		}

		_, err := reconciler.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pool)})
		require.NoError(t, err)

		err = cli.Get(t.Context(), client.ObjectKeyFromObject(pod), new(corev1.Pod))
		require.True(t, apierrors.IsNotFound(err), "the surplus warm Pod is deleted")

		remaining := new(corev1.PersistentVolumeClaim)
		require.NoError(t, cli.Get(t.Context(), client.ObjectKeyFromObject(foreignPVC), remaining))
		assert.Equal(t, foreignPVC.Name, remaining.Name, "PVC owned by another controller must not be deleted")
	})

	t.Run("clamps negative replicas to zero and recycles terminal Pods", func(t *testing.T) {
		t.Parallel()

		pool := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:       "pool-terminal-neg",
			Namespace:  testNamespace,
			UID:        "pool-terminal-neg-uid",
			Generation: 1,
			Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
				Replicas: -3,
				Image:    testRunnerImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("1Gi"),
				},
			},
		}
		failedPod := &corev1.Pod{
			Name:            "pool-terminal-neg-pod-1",
			Namespace:       testNamespace,
			OwnerReferences: poolOwnerReferences(pool),
			Labels: map[string]string{
				warmpods.PoolNameLabel: pool.Name,
				warmpods.StateLabel:    warmpods.StateAvailable,
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodFailed,
			},
		}

		cli := k8stest.NewFakeClientBuilder(t, pool, failedPod).
			WithStatusSubresource(pool).
			Build()

		reconciler := &WorkspaceWarmPoolReconciler{
			Client:    cli,
			APIReader: cli,
			Scheme:    cli.Scheme(),
			Config: workspacetest.NewManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.RCKubeImage = testRCKubeImage
			}),
		}

		_, err := reconciler.Reconcile(t.Context(), ctrl.Request{
			NamespacedName: client.ObjectKeyFromObject(pool),
		})
		require.NoError(t, err)

		pods := new(corev1.PodList)
		require.NoError(t, cli.List(t.Context(), pods, client.InNamespace(pool.Namespace)))
		assert.Empty(t, pods.Items, "terminal warm Pod must be recycled")

		updated := new(workspacesv1alpha1.WorkspaceWarmPool)
		require.NoError(t, cli.Get(t.Context(), client.ObjectKeyFromObject(pool), updated))
		assert.Equal(t, int32(0), updated.Status.TotalReplicas)
		assert.Equal(t, int32(0), updated.Status.ReadyReplicas)

		readyCond := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, readyCond)
		assert.Equal(t, metav1.ConditionTrue, readyCond.Status)
	})

	t.Run("fails cleanly when manager config store is unconfigured", func(t *testing.T) {
		t.Parallel()

		pool := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:      "pool-no-config",
			Namespace: testNamespace,
			UID:       "pool-no-config-uid",
		}
		kube := k8stest.NewFakeClientBuilder(t, pool).
			WithStatusSubresource(pool).
			Build()

		reconciler := &WorkspaceWarmPoolReconciler{
			Client:    kube,
			APIReader: kube,
			Scheme:    kube.Scheme(),
		}

		_, err := reconciler.Reconcile(t.Context(), ctrl.Request{
			NamespacedName: client.ObjectKeyFromObject(pool),
		})
		require.ErrorContains(t, err, "manager config store")
	})
}

// dockerManifestArgs returns the Pod Manifest argument a Docker sidecar of
// mode is rendered with.
// warmManifestArgs returns the leading rc-kube run arguments of a warm Pod
// container: a Pod Manifest with fingerprint and, unless mode is unset, a
// Docker entry in mode.
func warmManifestArgs(t *testing.T, fingerprint string, mode runtimedef.DockerMode) []string {
	t.Helper()

	manifest := &podmanifest.Manifest{
		APIVersion:  podmanifest.APIVersion,
		Fingerprint: fingerprint,
	}
	if mode != runtimedef.DockerModeUnset {
		manifest.Docker = &podmanifest.Docker{Mode: mode, Socket: podspec.DockerSocketPath}
	}

	encoded, err := podmanifest.Encode(manifest)
	require.NoError(t, err)

	return []string{"--" + podmanifest.ManifestFlag + "=" + encoded}
}
