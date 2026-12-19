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
	"encoding/json"
	"errors"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"strings"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/podvolume"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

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

func TestWorkspaceWarmPoolRolloutsLXCFS(t *testing.T) {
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

		ctx := context.Background()
		scheme := k8stest.NewScheme(t)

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

		_, err := reconciler.Reconcile(ctx, ctrl.Request{Namespace: testNamespace, Name: pool.Name})
		require.NoError(t, err)

		pods := new(corev1.PodList)
		require.NoError(t, cli.List(ctx, pods, client.InNamespace(testNamespace), client.MatchingLabels{
			workspaceobj.WarmPoolNameLabel:  pool.Name,
			workspaceobj.WarmPoolStateLabel: workspaceobj.WarmPoolStateAvailable,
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

		ctx := context.Background()
		scheme := k8stest.NewScheme(t)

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

		_, err := reconciler.Reconcile(ctx, ctrl.Request{Namespace: testNamespace, Name: pool.Name})
		require.NoError(t, err)

		pods := new(corev1.PodList)
		require.NoError(t, cli.List(ctx, pods, client.InNamespace(testNamespace), client.MatchingLabels{
			workspaceobj.WarmPoolNameLabel:  pool.Name,
			workspaceobj.WarmPoolStateLabel: workspaceobj.WarmPoolStateAvailable,
		}))
		require.Len(t, pods.Items, 1)
		assert.True(t, podHasLXCFSMounts(&pods.Items[0]), "non-matching runtimeClass warm Pod keeps lxcfs mounts")
	})
}

func TestWorkspaceWarmPoolBlockHomeVolumeAndClaim(t *testing.T) {
	t.Parallel()

	const (
		kataRC            = "kata-clh-runtime-rs"
		rolloutTestRunner = "example.com/rc-runner:v1"
	)

	bridgeVolName := podvolume.BlockMount{Name: rcplatform.HomeVolumeName}.BridgeVolumeName()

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

	ctx := context.Background()
	scheme := k8stest.NewScheme(t)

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

	platform, err := rcplatform.Resolve(rcplatform.Target{
		OS:        corev1.Linux,
		Placement: rcplatform.Placement{RuntimeClassName: ptr.To(kataRC)},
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
					StorageClassName: "block-sc",
					Size:             resource.MustParse("1Gi"),
				},
				Resources: res,
			},
		}
	}

	t.Run("WarmPoolCreatesBlockHomePodAndPVC", func(t *testing.T) {
		t.Parallel()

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

		_, err := poolReconciler.Reconcile(ctx, ctrl.Request{Namespace: testNamespace, Name: pool.Name})
		require.NoError(t, err)

		pods := new(corev1.PodList)
		require.NoError(t, cli.List(ctx, pods, client.InNamespace(testNamespace), client.MatchingLabels{
			workspaceobj.WarmPoolNameLabel:  pool.Name,
			workspaceobj.WarmPoolStateLabel: workspaceobj.WarmPoolStateAvailable,
		}))
		require.Len(t, pods.Items, 1)

		warmPod := pods.Items[0].DeepCopy()
		require.NotNil(t, warmPod.Spec.RuntimeClassName)
		assert.Equal(t, kataRC, *warmPod.Spec.RuntimeClassName)
		assert.False(t, podHasLXCFSMounts(warmPod), "kata warm Pod must skip lxcfs mounts")
		assert.True(t, rcplatform.PodUsesBlockHomeVolume(warmPod), "kata warm Pod must include mount-home initContainer for Block home PVC")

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
		require.NoError(t, cli.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: homePVCName}, homePVC))
		require.NotNil(t, homePVC.Spec.VolumeMode)
		assert.Equal(t, corev1.PersistentVolumeBlock, *homePVC.Spec.VolumeMode, "warm home PVC must use Block VolumeMode")
	})

	t.Run("FilesystemWorkspaceSkipsBlockWarmPod", func(t *testing.T) {
		t.Parallel()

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

		_, err := poolReconciler.Reconcile(ctx, ctrl.Request{Namespace: testNamespace, Name: pool.Name})
		require.NoError(t, err)

		pods := new(corev1.PodList)
		require.NoError(t, cli.List(ctx, pods, client.InNamespace(testNamespace), client.MatchingLabels{
			workspaceobj.WarmPoolNameLabel:  pool.Name,
			workspaceobj.WarmPoolStateLabel: workspaceobj.WarmPoolStateAvailable,
		}))
		require.Len(t, pods.Items, 1)

		warmPod := pods.Items[0].DeepCopy()
		warmPod.Status.Phase = corev1.PodRunning
		warmPod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		require.NoError(t, cli.Status().Update(ctx, warmPod))

		wsReconciler := &WorkspaceReconciler{
			Client:    cli,
			APIReader: cli,
			Scheme:    scheme,
			Config:    store,
		}

		fsCfg := wsReconciler.resolveManagerConfig(ctx, wsFS)
		fsResolved := plannedWarmWorkspace(t, wsFS, platform, rolloutTestRunner, fsCfg)

		claimed, claimErr := wsReconciler.tryClaimWarmPoolPod(ctx, wsFS, fsResolved)
		require.NoError(t, claimErr)
		assert.False(t, claimed, "Filesystem Workspace must not claim a Block warm Pod")
	})

	t.Run("MatchingBlockWorkspaceClaimsBlockWarmPod", func(t *testing.T) {
		t.Parallel()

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

		_, err := poolReconciler.Reconcile(ctx, ctrl.Request{Namespace: testNamespace, Name: pool.Name})
		require.NoError(t, err)

		pods := new(corev1.PodList)
		require.NoError(t, cli.List(ctx, pods, client.InNamespace(testNamespace), client.MatchingLabels{
			workspaceobj.WarmPoolNameLabel:  pool.Name,
			workspaceobj.WarmPoolStateLabel: workspaceobj.WarmPoolStateAvailable,
		}))
		require.Len(t, pods.Items, 1)

		warmPod := pods.Items[0].DeepCopy()
		homePVCName := workspaceobj.PodHomeClaimName(warmPod)
		require.NotEmpty(t, homePVCName)

		warmPod.Status.Phase = corev1.PodRunning
		warmPod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		require.NoError(t, cli.Status().Update(ctx, warmPod))

		wsReconciler := &WorkspaceReconciler{
			Client:    cli,
			APIReader: cli,
			Scheme:    scheme,
			Config:    store,
		}

		blockCfg := wsReconciler.resolveManagerConfig(ctx, wsBlock)
		blockResolved := plannedWarmWorkspace(t, wsBlock, platform, rolloutTestRunner, blockCfg)

		claimed, claimErr := wsReconciler.tryClaimWarmPoolPod(ctx, wsBlock, blockResolved)
		require.NoError(t, claimErr)
		require.True(t, claimed, "matching Block Workspace must claim the Block warm Pod")

		updatedWS := new(workspacesv1alpha1.Workspace)
		require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(wsBlock), updatedWS))
		assert.Equal(t, warmPod.Name, updatedWS.Status.RuntimePodName)
		assert.Equal(t, homePVCName, updatedWS.Status.HomeVolumeClaimName)

		adoptedPVC := new(corev1.PersistentVolumeClaim)
		require.NoError(t, cli.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: homePVCName}, adoptedPVC))
		assert.True(t, metav1.IsControlledBy(adoptedPVC, wsBlock))
		require.NotNil(t, adoptedPVC.Spec.VolumeMode)
		assert.Equal(t, corev1.PersistentVolumeBlock, *adoptedPVC.Spec.VolumeMode)
	})
}

