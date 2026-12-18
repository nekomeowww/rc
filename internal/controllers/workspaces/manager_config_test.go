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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/storagearchive"
)

func TestRetentionReconcilerReadsHotReloadedStartTimeout(t *testing.T) {
	t.Parallel()

	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, nil, "rv-1")
	require.NoError(t, err)

	rec := &WorkspaceRetentionReconciler{Config: store}

	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	workspace := &workspacesv1alpha1.Workspace{
		CreationTimestamp: metav1.NewTime(created),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			IdleTimeout:  &metav1.Duration{Duration: time.Minute},
		},
		Status: workspacesv1alpha1.WorkspaceStatus{
			LastActivityTime: &metav1.Time{Time: created},
		},
	}

	d1 := lifecycleDeadlinesWithTimeouts(workspace, workspaceProcesses{}, rec.lifecycleTimeouts())
	require.NotNil(t, d1.idleSuspendAt)
	assert.Equal(t, created.Add(time.Hour), *d1.idleSuspendAt, "default start timeout is 1h")

	_, err = store.ReloadFromYAML([]byte("lifecycle:\n  workspaceStartTimeout: 2h\n"), "rv-2")
	require.NoError(t, err)

	d2 := lifecycleDeadlinesWithTimeouts(workspace, workspaceProcesses{}, rec.lifecycleTimeouts())
	require.NotNil(t, d2.idleSuspendAt)
	assert.Equal(t, created.Add(2*time.Hour), *d2.idleSuspendAt, "hot reload updates start timeout immediately")
}

func TestPodRuntimeConfigOutdatedDetection(t *testing.T) {
	t.Parallel()

	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, nil, "rv-1")
	require.NoError(t, err)

	initialHash := store.Current().RuntimeConfigHash
	require.NotEmpty(t, initialHash)

	pod := &corev1.Pod{
		Annotations: map[string]string{
			workspaceRuntimeConfigHashAnnotation: initialHash,
		},
	}

	assert.False(t, podRuntimeConfigOutdated(pod, initialHash))

	_, err = store.ReloadFromYAML([]byte("runtime:\n  rcKubeImage: registry.example.com/rc/rc-kube:next\n"), "rv-2")
	require.NoError(t, err)

	updatedHash := store.Current().RuntimeConfigHash
	assert.NotEqual(t, initialHash, updatedHash)
	assert.True(t, podRuntimeConfigOutdated(pod, updatedHash), "changing runtime defaults marks running Pod as outdated")
}

func TestDockerLazyToggleDoesNotChangeTopologyHash(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{
		Name:      "ws-docker",
		Namespace: "tenant-a",
	}

	resolvedLazyOff := &resolvedWorkspace{
		runtime: testRCPlatform(t),
		image:   testRunnerImage,
		docker: &rcplatform.WorkspaceDockerPodConfig{
			Image: "docker:28-dind",
			Lazy:  false,
		},
	}

	resolvedLazyOn := &resolvedWorkspace{
		runtime: testRCPlatform(t),
		image:   testRunnerImage,
		docker: &rcplatform.WorkspaceDockerPodConfig{
			Image: "docker:28-dind",
			Lazy:  true,
		},
	}

	hashOff, err := workspaceTopologyHash(workspace, resolvedLazyOff)
	require.NoError(t, err)

	hashOn, err := workspaceTopologyHash(workspace, resolvedLazyOn)
	require.NoError(t, err)

	assert.Equal(t, hashOff, hashOn, "toggling docker.lazy must not change workspaceTopologyHash or replace running Pods")
}

