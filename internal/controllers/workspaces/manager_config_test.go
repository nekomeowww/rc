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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/storagearchive"
)

func TestManagerConfigRollout(t *testing.T) {
	t.Parallel()

	t.Run("rolls out the home volume mode and attributes Pods", func(t *testing.T) {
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
			assert.True(t, cfg.Docker.Lazy)

			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime:       testRCPlatform(t),
				Image:         cfg.RunnerImage().ToValue(),
				RCKubeImage:   cfg.RCKubeImage().ToValue(),
				HomeClaimName: "ws-canary-home",
				ManagerConfig: cfg,
			}
			resolved.Storage.VolumeMode = cfg.HomeVolumeMode().ToPtr()

			claim := workspaceobj.BuildHomeVolumeClaim(ws, resolved)
			require.NotNil(t, claim.Spec.VolumeMode)
			assert.Equal(t, corev1.PersistentVolumeBlock, *claim.Spec.VolumeMode)

			pod, err := workspaceobj.BuildRuntimePod(ws, resolved)
			require.NoError(t, err)

			rawAnn := pod.Annotations[workspaceobj.WorkspaceRolloutsAnnotation]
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

			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime:       testRCPlatform(t),
				Image:         cfg.RunnerImage().ToValue(),
				HomeClaimName: "ws-explicit-home",
				Storage:       workspacesv1alpha1.PersistentStorageSpec{VolumeMode: &explicitFS},
			}
			resolved.Storage.VolumeMode = cfg.HomeVolumeMode().ToPtr()

			claim := workspaceobj.BuildHomeVolumeClaim(ws, resolved)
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
			assert.NotEqual(t, prodCfg.RuntimeConfigHash, canaryCfg.RuntimeConfigHash)
		})
	})

	t.Run("resolves the effective Docker RuntimeClass for LXCFS", func(t *testing.T) {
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
	})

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
	t.Run("uses the RuntimeClass and Docker settings after defaults", func(t *testing.T) {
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

			placement := cfg.ArchivePlacement(ws, nil)
			assert.Equal(t, "docker", placement.NodeSelector["example.com/pool"])
			assert.Nil(t, placement.RuntimeClassName)

			ws.Spec.Docker = &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: false}
			optOut := rec.resolveManagerConfig(t.Context(), ws)
			assert.Empty(t, optOut.ArchivePlacement(ws, nil).NodeSelector)
		})
	})

	t.Run("keeps the topology hash when Docker lazy toggles", func(t *testing.T) {
		t.Parallel()

		workspace := &workspacesv1alpha1.Workspace{
			Name:      "ws-docker",
			Namespace: "tenant-a",
		}

		resolvedLazyOff := &workspaceobj.ResolvedWorkspace{
			Runtime: testRCPlatform(t),
			Image:   testRunnerImage,
			Docker: &rcplatform.WorkspaceDockerPodConfig{
				Image: "docker:28-dind",
				Lazy:  false,
			},
		}

		resolvedLazyOn := &workspaceobj.ResolvedWorkspace{
			Runtime: testRCPlatform(t),
			Image:   testRunnerImage,
			Docker: &rcplatform.WorkspaceDockerPodConfig{
				Image: "docker:28-dind",
				Lazy:  true,
			},
		}

		hashOff, err := workspaceobj.ComputeTopologyHash(workspace, resolvedLazyOff)
		require.NoError(t, err)

		hashOn, err := workspaceobj.ComputeTopologyHash(workspace, resolvedLazyOn)
		require.NoError(t, err)

		assert.Equal(t, hashOff, hashOn, "toggling docker.lazy must not change workspaceTopologyHash or replace running Pods")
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
		GPUResources:             workspaceobj.DefaultGPUResourceNames(),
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
	check.Equal(managerconfig.DefaultDockerDinDImage, cfg.Docker.DinDImage)
	check.Equal(managerconfig.DefaultDockerStorageSize, cfg.Docker.DefaultStorage.String())
	check.Equal(cfg.Docker, warm.Docker)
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
	assert.Equal(t, workspaceobj.DefaultGPUResourceNames(), r.GPUResources)
}

const (
	testDefaultsNamespace    = "defaults-ns"
	testDefaultsRuntimeClass = "kata-defaults"
	testDefaultsRunnerImage  = "ghcr.io/example/runner:test"
)

func TestDockerDefaults(t *testing.T) {
	t.Parallel()

	t.Run("follows the cluster default", func(t *testing.T) {
		t.Parallel()

		defaultOn := workspaceobj.DockerConfig{
			DefaultEnabled: true,
			RuntimeClass:   testDefaultsRuntimeClass,
		}

		t.Run("inherits cluster default when spec.docker is omitted", func(t *testing.T) {
			t.Parallel()

			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-default",
				Namespace: testDefaultsNamespace,
			}

			r := &WorkspaceReconciler{Docker: defaultOn}
			assert.True(t, r.staticManagerConfig(ws).DockerEnabled().ToValue())

			r.Docker.DefaultEnabled = false
			assert.False(t, r.staticManagerConfig(ws).DockerEnabled().ToValue())
		})

		t.Run("explicit spec.docker.enabled=false opts out of cluster default", func(t *testing.T) {
			t.Parallel()

			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-opt-out",
				Namespace: testDefaultsNamespace,
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
						Enabled: false,
					},
				},
			}

			r := &WorkspaceReconciler{Docker: defaultOn}
			assert.False(t, r.staticManagerConfig(ws).DockerEnabled().ToValue())
		})

		t.Run("non-Linux Workspace ignores cluster defaultEnabled when spec.docker is omitted", func(t *testing.T) {
			t.Parallel()

			r := &WorkspaceReconciler{
				Docker: defaultOn,
			}
			rt, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Windows})
			require.NoError(t, err)

			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-win",
				Namespace: testDefaultsNamespace,
			}
			resolved := &workspaceobj.ResolvedWorkspace{Runtime: rt}

			reason, msg, err := r.reconcileWorkspaceDocker(t.Context(), ws, resolved)
			require.NoError(t, err)
			assert.Empty(t, reason)
			assert.Empty(t, msg)
			assert.Nil(t, resolved.Docker)
		})
	})

	t.Run("applies to the default WarmPool", func(t *testing.T) {
		t.Parallel()

		defaultOn := workspaceobj.DockerConfig{
			DefaultEnabled: true,
			RuntimeClass:   testDefaultsRuntimeClass,
		}

		t.Run("resolves defaultWarmPool when spec.warmPoolRef is omitted", func(t *testing.T) {
			t.Parallel()

			rt, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
			require.NoError(t, err)

			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-blank",
				Namespace: testDefaultsNamespace,
			}
			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime: rt,
				Image:   testDefaultsRunnerImage,
			}

			assert.Equal(t, "pool-default", workspaceobj.WorkspaceWarmPoolName(ws, "pool-default"))
			assert.True(t, workspaceobj.WorkspaceEligibleForWarmPool(ws, resolved, "pool-default"))
			assert.False(t, workspaceobj.WorkspaceEligibleForWarmPool(ws, resolved, ""))

			ws.Spec.WarmPoolRef = &workspacesv1alpha1.LocalReference{Name: "pool-explicit"}
			assert.Equal(t, "pool-explicit", workspaceobj.WorkspaceWarmPoolName(ws, "pool-default"))
		})

		t.Run("warm pool inherits docker.defaultEnabled and matches Workspace", func(t *testing.T) {
			t.Parallel()

			pool := &workspacesv1alpha1.WorkspaceWarmPool{}
			rec := &WorkspaceWarmPoolReconciler{Docker: defaultOn}
			assert.True(t, rec.resolveManagerConfig(t.Context(), pool).DockerEnabled().ToValue())

			pool.Spec.Docker = &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: false}
			assert.False(t, rec.resolveManagerConfig(t.Context(), pool).DockerEnabled().ToValue())

			res := corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("1"),
					corev1.ResourceMemory: resource.MustParse("1Gi"),
				},
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("1"),
					corev1.ResourceMemory: resource.MustParse("1Gi"),
				},
			}
			runtimeRes, dockerRes := rcplatform.SplitDockerResources(res)
			candidate := &corev1.Pod{
				Spec: corev1.PodSpec{
					RuntimeClassName: new(testDefaultsRuntimeClass),
					InitContainers: []corev1.Container{
						{
							Name: rcplatform.DockerContainerName,
							SecurityContext: &corev1.SecurityContext{
								Privileged: new(true),
							},
							Resources: dockerRes,
						},
					},
					Containers: []corev1.Container{
						{
							Name:      "rc-kube",
							Image:     testDefaultsRunnerImage,
							Resources: runtimeRes,
						},
					},
				},
			}
			ws := &workspacesv1alpha1.Workspace{}
			r := &WorkspaceReconciler{Docker: defaultOn}
			cfg := r.staticManagerConfig(ws)
			resolved := plannedWarmWorkspace(t, ws, testRCPlatform(t), testDefaultsRunnerImage, cfg)

			assert.True(t, workspaceobj.WarmPodMatchesWorkspace(candidate, resolved, res))

			ws.Spec.Docker = &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: false}
			resolved = plannedWarmWorkspace(t, ws, testRCPlatform(t), testDefaultsRunnerImage, r.staticManagerConfig(ws))
			assert.False(t, workspaceobj.WarmPodMatchesWorkspace(candidate, resolved, res))
		})
	})

	// ROOT CAUSE:
	//
	// WorkspaceDockerSpec.Enabled previously had `json:"enabled,omitempty"` alongside
	// `+kubebuilder:default=true`. When a Go client (such as `rcctl workspace create --docker=false`)
	// serialized `&WorkspaceDockerSpec{Enabled: false}`, Go omitted `enabled` and emitted `{}`,
	// causing the Kubernetes API server to default `spec.docker.enabled` back to `true`.
	//
	// Removing `omitempty` from `Enabled` guarantees `"enabled":false` is emitted on the wire
	// whenever `spec.docker` is non-nil, while `spec.docker == nil` remains omitted.
	t.Run("keeps an explicit false in JSON", func(t *testing.T) {
		t.Parallel()

		raw, err := json.Marshal(&workspacesv1alpha1.WorkspaceDockerSpec{Enabled: false})
		require.NoError(t, err)
		assert.JSONEq(t, `{"enabled":false}`, string(raw))
	})
}