func TestWorkspaceWarmPoolExplicitBlockStorageAndRolloutRollover(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	scheme := k8stest.NewScheme(t)

	t.Run("ExplicitSpecVolumeModeBlockWithoutConfig", func(t *testing.T) {
		t.Parallel()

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
			Client:      cli,
			APIReader:   cli,
			Scheme:      scheme,
			RunnerImage: testRunnerImage,
			RCKubeImage: testRCKubeImage,
		}

		_, err := reconciler.Reconcile(ctx, ctrl.Request{Namespace: testNamespace, Name: pool.Name})
		require.NoError(t, err)

		pods := new(corev1.PodList)
		require.NoError(t, cli.List(ctx, pods, client.InNamespace(testNamespace), client.MatchingLabels{
			workspaceobj.WarmPoolNameLabel:  pool.Name,
			workspaceobj.WarmPoolStateLabel: workspaceobj.WarmPoolStateAvailable,
		}))
		require.Len(t, pods.Items, 1)
		assert.True(t, rcplatform.PodUsesBlockHomeVolume(&pods.Items[0]))

		homePVC := new(corev1.PersistentVolumeClaim)
		require.NoError(t, cli.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(&pods.Items[0])}, homePVC))
		require.NotNil(t, homePVC.Spec.VolumeMode)
		assert.Equal(t, corev1.PersistentVolumeBlock, *homePVC.Spec.VolumeMode)
	})

	t.Run("HomeVolumeModeRolloutChangeRecyclesIdlePods", func(t *testing.T) {
		t.Parallel()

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

		_, err = reconciler.Reconcile(ctx, ctrl.Request{Namespace: testNamespace, Name: pool.Name})
		require.NoError(t, err)

		pods := new(corev1.PodList)
		require.NoError(t, cli.List(ctx, pods, client.InNamespace(testNamespace), client.MatchingLabels{
			workspaceobj.WarmPoolNameLabel:  pool.Name,
			workspaceobj.WarmPoolStateLabel: workspaceobj.WarmPoolStateAvailable,
		}))
		require.Len(t, pods.Items, 1)
		oldPodName := pods.Items[0].Name
		assert.False(t, rcplatform.PodUsesBlockHomeVolume(&pods.Items[0]))

		// Flip rollouts.homeVolumeMode from Filesystem to Block and reconcile.
		_, err = store.ReloadFromYAML(blockCfg, "rv-2")
		require.NoError(t, err)

		_, err = reconciler.Reconcile(ctx, ctrl.Request{Namespace: testNamespace, Name: pool.Name})
		require.NoError(t, err)

		podsAfter := new(corev1.PodList)
		require.NoError(t, cli.List(ctx, podsAfter, client.InNamespace(testNamespace), client.MatchingLabels{
			workspaceobj.WarmPoolNameLabel:  pool.Name,
			workspaceobj.WarmPoolStateLabel: workspaceobj.WarmPoolStateAvailable,
		}))
		require.Len(t, podsAfter.Items, 1)
		assert.NotEqual(t, oldPodName, podsAfter.Items[0].Name, "stale Filesystem warm Pod must be recycled")
		assert.True(t, rcplatform.PodUsesBlockHomeVolume(&podsAfter.Items[0]), "replacement warm Pod must use Block home volume")
	})
}

