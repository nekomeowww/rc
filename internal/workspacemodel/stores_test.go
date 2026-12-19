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

package workspacemodel

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	testNamespace   = "default"
	testWarmPodName = "warm-pod-1"
	testSharedName  = "shared-name"
)

func newTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	return scheme
}

func newIndexedFakeClient(t *testing.T, scheme *runtime.Scheme, objs ...client.Object) client.Client {
	t.Helper()

	return fake.NewClientBuilder().
		WithScheme(scheme).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, ExecutionTargetIndex, func(obj client.Object) []string {
			return []string{obj.(*workspacesv1alpha1.WorkspaceExec).Spec.TargetRef.Name}
		}).
		WithObjects(objs...).
		Build()
}

func TestRuntimePodStore(t *testing.T) {
	t.Parallel()

	t.Run("a missing Secret leaves no partial Pod inputs and a retry observes its creation", func(t *testing.T) {
		t.Parallel()

		config := &corev1.ConfigMap{Name: "settings", Namespace: testNamespace}
		secret := &corev1.Secret{Name: "access", Namespace: testNamespace}
		reader := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(config).Build()
		store := NewRuntimePodStore(reconcilex.NewKube(reader))
		ws := &workspacesv1alpha1.Workspace{
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				ConfigMapRefs: []workspacesv1alpha1.LocalReference{{Name: config.Name}},
				SecretRefs:    []workspacesv1alpha1.LocalReference{{Name: secret.Name}},
			},
		}
		platform, err := rcplatform.Resolve(rcplatform.Target{})
		require.NoError(t, err)

		plan := &workspaceobj.RuntimePlan{
			Runtime:       platform,
			ManagerConfig: workspaceobj.ReconciledManagerConfig{ResolvedHomeConfig: new(managerconfig.ResolvedHomeConfig)},
		}
		sources, err := store.ResolvePodSources(t.Context(), ws, plan)
		rejection, ok := workspaceobj.AsPlanRejection(err)
		require.True(t, ok)
		require.Equal(t, "SecretNotFound", rejection.Reason)
		require.True(t, rejection.Retryable)
		require.Nil(t, sources)
		require.NoError(t, reader.Create(t.Context(), secret))
		sources, err = store.ResolvePodSources(t.Context(), ws, plan)
		require.NoError(t, err)

		deps := sources.Dependencies
		require.Len(t, deps.Volumes, 2)
		assert.Equal(t, config.Name, deps.Volumes[0].ConfigMap.Name)
		assert.Equal(t, secret.Name, deps.Volumes[1].Secret.SecretName)
		again, err := store.ResolvePodSources(t.Context(), ws, plan)
		require.NoError(t, err)
		assert.Equal(t, deps, again.Dependencies)
	})

	scheme := newTestScheme(t)
	ws := &workspacesv1alpha1.Workspace{
		Name:      "ws-a",
		Namespace: testNamespace,
		Status: workspacesv1alpha1.WorkspaceStatus{
			RuntimePodName: testWarmPodName,
		},
	}

	assert.Equal(t, types.NamespacedName{Namespace: testNamespace, Name: testWarmPodName}, RuntimePodKeyOf(ws))
	assert.Equal(t, types.NamespacedName{Namespace: testNamespace, Name: "ws-b"}, RuntimePodKeyOf(&workspacesv1alpha1.Workspace{
		Name:      "ws-b",
		Namespace: testNamespace,
	}))

	livePod := &corev1.Pod{
		Name:      testWarmPodName,
		Namespace: testNamespace,
		UID:       types.UID("pod-uid-live"),
		Labels: map[string]string{
			"source": "live",
		},
	}
	cachedPod := &corev1.Pod{
		Name:      testWarmPodName,
		Namespace: testNamespace,
		UID:       types.UID("pod-uid-cached"),
		Labels: map[string]string{
			"source": "cached",
		},
	}

	cachedClient := newIndexedFakeClient(t, scheme, cachedPod)
	liveClient := newIndexedFakeClient(t, scheme, livePod)
	kube := reconcilex.NewKube(cachedClient, reconcilex.WithLiveReader(liveClient), reconcilex.WithScheme(scheme))
	store := NewRuntimePodStore(kube)

	gotLive, err := store.GetOneOf(t.Context(), ws)
	require.NoError(t, err)
	assert.Equal(t, "live", gotLive.Labels["source"])

	gotCached, err := store.GetCachedOneOf(t.Context(), ws)
	require.NoError(t, err)
	assert.Equal(t, "cached", gotCached.Labels["source"])

	require.NoError(t, store.DeleteOneWithUID(t.Context(), gotCached))

	_, err = store.GetCachedOneOf(t.Context(), ws)
	assert.True(t, apierrors.IsNotFound(err))

	// Deleting an already-gone Pod ignores NotFound.
	require.NoError(t, store.DeleteOneWithUID(t.Context(), gotCached))
}

