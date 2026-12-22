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

package workspace

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	testingclock "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/hotmountpods"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const testObjNamespace = "dev"

func TestWorkspaceDomainWrappers(t *testing.T) {
	t.Parallel()

	t.Run("pure predicates inspect wrapped objects without I/O", func(t *testing.T) {
		t.Parallel()

		linuxRT, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
		require.NoError(t, err)

		raw := &workspacesv1alpha1.Workspace{
			Name:      "demo",
			Namespace: testObjNamespace,
			UID:       types.UID("ws-uid"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
			},
		}
		ws := New(raw)
		ws.Plan = &workspaceobj.ResolvedWorkspace{
			Runtime: linuxRT,
		}

		assert.Equal(t, "demo", ws.Raw.Name)
		assert.Equal(t, testObjNamespace, ws.Raw.Namespace)
		assert.True(t, ws.DesiredSuspended())
		assert.True(t, ws.IsLinux())
		assert.False(t, ws.IsDarwin())

		ws.Pod = &corev1.Pod{
			Name:      "demo",
			Namespace: testObjNamespace,
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       "Workspace",
					Name:       raw.Name,
					UID:        raw.UID,
					Controller: new(true),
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
		assert.True(t, ws.PodOwned())

		ws.Plan.HomeClaimName = "home-pvc"
		ws.Home = &corev1.PersistentVolumeClaim{
			Name:   "home-pvc",
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		assert.True(t, ws.HomeBound())
	})
}

func TestHotMounterReadConsistencySeparation(t *testing.T) {
	t.Parallel()

	scheme := workspacetest.NewScheme(t)

	ws := &workspacesv1alpha1.Workspace{
		Name:      "hot-ws",
		Namespace: testObjNamespace,
		UID:       types.UID("hot-ws-uid"),
	}
	runtimePod := &corev1.Pod{
		Name:      ws.Name,
		Namespace: ws.Namespace,
		UID:       types.UID("runtime-uid"),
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

	staleHelper := &corev1.Pod{
		Name:       "hot-ws-helper",
		Namespace:  ws.Namespace,
		UID:        types.UID("helper-uid"),
		Finalizers: []string{"example.com/hold"},
		Labels: map[string]string{
			workspaceobj.WorkspaceManagedByLabel: ws.Name,
			hotmountpods.HelperLabel:             hotmountpods.LabelValue,
		},
		OwnerReferences: []metav1.OwnerReference{
			{
				APIVersion: workspacesv1alpha1.GroupVersion.String(),
				Kind:       "Workspace",
				Name:       ws.Name,
				UID:        ws.UID,
				Controller: new(true),
			},
		},
	}

	// Empty cache vs live API server that still contains staleHelper.
	cachedClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws).Build()
	liveClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, staleHelper).Build()

	cachedCounter := k8stest.NewCallCounter()
	liveCounter := k8stest.NewCallCounter()

	kube := reconcilex.NewKube(
		cachedCounter.Wrap(cachedClient),
		reconcilex.WithLiveReader(liveCounter.Wrap(liveClient)),
		reconcilex.WithScheme(scheme),
	)
	session := reconcilex.NewSession(t.Context(), kube)

	clk := testingclock.NewFakePassiveClock(time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC))
	mounter := NewHotMounter(clk, reconcilex.NewAdmissionRetries(reconcilex.WithAdmissionRetryClock(clk)))

	// Sync uses cached listings only (0 live reads in steady-state Running).
	err := mounter.Sync(session, ws, runtimePod, nil, false, "runner:test")
	require.NoError(t, err)
	assert.Zero(t, liveCounter.Snapshot().Reads(), "Sync must read only from informer cache")

	// RemoveAll uses live APIReader listings so stale cache misses never report teardown complete.
	removed, err := mounter.RemoveAll(session, ws, "runner:test")
	require.NoError(t, err)
	assert.False(t, removed, "RemoveAll must observe live helper Pods even when cache is empty")
	assert.Positive(t, liveCounter.Snapshot().Reads(), "RemoveAll must verify absence via live APIReader")
}