func TestWarmPoolRolloutEvalContextPrecedence(t *testing.T) {
	t.Parallel()

	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{
		Docker: managerconfig.DockerConfig{RuntimeClass: "docker-rc"},
		Defaults: managerconfig.DefaultsConfig{Workspace: managerconfig.WorkspaceDefaults{
			RuntimeClassName: "default-rc",
			Docker:           &managerconfig.DockerDefaults{Enabled: ptr.To(true)},
		}},
	}, nil, "")
	require.NoError(t, err)

	view := store.Current().Resolved()

	t.Run("ExplicitRuntimeClassWinsOverDockerRuntimeClass", func(t *testing.T) {
		t.Parallel()

		pool := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:      "pool-explicit-rc",
			Namespace: testNamespace,
			UID:       "pool-explicit-rc-uid",
			Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
				RuntimeClassName: ptr.To("gvisor"),
			},
		}

		evalCtx := view.ForWarmPool(pool)
		assert.Equal(t, "gvisor", evalCtx.RuntimeClassName().ToValue())
	})

	t.Run("DockerRuntimeClassWinsOverDefault", func(t *testing.T) {
		t.Parallel()

		pool := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:      "pool-docker-rc",
			Namespace: testNamespace,
			UID:       "pool-docker-rc-uid",
		}

		evalCtx := view.ForWarmPool(pool)
		assert.Equal(t, "docker-rc", evalCtx.RuntimeClassName().ToValue())
	})

	t.Run("DefaultRuntimeClassFallback", func(t *testing.T) {
		t.Parallel()

		pool := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:      "pool-default-rc",
			Namespace: testNamespace,
			UID:       "pool-default-rc-uid",
			Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: false},
			},
		}

		evalCtx := view.ForWarmPool(pool)
		assert.Equal(t, "default-rc", evalCtx.RuntimeClassName().ToValue())
	})
}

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
		plan, found := workspaceobj.PlanPodResourceResize(pod, desired)
		require.True(t, found)
		assert.True(t, plan.PodLevel)
		assert.True(t, plan.NeedsResize)
		assert.Equal(t, resource.MustParse("4"), plan.DesiredPod.Limits[corev1.ResourceCPU])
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
		Docker: workspaceobj.DockerConfig{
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
		workspaceobj.WarmPoolNameLabel:  pool.Name,
		workspaceobj.WarmPoolStateLabel: workspaceobj.WarmPoolStateAvailable,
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
	assert.Equal(t, workspaceobj.PodHomeClaimName(readyPod), updatedWS.Status.HomeVolumeClaimName)

	adoptedPod := new(corev1.Pod)
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(readyPod), adoptedPod))
	assert.True(t, metav1.IsControlledBy(adoptedPod, ws))
	assert.Equal(t, warmPoolStateClaimed, adoptedPod.Labels[workspaceobj.WarmPoolStateLabel])
	assert.Equal(t, ws.Name, adoptedPod.Labels[workspaceobj.WorkspaceManagedByLabel])

	// 3. Reconcile pool again -> replenishes back to 2 available warm Pods.
	_, err = poolReconciler.Reconcile(ctx, ctrl.Request{Namespace: testNamespace, Name: pool.Name})
	require.NoError(t, err)

	availableAfter := new(corev1.PodList)
	require.NoError(t, cli.List(ctx, availableAfter, client.InNamespace(testNamespace), client.MatchingLabels{
		workspaceobj.WarmPoolNameLabel:  pool.Name,
		workspaceobj.WarmPoolStateLabel: workspaceobj.WarmPoolStateAvailable,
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
		Docker: workspaceobj.DockerConfig{
			RuntimeClass:      kataRC,
			StorageClass:      "block-sc",
			StorageVolumeMode: "block",
			DinDImage:         "docker:27-dind",
		},
	}

	_, err := poolReconciler.Reconcile(ctx, ctrl.Request{Namespace: testNamespace, Name: pool.Name})
	require.NoError(t, err)

	pods := new(corev1.PodList)
	require.NoError(t, cli.List(ctx, pods, client.InNamespace(testNamespace), client.MatchingLabels{workspaceobj.WarmPoolNameLabel: pool.Name}))
	require.Len(t, pods.Items, 1)

	warmPod := pods.Items[0].DeepCopy()
	require.NotNil(t, warmPod.Spec.RuntimeClassName)
	assert.Equal(t, kataRC, *warmPod.Spec.RuntimeClassName)
	dockerPVCName := workspaceobj.PodDockerClaimName(warmPod)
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
		workspaceobj.WarmPoolNameLabel:  pool.Name,
		workspaceobj.WarmPoolStateLabel: workspaceobj.WarmPoolStateAvailable,
	}))
	require.Len(t, available.Items, 1)
	assert.Equal(t, "example.com/rc-runner:v2", available.Items[0].Spec.Containers[0].Image)
}

