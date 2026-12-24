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

package workspacectrl

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/homeclaims"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/storagearchive"
)

func resolveTestWorkspaceConfig(
	tb testing.TB,
	r *WorkspaceReconciler,
	ctx context.Context,
	ws *workspacesv1alpha1.Workspace,
) workspaceobj.ReconciledManagerConfig {
	tb.Helper()

	cfg, err := r.resolveManagerConfig(ctx, ws)
	require.NoError(tb, err)

	return cfg
}

func resolveTestWarmPoolConfig(
	tb testing.TB,
	store *managerconfig.Store,
	pool *workspacesv1alpha1.WorkspaceWarmPool,
) workspaceobj.ReconciledManagerConfig {
	tb.Helper()

	target, err := store.ResolveForWarmPool(tb.Context(), pool, nil)
	require.NoError(tb, err)

	return workspaceobj.ReconcileHomeConfig(target, storagearchive.Config{})
}

func newTestWorkspaceManagerConfig(
	tb testing.TB,
	ws *workspacesv1alpha1.Workspace,
	mutate ...func(*managerconfig.ManagerConfig),
) workspaceobj.ReconciledManagerConfig {
	tb.Helper()

	store := newTestManagerConfigStore(tb, mutate...)

	target, err := store.ResolveForWorkspace(tb.Context(), ws, nil)
	require.NoError(tb, err)

	return workspaceobj.ReconcileHomeConfig(target, storagearchive.Config{})
}

