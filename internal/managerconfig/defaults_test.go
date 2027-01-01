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

package managerconfig

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDefaultsMerge(t *testing.T) {
	t.Parallel()

	const (
		ruleKeepDocker = "keep-docker"
		globTeam       = "team-*"
		globProd       = "prod-*"
		scFastSSD      = "fast-ssd"
		modeBlock      = "Block"
		modeFilesystem = "Filesystem"
	)

	t.Run("false bool pointer overrides true and nil preserves true", func(t *testing.T) {
		t.Parallel()

		cfg := DefaultsConfig{
			Workspace: WorkspaceDefaults{
				Docker: &DockerDefaults{
					Enabled: new(true),
				},
			},
			Rules: []DefaultRule{
				{
					Name:            ruleKeepDocker,
					MatchNamespaces: []string{globTeam},
					Workspace: WorkspaceDefaults{
						Docker: &DockerDefaults{
							Enabled: nil,
						},
					},
				},
				{
					Name:            "disable-docker",
					MatchNamespaces: []string{"team-restricted"},
					Workspace: WorkspaceDefaults{
						Docker: &DockerDefaults{
							Enabled: new(false),
						},
					},
				},
			},
		}

		kept, matched := cfg.ResolveWorkspace(EvalContext{Namespace: "team-alpha"})
		assert.Equal(t, []string{ruleKeepDocker}, matched)
		require.NotNil(t, kept.Docker)
		require.NotNil(t, kept.Docker.Enabled)
		assert.True(t, *kept.Docker.Enabled)

		disabled, matched := cfg.ResolveWorkspace(EvalContext{Namespace: "team-restricted"})
		assert.Equal(t, []string{ruleKeepDocker, "disable-docker"}, matched)
		require.NotNil(t, disabled.Docker)
		require.NotNil(t, disabled.Docker.Enabled)
		assert.False(t, *disabled.Docker.Enabled)
	})

	t.Run("automountServiceAccountToken false overrides true, nil preserves, and rule overrides base", func(t *testing.T) {
		t.Parallel()

		const (
			ruleKeepBase   = "keep-base"
			ruleAllowToken = "allow-token"
			nsTeamOps      = "team-ops"
		)

		cfg := DefaultsConfig{
			Workspace: WorkspaceDefaults{
				AutomountServiceAccountToken: new(false),
			},
			Rules: []DefaultRule{
				{
					Name:            ruleKeepBase,
					MatchNamespaces: []string{globTeam},
					Workspace: WorkspaceDefaults{
						Image: "registry.example.com/team:1",
					},
				},
				{
					Name:            ruleAllowToken,
					MatchNamespaces: []string{nsTeamOps},
					Workspace: WorkspaceDefaults{
						AutomountServiceAccountToken: new(true),
					},
				},
				{
					Name:            "deny-token-override",
					MatchNamespaces: []string{nsTeamOps},
					MatchLabels: map[string]string{
						"security": "restricted",
					},
					Workspace: WorkspaceDefaults{
						AutomountServiceAccountToken: new(false),
					},
				},
			},
		}

		kept, matched := cfg.ResolveWorkspace(EvalContext{Namespace: "team-alpha"})
		assert.Equal(t, []string{ruleKeepBase}, matched)
		require.NotNil(t, kept.AutomountServiceAccountToken)
		assert.False(t, *kept.AutomountServiceAccountToken)

		enabled, matched := cfg.ResolveWorkspace(EvalContext{Namespace: nsTeamOps})
		assert.Equal(t, []string{ruleKeepBase, ruleAllowToken}, matched)
		require.NotNil(t, enabled.AutomountServiceAccountToken)
		assert.True(t, *enabled.AutomountServiceAccountToken)

		denied, matched := cfg.ResolveWorkspace(EvalContext{
			Namespace: nsTeamOps,
			Labels: map[string]string{
				"security": "restricted",
			},
		})
		assert.Equal(t, []string{ruleKeepBase, ruleAllowToken, "deny-token-override"}, matched)
		require.NotNil(t, denied.AutomountServiceAccountToken)
		assert.False(t, *denied.AutomountServiceAccountToken)
	})

	t.Run("mutating resolved defaults does not alias base or overlay pointers", func(t *testing.T) {
		t.Parallel()

		baseEnabled := true
		ruleEnabled := false
		baseAutomount := false

		cfg := DefaultsConfig{
			Workspace: WorkspaceDefaults{
				Image:                        "registry.example.com/base:1",
				AutomountServiceAccountToken: &baseAutomount,
				Storage: &StorageDefaults{
					StorageClassName: scFastSSD,
					VolumeMode:       modeBlock,
				},
				Docker: &DockerDefaults{
					Enabled: &baseEnabled,
				},
				WarmPoolRef: &LocalReferenceDefault{
					Name: "pool-a",
				},
			},
			Env: EnvDefaults{
				Storage: &StorageDefaults{
					StorageClassName: "env-ssd",
					VolumeMode:       modeFilesystem,
				},
			},
			Rules: []DefaultRule{
				{
					Name:            "override",
					MatchNamespaces: []string{globProd},
					Workspace: WorkspaceDefaults{
						Docker: &DockerDefaults{
							Enabled: &ruleEnabled,
						},
					},
				},
			},
		}

		ws, _ := cfg.ResolveWorkspace(EvalContext{Namespace: testNSProd})
		require.NotNil(t, ws.Storage)
		require.NotNil(t, ws.Docker)
		require.NotNil(t, ws.Docker.Enabled)
		require.NotNil(t, ws.AutomountServiceAccountToken)
		require.NotNil(t, ws.WarmPoolRef)

		ws.Storage.StorageClassName = "mutated-sc"
		ws.Storage.VolumeMode = modeFilesystem
		*ws.Docker.Enabled = true
		*ws.AutomountServiceAccountToken = true
		ws.WarmPoolRef.Name = "mutated-pool"

		env, _ := cfg.ResolveEnv(EvalContext{Namespace: testNSProd})
		require.NotNil(t, env.Storage)
		env.Storage.StorageClassName = "mutated-env-sc"

		assert.Equal(t, scFastSSD, cfg.Workspace.Storage.StorageClassName)
		assert.Equal(t, modeBlock, cfg.Workspace.Storage.VolumeMode)
		assert.True(t, baseEnabled)
		assert.False(t, ruleEnabled)
		assert.False(t, baseAutomount)
		assert.Equal(t, "pool-a", cfg.Workspace.WarmPoolRef.Name)
		assert.Equal(t, "env-ssd", cfg.Env.Storage.StorageClassName)

		wsAgain, _ := cfg.ResolveWorkspace(EvalContext{Namespace: testNSProd})
		assert.Equal(t, scFastSSD, wsAgain.Storage.StorageClassName)
		assert.Equal(t, modeBlock, wsAgain.Storage.VolumeMode)
		assert.False(t, *wsAgain.Docker.Enabled)
		require.NotNil(t, wsAgain.AutomountServiceAccountToken)
		assert.False(t, *wsAgain.AutomountServiceAccountToken)
		assert.Equal(t, "pool-a", wsAgain.WarmPoolRef.Name)
	})

	t.Run("zero values in overlay preserve base fields", func(t *testing.T) {
		t.Parallel()

		base := DefaultsConfig{
			Workspace: WorkspaceDefaults{
				Image:                        "registry.example.com/base:1",
				RuntimeClassName:             "kata",
				AutomountServiceAccountToken: new(false),
				Storage: &StorageDefaults{
					StorageClassName: scFastSSD,
					VolumeMode:       modeBlock,
				},
				WarmPoolRef: &LocalReferenceDefault{
					Name: "pool-base",
				},
			},
			Env: EnvDefaults{
				Storage: &StorageDefaults{
					StorageClassName: "env-fast",
					VolumeMode:       modeBlock,
				},
			},
		}

		overlay := DefaultsConfig{
			Workspace: WorkspaceDefaults{
				RuntimeClassName: testRuntimeClassGVisor,
				Storage: &StorageDefaults{
					StorageClassName: "ultra-ssd",
				},
				WarmPoolRef: &LocalReferenceDefault{},
			},
			Env: EnvDefaults{
				Storage: &StorageDefaults{
					VolumeMode: modeFilesystem,
				},
			},
		}

		merged := Merge(ManagerConfig{Defaults: base}, ManagerConfig{Defaults: overlay}).Defaults

		assert.Equal(t, "registry.example.com/base:1", merged.Workspace.Image)
		assert.Equal(t, testRuntimeClassGVisor, merged.Workspace.RuntimeClassName)
		require.NotNil(t, merged.Workspace.AutomountServiceAccountToken)
		assert.False(t, *merged.Workspace.AutomountServiceAccountToken)
		require.NotNil(t, merged.Workspace.Storage)
		assert.Equal(t, "ultra-ssd", merged.Workspace.Storage.StorageClassName)
		assert.Equal(t, modeBlock, merged.Workspace.Storage.VolumeMode)
		require.NotNil(t, merged.Workspace.WarmPoolRef)
		assert.Equal(t, "pool-base", merged.Workspace.WarmPoolRef.Name)

		require.NotNil(t, merged.Env.Storage)
		assert.Equal(t, "env-fast", merged.Env.Storage.StorageClassName)
		assert.Equal(t, modeFilesystem, merged.Env.Storage.VolumeMode)
	})
}