func TestWarmPodMatchesWorkspaceRuntimeParity(t *testing.T) {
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

		rt, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
		require.NoError(t, err)

		res := &workspaceobj.ResolvedWorkspace{
			Runtime: rt,
			Image:   testRunnerImage,
		}
		cfg = (&WorkspaceReconciler{Docker: cfg.Docker}).staticManagerConfig(ws)
		res.ManagerConfig = cfg
		plan, rej := cfg.PlanRuntimeDefinitionForWorkspace(ws, res, nil)
		require.Nil(t, rej)
		require.NotNil(t, plan)

		res.RuntimeDef = plan

		return res
	}

	newWarmPod := func(rcName string, hostUsers *bool, withDocker bool, dockerPrivileged bool, res corev1.ResourceRequirements) *corev1.Pod {
		pod := &corev1.Pod{
			Spec: corev1.PodSpec{
				HostUsers: hostUsers,
				Containers: []corev1.Container{
					{
						Name:      workspaceobj.RuntimeContainerName,
						Image:     testRunnerImage,
						Resources: res,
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

			runtimeRes, dockerRes := rcplatform.SplitDockerResources(res)
			pod.Spec.Containers[0].Resources = runtimeRes
			pod.Spec.InitContainers = []corev1.Container{
				{
					Name:            rcplatform.DockerContainerName,
					SecurityContext: sc,
					Resources:       dockerRes,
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
		candidate := newWarmPod("", nil, true, true, baseResources)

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
		candidate := newWarmPod("", ptr.To(true), false, false, baseResources)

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

		kataCandidate := newWarmPod(testKataRuntimeClass, nil, false, false, baseResources)
		assert.False(t, workspaceobj.WarmPodMatchesWorkspace(kataCandidate, resolved, baseResources))

		sysboxCandidate := newWarmPod(testSysboxRuntimeClass, ptr.To(false), false, false, baseResources)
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
		candidate := newWarmPod(testSysboxRuntimeClass, nil, false, false, baseResources)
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
		privilegedCandidate := newWarmPod(testSysboxRuntimeClass, ptr.To(false), true, true, baseResources)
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

		candidate := newWarmPod(testSysboxRuntimeClass, ptr.To(false), true, false, baseResources)
		assert.True(t, workspaceobj.WarmPodMatchesWorkspace(candidate, resolved, baseResources))
		assert.False(t, workspaceobj.WarmPodMatchesWorkspace(candidate, resolved, biggerResources))
	})
}

func TestWorkspaceWarmPoolReconcilerRuntimeDefinitionRejection(t *testing.T) {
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

		ctx := context.Background()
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

		r := &WorkspaceWarmPoolReconciler{
			Client:      kube,
			APIReader:   kube,
			Scheme:      kube.Scheme(),
			RunnerImage: testRunnerImage,
			RCKubeImage: testRCKubeImage,
		}

		res, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pool)})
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

		ctx := context.Background()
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
			Labels: map[string]string{
				workspaceobj.WarmPoolNameLabel:  pool.Name,
				workspaceobj.WarmPoolStateLabel: workspaceobj.WarmPoolStateAvailable,
			},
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
			OwnerReferences: idlePVC.OwnerReferences,
			Name:            "pool-rejected-scaledown-pod-1",
			Namespace:       testNamespace,
			Labels: map[string]string{
				workspaceobj.WarmPoolNameLabel:  pool.Name,
				workspaceobj.WarmPoolStateLabel: workspaceobj.WarmPoolStateAvailable,
			},
			Spec: corev1.PodSpec{
				Volumes: []corev1.Volume{
					{
						Name: rcplatform.HomeVolumeName,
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

		r := &WorkspaceWarmPoolReconciler{
			Client:      kube,
			APIReader:   kube,
			Scheme:      kube.Scheme(),
			RunnerImage: testRunnerImage,
			RCKubeImage: testRCKubeImage,
		}

		res, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pool)})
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

		ctx := context.Background()
		customRC := "custom-vm"
		rd := &configsv1alpha1.RuntimeDefinition{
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
		}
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

		r := &WorkspaceWarmPoolReconciler{
			Client:      kube,
			APIReader:   kube,
			Scheme:      kube.Scheme(),
			RunnerImage: testRunnerImage,
			RCKubeImage: testRCKubeImage,
		}

		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pool)})
		require.NoError(t, err)

		pods := new(corev1.PodList)
		require.NoError(t, kube.List(ctx, pods, client.InNamespace(testNamespace)))
		require.Len(t, pods.Items, 1)
		require.NotNil(t, pods.Items[0].Spec.RuntimeClassName)
		assert.Equal(t, customRC, *pods.Items[0].Spec.RuntimeClassName)
	})
}

