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

package workspaces

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
)

const testWarmPoolDinDImage = "docker:28-dind"

func TestPodLevelResourcesPlanAndSpec(t *testing.T) {
	t.Parallel()

	t.Run("places CPU and memory on pod.Spec.Resources and leaves docker sidecar uncapped", func(t *testing.T) {
		t.Parallel()

		platform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
		require.NoError(t, err)

		pod, err := platform.WorkspacePod(rcplatform.WorkspacePodIntent{
			Metadata:          metav1.ObjectMeta{Name: "ws-plr", Namespace: testNamespace},
			Image:             testRunnerImage,
			HomeClaim:         "ws-plr-home",
			RCKubeImage:       testRCKubeImage,
			PodLevelResources: true,
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("2"),
					corev1.ResourceMemory: resource.MustParse("4Gi"),
					"nvidia.com/gpu":      resource.MustParse("1"),
				},
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("2"),
					corev1.ResourceMemory: resource.MustParse("4Gi"),
					"nvidia.com/gpu":      resource.MustParse("1"),
				},
			},
			Docker: &rcplatform.WorkspaceDockerPodConfig{
				Image: testWarmPoolDinDImage,
				Lazy:  true,
			},
		})
		require.NoError(t, err)
		require.NotNil(t, pod.Spec.Resources)
		assert.Equal(t, resource.MustParse("2"), pod.Spec.Resources.Requests[corev1.ResourceCPU])
		assert.Equal(t, resource.MustParse("4Gi"), pod.Spec.Resources.Limits[corev1.ResourceMemory])

		// Runtime container keeps only non-resizable GPU resource.
		rt := pod.Spec.Containers[0]
		assert.NotContains(t, rt.Resources.Requests, corev1.ResourceCPU)
		assert.NotContains(t, rt.Resources.Limits, corev1.ResourceMemory)
		assert.Equal(t, resource.MustParse("1"), rt.Resources.Limits["nvidia.com/gpu"])

		// Docker native sidecar shares the Pod-level cgroup pool without static split.
		var dockerSidecar *corev1.Container

		for i := range pod.Spec.InitContainers {
			if pod.Spec.InitContainers[i].Name == rcplatform.DockerContainerName {
				dockerSidecar = &pod.Spec.InitContainers[i]
			}
		}

		require.NotNil(t, dockerSidecar)
		assert.Empty(t, dockerSidecar.Resources.Requests)
		assert.Empty(t, dockerSidecar.Resources.Limits)

		// Plan in-place Pod-level resize.
		desired := corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("4"),
				corev1.ResourceMemory: resource.MustParse("8Gi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("4"),
				corev1.ResourceMemory: resource.MustParse("8Gi"),
			},
		}
		plan, found := planPodResourceResize(pod, desired)
		require.True(t, found)
		assert.True(t, plan.podLevel)
		assert.True(t, plan.needsResize)
		assert.Equal(t, resource.MustParse("4"), plan.desiredPod.Limits[corev1.ResourceCPU])
	})
}

