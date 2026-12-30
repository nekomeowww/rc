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
	"strconv"
	"strings"
	"testing"

	"github.com/samber/lo"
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
	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/warmpods"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

func TestPodLevelResourcesPlanAndSpec(t *testing.T) {
	t.Parallel()

	t.Run("places CPU and memory on pod.Spec.Resources and leaves docker sidecar uncapped", func(t *testing.T) {
		t.Parallel()

		platform, err := podspec.Resolve(podspec.Target{OS: corev1.Linux})
		require.NoError(t, err)

		pod, err := platform.WorkspacePod(podspec.WorkspacePodIntent{
			Metadata: metav1.ObjectMeta{
				Name:      "ws-plr",
				Namespace: testNamespace,
			},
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
			Features: []runtimedef.EnabledFeature{{Name: runtimedef.FeatureDocker, Mode: string(runtimedef.DockerModePrivileged)}},
			Docker: &podspec.WorkspaceDockerPodConfig{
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
			if pod.Spec.InitContainers[i].Name == podspec.DockerContainerName {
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
		plan, found := workspaceobj.PlanPodResourceResize(pod, desired)
		require.True(t, found)
		assert.True(t, plan.PodLevel)
		assert.True(t, plan.NeedsResize)
		assert.Equal(t, resource.MustParse("4"), plan.DesiredPod.Limits[corev1.ResourceCPU])
	})
}

// manifestArg returns the --manifest argument of the container named name in
// pod, as rendered.
func manifestArg(t *testing.T, pod *corev1.Pod, name string) string {
	t.Helper()

	container, ok := lo.Find(append(pod.Spec.InitContainers, pod.Spec.Containers...), func(c corev1.Container) bool { return c.Name == name })
	require.True(t, ok, "pod %s has no %s container", pod.Name, name)

	arg, ok := lo.Find(container.Args, func(arg string) bool { return strings.HasPrefix(arg, "--"+podmanifest.ManifestFlag+"=") })
	require.True(t, ok, "container %s has no Pod Manifest", name)

	return arg
}

// TestCreateReplicaManifest checks section 7 of the Pod Modules design: two
// Workspaces that can claim the same warm Pod render byte-identical Pod
// Manifests, equal to the warm Pod's, in every rc-kube container.
func TestCreateReplicaManifest(t *testing.T) {
	t.Parallel()

	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte(`
runtime:
  runnerImage: example.com/rc-runner:v1
  rcKubeImage: example.com/rc-kube:v1
docker:
  runtimeClass: sysbox-runc
  dindImage: docker:28-dind
  lazy: true
defaults:
  workspace:
    docker:
      enabled: true
`), "rv-1")
	require.NoError(t, err)

	pool := &workspacesv1alpha1.WorkspaceWarmPool{
		Name:       "pool-docker",
		Namespace:  testNamespace,
		UID:        "pool-docker-uid",
		Generation: 1,
		Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
			Replicas: 1,
			Storage: workspacesv1alpha1.PersistentStorageSpec{
				Size: resource.MustParse("1Gi"),
			},
		},
	}

	scheme := workspacetest.NewScheme(t)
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

	_, err = reconciler.Reconcile(t.Context(), ctrl.Request{
		Namespace: testNamespace,
		Name:      pool.Name,
	})
	require.NoError(t, err)

	pods := new(corev1.PodList)
	require.NoError(t, cli.List(t.Context(), pods, client.InNamespace(testNamespace), client.MatchingLabels{warmpods.PoolNameLabel: pool.Name}))
	require.Len(t, pods.Items, 1)

	warmPod := &pods.Items[0]
	warmManifest := manifestArg(t, warmPod, podmanifest.RuntimeContainerName)
	assert.Equal(t, warmManifest, manifestArg(t, warmPod, podspec.DockerContainerName), "every rc-kube container gets the same Pod Manifest")

	decoded, err := podspec.DecodeManifest(warmPod, podmanifest.RuntimeContainerName)
	require.NoError(t, err)
	assert.NotEmpty(t, decoded.Fingerprint)
	require.NotNil(t, decoded.Docker)
	assert.Equal(t, runtimedef.DockerModeUnprivileged, decoded.Docker.Mode)
	assert.True(t, decoded.Docker.Lazy)

	for _, name := range []string{"ws-a", "ws-b"} {
		ws := &workspacesv1alpha1.Workspace{
			Name:      name,
			Namespace: testNamespace,
			UID:       types.UID(name + "-uid"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Storage: &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
			},
		}

		target, err := store.ResolveForWorkspace(t.Context(), ws, nil)
		require.NoError(t, err)

		cfg := workspaceobj.ReconcileHomeConfig(target, archiveobj.Config{})
		resolved, err := workspaceobj.PlanPlatform(ws, cfg)
		require.NoError(t, err)
		require.NoError(t, workspaceobj.PlanBlankWorkspace(ws, resolved))
		require.NoError(t, resolved.ResolveRuntime(ws, nil, nil, false))

		require.True(t, workspaceobj.WorkspaceEligibleForWarmPool(ws, resolved, pool.Name), name)
		require.True(t, workspaceobj.WarmPodMatchesWorkspace(warmPod, resolved, warmPod.Spec.Containers[0].Resources), "%s can claim the warm Pod", name)

		resolved.HomeClaimName = volumeclaim.Name(volumeclaim.WorkspaceHome, ws.Name, 0)
		resolved.HomeBlockVolume = resolved.RuntimeDef.HomeVolume.Effective == corev1.PersistentVolumeBlock
		resolved.Docker = workspaceobj.NewDockerPodConfig(cfg.Docker)

		pod, err := workspaceobj.BuildRuntimePod(ws, resolved)
		require.NoError(t, err)
		assert.Equal(t, warmManifest, manifestArg(t, pod, podmanifest.RuntimeContainerName), "%s renders the warm Pod's manifest", name)
		assert.Equal(t, warmManifest, manifestArg(t, pod, podspec.DockerContainerName), name)
	}
}

// ROOT CAUSE:
//
// createReplica added the hot-mount bus whenever the pool's runtime
// supported hot mounts, so on a cluster without rc-node every warm Pod
// stayed in ContainerCreating, and WarmRuntimeHash did not tell a Pod with
// the bus from one without it.
//
// The bus now follows the manager config switch runtime.hotMounts, and a
// Workspace claims only a warm Pod made with the same switch.
func TestCreateReplicaHotMountBus(t *testing.T) {
	t.Parallel()

	config := func(hotMounts bool) *managerconfig.Store {
		store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte(`
runtime:
  runnerImage: example.com/rc-runner:v1
  rcKubeImage: example.com/rc-kube:v1
  hotMounts: `+strconv.FormatBool(hotMounts)+`
`), "rv-1")
		require.NoError(t, err)

		return store
	}

	for _, hotMounts := range []bool{true, false} {
		t.Run("hotMounts "+strconv.FormatBool(hotMounts), func(t *testing.T) {
			t.Parallel()

			pool := &workspacesv1alpha1.WorkspaceWarmPool{
				Name:       "pool-hot-mounts",
				Namespace:  testNamespace,
				UID:        "pool-hot-mounts-uid",
				Generation: 1,
				Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
					Replicas: 1,
					Storage:  workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
				},
			}
			scheme := workspacetest.NewScheme(t)
			cli := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(pool).WithObjects(pool).Build()
			reconciler := &WorkspaceWarmPoolReconciler{Client: cli, APIReader: cli, Scheme: scheme, Config: config(hotMounts)}

			_, err := reconciler.Reconcile(t.Context(), ctrl.Request{Namespace: testNamespace, Name: pool.Name})
			require.NoError(t, err)

			pods := new(corev1.PodList)
			require.NoError(t, cli.List(t.Context(), pods, client.InNamespace(testNamespace), client.MatchingLabels{warmpods.PoolNameLabel: pool.Name}))
			require.Len(t, pods.Items, 1)

			warmPod := &pods.Items[0]
			assert.Equal(t, hotMounts, lo.ContainsBy(warmPod.Spec.Volumes, func(volume corev1.Volume) bool {
				return volume.CSI != nil && volume.CSI.Driver == hotmount.DriverName
			}), "the warm Pod has the bus only with hot mounts on")

			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws",
				Namespace: testNamespace,
				UID:       "ws-uid",
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Storage: &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
				},
			}

			for _, workspaceHotMounts := range []bool{true, false} {
				target, err := config(workspaceHotMounts).ResolveForWorkspace(t.Context(), ws, nil)
				require.NoError(t, err)

				cfg := workspaceobj.ReconcileHomeConfig(target, archiveobj.Config{})
				resolved, err := workspaceobj.PlanPlatform(ws, cfg)
				require.NoError(t, err)
				require.NoError(t, workspaceobj.PlanBlankWorkspace(ws, resolved))
				require.NoError(t, resolved.ResolveRuntime(ws, nil, nil, false))

				runtimeHash, err := cfg.WarmRuntimeHash(resolved.RuntimeDef)
				require.NoError(t, err)
				assert.Equal(
					t,
					hotMounts == workspaceHotMounts,
					strings.HasPrefix(warmPod.Annotations[workspaceobj.WarmPoolTemplateHashAnnotation], runtimeHash+":"),
					"a Workspace with hotMounts %t claims the warm Pod only when the switch matches", workspaceHotMounts,
				)
			}
		})
	}
}