func withTestStorageArchive(archive storagearchive.Config) func(*managerconfig.ManagerConfig) {
	return func(cfg *managerconfig.ManagerConfig) {
		sa := managerconfig.StorageArchiveConfig{
			ClusterName:       archive.ClusterName,
			Bucket:            archive.DefaultBucket,
			Region:            archive.DefaultRegion,
			Endpoint:          archive.Endpoint,
			AccessRoleARN:     archive.AccessRoleARN,
			BlockArchiveImage: archive.BlockArchiveImage,
			HoldImage:         archive.HoldImage,
			Format:            archive.Format,
			RestoreMode:       archive.RestoreMode,
		}
		if archive.DisableTLS {
			sa.DisableTLS = new(true)
		}
		if archive.DefaultAfterSuspended != 0 {
			sa.AfterSuspended = &metav1.Duration{Duration: archive.DefaultAfterSuspended}
		}
		if archive.SessionDuration != 0 {
			sa.SessionDuration = &metav1.Duration{Duration: archive.SessionDuration}
		}
		if archive.RestoreParallel != 0 {
			sa.RestoreParallel = new(archive.RestoreParallel)
		}

		kopia := managerconfig.KopiaConfig{
			Image:     archive.KopiaImage,
			Resources: archive.KopiaResources.DeepCopy(),
			TmpfsSize: archive.KopiaTmpfsSize,
			ExtraArgs: archive.KopiaExtraArgs,
			ExtraEnvs: archive.KopiaExtraEnvs,
		}
		if archive.KopiaContentCacheMB != 0 {
			kopia.ContentCacheMB = new(archive.KopiaContentCacheMB)
		}
		if archive.KopiaMetadataCacheMB != 0 {
			kopia.MetadataCacheMB = new(archive.KopiaMetadataCacheMB)
		}
		if kopia.Image != "" || kopia.Resources != nil || kopia.ContentCacheMB != nil || kopia.MetadataCacheMB != nil || kopia.TmpfsSize != nil || len(kopia.ExtraArgs) > 0 || len(kopia.ExtraEnvs) > 0 {
			sa.Kopia = &kopia
		}

		cfg.StorageArchive = sa
	}
}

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
			cfg := resolveTestWorkspaceConfig(t, rec, context.Background(), ws)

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

			claim := homeclaims.New(ws, homeclaims.Inputs{
				Name:    resolved.HomeClaimName,
				Storage: resolved.Storage,
				Image:   resolved.Image,
			})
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
			cfg := resolveTestWorkspaceConfig(t, rec, context.Background(), ws)

			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime:       testRCPlatform(t),
				Image:         cfg.RunnerImage().ToValue(),
				HomeClaimName: "ws-explicit-home",
				Storage:       workspacesv1alpha1.PersistentStorageSpec{VolumeMode: &explicitFS},
			}
			resolved.Storage.VolumeMode = cfg.HomeVolumeMode().ToPtr()

			claim := homeclaims.New(ws, homeclaims.Inputs{
				Name:    resolved.HomeClaimName,
				Storage: resolved.Storage,
				Image:   resolved.Image,
			})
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

			prodCfg := resolveTestWorkspaceConfig(t, rec, context.Background(), prodWS)
			canaryCfg := resolveTestWorkspaceConfig(t, rec, context.Background(), canaryWS)

			assert.Empty(t, prodCfg.Rollouts.ActiveDecisions)
			assert.NotEqual(t, prodCfg.Effective.RuntimeConfigHash(), canaryCfg.Effective.RuntimeConfigHash())
		})

		t.Run("keeps running Pods current when only homeVolumeMode rolls out", func(t *testing.T) {
			t.Parallel()

			store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
rollouts:
  homeVolumeMode:
    default: Filesystem
`), "rv-1")
			require.NoError(t, err)

			rec := &WorkspaceReconciler{Config: store}
			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-home-mode",
				Namespace: canaryNS,
				UID:       "uid-home-mode",
			}

			cfgBefore := resolveTestWorkspaceConfig(t, rec, t.Context(), ws)
			assert.Equal(t, corev1.PersistentVolumeFilesystem, cfgBefore.HomeVolumeMode().ToValue())

			resolvedBefore := &workspaceobj.ResolvedWorkspace{
				Runtime:       testRCPlatform(t),
				Image:         cfgBefore.RunnerImage().ToValue(),
				RCKubeImage:   cfgBefore.RCKubeImage().ToValue(),
				HomeClaimName: "ws-home-mode-home",
				ManagerConfig: cfgBefore,
			}
			podBefore, err := workspaceobj.BuildRuntimePod(ws, resolvedBefore)
			require.NoError(t, err)

			_, err = store.ReloadFromYAML([]byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
rollouts:
  homeVolumeMode:
    default: Filesystem
    rules:
      - name: canary-block
        matchNamespaces: ["canary-*"]
        value: Block
`), "rv-2")
			require.NoError(t, err)

			cfgAfter := resolveTestWorkspaceConfig(t, rec, t.Context(), ws)
			assert.Equal(t, corev1.PersistentVolumeBlock, cfgAfter.HomeVolumeMode().ToValue())
			assert.Equal(t, "canary-block=Block", cfgAfter.Rollouts.ActiveDecisions[string(managerconfig.RolloutFlagHomeVolumeMode)])
			assert.Equal(t, cfgBefore.Effective.RuntimeConfigHash(), cfgAfter.Effective.RuntimeConfigHash(), "homeVolumeMode-only rollout must keep RuntimeConfigHash stable")

			resolvedAfter := *resolvedBefore
			resolvedAfter.ManagerConfig = cfgAfter
			fingerprintAfter, err := workspaceobj.ComputePlanFingerprint(ws, &resolvedAfter)
			require.NoError(t, err)
			assert.Equal(t, podBefore.Annotations[workspaceobj.WorkspacePlanFingerprintAnnotation], fingerprintAfter, "existing running Pod keeps its plan on homeVolumeMode rollout")

			newClaim := homeclaims.New(ws, homeclaims.Inputs{
				Name:    "ws-home-mode-home-new",
				Storage: workspacesv1alpha1.PersistentStorageSpec{VolumeMode: cfgAfter.HomeVolumeMode().ToPtr()},
				Image:   cfgAfter.RunnerImage().ToValue(),
			})
			require.NotNil(t, newClaim.Spec.VolumeMode)
			assert.Equal(t, corev1.PersistentVolumeBlock, *newClaim.Spec.VolumeMode, "new home PVC must receive rolled-out Block mode")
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

			cfg := resolveTestWorkspaceConfig(t, rec, context.Background(), ws)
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

			cfg := resolveTestWorkspaceConfig(t, rec, context.Background(), ws)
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

			cfg := resolveTestWorkspaceConfig(t, rec, context.Background(), ws)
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

			cfg := resolveTestWorkspaceConfig(t, rec, context.Background(), ws)
			assert.True(t, cfg.DockerEnabled().ToValue())
			assert.Equal(t, corev1.PersistentVolumeBlock, cfg.HomeVolumeMode().ToValue())
			assert.Equal(t, "kata-block=Block", cfg.Rollouts.ActiveDecisions[string(managerconfig.RolloutFlagHomeVolumeMode)])

			placement := cfg.ArchivePlacement(ws, nil)
			assert.Empty(t, placement.NodeSelector, "manager config Docker settings are no longer a placement source")
			assert.Nil(t, placement.RuntimeClassName)
		})
	})

	t.Run("keeps the plan fingerprint when Docker lazy toggles", func(t *testing.T) {
		t.Parallel()

		wsObj := &workspacesv1alpha1.Workspace{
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

		hashOff, err := workspaceobj.ComputePlanFingerprint(wsObj, resolvedLazyOff)
		require.NoError(t, err)

		hashOn, err := workspaceobj.ComputePlanFingerprint(wsObj, resolvedLazyOn)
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

func TestManagerConfigWorkspaceSettings(t *testing.T) {
	t.Parallel()

	store := newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
		cfg.Runtime.PodLevelResources = new(true)
		cfg.Needy.Image = "example/actor"
		cfg.DataPlane.GatewaySPIFFEID = "spiffe://example.test/gateway"
	})

	r := &WorkspaceReconciler{Config: store}
	cfg := resolveTestWorkspaceConfig(t, r, t.Context(), new(workspacesv1alpha1.Workspace))
	check := assert.New(t)
	check.Equal(new(true), cfg.Effective.Runtime.PodLevelResources)
	check.Equal("example/actor", cfg.Effective.Needy.Image)
	check.Equal("spiffe://example.test/gateway", cfg.Effective.DataPlane.GatewaySPIFFEID)
	check.Equal(string(workspaceobj.DefaultGPUResourceNames().Count), cfg.Effective.GPU.Resource)

	warm := resolveTestWarmPoolConfig(t, store, new(workspacesv1alpha1.WorkspaceWarmPool))
	check.Equal(cfg.Effective.Runtime.PodLevelResources, warm.Effective.Runtime.PodLevelResources)
	check.Equal(managerconfig.DefaultDockerDinDImage, cfg.Docker.DinDImage)
	check.Equal(managerconfig.DefaultDockerStorageSize, cfg.Docker.DefaultStorage.String())
	check.Equal(cfg.Docker, warm.Docker)
}

func TestWorkspaceConfigSetup(t *testing.T) {
	t.Parallel()

	store := newTestManagerConfigStore(t)

	r := &WorkspaceReconciler{Config: store}
	_, err := r.resolveManagerConfig(t.Context(), new(workspacesv1alpha1.Workspace))
	require.NoError(t, err)

	r.Config = nil
	_, err = r.resolveManagerConfig(t.Context(), new(workspacesv1alpha1.Workspace))
	require.ErrorContains(t, err, "manager config store")
}

const (
	testDefaultsNamespace    = "defaults-ns"
	testDefaultsRuntimeClass = "kata-defaults"
	testDefaultsRunnerImage  = "ghcr.io/example/runner:test"
)

func TestDockerDefaults(t *testing.T) {
	t.Parallel()

	withDockerDefaultOn := func(cfg *managerconfig.ManagerConfig) {
		cfg.Docker.RuntimeClass = testDefaultsRuntimeClass
		cfg.Defaults.Workspace.Docker = &managerconfig.DockerDefaults{Enabled: new(true)}
	}

	t.Run("follows the cluster default", func(t *testing.T) {
		t.Parallel()

		t.Run("inherits cluster default when spec.docker is omitted", func(t *testing.T) {
			t.Parallel()

			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-default",
				Namespace: testDefaultsNamespace,
			}

			r := &WorkspaceReconciler{Config: newTestManagerConfigStore(t, withDockerDefaultOn)}
			assert.True(t, resolveTestWorkspaceConfig(t, r, t.Context(), ws).DockerEnabled().ToValue())

			r.Config = newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.Docker.RuntimeClass = testDefaultsRuntimeClass
				cfg.Defaults.Workspace.Docker = &managerconfig.DockerDefaults{Enabled: new(false)}
			})
			assert.False(t, resolveTestWorkspaceConfig(t, r, t.Context(), ws).DockerEnabled().ToValue())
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

			r := &WorkspaceReconciler{Config: newTestManagerConfigStore(t, withDockerDefaultOn)}
			assert.False(t, resolveTestWorkspaceConfig(t, r, t.Context(), ws).DockerEnabled().ToValue())
		})

		t.Run("non-Linux Workspace ignores cluster defaultEnabled when spec.docker is omitted", func(t *testing.T) {
			t.Parallel()

			r := &WorkspaceReconciler{
				Config: newTestManagerConfigStore(t, withDockerDefaultOn),
			}
			rt, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Windows})
			require.NoError(t, err)

			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-win",
				Namespace: testDefaultsNamespace,
			}
			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime:       rt,
				ManagerConfig: resolveTestWorkspaceConfig(t, r, t.Context(), ws),
			}

			require.NoError(t, (&workspace.Workspace{
				Raw:  ws,
				Plan: resolved,
			}).SyncDocker(t.Context(), r.kube().Client()))
			assert.Nil(t, resolved.Docker)
		})
	})

	t.Run("applies to the default WarmPool", func(t *testing.T) {
		t.Parallel()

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

			store := newTestManagerConfigStore(t, withDockerDefaultOn)
			pool := &workspacesv1alpha1.WorkspaceWarmPool{}
			assert.True(t, resolveTestWarmPoolConfig(t, store, pool).DockerEnabled().ToValue())

			pool.Spec.Docker = &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: false}
			assert.False(t, resolveTestWarmPoolConfig(t, store, pool).DockerEnabled().ToValue())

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
			r := &WorkspaceReconciler{Config: store}
			cfg := resolveTestWorkspaceConfig(t, r, t.Context(), ws)
			resolved := plannedWarmWorkspace(t, ws, testRCPlatform(t), testDefaultsRunnerImage, cfg)

			assert.True(t, workspaceobj.WarmPodMatchesWorkspace(candidate, resolved, res))

			ws.Spec.Docker = &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: false}
			resolved = plannedWarmWorkspace(t, ws, testRCPlatform(t), testDefaultsRunnerImage, resolveTestWorkspaceConfig(t, r, t.Context(), ws))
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