func TestRolloutHomeVolumeModeAndPodAttribution(t *testing.T) {
	t.Parallel()

	raw := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
rollouts:
  homeVolumeMode:
    default: Filesystem
    rules:
      - name: canary-block
        matchNamespaces: ["canary-*"]
        value: Block
  features:
    dockerLazy:
      default: false
      rules:
        - name: canary-lazy
          matchNamespaces: ["canary-*"]
          value: true
`)

	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, raw, "rv-1")
	require.NoError(t, err)

	rec := &WorkspaceReconciler{Config: store}

	const canaryNS = "canary-1"

	t.Run("RolloutAppliesWhenSpecVolumeModeUnset", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "ws-canary",
			Namespace: canaryNS,
			UID:       "uid-canary",
		}
		cfg := rec.resolveManagerConfig(context.Background(), ws)

		assert.Equal(t, corev1.PersistentVolumeBlock, cfg.HomeVolumeMode().ToValue())
		assert.True(t, cfg.docker.Lazy)

		resolved := &resolvedWorkspace{
			runtime:       testRCPlatform(t),
			image:         cfg.RunnerImage().ToValue(),
			rcKubeImage:   cfg.RCKubeImage().ToValue(),
			homeClaimName: "ws-canary-home",
			mgrCfg:        cfg,
		}
		resolved.storage.VolumeMode = cfg.HomeVolumeMode().ToPtr()

		claim := workspaceHomeVolumeClaim(ws, resolved)
		require.NotNil(t, claim.Spec.VolumeMode)
		assert.Equal(t, corev1.PersistentVolumeBlock, *claim.Spec.VolumeMode)

		pod, err := workspaceRuntimePod(ws, resolved)
		require.NoError(t, err)

		rawAnn := pod.Annotations[workspaceRolloutsAnnotation]
		require.NotEmpty(t, rawAnn, "non-default rollout decisions must be stamped on runtime Pod")

		var decoded map[string]string
		require.NoError(t, json.Unmarshal([]byte(rawAnn), &decoded))
		assert.Equal(t, "canary-block=Block", decoded[string(managerconfig.RolloutFlagHomeVolumeMode)])
		assert.Equal(t, "canary-lazy=true", decoded[managerconfig.FeatureFlagKey(managerconfig.RolloutFeatureDockerLazy)])
	})

	t.Run("ExplicitSpecVolumeModeWinsOverRollout", func(t *testing.T) {
		t.Parallel()

		explicitFS := corev1.PersistentVolumeFilesystem
		ws := &workspacesv1alpha1.Workspace{
			Name:      "ws-explicit",
			Namespace: canaryNS,
			UID:       "uid-explicit",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					VolumeMode: &explicitFS,
				},
			},
		}
		cfg := rec.resolveManagerConfig(context.Background(), ws)

		resolved := &resolvedWorkspace{
			runtime:       testRCPlatform(t),
			image:         cfg.RunnerImage().ToValue(),
			homeClaimName: "ws-explicit-home",
			storage:       workspacesv1alpha1.PersistentStorageSpec{VolumeMode: &explicitFS},
		}
		resolved.storage.VolumeMode = cfg.HomeVolumeMode().ToPtr()

		claim := workspaceHomeVolumeClaim(ws, resolved)
		require.NotNil(t, claim.Spec.VolumeMode)
		assert.Equal(t, corev1.PersistentVolumeFilesystem, *claim.Spec.VolumeMode, "explicit spec.storage.volumeMode must override rollout")
	})

	t.Run("UnmatchedCohortStaysCurrentOnCanaryRollout", func(t *testing.T) {
		t.Parallel()

		prodWS := &workspacesv1alpha1.Workspace{
			Name:      "ws-prod",
			Namespace: "prod-1",
			UID:       "uid-prod",
		}
		canaryWS := &workspacesv1alpha1.Workspace{
			Name:      "ws-canary",
			Namespace: canaryNS,
			UID:       "uid-canary",
		}

		prodCfg := rec.resolveManagerConfig(context.Background(), prodWS)
		canaryCfg := rec.resolveManagerConfig(context.Background(), canaryWS)

		assert.Empty(t, prodCfg.Rollouts.ActiveDecisions)
		assert.NotEqual(t, prodCfg.runtimeConfigHash, canaryCfg.runtimeConfigHash)
	})
}

func TestRolloutLXCFSDirResolvesEffectiveDockerRuntimeClass(t *testing.T) {
	t.Parallel()

	raw := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
runtime:
  lxcfsDir: /var/lib/lxcfs
docker:
  runtimeClass: kata-example
rollouts:
  lxcfsDir:
    default: /var/lib/lxcfs
    rules:
      - name: skip-kata
        matchRuntimeClasses: ["kata-*"]
        value: ""
`)

	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, raw, "rv-1")
	require.NoError(t, err)

	rec := &WorkspaceReconciler{Config: store}

	t.Run("ImplicitKataViaDockerSkipsLXCFS", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "ws-docker-kata",
			Namespace: "tenant-1",
			UID:       "uid-docker-kata",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
			},
		}

		cfg := rec.resolveManagerConfig(context.Background(), ws)
		assert.Empty(t, cfg.Effective.Runtime.LXCFSDir, "Workspace inheriting docker.runtimeClass=kata-example must skip LXCFS")
		assert.Equal(t, "skip-kata=disabled", cfg.Rollouts.ActiveDecisions[string(managerconfig.RolloutFlagLXCFSDir)])
	})

	t.Run("ExplicitGVisorKeepsLXCFS", func(t *testing.T) {
		t.Parallel()

		gvisor := "gvisor"
		ws := &workspacesv1alpha1.Workspace{
			Name:      "ws-gvisor",
			Namespace: "tenant-1",
			UID:       "uid-gvisor",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				RuntimeClassName: &gvisor,
			},
		}

		cfg := rec.resolveManagerConfig(context.Background(), ws)
		assert.Equal(t, "/var/lib/lxcfs", cfg.Effective.Runtime.LXCFSDir)
		assert.Empty(t, cfg.Rollouts.ActiveDecisions)
	})
}