// ROOT CAUSE:
//
// Workspace.StampAdoptedTopology used runtimepods.Patch (non-optimistic merge
// patch) against a cached ws.Pod snapshot. When another writer advanced the
// live Pod's resourceVersion concurrently, StampAdoptedTopology blindly applied
// its merge patch and overwrote newer annotations instead of returning Conflict.
//
// Switching StampAdoptedTopology to runtimepods.PatchWithOptimisticLock causes
// stale snapshots to fail with a Conflict error so the controller requeues with
// a fresh Pod state, matching SyncPodMetadata and ReleaseOldWorktreeMounts.
func TestStampAdoptedTopology(t *testing.T) {
	t.Parallel()

	t.Run("returns conflict when live Pod resourceVersion advanced past cached snapshot", func(t *testing.T) {
		t.Parallel()

		scheme := workspacetest.NewScheme(t)
		raw := &workspacesv1alpha1.Workspace{
			Name:      "warm-ws",
			Namespace: testObjNamespace,
			UID:       types.UID("warm-ws-uid"),
		}
		pod := &corev1.Pod{
			Name:      "warm-pod-1",
			Namespace: testObjNamespace,
			Annotations: map[string]string{
				WarmPoolAdoptedTopologyPendingAnnotation: WarmPoolTopologyPendingValue,
			},
		}

		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(raw, pod).Build()
		session := reconcilex.NewSession(t.Context(), reconcilex.NewKube(kubeClient, reconcilex.WithScheme(scheme)))

		// Simulate a stale cached snapshot of ws.Pod before a concurrent write.
		staleSnapshot := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(t.Context(), client.ObjectKeyFromObject(pod), staleSnapshot))

		// Advance the live Pod's ResourceVersion via a concurrent annotation update.
		concurrent := staleSnapshot.DeepCopy()
		concurrent.Annotations["example.com/concurrent"] = "v2"
		concurrent.Annotations[workspaceobj.WorkspaceTopologyAnnotation] = "newer-topo"
		require.NoError(t, kubeClient.Update(t.Context(), concurrent))

		ws := New(raw)
		ws.Pod = staleSnapshot

		err := ws.StampAdoptedTopology(session, "stale-topo")
		require.Error(t, err, "StampAdoptedTopology must reject a stale cached Pod snapshot")
		assert.True(t, apierrors.IsConflict(err), "expected Conflict error, got: %v", err)

		live := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(t.Context(), client.ObjectKeyFromObject(pod), live))
		assert.Equal(t, "newer-topo", live.Annotations[workspaceobj.WorkspaceTopologyAnnotation])
		assert.Equal(t, "v2", live.Annotations["example.com/concurrent"])
	})

	t.Run("stamps topology and clears pending annotation when resourceVersion matches", func(t *testing.T) {
		t.Parallel()

		scheme := workspacetest.NewScheme(t)
		raw := &workspacesv1alpha1.Workspace{
			Name:      "warm-ws",
			Namespace: testObjNamespace,
			UID:       types.UID("warm-ws-uid"),
		}
		pod := &corev1.Pod{
			Name:      "warm-pod-2",
			Namespace: testObjNamespace,
			Annotations: map[string]string{
				WarmPoolAdoptedTopologyPendingAnnotation: WarmPoolTopologyPendingValue,
			},
		}

		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(raw, pod).Build()
		session := reconcilex.NewSession(t.Context(), reconcilex.NewKube(kubeClient, reconcilex.WithScheme(scheme)))

		current := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(t.Context(), client.ObjectKeyFromObject(pod), current))

		ws := New(raw)
		ws.Pod = current

		require.NoError(t, ws.StampAdoptedTopology(session, "expected-topo"))

		live := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(t.Context(), client.ObjectKeyFromObject(pod), live))
		assert.Equal(t, "expected-topo", live.Annotations[workspaceobj.WorkspaceTopologyAnnotation])
		_, stillPending := live.Annotations[WarmPoolAdoptedTopologyPendingAnnotation]
		assert.False(t, stillPending)
	})
}

