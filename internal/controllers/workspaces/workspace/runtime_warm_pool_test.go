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
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	warmpoolctrl "github.com/nekomeowww/rc/internal/controllers/workspaces/warmpool"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex/reconcilextest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

type warmClaimFixture struct {
	kube     client.WithWatch
	config   *managerconfig.Store
	pool     *workspacesv1alpha1.WorkspaceWarmPool
	ws       *workspacesv1alpha1.Workspace
	resolved *workspaceobj.ResolvedWorkspace
	pods     []corev1.Pod
}

func (f warmClaimFixture) reconciler(writer client.Client) *WorkspaceReconciler {
	return &WorkspaceReconciler{
		Client:    writer,
		APIReader: f.kube,
		Scheme:    f.kube.Scheme(),
		Config:    f.config,
	}
}

func newWarmClaimFixture(t *testing.T, replicas int32) warmClaimFixture {
	t.Helper()
	check := require.New(t)
	store := newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
		cfg.Runtime.RCKubeImage = testRCKubeImage
	})
	pool := &workspacesv1alpha1.WorkspaceWarmPool{
		Name:      "warm",
		Namespace: testNamespace,
		UID:       "pool-uid",
		Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
			Replicas: replicas,
			Image:    testRunnerImage,
			Storage:  workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
		},
	}
	ws := &workspacesv1alpha1.Workspace{
		Name:       "warm-client",
		Namespace:  testNamespace,
		UID:        "first-uid",
		Finalizers: []string{workspaceFinalizer},
		Spec: workspacesv1alpha1.WorkspaceSpec{
			Image:       testRunnerImage,
			WarmPoolRef: &workspacesv1alpha1.LocalReference{Name: pool.Name},
			Storage:     pool.Spec.Storage.DeepCopy(),
		},
	}
	kube := k8stest.NewFakeClientBuilder(t, pool, ws).
		WithStatusSubresource(pool).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
		Build()
	poolController := warmpoolctrl.WorkspaceWarmPoolReconciler{
		Client:    kube,
		APIReader: kube,
		Scheme:    kube.Scheme(),
		Config:    store,
	}
	_, err := poolController.Reconcile(t.Context(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(pool)})
	check.NoError(err)

	pods := new(corev1.PodList)
	check.NoError(kube.List(t.Context(), pods, client.InNamespace(testNamespace)))
	check.Len(pods.Items, int(replicas))

	for i := range pods.Items {
		pod := &pods.Items[i]
		pod.Status.Phase = corev1.PodRunning
		pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		check.NoError(kube.Status().Update(t.Context(), pod))
	}

	platform, err := podspec.Resolve(podspec.Target{OS: corev1.Linux})
	check.NoError(err)

	f := warmClaimFixture{
		kube:   kube,
		config: store,
		ws:     ws,
		pool:   pool,
		pods:   pods.Items,
	}
	f.resolved = plannedWarmWorkspace(t, ws, platform, testRunnerImage, resolveTestWorkspaceConfig(t, f.reconciler(kube), t.Context(), ws))

	return f
}

func tryClaimWarmPool(
	t *testing.T,
	ctx context.Context,
	r *WorkspaceReconciler,
	ws *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
) (bool, error) {
	t.Helper()

	claim, err := (&workspace.Workspace{Raw: ws, Plan: resolved}).TryClaimWarmPoolPod(ctx, clientWarmPoolAccess{ctx: ctx, r: r, owner: ws})
	if err != nil || claim == nil {
		return false, err
	}

	// Stands in for the status write at the end of the pass, which publishes
	// what StorageReady and RuntimeReady record for the claim.
	before := ws.DeepCopy()
	ws.Status.PodName = claim.PodName
	ws.Status.HomeVolumeClaimName = claim.HomeClaimName

	if ws.Status.RuntimeImage == "" {
		ws.Status.RuntimeImage = resolved.Image
	}

	err = r.Client.Status().Patch(ctx, ws, client.MergeFrom(before))
	if err != nil {
		return false, err
	}

	return true, nil
}

// clientWarmPoolAccess backs a direct claim call with the reconciler's
// clients. It adopts like reconcilex.Pass.Adopt, without the expectation.
type clientWarmPoolAccess struct {
	ctx   context.Context
	r     *WorkspaceReconciler
	owner *workspacesv1alpha1.Workspace
}