// ROOT CAUSE:
//
// resolveManagerConfigForTarget previously built EvalContext from base
// cfg.Defaults.Workspace before evaluating defaults.rules. When a default rule
// assigned runtimeClassName or docker.enabled (which selects docker.runtimeClass),
// subsequent rollouts matching matchRuntimeClasses saw an empty RuntimeClass and
// failed to match.
//
// Resolve defaults.rules first against base target metadata, recompute effective
// RuntimeClass and DockerEnabled from post-defaults values, then evaluate rollouts.
func TestRolloutUsesPostDefaultsRuntimeClassAndDocker(t *testing.T) {
	t.Parallel()

	raw := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
docker:
  runtimeClass: kata-docker
  nodeSelector:
    example.com/pool: docker
defaults:
  rules:
    - name: prod-kata
      matchNamespaces: ["prod-*"]
      workspace:
        runtimeClassName: kata-prod
    - name: docker-team
      matchNamespaces: ["docker-*"]
      workspace:
        docker:
          enabled: true
rollouts:
  homeVolumeMode:
    default: Filesystem
    rules:
      - name: kata-block
        matchRuntimeClasses: ["kata-*"]
        value: Block
`)

	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, raw, "rv-1")
	require.NoError(t, err)

	rec := &WorkspaceReconciler{Config: store}

	t.Run("matches rollout on runtimeClass assigned by defaults rule", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "ws-prod",
			Namespace: "prod-alpha",
			UID:       "uid-prod-alpha",
		}

		cfg := rec.resolveManagerConfig(context.Background(), ws)
		assert.Equal(t, "kata-prod", cfg.RuntimeClassName().ToValue())
		assert.Equal(t, corev1.PersistentVolumeBlock, cfg.HomeVolumeMode().ToValue())
		assert.Equal(t, "kata-block=Block", cfg.Rollouts.ActiveDecisions[string(managerconfig.RolloutFlagHomeVolumeMode)])
	})

	t.Run("matches rollout on docker runtimeClass assigned by defaults rule", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "ws-docker",
			Namespace: "docker-team",
			UID:       "uid-docker-team",
		}

		cfg := rec.resolveManagerConfig(context.Background(), ws)
		assert.True(t, cfg.DockerEnabled().ToValue())
		assert.Equal(t, corev1.PersistentVolumeBlock, cfg.HomeVolumeMode().ToValue())
		assert.Equal(t, "kata-block=Block", cfg.Rollouts.ActiveDecisions[string(managerconfig.RolloutFlagHomeVolumeMode)])

		placement := cfg.archivePlacement(ws, nil)
		assert.Equal(t, "docker", placement.NodeSelector["example.com/pool"])
		assert.Nil(t, placement.RuntimeClassName)

		ws.Spec.Docker = &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: false}
		optOut := rec.resolveManagerConfig(t.Context(), ws)
		assert.Empty(t, optOut.archivePlacement(ws, nil).NodeSelector)
	})
}

func TestStorageArchiveConfigWithManagerConfig(t *testing.T) {
	t.Parallel()

	envSecrets := storagearchive.Config{
		StaticAccessKeyID:     "ak-env",
		StaticSecretAccessKey: "sk-env",
		RepoPasswordSecret:    "repo-pass",
	}

	merged := envSecrets.WithManagerConfig(managerconfig.StorageArchiveConfig{
		ClusterName:   "cluster-a",
		Bucket:        "archive-bucket",
		Region:        "us-west-2",
		Endpoint:      "https://s3.example.test",
		AccessRoleARN: "arn:aws:iam::123456789012:role/archive",
	})

	assert.Equal(t, "cluster-a", merged.ClusterName)
	assert.Equal(t, "archive-bucket", merged.DefaultBucket)
	assert.Equal(t, "us-west-2", merged.DefaultRegion)
	assert.Equal(t, "https://s3.example.test", merged.Endpoint)
	assert.Equal(t, "arn:aws:iam::123456789012:role/archive", merged.AccessRoleARN)
	assert.Equal(t, "ak-env", merged.StaticAccessKeyID)
	assert.Equal(t, "sk-env", merged.StaticSecretAccessKey)
	assert.Equal(t, "repo-pass", merged.RepoPasswordSecret)
}

func TestStaticWorkspaceSettings(t *testing.T) {
	t.Parallel()

	r := &WorkspaceReconciler{
		PodLevelResources:        true,
		NeedyImage:               "example/actor",
		DataPlaneGatewaySPIFFEID: "spiffe://example.test/gateway",
		GPUResources:             DefaultGPUResourceNames(),
	}
	cfg := r.resolveManagerConfig(t.Context(), new(workspacesv1alpha1.Workspace))
	check := assert.New(t)
	check.Equal(new(true), cfg.Effective.Runtime.PodLevelResources)
	check.Equal(r.NeedyImage, cfg.Effective.Needy.Image)
	check.Equal(r.DataPlaneGatewaySPIFFEID, cfg.Effective.DataPlane.GatewaySPIFFEID)
	check.Equal(string(r.GPUResources.Count), cfg.Effective.GPU.Resource)

	pool := &WorkspaceWarmPoolReconciler{PodLevelResources: true}
	warm := pool.resolveManagerConfig(t.Context(), new(workspacesv1alpha1.WorkspaceWarmPool))
	check.Equal(cfg.Effective.Runtime.PodLevelResources, warm.Effective.Runtime.PodLevelResources)
	check.Equal(managerconfig.DefaultDockerDinDImage, cfg.docker.DinDImage)
	check.Equal(managerconfig.DefaultDockerStorageSize, cfg.docker.DefaultStorage.String())
	check.Equal(cfg.docker, warm.docker)
	check.True(r.Docker.DefaultStorage.IsZero())
}

func TestWorkspaceConfigSetup(t *testing.T) {
	t.Parallel()

	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, nil, "")
	require.NoError(t, err)

	r := &WorkspaceReconciler{Config: store}
	require.NoError(t, r.prepareManagerConfig())
	assert.Empty(t, r.GPUResources)

	r.Config = nil
	require.ErrorContains(t, r.prepareManagerConfig(), "workspace runner image")
	r.RunnerImage = "example/runner"
	require.NoError(t, r.prepareManagerConfig())
	assert.Equal(t, DefaultGPUResourceNames(), r.GPUResources)
}