func TestExecStore(t *testing.T) {
	t.Parallel()

	scheme := newTestScheme(t)
	ws := &workspacesv1alpha1.Workspace{
		Name:      testSharedName,
		Namespace: testNamespace,
	}
	pod := &corev1.Pod{
		Name:      testSharedName,
		Namespace: testNamespace,
		UID:       types.UID("pod-uid-1"),
	}

	wsExecActive := &workspacesv1alpha1.WorkspaceExec{
		Name:      "exec-ws-active",
		Namespace: testNamespace,
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
				Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
				Name: testSharedName,
			},
		},
		Status: workspacesv1alpha1.WorkspaceExecStatus{
			Phase:          workspacesv1alpha1.WorkspaceExecPhaseRunning,
			RuntimePodName: testSharedName,
			RuntimePodUID:  "pod-uid-1",
		},
	}
	wsExecTerminal := &workspacesv1alpha1.WorkspaceExec{
		Name:      "exec-ws-done",
		Namespace: testNamespace,
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
				Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
				Name: testSharedName,
			},
		},
		Status: workspacesv1alpha1.WorkspaceExecStatus{
			Phase:          workspacesv1alpha1.WorkspaceExecPhaseSucceeded,
			RuntimePodName: testSharedName,
			RuntimePodUID:  "pod-uid-1",
		},
	}

	// Same target name but targeting a WorkspaceEnvironment, not the Workspace.
	envExecActive := &workspacesv1alpha1.WorkspaceExec{
		Name:      "exec-env-active",
		Namespace: testNamespace,
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
				Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
				Name: testSharedName,
			},
		},
		Status: workspacesv1alpha1.WorkspaceExecStatus{
			Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning,
		},
	}

	c := newIndexedFakeClient(t, scheme, wsExecActive, wsExecTerminal, envExecActive)
	kube := reconcilex.NewKube(c, reconcilex.WithLiveReader(c), reconcilex.WithScheme(scheme))
	store := NewExecStore(kube)

	wsItems, err := store.ListManyInWorkspace(t.Context(), ws)
	require.NoError(t, err)
	assert.Len(t, wsItems, 2)

	cachedWSItems, err := store.ListCachedManyInWorkspace(t.Context(), ws)
	require.NoError(t, err)
	assert.Len(t, cachedWSItems, 2)

	envItems, err := store.ListCachedManyInEnvironment(t.Context(), testNamespace, testSharedName)
	require.NoError(t, err)
	require.Len(t, envItems, 1)
	assert.Equal(t, "exec-env-active", envItems[0].Name)

	activeOnPod, err := store.HasActiveOnPod(t.Context(), ws, pod)
	require.NoError(t, err)
	assert.True(t, activeOnPod)

	activeOnOtherPod, err := store.HasActiveOnPod(t.Context(), ws, &corev1.Pod{
		Name: testSharedName,
		UID:  types.UID("other-uid"),
	})
	require.NoError(t, err)
	assert.False(t, activeOnOtherPod)

	activeInEnv, err := store.HasActiveInEnvironment(t.Context(), testNamespace, testSharedName)
	require.NoError(t, err)
	assert.True(t, activeInEnv)

	activeInMissingEnv, err := store.HasActiveInEnvironment(t.Context(), testNamespace, "other-env")
	require.NoError(t, err)
	assert.False(t, activeInMissingEnv)
}

func TestHotMountPodStore(t *testing.T) {
	t.Parallel()

	scheme := newTestScheme(t)
	ws := &workspacesv1alpha1.Workspace{
		Name:      "ws-hot",
		Namespace: testNamespace,
	}

	helper := &corev1.Pod{
		Name:      "ws-hot-hm-1",
		Namespace: testNamespace,
		Labels: map[string]string{
			WorkspaceManagedByLabel: ws.Name,
			HotMountHelperLabel:     HotMountLabelValue,
		},
	}
	cleanup := &corev1.Pod{
		Name:      "ws-hot-hm-1-clean",
		Namespace: testNamespace,
		Labels: map[string]string{
			WorkspaceManagedByLabel: ws.Name,
			HotMountCleanupLabel:    HotMountLabelValue,
		},
	}

	c := newIndexedFakeClient(t, scheme, helper, cleanup)
	kube := reconcilex.NewKube(c, reconcilex.WithLiveReader(c), reconcilex.WithScheme(scheme))
	store := NewHotMountPodStore(kube)

	helpers, err := store.ListManyHelpersOf(t.Context(), ws)
	require.NoError(t, err)
	require.Len(t, helpers, 1)
	assert.Equal(t, helper.Name, helpers[0].Name)

	cleanups, err := store.ListManyCleanupsOf(t.Context(), ws)
	require.NoError(t, err)
	require.Len(t, cleanups, 1)
	assert.Equal(t, cleanup.Name, cleanups[0].Name)
}