func TestPodNeedsDevicesMount(t *testing.T) {
	t.Parallel()

	scheme := workspacetest.NewScheme(t)
	linuxRT, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
	require.NoError(t, err)

	darwinRT, err := rcplatform.Resolve(rcplatform.Target{OS: rcplatform.Darwin})
	require.NoError(t, err)

	const wsName = "ws-dev"

	secretWithDevice := func() *corev1.Secret {
		return &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      deviceobj.WorkspaceDevicesSecretName(wsName),
				Namespace: testObjNamespace,
			},
			Data: map[string][]byte{
				deviceobj.WorkspaceDevicesManifestKey: []byte(`{"devices":[{"name":"ios-dev"}]}`),
			},
		}
	}

	t.Run("returns false when Pod already mounts rc-devices", func(t *testing.T) {
		t.Parallel()

		raw := &workspacesv1alpha1.Workspace{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      wsName,
				Namespace: testObjNamespace,
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(secretWithDevice()).Build()
		session := reconcilex.NewSession(t.Context(), reconcilex.NewKube(kubeClient, reconcilex.WithScheme(scheme)))

		ws := New(raw)
		ws.Plan = &workspaceobj.ResolvedWorkspace{Runtime: linuxRT}
		ws.Pod = &corev1.Pod{
			Spec: corev1.PodSpec{
				Volumes: []corev1.Volume{{Name: rcplatform.DevicesVolumeName}},
			},
		}

		needed, checkErr := ws.PodNeedsDevicesMount(session)
		require.NoError(t, checkErr)
		assert.False(t, needed)
	})

	t.Run("returns false when devices Secret does not exist", func(t *testing.T) {
		t.Parallel()

		raw := &workspacesv1alpha1.Workspace{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      wsName,
				Namespace: testObjNamespace,
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
		session := reconcilex.NewSession(t.Context(), reconcilex.NewKube(kubeClient, reconcilex.WithScheme(scheme)))

		ws := New(raw)
		ws.Plan = &workspaceobj.ResolvedWorkspace{Runtime: linuxRT}
		ws.Pod = &corev1.Pod{}

		needed, checkErr := ws.PodNeedsDevicesMount(session)
		require.NoError(t, checkErr)
		assert.False(t, needed)
	})

	t.Run("returns false when devices Secret manifest is empty", func(t *testing.T) {
		t.Parallel()

		raw := &workspacesv1alpha1.Workspace{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      wsName,
				Namespace: testObjNamespace,
			},
		}
		emptySecret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      deviceobj.WorkspaceDevicesSecretName(wsName),
				Namespace: testObjNamespace,
			},
			Data: map[string][]byte{
				deviceobj.WorkspaceDevicesManifestKey: []byte(`{"devices":[]}`),
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(emptySecret).Build()
		session := reconcilex.NewSession(t.Context(), reconcilex.NewKube(kubeClient, reconcilex.WithScheme(scheme)))

		ws := New(raw)
		ws.Plan = &workspaceobj.ResolvedWorkspace{Runtime: linuxRT}
		ws.Pod = &corev1.Pod{}

		needed, checkErr := ws.PodNeedsDevicesMount(session)
		require.NoError(t, checkErr)
		assert.False(t, needed)
	})

	t.Run("returns true when Pod lacks rc-devices and Secret has attached device", func(t *testing.T) {
		t.Parallel()

		raw := &workspacesv1alpha1.Workspace{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      wsName,
				Namespace: testObjNamespace,
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(secretWithDevice()).Build()
		session := reconcilex.NewSession(t.Context(), reconcilex.NewKube(kubeClient, reconcilex.WithScheme(scheme)))

		ws := New(raw)
		ws.Plan = &workspaceobj.ResolvedWorkspace{Runtime: linuxRT}
		ws.Pod = &corev1.Pod{}

		needed, checkErr := ws.PodNeedsDevicesMount(session)
		require.NoError(t, checkErr)
		assert.True(t, needed)
	})

	t.Run("returns false on Darwin even when Secret has attached device", func(t *testing.T) {
		t.Parallel()

		raw := &workspacesv1alpha1.Workspace{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      wsName,
				Namespace: testObjNamespace,
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(secretWithDevice()).Build()
		session := reconcilex.NewSession(t.Context(), reconcilex.NewKube(kubeClient, reconcilex.WithScheme(scheme)))

		ws := New(raw)
		ws.Plan = &workspaceobj.ResolvedWorkspace{Runtime: darwinRT}
		ws.Pod = &corev1.Pod{}

		needed, checkErr := ws.PodNeedsDevicesMount(session)
		require.NoError(t, checkErr)
		assert.False(t, needed)
	})

	t.Run("returns false when devices Secret manifest is malformed", func(t *testing.T) {
		t.Parallel()

		raw := &workspacesv1alpha1.Workspace{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      wsName,
				Namespace: testObjNamespace,
			},
		}
		malformedSecret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      deviceobj.WorkspaceDevicesSecretName(wsName),
				Namespace: testObjNamespace,
			},
			Data: map[string][]byte{
				deviceobj.WorkspaceDevicesManifestKey: []byte("{invalid"),
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(malformedSecret).Build()
		session := reconcilex.NewSession(t.Context(), reconcilex.NewKube(kubeClient, reconcilex.WithScheme(scheme)))

		ws := New(raw)
		ws.Plan = &workspaceobj.ResolvedWorkspace{Runtime: linuxRT}
		ws.Pod = &corev1.Pod{}

		needed, checkErr := ws.PodNeedsDevicesMount(session)
		require.NoError(t, checkErr)
		assert.False(t, needed)
	})
}