func TestStoreIsolation(t *testing.T) {
	t.Parallel()

	cfg := ManagerConfig{
		Runtime: RuntimeConfig{
			RCKubeImage: "registry.example.com/rc-kube:test",
		},
		Defaults: DefaultsConfig{
			Workspace: WorkspaceDefaults{
				Storage: &StorageDefaults{
					StorageClassName: "static-ssd",
				},
			},
		},
	}

	store, err := NewStore(cfg, nil, "")
	require.NoError(t, err)
	require.NotNil(t, store)

	// Mutating the caller's struct must not affect the stored snapshot.
	cfg.Defaults.Workspace.Storage.StorageClassName = "mutated"

	snap := store.Current()
	require.NotNil(t, snap)
	assert.Equal(t, uint64(1), snap.Generation)
	assert.Equal(t, "registry.example.com/rc-kube:test", snap.Config.Runtime.RCKubeImage)
	assert.Equal(t, DefaultConfig().Runtime.RunnerImage, snap.Config.Runtime.RunnerImage)
	assert.Equal(t, "static-ssd", snap.Config.Defaults.Workspace.Storage.StorageClassName)
	assert.NotEmpty(t, snap.RuntimeConfigHash)
	assert.NotEmpty(t, snap.RolloutsHash)
}

func TestMatchesAnyGlob(t *testing.T) {
	t.Parallel()

	assert.True(t, MatchesAnyGlob("anything", nil))
	assert.True(t, MatchesAnyGlob("anything", []string{}))
	assert.True(t, MatchesAnyGlob("team-alpha", []string{"prod-*", "team-*"}))
	assert.False(t, MatchesAnyGlob("dev-alpha", []string{"prod-*", "team-*"}))
	assert.False(t, MatchesAnyGlob("team-alpha", []string{"[invalid"}))
}