func TestWorkspaceWarmPoolScaleAndClaim(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	scheme := k8stest.NewScheme(t)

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

	poolReconciler := &WorkspaceWarmPoolReconciler{
		Client:            cli,
		APIReader:         cli,
		Scheme:            scheme,
		RunnerImage:       testRunnerImage,
		RCKubeImage:       testRCKubeImage,
		PodLevelResources: true,
		Docker: DockerConfig{
			AllowUnsafeDefaultRuntime: true,
			DinDImage:                 testWarmPoolDinDImage,
			Lazy:                      true,
		},
	}

	// 1. Reconcile pool -> creates 2 warm Pods + 2 Home PVCs with PodLevelResources.
	_, err := poolReconciler.Reconcile(ctx, ctrl.Request{Namespace: testNamespace, Name: pool.Name})
	require.NoError(t, err)

	pods := new(corev1.PodList)
	require.NoError(t, cli.List(ctx, pods, client.InNamespace(testNamespace), client.MatchingLabels{
		warmPoolNameLabel:  pool.Name,
		warmPoolStateLabel: warmPoolStateAvailable,
	}))
	require.Len(t, pods.Items, 2)
	require.NotNil(t, pods.Items[0].Spec.Resources, "warm Pod uses PodLevelResources")

	// Mark one warm Pod Ready so it is eligible for claim.
	readyPod := pods.Items[0].DeepCopy()
	readyPod.Status.Phase = corev1.PodRunning
	readyPod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	require.NoError(t, cli.Status().Update(ctx, readyPod))

	// 2. Claim warm Pod for ws-fast.
	wsReconciler := &WorkspaceReconciler{
		Client:            cli,
		APIReader:         cli,
		Scheme:            scheme,
		RunnerImage:       testRunnerImage,
		RCKubeImage:       testRCKubeImage,
		PodLevelResources: true,
		Docker:            poolReconciler.Docker,
	}
	platform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
	require.NoError(t, err)

	claimed, err := wsReconciler.tryClaimWarmPoolPod(ctx, ws, plannedWarmWorkspace(t, ws, platform, testRunnerImage, wsReconciler.staticManagerConfig(ws)))
	require.NoError(t, err)
	require.True(t, claimed)

	updatedWS := new(workspacesv1alpha1.Workspace)
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(ws), updatedWS))
	assert.Equal(t, readyPod.Name, updatedWS.Status.RuntimePodName)
	assert.Equal(t, podHomeClaimName(readyPod), updatedWS.Status.HomeVolumeClaimName)

	adoptedPod := new(corev1.Pod)
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(readyPod), adoptedPod))
	assert.True(t, metav1.IsControlledBy(adoptedPod, ws))
	assert.Equal(t, warmPoolStateClaimed, adoptedPod.Labels[warmPoolStateLabel])
	assert.Equal(t, ws.Name, adoptedPod.Labels[workspaceManagedByLabel])

	// 3. Reconcile pool again -> replenishes back to 2 available warm Pods.
	_, err = poolReconciler.Reconcile(ctx, ctrl.Request{Namespace: testNamespace, Name: pool.Name})
	require.NoError(t, err)

	availableAfter := new(corev1.PodList)
	require.NoError(t, cli.List(ctx, availableAfter, client.InNamespace(testNamespace), client.MatchingLabels{
		warmPoolNameLabel:  pool.Name,
		warmPoolStateLabel: warmPoolStateAvailable,
	}))
	assert.Len(t, availableAfter.Items, 2)
}

