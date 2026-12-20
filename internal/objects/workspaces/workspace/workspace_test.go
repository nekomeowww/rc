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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	testingclock "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/hotmountpods"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

func TestVolumeBackedPrefixes(t *testing.T) {
	t.Parallel()

	t.Run("yields clone and replay prefixes while skipping image prefixes", func(t *testing.T) {
		t.Parallel()

		resolved := &workspaceobj.ResolvedWorkspace{
			Prefixes: []workspaceobj.PrefixEnvironment{
				{
					Pinned: workspacesv1alpha1.PinnedEnvironment{
						Name:            "clone-env",
						Materialization: workspacesv1alpha1.EnvironmentMaterializationClone,
					},
				},
				{
					Pinned: workspacesv1alpha1.PinnedEnvironment{
						Name:            "image-env",
						Materialization: workspacesv1alpha1.EnvironmentMaterializationImage,
					},
				},
				{
					Pinned: workspacesv1alpha1.PinnedEnvironment{
						Name:            "replay-env",
						Materialization: workspacesv1alpha1.EnvironmentMaterializationReplay,
					},
				},
			},
		}

		var names []string
		for prefix := range VolumeBackedPrefixes(resolved) {
			names = append(names, prefix.Pinned.Name)
		}

		assert.Equal(t, []string{"clone-env", "replay-env"}, names)
	})

	t.Run("handles nil plan and early break", func(t *testing.T) {
		t.Parallel()

		for range VolumeBackedPrefixes(nil) {
			t.Fatal("nil plan must yield nothing")
		}

		resolved := &workspaceobj.ResolvedWorkspace{
			Prefixes: []workspaceobj.PrefixEnvironment{
				{
					Pinned: workspacesv1alpha1.PinnedEnvironment{
						Name:            "first",
						Materialization: workspacesv1alpha1.EnvironmentMaterializationClone,
					},
				},
				{
					Pinned: workspacesv1alpha1.PinnedEnvironment{
						Name:            "second",
						Materialization: workspacesv1alpha1.EnvironmentMaterializationReplay,
					},
				},
			},
		}

		count := 0
		for range VolumeBackedPrefixes(resolved) {
			count++
			break
		}

		assert.Equal(t, 1, count)
	})
}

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