func TestWarmPoolStore(t *testing.T) {
	t.Parallel()

	scheme := newTestScheme(t)
	pool := &workspacesv1alpha1.WorkspaceWarmPool{
		Name:      "linux-pool",
		Namespace: testNamespace,
		UID:       types.UID("pool-uid-1"),
	}
	ws := &workspacesv1alpha1.Workspace{
		Name:      "ws-claim",
		Namespace: testNamespace,
		UID:       types.UID("ws-uid-1"),
	}

	availPod := &corev1.Pod{
		Name:      "warm-avail-1",
		Namespace: testNamespace,
		Labels: map[string]string{
			WarmPoolNameLabel:  pool.Name,
			WarmPoolStateLabel: WarmPoolStateAvailable,
		},
		Spec: corev1.PodSpec{
			Volumes: []corev1.Volume{
				{
					Name: homeVolumeName,
					PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
						ClaimName: "warm-avail-1-home",
					},
				},
				{
					Name: dockerDataVolumeName,
					PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
						ClaimName: "warm-avail-1-docker",
					},
				},
			},
		},
	}
	require.NoError(t, controllerutil.SetControllerReference(pool, availPod, scheme))

	poolHomePVC := &corev1.PersistentVolumeClaim{
		Name:      "warm-avail-1-home",
		Namespace: testNamespace,
	}
	require.NoError(t, controllerutil.SetControllerReference(pool, poolHomePVC, scheme))

	// Docker PVC owned by ws (simulates concurrent claim) must NOT be deleted by pool teardown.
	wsDockerPVC := &corev1.PersistentVolumeClaim{
		Name:      "warm-avail-1-docker",
		Namespace: testNamespace,
	}
	require.NoError(t, controllerutil.SetControllerReference(ws, wsDockerPVC, scheme))

	claimedPod := &corev1.Pod{
		Name:      "warm-claimed-1",
		Namespace: testNamespace,
		Labels: map[string]string{
			WorkspaceManagedByLabel: ws.Name,
			WarmPoolStateLabel:      WarmPoolStateClaimed,
		},
	}
	require.NoError(t, controllerutil.SetControllerReference(ws, claimedPod, scheme))

	c := newIndexedFakeClient(t, scheme, availPod, poolHomePVC, wsDockerPVC, claimedPod)
	kube := reconcilex.NewKube(c, reconcilex.WithLiveReader(c), reconcilex.WithScheme(scheme))
	store := NewWarmPoolStore(kube)

	available, err := store.ListManyAvailableIn(t.Context(), pool)
	require.NoError(t, err)
	require.Len(t, available, 1)
	assert.Equal(t, availPod.Name, available[0].Name)

	claimed, err := store.GetClaimedOneOf(t.Context(), ws)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	assert.Equal(t, claimedPod.Name, claimed.Name)
}

func TestGetCloneSource(t *testing.T) {
	t.Parallel()

	scheme := newTestScheme(t)
	env := &workspacesv1alpha1.WorkspaceEnvironment{
		Name:      "environment",
		Namespace: testNamespace,
		UID:       "environment-uid",
	}
	claim := &corev1.PersistentVolumeClaim{
		Name:      "revision",
		Namespace: testNamespace,
	}
	require.NoError(t, controllerutil.SetControllerReference(env, claim, scheme))

	t.Run("returns the owned revision with its actual mode", func(t *testing.T) {
		t.Parallel()

		block := claim.DeepCopy()
		block.Spec.VolumeMode = new(corev1.PersistentVolumeBlock)
		reader := newIndexedFakeClient(t, scheme, block)

		got, err := GetCloneSource(t.Context(), reader, env, claim.Name)
		require.NoError(t, err)
		assert.Equal(t, block.Spec.VolumeMode, got.Spec.VolumeMode)
	})

	t.Run("rejects an explicit mode conflicting with the implicit filesystem default", func(t *testing.T) {
		t.Parallel()

		requested := env.DeepCopy()
		requested.Spec.Storage.VolumeMode = new(corev1.PersistentVolumeBlock)
		reader := newIndexedFakeClient(t, scheme, claim)

		_, err := GetCloneSource(t.Context(), reader, requested, claim.Name)
		rej, ok := workspaceobj.AsPlanRejection(err)
		require.True(t, ok)
		assert.False(t, rej.Retryable)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimConflict, rej.Reason)
	})

	t.Run("only a missing named revision is retryable", func(t *testing.T) {
		t.Parallel()

		reader := newIndexedFakeClient(t, scheme)

		_, err := GetCloneSource(t.Context(), reader, env, "")
		rej, ok := workspaceobj.AsPlanRejection(err)
		require.True(t, ok)
		assert.False(t, rej.Retryable)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimLost, rej.Reason)

		_, err = GetCloneSource(t.Context(), reader, env, claim.Name)
		rej, ok = workspaceobj.AsPlanRejection(err)
		require.True(t, ok)
		assert.True(t, rej.Retryable)
		assert.Equal(t, workspaceobj.ReasonEnvironmentNotReady, rej.Reason)
	})
}