func TestWorkspaceWarmPoolKataBlockAndTemplateRollover(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	scheme := k8stest.NewScheme(t)

	kataRC := "kata-clh-runtime-rs"
	pool := &workspacesv1alpha1.WorkspaceWarmPool{
		Name:       "pool-kata",
		Namespace:  testNamespace,
		UID:        "pool-kata-uid",
		Generation: 1,
		Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
			Replicas: 1,
			Image:    testRunnerImage,
			Storage:  workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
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
		Name: "ws-kata-4c", Namespace: testNamespace, UID: "ws-4c-uid",
		Spec: workspacesv1alpha1.WorkspaceSpec{
			Docker:      &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
			Image:       testRunnerImage,
			WarmPoolRef: &workspacesv1alpha1.LocalReference{Name: pool.Name},
			Storage:     &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("4"), corev1.ResourceMemory: resource.MustParse("4Gi")},
				Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("4"), corev1.ResourceMemory: resource.MustParse("4Gi")},
			},
		},
	}

	wsMatch := &workspacesv1alpha1.Workspace{
		Name: "ws-kata-2c", Namespace: testNamespace, UID: "ws-2c-uid",
		Spec: workspacesv1alpha1.WorkspaceSpec{
			Image:       testRunnerImage,
			WarmPoolRef: &workspacesv1alpha1.LocalReference{Name: pool.Name},
			Storage:     &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
			Docker:      &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("2Gi")},
				Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("2Gi")},
			},
		},
	}

	cli := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(pool, wsMismatch, wsMatch).
		WithObjects(pool, wsMismatch, wsMatch).
		Build()

	poolReconciler := &WorkspaceWarmPoolReconciler{
		Client:            cli,
		APIReader:         cli,
		Scheme:            scheme,
		RunnerImage:       testRunnerImage,
		RCKubeImage:       testRCKubeImage,
		PodLevelResources: true,
		Docker: DockerConfig{
			RuntimeClass:      kataRC,
			StorageClass:      "block-sc",
			StorageVolumeMode: "block",
			DinDImage:         "docker:27-dind",
		},
	}

	_, err := poolReconciler.Reconcile(ctx, ctrl.Request{Namespace: testNamespace, Name: pool.Name})
	require.NoError(t, err)

	pods := new(corev1.PodList)
	require.NoError(t, cli.List(ctx, pods, client.InNamespace(testNamespace), client.MatchingLabels{warmPoolNameLabel: pool.Name}))
	require.Len(t, pods.Items, 1)

	warmPod := pods.Items[0].DeepCopy()
	require.NotNil(t, warmPod.Spec.RuntimeClassName)
	assert.Equal(t, kataRC, *warmPod.Spec.RuntimeClassName)
	dockerPVCName := podDockerClaimName(warmPod)
	require.NotEmpty(t, dockerPVCName, "Kata warm Pod pre-creates Block Docker PVC")

	dockerPVC := new(corev1.PersistentVolumeClaim)
	require.NoError(t, cli.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: dockerPVCName}, dockerPVC))
	require.NotNil(t, dockerPVC.Spec.VolumeMode)
	assert.Equal(t, corev1.PersistentVolumeBlock, *dockerPVC.Spec.VolumeMode)

	// Mark warm Pod Ready.
	warmPod.Status.Phase = corev1.PodRunning
	warmPod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	require.NoError(t, cli.Status().Update(ctx, warmPod))

	wsReconciler := &WorkspaceReconciler{
		Client:            cli,
		APIReader:         cli,
		Scheme:            scheme,
		Docker:            poolReconciler.Docker,
		RCKubeImage:       poolReconciler.RCKubeImage,
		PodLevelResources: poolReconciler.PodLevelResources,
	}
	platform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
	require.NoError(t, err)

	// Mismatched 4C Workspace must NOT claim the 2C Kata warm Pod.
	claimed, err := wsReconciler.tryClaimWarmPoolPod(ctx, wsMismatch, plannedWarmWorkspace(t, wsMismatch, platform, testRunnerImage, wsReconciler.staticManagerConfig(wsMismatch)))
	require.NoError(t, err)
	assert.False(t, claimed, "Kata warm Pod with mismatched resources must not be claimed")

	// Matching 2C Workspace claims the Kata warm Pod AND adopts its Docker Block PVC.
	claimed, err = wsReconciler.tryClaimWarmPoolPod(ctx, wsMatch, plannedWarmWorkspace(t, wsMatch, platform, testRunnerImage, wsReconciler.staticManagerConfig(wsMatch)))
	require.NoError(t, err)
	require.True(t, claimed)

	adoptedDockerPVC := new(corev1.PersistentVolumeClaim)
	require.NoError(t, cli.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: dockerPVCName}, adoptedDockerPVC))
	assert.True(t, metav1.IsControlledBy(adoptedDockerPVC, wsMatch), "Docker Block PVC ownership transfers to Workspace")

	// Replenish + update pool image -> stale idle Pod is recycled and replaced.
	_, err = poolReconciler.Reconcile(ctx, ctrl.Request{Namespace: testNamespace, Name: pool.Name})
	require.NoError(t, err)

	freshPool := new(workspacesv1alpha1.WorkspaceWarmPool)
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(pool), freshPool))
	freshPool.Spec.Image = "example.com/rc-runner:v2"
	require.NoError(t, cli.Update(ctx, freshPool))

	_, err = poolReconciler.Reconcile(ctx, ctrl.Request{Namespace: testNamespace, Name: pool.Name})
	require.NoError(t, err)

	available := new(corev1.PodList)
	require.NoError(t, cli.List(ctx, available, client.InNamespace(testNamespace), client.MatchingLabels{
		warmPoolNameLabel:  pool.Name,
		warmPoolStateLabel: warmPoolStateAvailable,
	}))
	require.Len(t, available.Items, 1)
	assert.Equal(t, "example.com/rc-runner:v2", available.Items[0].Spec.Containers[0].Image)
}
