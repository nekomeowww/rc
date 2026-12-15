package workspaces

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
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
)

type warmClaimFixture struct {
	kube     client.WithWatch
	pool     *workspacesv1alpha1.WorkspaceWarmPool
	ws       *workspacesv1alpha1.Workspace
	resolved *resolvedWorkspace
	pods     []corev1.Pod
}

func newWarmClaimFixture(t *testing.T, replicas int32) warmClaimFixture {
	t.Helper()
	check := require.New(t)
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
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		Build()
	poolController := WorkspaceWarmPoolReconciler{
		Client:      kube,
		APIReader:   kube,
		Scheme:      kube.Scheme(),
		RunnerImage: testRunnerImage,
		RCKubeImage: testRCKubeImage,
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

	platform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
	check.NoError(err)

	return warmClaimFixture{
		kube:     kube,
		ws:       ws,
		pool:     pool,
		pods:     pods.Items,
		resolved: &resolvedWorkspace{runtime: platform, image: testRunnerImage},
	}
}

func (f warmClaimFixture) reconciler(writer client.Client) *WorkspaceReconciler {
	return &WorkspaceReconciler{
		Client:      writer,
		APIReader:   f.kube,
		Scheme:      f.kube.Scheme(),
		RunnerImage: testRunnerImage,
		RCKubeImage: testRCKubeImage,
	}
}

func TestWarmPoolFallback(t *testing.T) {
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
				pod.Finalizers = []string{"example.com/hold"}
				require.NoError(t, f.kube.Update(t.Context(), pod))
				require.NoError(t, f.kube.Delete(t.Context(), pod))
			},
		},
		{
			name:   "pod image differs",
			change: func(_ *testing.T, f *warmClaimFixture) { f.resolved.image = "example.com/other:v2" },
		},
		{
			name: "workspace requires a Docker sidecar",
			change: func(_ *testing.T, f *warmClaimFixture) {
				f.ws.Spec.Docker = &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true}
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
			claimed, err := f.reconciler(f.kube).tryClaimWarmPoolPod(ctx, f.ws, f.resolved)
			check.NoError(err)
			verify.False(claimed)
			check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(pod), pod))
			verify.True(metav1.IsControlledBy(pod, f.pool))
			verify.Equal(warmPoolStateAvailable, pod.Labels[warmPoolStateLabel])

			home := new(corev1.PersistentVolumeClaim)
			check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: podHomeClaimName(pod)}, home))
			verify.True(metav1.IsControlledBy(home, f.pool))
		})
	}
}

func TestWarmPoolClaimRecovery(t *testing.T) {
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
				SubResourceUpdate: func(_ context.Context, _ client.Client, sub string, obj client.Object, _ ...client.SubResourceUpdateOption) error {
					check.False(tc.failHomeUpdate, "status must wait for home adoption")

					const statusSubresource = "status"

					check.Equal(statusSubresource, sub)
					check.IsType(f.ws, obj)

					return failure
				},
			})
			claimed, err := f.reconciler(writer).tryClaimWarmPoolPod(ctx, f.ws, f.resolved)
			check.ErrorIs(err, failure)
			verify.False(claimed)

			key := client.ObjectKeyFromObject(f.ws)
			check.NoError(f.kube.Get(ctx, key, f.ws))
			check.Empty(f.ws.Status.RuntimePodName)
			check.Empty(f.ws.Status.HomeVolumeClaimName)

			pods := new(corev1.PodList)
			selector := client.MatchingLabels{warmPoolStateLabel: warmPoolStateClaimed}
			check.NoError(f.kube.List(ctx, pods, selector))
			check.Len(pods.Items, 1)
			first := pods.Items[0]
			check.True(metav1.IsControlledBy(&first, f.ws))

			home := new(corev1.PersistentVolumeClaim)
			homeKey := client.ObjectKey{Namespace: testNamespace, Name: podHomeClaimName(&first)}
			check.NoError(f.kube.Get(ctx, homeKey, home))

			if tc.failHomeUpdate {
				check.True(metav1.IsControlledBy(home, f.pool))
			} else {
				check.True(metav1.IsControlledBy(home, f.ws))
			}

			// A fresh reconciler has only the persisted ownership to recover from.
			claimed, err = f.reconciler(f.kube).tryClaimWarmPoolPod(ctx, f.ws, f.resolved)
			check.NoError(err)
			check.True(claimed)
			check.NoError(f.kube.Get(ctx, key, f.ws))
			verify.Equal(first.Name, f.ws.Status.RuntimePodName)
			verify.Equal(home.Name, f.ws.Status.HomeVolumeClaimName)
			verify.Equal(testRunnerImage, f.ws.Status.RuntimeImage)
			check.NoError(f.kube.Get(ctx, homeKey, home))
			verify.True(metav1.IsControlledBy(home, f.ws))
			verify.Equal(warmPoolStateClaimed, home.Labels[warmPoolStateLabel])

			// Check the original spare by name so deletion cannot pass a claimed-count check.
			for i := range f.pods {
				spare := &f.pods[i]
				if spare.Name == first.Name {
					continue
				}

				spareHome := podHomeClaimName(spare)
				check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(spare), spare))
				verify.True(metav1.IsControlledBy(spare, f.pool))
				verify.Equal(warmPoolStateAvailable, spare.Labels[warmPoolStateLabel])
				verify.Equal(spareHome, podHomeClaimName(spare))
				verify.True(podReady(spare))
				verify.Nil(spare.DeletionTimestamp)

				pvc := new(corev1.PersistentVolumeClaim)
				check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: spareHome}, pvc))
				verify.True(metav1.IsControlledBy(pvc, f.pool))
				verify.Equal(warmPoolStateAvailable, pvc.Labels[warmPoolStateLabel])
				verify.Nil(pvc.DeletionTimestamp)
			}
		})
	}
}

func TestWarmPoolClaimConflict(t *testing.T) {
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
						claimed, err := other.tryClaimWarmPoolPod(ctx, winner, f.resolved)
						check.NoError(err)
						check.True(claimed)

						staleWrite = c.Update(ctx, obj, opts...)

						return staleWrite
					}

					return c.Update(ctx, obj, opts...)
				},
			})
			claimed, err := f.reconciler(writer).tryClaimWarmPoolPod(ctx, f.ws, f.resolved)
			check.NoError(err)
			check.True(apierrors.IsConflict(staleWrite), "both workspaces must have selected the same pod")
			check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(f.ws), f.ws))
			check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(winner), winner))
			verify.Equal(contested, winner.Status.RuntimePodName)

			if tc.replicas == 1 {
				verify.False(claimed)
				verify.Empty(f.ws.Status.RuntimePodName)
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
				verify.Equal(pod.Name, owner.Status.RuntimePodName)

				home := new(corev1.PersistentVolumeClaim)
				check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: podHomeClaimName(pod)}, home))
				verify.True(metav1.IsControlledBy(home, owner))
				verify.Equal(home.Name, owner.Status.HomeVolumeClaimName)
			}
		})
	}
}