func TestResolveWorkspaceLayers(t *testing.T) {
	t.Parallel()

	cfg := DefaultsConfig{
		Workspace: WorkspaceDefaults{Docker: &DockerDefaults{Enabled: new(true)}},
		Rules: []DefaultRule{
			{
				Name:      "disable",
				When:      "hasGPU",
				Workspace: WorkspaceDefaults{Docker: &DockerDefaults{Enabled: new(false)}},
			},
			{
				Name:      "independent",
				Workspace: WorkspaceDefaults{Image: "example/image"},
			},
		},
	}
	layers := cfg.ResolveWorkspaceLayers(EvalContext{HasGPU: true})
	enabled := layers.ResolvePtr(func(ws WorkspaceDefaults) *bool {
		if ws.Docker == nil {
			return nil
		}

		return ws.Docker.Enabled
	})
	assert.Equal(t, new(false), enabled.ToPtr())
	assert.Equal(t, "disable", enabled.Source())
	assert.Equal(t, []string{"", "disable"}, enabled.Sources())
}

func TestDefaultSources(t *testing.T) {
	t.Parallel()

	const raw = `
defaults:
  workspace:
    storage:
      volumeMode: Block
  rules:
    - name: example
      workspace:
        image: example/image
rollouts:
  runnerImage:
    default: example/base
  features:
    dockerLazy:
      default: false
`

	var explicit ManagerConfig

	explicit.Defaults.Workspace.Storage = &StorageDefaults{StorageClassName: "premium"}
	store, err := NewStore(explicit, []byte(raw), "1")
	require.NoError(t, err)

	first := store.Current()
	check := assert.New(t)
	check.Equal([]Origin{Document}, first.Sources("defaults.workspace.storage.volumeMode"))
	check.Equal([]Origin{Explicit}, first.Sources("defaults.workspace.storage.storageClassName"))
	check.Equal([]Origin{Document}, first.Sources("defaults.rules"))
	check.Equal([]Origin{Document}, first.Sources("rollouts.runnerImage"))
	check.Equal([]Origin{Document}, first.Sources("rollouts.features.dockerLazy"))
}

func TestValidateWorkspaceDefaults(t *testing.T) {
	t.Parallel()

	_, err := NewStore(ManagerConfig{}, []byte(`
defaults:
  workspace:
    tolerations:
      - {operator: Equal}
      - {key: "bad key", operator: Bad, effect: Unknown}
      - {key: pool, value: "bad value"}
  rules:
    - name: invalid
      when: 'os == 1'
      workspace:
        tolerations:
          - {key: pool, operator: Exists, value: reserved}
          - {key: pool, effect: NoSchedule, tolerationSeconds: 60}
          - {key: pool, operator: Gt, value: large}
`), "")
	require.Error(t, err)

	for _, path := range []string{
		"defaults.workspace.tolerations[0].key",
		"defaults.workspace.tolerations[1].key",
		"defaults.workspace.tolerations[1].operator",
		"defaults.workspace.tolerations[1].effect",
		"defaults.workspace.tolerations[2].value",
		"defaults.rules[0].when",
		"defaults.rules[0].workspace.tolerations[0].value",
		"defaults.rules[0].workspace.tolerations[1].tolerationSeconds",
		"defaults.rules[0].workspace.tolerations[2].value",
	} {
		assert.ErrorContains(t, err, path)
	}
}
