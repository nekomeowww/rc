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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/podvolume"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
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
			warmPoolNameLabel:  pool.Name,
			warmPoolStateLabel: warmPoolStateAvailable,
		}))
		require.Len(t, pods.Items, 1)

		warmPod := &pods.Items[0]
		require.NotNil(t, warmPod.Spec.RuntimeClassName)
		assert.Equal(t, "gvisor", *warmPod.Spec.RuntimeClassName)
		assert.False(t, podHasLXCFSMounts(warmPod), "gvisor warm Pod must skip lxcfs mounts when rollouts.lxcfsDir disables it")

		var decoded map[string]string
		require.NoError(t, json.Unmarshal([]byte(warmPod.Annotations[workspaceRolloutsAnnotation]), &decoded))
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
			warmPoolNameLabel:  pool.Name,
			warmPoolStateLabel: warmPoolStateAvailable,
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
			warmPoolNameLabel:  pool.Name,
			warmPoolStateLabel: warmPoolStateAvailable,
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

		homePVCName := podHomeClaimName(warmPod)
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
			warmPoolNameLabel:  pool.Name,
			warmPoolStateLabel: warmPoolStateAvailable,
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
		fsResolved := &resolvedWorkspace{
			runtime:      platform,
			image:        rolloutTestRunner,
			storage:      *wsFS.Spec.Storage.DeepCopy(),
			mgrCfg:       fsCfg,
			mgrCfgPinned: true,
		}
		applyHomeStorageDefaults(&fsResolved.storage, fsCfg)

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
			warmPoolNameLabel:  pool.Name,
			warmPoolStateLabel: warmPoolStateAvailable,
		}))
		require.Len(t, pods.Items, 1)

		warmPod := pods.Items[0].DeepCopy()
		homePVCName := podHomeClaimName(warmPod)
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
		blockResolved := &resolvedWorkspace{
			runtime:      platform,
			image:        rolloutTestRunner,
			storage:      *wsBlock.Spec.Storage.DeepCopy(),
			mgrCfg:       blockCfg,
			mgrCfgPinned: true,
		}
		applyHomeStorageDefaults(&blockResolved.storage, blockCfg)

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
			warmPoolNameLabel:  pool.Name,
			warmPoolStateLabel: warmPoolStateAvailable,
		}))
		require.Len(t, pods.Items, 1)
		assert.True(t, rcplatform.PodUsesBlockHomeVolume(&pods.Items[0]))

		homePVC := new(corev1.PersistentVolumeClaim)
		require.NoError(t, cli.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: podHomeClaimName(&pods.Items[0])}, homePVC))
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
			warmPoolNameLabel:  pool.Name,
			warmPoolStateLabel: warmPoolStateAvailable,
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
			warmPoolNameLabel:  pool.Name,
			warmPoolStateLabel: warmPoolStateAvailable,
		}))
		require.Len(t, podsAfter.Items, 1)
		assert.NotEqual(t, oldPodName, podsAfter.Items[0].Name, "stale Filesystem warm Pod must be recycled")
		assert.True(t, rcplatform.PodUsesBlockHomeVolume(&podsAfter.Items[0]), "replacement warm Pod must use Block home volume")
	})
}

func TestWarmPoolRolloutEvalContextPrecedence(t *testing.T) {
	t.Parallel()

	dockerCfg := DockerConfig{
		RuntimeClass:   "docker-rc",
		DefaultEnabled: true,
	}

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

		evalCtx := warmPoolRolloutEvalContext(pool, dockerCfg, "default-rc")
		assert.Equal(t, "gvisor", evalCtx.RuntimeClass)
	})

	t.Run("DockerRuntimeClassWinsOverDefault", func(t *testing.T) {
		t.Parallel()

		pool := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:      "pool-docker-rc",
			Namespace: testNamespace,
			UID:       "pool-docker-rc-uid",
		}

		evalCtx := warmPoolRolloutEvalContext(pool, dockerCfg, "default-rc")
		assert.Equal(t, "docker-rc", evalCtx.RuntimeClass)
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

		evalCtx := warmPoolRolloutEvalContext(pool, dockerCfg, "default-rc")
		assert.Equal(t, "default-rc", evalCtx.RuntimeClass)
	})
}