func (a clientWarmPoolAccess) ListPods(opts ...client.ListOption) ([]corev1.Pod, error) {
	list := new(corev1.PodList)

	err := a.r.List(a.ctx, list, opts...)
	if err != nil {
		return nil, err
	}

	return list.Items, nil
}

func (a clientWarmPoolAccess) GetClaimLive(key client.ObjectKey) (*corev1.PersistentVolumeClaim, error) {
	claim := new(corev1.PersistentVolumeClaim)

	err := a.r.APIReader.Get(a.ctx, key, claim)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}

	return claim, err
}

func (a clientWarmPoolAccess) AdoptPod(pod *corev1.Pod, mutate func(*corev1.Pod)) error {
	return a.adopt(pod, func() { mutate(pod) })
}

func (a clientWarmPoolAccess) AdoptClaim(claim *corev1.PersistentVolumeClaim, mutate func(*corev1.PersistentVolumeClaim)) error {
	return a.adopt(claim, func() { mutate(claim) })
}

func (a clientWarmPoolAccess) adopt(child client.Object, mutate func()) error {
	child.SetOwnerReferences(nil)

	err := controllerutil.SetControllerReference(a.owner, child, a.r.Scheme)
	if err != nil {
		return err
	}

	mutate()

	return a.r.Update(a.ctx, child)
}