// ROOT CAUSE:
//
// On a lost Pod create response, unconditional rollback deleted the Home
// already mounted by the Pod. Recover using live ownership and references.
func TestWarmPoolCapacity(t *testing.T) {
	t.Parallel()
	t.Run("keeps storage after a successful Pod create loses its response", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		check := require.New(t)
		pool := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:      "linux-pool",
			Namespace: testNamespace,
			UID:       "pool-owner",
			Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
				Replicas: 1,
				Image:    testRunnerImage,
				Storage:  workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
			},
		}
		live := k8stest.NewFakeClientBuilder(t, pool).WithStatusSubresource(pool).Build()
		lost := errors.New("lost Pod create response")
		writer := interceptor.NewClient(live, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				err := c.Create(ctx, obj, opts...)
				if _, ok := obj.(*corev1.Pod); ok && err == nil {
					return lost
				}
				return err
			},
		})
		r := &WorkspaceWarmPoolReconciler{Client: writer, APIReader: live, Scheme: live.Scheme(), RCKubeImage: testRCKubeImage}
		req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pool)}
		_, err := r.Reconcile(ctx, req)
		check.ErrorIs(err, lost)
		result, err := r.Reconcile(ctx, req)
		check.NoError(err)
		check.Zero(result)
		pods := new(corev1.PodList)
		check.NoError(live.List(ctx, pods))
		check.Len(pods.Items, 1)
		home := new(corev1.PersistentVolumeClaim)
		check.NoError(live.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(&pods.Items[0])}, home))
		check.True(metav1.IsControlledBy(home, pool))
	})

	t.Run("stops scale down when adoption wins before deletion", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		check := require.New(t)
		f := newWarmClaimFixture(t, 1)
		req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(f.pool)}
		check.NoError(f.kube.Get(ctx, req.NamespacedName, f.pool))
		f.pool.Spec.Replicas = 0
		check.NoError(f.kube.Update(ctx, f.pool))
		pod := &f.pods[0]
		writer := interceptor.NewClient(f.kube, interceptor.Funcs{
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				pod.OwnerReferences = nil
				check.NoError(controllerutil.SetControllerReference(f.ws, pod, c.Scheme()))
				pod.Labels[workspaceobj.WarmPoolStateLabel] = warmPoolStateClaimed
				check.NoError(c.Update(ctx, pod))
				return c.Delete(ctx, obj, opts...)
			},
		})
		r := &WorkspaceWarmPoolReconciler{Client: writer, APIReader: f.kube, Scheme: f.kube.Scheme(), RCKubeImage: testRCKubeImage}
		_, err := r.Reconcile(ctx, req)
		check.True(apierrors.IsConflict(err), "stale deletion should conflict, got %v", err)
		result, err := r.Reconcile(ctx, req)
		check.NoError(err)
		check.Zero(result)
		check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(pod), pod))
		check.True(metav1.IsControlledBy(pod, f.ws))
		home := new(corev1.PersistentVolumeClaim)
		check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(pod)}, home))
		check.True(metav1.IsControlledBy(home, f.pool), "the Workspace still needs to transfer this PVC")
	})

	t.Run("rejects incompatible storage before adopting a ready candidate", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		check := require.New(t)
		f := newWarmClaimFixture(t, 1)
		key := client.ObjectKeyFromObject(f.ws)
		check.NoError(f.kube.Get(ctx, key, f.ws))
		f.ws.Spec.RuntimeClassName = ptr.To(testSysboxRuntimeClass)
		f.ws.Spec.Storage.VolumeMode = ptr.To(corev1.PersistentVolumeBlock)
		check.NoError(f.kube.Update(ctx, f.ws))
		result, err := f.reconciler(f.kube).Reconcile(ctx, ctrl.Request{NamespacedName: key})
		check.NoError(err)
		check.Zero(result)
		check.NoError(f.kube.Get(ctx, key, f.ws))
		ready := meta.FindStatusCondition(f.ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		check.NotNil(ready)
		check.Equal(workspaceobj.ReasonIncompatibleRuntimeCapabilities, ready.Reason)
		check.Empty(f.ws.Status.HomeVolumeClaimName)
		check.Empty(f.ws.Status.RuntimePodName)
		pod := &f.pods[0]
		check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(pod), pod))
		check.True(metav1.IsControlledBy(pod, f.pool))
		pvcs := new(corev1.PersistentVolumeClaimList)
		check.NoError(f.kube.List(ctx, pvcs))
		check.Len(pvcs.Items, 1)
		check.True(metav1.IsControlledBy(&pvcs.Items[0], f.pool))
	})
}