func TestWarmPoolClaim(t *testing.T) {
	t.Parallel()

	t.Run("falls back without a matching Pod", func(t *testing.T) {
		t.Parallel()

		t.Run("empty pool provisions a new home", func(t *testing.T) {
			t.Parallel()
			f := newWarmClaimFixture(t, 0)
			ctx := t.Context()
			check := require.New(t)
			key := client.ObjectKeyFromObject(f.ws)
			_, err := f.reconciler(f.kube).Reconcile(ctx, reconcile.Request{NamespacedName: key})
			check.NoError(err)
			check.NoError(f.kube.Get(ctx, key, f.ws))
			check.NotEmpty(f.ws.Status.HomeVolumeClaimName)

			home := new(corev1.PersistentVolumeClaim)
			check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: f.ws.Status.HomeVolumeClaimName}, home))
			assert.True(t, metav1.IsControlledBy(home, f.ws))
		})

		for _, tc := range []struct {
			name   string
			change func(*testing.T, *warmClaimFixture)
		}{
			{
				name: "pod is running but not ready",
				change: func(t *testing.T, f *warmClaimFixture) {
					t.Helper()

					pod := &f.pods[0]
					pod.Status.Conditions[0].Status = corev1.ConditionFalse
					require.NoError(t, f.kube.Status().Update(t.Context(), pod))
				},
			},
			{
				name: "ready pod is being deleted",
				change: func(t *testing.T, f *warmClaimFixture) {
					t.Helper()

					pod := &f.pods[0]
					pod.Finalizers = []string{testHoldFinalizer}
					require.NoError(t, f.kube.Update(t.Context(), pod))
					require.NoError(t, f.kube.Delete(t.Context(), pod))
				},
			},
			{
				// ROOT CAUSE:
				// Comparing class names alone missed label-selected placement
				// requirements on Workspaces sharing a class with the pool.
				name: "same class but a different RuntimeDefinition placement",
				change: func(t *testing.T, f *warmClaimFixture) {
					t.Helper()

					f.ws.Labels = map[string]string{"tier": "scheduled"}
					cfg := resolveTestWorkspaceConfig(t, f.reconciler(f.kube), t.Context(), f.ws)
					def := *k8stest.AcceptRuntimeDefinition(&configsv1alpha1.RuntimeDefinition{
						Name: "scheduled-runtime",
						Spec: configsv1alpha1.RuntimeDefinitionSpec{
							Match: configsv1alpha1.RuntimeDefinitionMatch{Labels: map[string]string{"tier": "scheduled"}},
							Pod:   &runtimedef.PodRequirements{NodeSelector: map[string]string{"storage": "ssd"}},
						},
					})
					plan, err := cfg.PlanRuntimeDefinitionForWorkspace(f.ws, f.resolved, []configsv1alpha1.RuntimeDefinition{def}, false)
					require.NoError(t, err)
					require.Equal(t, "ssd", plan.Placement.NodeSelector["storage"])

					f.resolved.ManagerConfig = cfg
					f.resolved.RuntimeDef = plan
				},
			},
			{
				name: "different injected rc-kube image",
				change: func(t *testing.T, f *warmClaimFixture) {
					t.Helper()
					f.resolved.ManagerConfig = newTestWorkspaceManagerConfig(t, f.ws, func(cfg *managerconfig.ManagerConfig) {
						cfg.Runtime.RCKubeImage = "example.com/rc-kube:v2"
					})
				},
			},
			{
				name: "missing compatibility fingerprint",
				change: func(t *testing.T, f *warmClaimFixture) {
					t.Helper()

					pod := &f.pods[0]
					pod.Annotations = nil
					require.NoError(t, f.kube.Update(t.Context(), pod))
				},
			},
			{
				name:   "pod image differs",
				change: func(_ *testing.T, f *warmClaimFixture) { f.resolved.Image = "example.com/other:v2" },
			},
			{
				name: "workspace requires a Docker sidecar",
				change: func(t *testing.T, f *warmClaimFixture) {
					t.Helper()

					f.ws.Spec.Docker = &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true}
					cfg := newTestWorkspaceManagerConfig(t, f.ws, func(c *managerconfig.ManagerConfig) {
						c.Runtime.RCKubeImage = testRCKubeImage
						c.Docker.AllowUnsafeDefaultRuntime = new(true)
					})
					f.resolved = plannedWarmWorkspace(t, f.ws, f.resolved.Runtime, f.resolved.Image, cfg)
				},
			},
			{
				name: "workspace needs a data plane identity",
				change: func(_ *testing.T, f *warmClaimFixture) {
					f.ws.Spec.DataPlane = &workspacesv1alpha1.WorkspaceDataPlaneSpec{Enabled: true}
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				f := newWarmClaimFixture(t, 1)
				ctx := t.Context()
				check := require.New(t)
				verify := assert.New(t)
				tc.change(t, &f)

				pod := &f.pods[0]
				r := f.reconciler(f.kube)
				claimed, err := tryClaimWarmPool(t, ctx, r, f.ws, f.resolved)
				check.NoError(err)
				verify.False(claimed)
				check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(pod), pod))
				verify.True(metav1.IsControlledBy(pod, f.pool))
				verify.Equal(workspaceobj.WarmPoolStateAvailable, pod.Labels[workspaceobj.WarmPoolStateLabel])

				home := new(corev1.PersistentVolumeClaim)
				check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(pod)}, home))
				verify.True(metav1.IsControlledBy(home, f.pool))
			})
		}
	})

	t.Run("recovers an interrupted claim", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name           string
			failHomeUpdate bool
		}{
			{name: "status retry keeps the original pod and home"},
			{name: "retry finishes a failed home transfer", failHomeUpdate: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()
				check := require.New(t)
				verify := assert.New(t)
				f := newWarmClaimFixture(t, 2)
				failure := errors.New("injected write failure")
				writer := interceptor.NewClient(f.kube, interceptor.Funcs{
					Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
						if _, ok := obj.(*corev1.PersistentVolumeClaim); ok && tc.failHomeUpdate {
							return failure
						}

						return c.Update(ctx, obj, opts...)
					},
					SubResourcePatch: func(_ context.Context, _ client.Client, sub string, obj client.Object, _ client.Patch, _ ...client.SubResourcePatchOption) error {
						check.False(tc.failHomeUpdate, "status must wait for home adoption")

						const statusSubresource = "status"

						check.Equal(statusSubresource, sub)
						check.IsType(f.ws, obj)

						return failure
					},
				})
				rWriter := f.reconciler(writer)
				claimed, err := tryClaimWarmPool(t, ctx, rWriter, f.ws, f.resolved)
				check.ErrorIs(err, failure)
				verify.False(claimed)

				key := client.ObjectKeyFromObject(f.ws)
				check.NoError(f.kube.Get(ctx, key, f.ws))
				check.Empty(f.ws.Status.PodName)
				check.Empty(f.ws.Status.HomeVolumeClaimName)

				pods := new(corev1.PodList)
				selector := client.MatchingLabels{workspaceobj.WarmPoolStateLabel: warmPoolStateClaimed}
				check.NoError(f.kube.List(ctx, pods, selector))
				check.Len(pods.Items, 1)
				first := pods.Items[0]
				check.True(metav1.IsControlledBy(&first, f.ws))

				home := new(corev1.PersistentVolumeClaim)
				homeKey := client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(&first)}
				check.NoError(f.kube.Get(ctx, homeKey, home))

				if tc.failHomeUpdate {
					check.True(metav1.IsControlledBy(home, f.pool))
				} else {
					check.True(metav1.IsControlledBy(home, f.ws))
				}

				// A fresh reconciler has only the persisted ownership to recover from.
				// A new default must not disqualify a Pod already adopted on the first pass.
				f.resolved.Storage.StorageClassName = "new-default"
				rFresh := f.reconciler(f.kube)
				claimed, err = tryClaimWarmPool(t, ctx, rFresh, f.ws, f.resolved)
				check.NoError(err)
				check.True(claimed)
				check.NoError(f.kube.Get(ctx, key, f.ws))
				verify.Equal(first.Name, f.ws.Status.PodName)
				verify.Equal(home.Name, f.ws.Status.HomeVolumeClaimName)
				verify.Equal(testRunnerImage, f.ws.Status.RuntimeImage)
				check.NoError(f.kube.Get(ctx, homeKey, home))
				verify.True(metav1.IsControlledBy(home, f.ws))
				verify.Equal(warmPoolStateClaimed, home.Labels[workspaceobj.WarmPoolStateLabel])

				// Check the original spare by name so deletion cannot pass a claimed-count check.
				for i := range f.pods {
					spare := &f.pods[i]
					if spare.Name == first.Name {
						continue
					}

					spareHome := workspaceobj.PodHomeClaimName(spare)
					check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(spare), spare))
					verify.True(metav1.IsControlledBy(spare, f.pool))
					verify.Equal(workspaceobj.WarmPoolStateAvailable, spare.Labels[workspaceobj.WarmPoolStateLabel])
					verify.Equal(spareHome, workspaceobj.PodHomeClaimName(spare))
					verify.True(conditions.IsPodReady(spare))
					verify.Nil(spare.DeletionTimestamp)

					pvc := new(corev1.PersistentVolumeClaim)
					check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: spareHome}, pvc))
					verify.True(metav1.IsControlledBy(pvc, f.pool))
					verify.Equal(workspaceobj.WarmPoolStateAvailable, pvc.Labels[workspaceobj.WarmPoolStateLabel])
					verify.Nil(pvc.DeletionTimestamp)
				}
			})
		}
	})

	// ROOT CAUSE:
	//
	// finalizeWarmPodClaim checked the pool owner only for the Home PVC it
	// had read before adopting the Pod. PVCs it read itself (the Docker PVC,
	// and the Home PVC on a retry after an interrupted claim) were adopted
	// whatever controlled them: AdoptClaim cleared their owner references,
	// so deleting the Workspace would later garbage-collect another
	// workload's storage.
	//
	// The fix adopts a PVC only when the Workspace or the Pod's warm pool
	// controls it, and fails the claim otherwise.
	t.Run("does not adopt a foreign PVC on an interrupted claim", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		check := require.New(t)
		verify := assert.New(t)
		f := newWarmClaimFixture(t, 1)
		failure := errors.New("injected write failure")
		writer := interceptor.NewClient(f.kube, interceptor.Funcs{
			Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				if _, ok := obj.(*corev1.PersistentVolumeClaim); ok {
					return failure
				}

				return c.Update(ctx, obj, opts...)
			},
		})
		_, err := tryClaimWarmPool(t, ctx, f.reconciler(writer), f.ws, f.resolved)
		check.ErrorIs(err, failure)

		// Between the passes, the Home name is taken by another workload's PVC.
		homeKey := client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(&f.pods[0])}
		home := new(corev1.PersistentVolumeClaim)
		check.NoError(f.kube.Get(ctx, homeKey, home))
		check.NoError(f.kube.Delete(ctx, home))

		foreignOwner := metav1.OwnerReference{
			APIVersion: testForeignOwnerAPIVersion,
			Kind:       "StatefulSet",
			Name:       testForeignOwnerName,
			UID:        "other-app-uid",
			Controller: new(true),
		}
		foreign := &corev1.PersistentVolumeClaim{
			Name:            homeKey.Name,
			Namespace:       testNamespace,
			OwnerReferences: []metav1.OwnerReference{foreignOwner},
			Spec:            *home.Spec.DeepCopy(),
		}
		check.NoError(f.kube.Create(ctx, foreign))

		claimed, err := tryClaimWarmPool(t, ctx, f.reconciler(f.kube), f.ws, f.resolved)
		check.Error(err)
		verify.False(claimed)

		check.NoError(f.kube.Get(ctx, homeKey, foreign))
		verify.Equal([]metav1.OwnerReference{foreignOwner}, foreign.OwnerReferences, "a foreign PVC must keep its owner")
	})

	t.Run("handles a claim conflict", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name     string
			replicas int32
		}{
			{name: "a competing workspace wins the last pod", replicas: 1},
			{name: "a conflict leaves another pod available to claim", replicas: 2},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()
				check := require.New(t)
				verify := assert.New(t)
				f := newWarmClaimFixture(t, tc.replicas)
				winner := f.ws.DeepCopy()
				winner.Name = "contender"
				winner.UID = "second-uid"
				winner.ResourceVersion = ""
				check.NoError(f.kube.Create(ctx, winner))

				// Interleave the other claim between listing the pod and writing its resource version.
				var (
					staleWrite error
					contested  string
				)

				// Give the contender only the selected pod, independent of list order.
				other := f.reconciler(f.kube)
				other.APIReader = interceptor.NewClient(f.kube, interceptor.Funcs{
					List: func(ctx context.Context, reader client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
						err := reader.List(ctx, list, opts...)
						if err != nil {
							return err
						}

						if pods, ok := list.(*corev1.PodList); ok {
							pods.Items = slices.DeleteFunc(pods.Items, func(p corev1.Pod) bool {
								return p.Name != contested
							})
						}

						return nil
					},
				})

				writer := interceptor.NewClient(f.kube, interceptor.Funcs{
					Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
						if pod, ok := obj.(*corev1.Pod); ok && contested == "" {
							contested = pod.Name
							claimed, err := tryClaimWarmPool(t, ctx, other, winner, f.resolved)
							check.NoError(err)
							check.True(claimed)

							staleWrite = c.Update(ctx, obj, opts...)

							return staleWrite
						}

						return c.Update(ctx, obj, opts...)
					},
				})
				rWriter := f.reconciler(writer)
				claimed, err := tryClaimWarmPool(t, ctx, rWriter, f.ws, f.resolved)
				check.NoError(err)
				check.True(apierrors.IsConflict(staleWrite), "both workspaces must have selected the same pod")
				check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(f.ws), f.ws))
				check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(winner), winner))
				verify.Equal(contested, winner.Status.PodName)

				if tc.replicas == 1 {
					verify.False(claimed)
					verify.Empty(f.ws.Status.PodName)
					verify.Empty(f.ws.Status.HomeVolumeClaimName)
				} else {
					verify.True(claimed)
					verify.NotEqual(winner.Status.HomeVolumeClaimName, f.ws.Status.HomeVolumeClaimName)
				}

				for i := range f.pods {
					pod := &f.pods[i]

					owner := f.ws
					if pod.Name == contested {
						owner = winner
					}

					check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(pod), pod))
					verify.True(metav1.IsControlledBy(pod, owner))
					verify.Equal(pod.Name, owner.Status.PodName)

					home := new(corev1.PersistentVolumeClaim)
					check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(pod)}, home))
					verify.True(metav1.IsControlledBy(home, owner))
					verify.Equal(home.Name, owner.Status.HomeVolumeClaimName)
				}
			})
		}
	})

	// ROOT CAUSE:
	//
	// Warm claims checked the Home volume mode but ignored the StorageClass
	// selected for cold provisioning. An available Pod could therefore change
	// the class a Workspace received. Check the actual PVC before adopting the Pod.
	t.Run("matches the storage class", func(t *testing.T) {
		t.Parallel()

		const (
			bulk = "bulk"
			fast = "fast"
		)
		for _, tc := range []struct {
			name           string
			explicit       string
			managerDefault string
			warmClass      string
			wantClass      string
			wantWarm       bool
		}{
			{name: "explicit class rejects a different home", explicit: fast, warmClass: bulk, wantClass: fast},
			{name: "manager default rejects a different home", managerDefault: fast, warmClass: bulk, wantClass: fast},
			{name: "a required class rejects an unclassified home", explicit: fast, wantClass: fast},
			{name: "explicit class overrides the manager default", explicit: bulk, managerDefault: fast, warmClass: bulk, wantClass: bulk, wantWarm: true},
			{name: "manager default accepts a matching home", managerDefault: fast, warmClass: fast, wantClass: fast, wantWarm: true},
			{name: "an unspecified class accepts the pool home", warmClass: bulk, wantClass: bulk, wantWarm: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()
				check := require.New(t)
				verify := assert.New(t)
				f := newWarmClaimFixture(t, 1)
				r := f.reconciler(f.kube)

				if tc.managerDefault != "" {
					cfg := []byte(`apiVersion: config.rc.ayaka.io/v1alpha1
defaults:
  workspace:
    storage:
      storageClassName: ` + tc.managerDefault)
					store, err := managerconfig.NewStore(managerconfig.ManagerConfig{
						Runtime: managerconfig.RuntimeConfig{
							RCKubeImage:       testRCKubeImage,
							PodLevelResources: new(false),
							// The warm Pods of the fixture have the bus.
							HotMounts: new(true),
						},
					}, cfg, "rv-1")
					check.NoError(err)

					r.Config = store
				}

				pod := &f.pods[0]
				warmKey := client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(pod)}
				warm := new(corev1.PersistentVolumeClaim)
				check.NoError(f.kube.Get(ctx, warmKey, warm))
				// Simulate a class assigned at provisioning, absent from the pool template.
				if tc.warmClass != "" {
					warm.Spec.StorageClassName = &tc.warmClass
					check.NoError(f.kube.Update(ctx, warm))
				}

				key := client.ObjectKeyFromObject(f.ws)
				check.NoError(f.kube.Get(ctx, key, f.ws))
				f.ws.Spec.Storage.StorageClassName = tc.explicit
				check.NoError(f.kube.Update(ctx, f.ws))
				_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				check.NoError(err)
				check.NoError(f.kube.Get(ctx, key, f.ws))
				check.NotEmpty(f.ws.Status.HomeVolumeClaimName)

				home := new(corev1.PersistentVolumeClaim)
				check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: f.ws.Status.HomeVolumeClaimName}, home))
				verify.Equal(&tc.wantClass, home.Spec.StorageClassName)
				verify.True(metav1.IsControlledBy(home, f.ws))
				check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(pod), pod))

				if tc.wantWarm {
					verify.Equal(pod.Name, f.ws.Status.PodName)
					verify.Equal(warm.Name, home.Name)
					verify.True(metav1.IsControlledBy(pod, f.ws))

					return
				}

				verify.NotEqual(warm.Name, home.Name)
				verify.True(metav1.IsControlledBy(pod, f.pool))
				verify.Equal(workspaceobj.WarmPoolStateAvailable, pod.Labels[workspaceobj.WarmPoolStateLabel])
				check.NoError(f.kube.Get(ctx, warmKey, warm))
				verify.True(metav1.IsControlledBy(warm, f.pool))
				verify.Equal(workspaceobj.WarmPoolStateAvailable, warm.Labels[workspaceobj.WarmPoolStateLabel])
			})
		}
	})

	t.Run("selects a warm home", func(t *testing.T) {
		t.Parallel()

		const requiredClass = "fast"

		// ROOT CAUSE:
		//
		// Finalization fetched the matching Home again after Pod adoption.
		// Reuse the checked PVC and let its resource version guard the update.
		t.Run("skips an incompatible home and claims the next pod", func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			check := require.New(t)
			f := newWarmClaimFixture(t, 2)
			f.resolved.Storage.StorageClassName = requiredClass
			first, second := &f.pods[0], &f.pods[1]
			home := new(corev1.PersistentVolumeClaim)
			check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(second)}, home))
			home.Spec.StorageClassName = &f.resolved.Storage.StorageClassName
			check.NoError(f.kube.Update(ctx, home))

			// Present the incompatible Pod first regardless of the API's list order.
			var homeReads []string

			r := f.reconciler(f.kube)
			r.APIReader = interceptor.NewClient(f.kube, interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if _, ok := obj.(*corev1.PersistentVolumeClaim); ok {
						homeReads = append(homeReads, key.Name)
					}

					return c.Get(ctx, key, obj, opts...)
				},
				List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
					err := c.List(ctx, list, opts...)
					if err != nil {
						return err
					}

					if pods, ok := list.(*corev1.PodList); ok && len(pods.Items) == 2 && pods.Items[0].Name != first.Name {
						slices.Reverse(pods.Items)
					}

					return nil
				},
			})

			claimed, err := tryClaimWarmPool(t, ctx, r, f.ws, f.resolved)
			check.NoError(err)
			check.True(claimed)
			assert.Equal(t, []string{workspaceobj.PodHomeClaimName(first), home.Name}, homeReads)
			check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(f.ws), f.ws))
			assert.Equal(t, second.Name, f.ws.Status.PodName)
			assert.Equal(t, home.Name, f.ws.Status.HomeVolumeClaimName)
			check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(first), first))
			assert.True(t, metav1.IsControlledBy(first, f.pool))
		})

		for _, tc := range []struct {
			name        string
			terminating bool
		}{
			{name: "a missing home leaves the pod in the pool"},
			{name: "a terminating home cannot be claimed even if the class matches", terminating: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()
				check := require.New(t)
				f := newWarmClaimFixture(t, 1)
				f.resolved.Storage.StorageClassName = requiredClass
				pod := &f.pods[0]
				home := new(corev1.PersistentVolumeClaim)
				check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(pod)}, home))

				if tc.terminating {
					home.Spec.StorageClassName = &f.resolved.Storage.StorageClassName
					home.Finalizers = []string{"example.com/hold-home"}
					check.NoError(f.kube.Update(ctx, home))
				}

				check.NoError(f.kube.Delete(ctx, home))

				r := f.reconciler(f.kube)
				claimed, err := tryClaimWarmPool(t, ctx, r, f.ws, f.resolved)
				check.NoError(err)
				assert.False(t, claimed)
				check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(pod), pod))
				assert.True(t, metav1.IsControlledBy(pod, f.pool))
			})
		}

		t.Run("a home read error stops the claim before pod adoption", func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			check := require.New(t)
			f := newWarmClaimFixture(t, 1)
			f.resolved.Storage.StorageClassName = requiredClass
			pod := &f.pods[0]
			failure := errors.New("home lookup failed")
			r := f.reconciler(f.kube)
			r.APIReader = interceptor.NewClient(f.kube, interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if key.Name == workspaceobj.PodHomeClaimName(pod) {
						return failure
					}

					return c.Get(ctx, key, obj, opts...)
				},
			})

			claimed, err := tryClaimWarmPool(t, ctx, r, f.ws, f.resolved)
			check.ErrorIs(err, failure)
			assert.False(t, claimed)
			check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(pod), pod))
			assert.True(t, metav1.IsControlledBy(pod, f.pool))
		})
	})

	t.Run("handles a warm home conflict", func(t *testing.T) {
		t.Parallel()

		t.Run("retry reads the current home of the adopted pod", func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			check := require.New(t)
			f := newWarmClaimFixture(t, 1)
			f.resolved.Storage.StorageClassName = "fast"
			home := new(corev1.PersistentVolumeClaim)
			key := client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(&f.pods[0])}
			check.NoError(f.kube.Get(ctx, key, home))
			home.Spec.StorageClassName = &f.resolved.Storage.StorageClassName
			check.NoError(f.kube.Update(ctx, home))

			const concurrentValue = "updated"

			// Another writer changes the PVC between class validation and adoption.
			writer := interceptor.NewClient(f.kube, interceptor.Funcs{
				Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
					if _, ok := obj.(*corev1.Pod); ok {
						home.Labels["other-writer"] = concurrentValue
						check.NoError(c.Update(ctx, home))
					}

					return c.Update(ctx, obj, opts...)
				},
			})
			rWriter := f.reconciler(writer)
			claimed, err := tryClaimWarmPool(t, ctx, rWriter, f.ws, f.resolved)
			check.True(apierrors.IsConflict(err), "expected a PVC conflict, got %v", err)
			check.False(claimed)

			rFresh := f.reconciler(f.kube)
			claimed, err = tryClaimWarmPool(t, ctx, rFresh, f.ws, f.resolved)
			check.NoError(err)
			check.True(claimed)
			check.NoError(f.kube.Get(ctx, key, home))
			assert.True(t, metav1.IsControlledBy(home, f.ws))
			assert.Equal(t, concurrentValue, home.Labels["other-writer"])
		})
	})

	// ROOT CAUSE:
	// Checking only the Pod mount shape allowed a mismatched PVC to be adopted
	// when no storage class was requested. Check the live Home before adoption (#526).
	t.Run("matches the home volume mode", func(t *testing.T) {
		t.Parallel()

		f := newWarmClaimFixture(t, 1)
		pod := &f.pods[0]
		home := new(corev1.PersistentVolumeClaim)
		key := client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(pod)}
		require.NoError(t, f.kube.Get(t.Context(), key, home))
		home.Spec.VolumeMode = new(corev1.PersistentVolumeBlock)
		require.NoError(t, f.kube.Update(t.Context(), home))

		r := f.reconciler(f.kube)
		claimed, err := tryClaimWarmPool(t, t.Context(), r, f.ws, f.resolved)
		require.NoError(t, err)
		assert.False(t, claimed)
		require.NoError(t, f.kube.Get(t.Context(), client.ObjectKeyFromObject(pod), pod))
		assert.True(t, metav1.IsControlledBy(pod, f.pool))
	})
}

func TestClaimWarmPodPhase(t *testing.T) {
	t.Parallel()

	t.Run("claims no warm Pod before the Workspace is planned", func(t *testing.T) {
		t.Parallel()

		phase, err := NewClaimWarmPodPhase()(NewClaimWarmPodPhaseParams{})
		require.NoError(t, err)

		state := newPhaseTestState(t, newPhaseTestWorkspace())

		observed, err := phase.Act(state)
		require.NoError(t, err)
		assert.True(t, observed.IsZero())
		assert.Nil(t, state.warmClaim)
		assert.Empty(t, state.raw().Status.PodName)
	})
	// ROOT CAUSE:
	//
	// ClaimWarmPod, a housekeeping phase, wrote status.podName,
	// homeVolumeClaimName, runtimeImage, and runtime, which the phase table
	// gives to StorageReady and RuntimeReady.
	//
	// Act now only adopts the warm Pod and records the claim in the pass
	// state; the Observe steps of the owning phases publish it.
	t.Run("leaves status.podName and homeVolumeClaimName to their owning phases", func(t *testing.T) {
		t.Parallel()
		f := newWarmClaimFixture(t, 1)
		check := require.New(t)

		pass := reconcilextest.NewPassFromClient(t, f.kube, f.ws)
		state, err := f.reconciler(f.kube).newState(pass)
		check.NoError(err)

		resolvedPhase, err := NewRuntimeResolvedPhase()(NewRuntimeResolvedPhaseParams{})
		check.NoError(err)
		_, err = resolvedPhase.Observe(state)
		check.NoError(err)
		check.True(state.planned)

		claimPhase, err := NewClaimWarmPodPhase()(NewClaimWarmPodPhaseParams{})
		check.NoError(err)

		before := state.raw().Status.DeepCopy()
		_, err = claimPhase.Act(state)
		check.NoError(err)
		check.NotNil(state.warmClaim)
		assert.Equal(t, before, &state.raw().Status, "ClaimWarmPod owns no status field")

		archiver, mounter, retries := newPhaseTestCollaborators(t)
		storagePhase, err := NewStoragePhase()(NewStoragePhaseParams{Archiver: archiver, AdmissionRetries: retries})
		check.NoError(err)
		_, err = storagePhase.Observe(state)
		check.NoError(err)
		assert.Equal(t, state.warmClaim.HomeClaimName, state.raw().Status.HomeVolumeClaimName)

		runtimePhase, err := NewRuntimePhase()(NewRuntimePhaseParams{Archiver: archiver, HotMounter: mounter, AdmissionRetries: retries})
		check.NoError(err)
		_, err = runtimePhase.Observe(state)
		check.NoError(err)
		assert.Equal(t, state.warmClaim.PodName, state.raw().Status.PodName)
		assert.Equal(t, state.ws.Plan.Image, state.raw().Status.RuntimeImage)
		assert.NotNil(t, state.raw().Status.Runtime)
	})
}
