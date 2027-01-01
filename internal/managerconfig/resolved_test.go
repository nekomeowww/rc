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
	corev1 "k8s.io/api/core/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/pkg/cfval"
)

func TestResolvedConfig(t *testing.T) {
	t.Parallel()

	t.Run("distinguishes identical defaults across a reload", func(t *testing.T) {
		t.Parallel()

		store, err := NewStore(ManagerConfig{}, nil, "")
		require.NoError(t, err)

		const defaults = "defaults:\n  workspace:\n    storage:\n      volumeMode: Block\n"

		_, err = store.ReloadFromYAML([]byte(defaults), "1")
		require.NoError(t, err)

		ws := new(workspacesv1alpha1.Workspace)
		view := store.Current().Resolved().ForWorkspace(ws)
		_, err = store.ReloadFromYAML([]byte(defaults+"rollouts:\n  homeVolumeMode:\n    default: Block\n"), "2")
		require.NoError(t, err)

		pool := store.Current().Resolved().ForWarmPool(new(workspacesv1alpha1.WorkspaceWarmPool))

		assert.Equal(t, corev1.PersistentVolumeBlock, view.HomeVolumeMode().ToValue())
		assert.Equal(t, cfval.SourceDefault, view.HomeVolumeMode().Source())
		assert.Equal(t, cfval.SourceRollout, pool.HomeVolumeMode().Source())
		assert.True(t, pool.HomeVolumeMode().IsDefault())
	})
}

func TestAbsentStoragePolicy(t *testing.T) {
	t.Parallel()

	store, err := NewStore(ManagerConfig{}, nil, "")
	require.NoError(t, err)

	view := store.Current().Resolved().ForWorkspace(new(workspacesv1alpha1.Workspace))
	assert.False(t, view.Rollouts.HomeVolumeMode.IsSet())
	assert.Equal(t, cfval.SourceBuiltin, view.HomeVolumeMode().Source())
}

func TestResolvedTargetIsolation(t *testing.T) {
	t.Parallel()

	store, err := NewStore(ManagerConfig{
		Runtime: RuntimeConfig{WindowsRunnerImage: "example/windows"},
	}, nil, "")
	require.NoError(t, err)

	cfg := store.Current().Resolved()
	ws := new(workspacesv1alpha1.Workspace)
	ws.Spec.OS = corev1.Windows
	ws.Spec.Docker = &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: false}
	ws.Spec.Storage = &workspacesv1alpha1.PersistentStorageSpec{VolumeMode: new(corev1.PersistentVolumeBlock)}
	view := cfg.ForWorkspace(ws)
	ws.Spec.Docker.Enabled = true
	*ws.Spec.Storage.VolumeMode = corev1.PersistentVolumeFilesystem
	ws.Spec.Image = "example/custom"

	assert.False(t, view.DockerEnabled().ToValue())
	assert.True(t, view.DockerEnabled().IsExplicit())
	assert.Equal(t, corev1.PersistentVolumeBlock, view.HomeVolumeMode().ToValue())
	assert.Equal(t, "example/windows", view.RunnerImage().ToValue())
	assert.Equal(t, "example/custom", cfg.ForWorkspace(ws).RunnerImage().ToValue())

	env := new(workspacesv1alpha1.WorkspaceEnvironment)
	env.Status.CurrentImage = "example/pinned"
	editor := cfg.ForEnvironment(env)
	env.Spec.Image = "example/explicit"

	assert.Equal(t, "example/pinned", editor.EditorImage().ToValue())
	assert.Equal(t, cfval.SourceObserved, editor.EditorImage().Source())
	assert.Equal(t, "example/explicit", cfg.ForEnvironment(env).EditorImage().ToValue())
}

func TestRunnerImageByOS(t *testing.T) {
	t.Parallel()

	store, err := NewStore(ManagerConfig{
		Runtime: RuntimeConfig{
			RunnerImage:       "example/linux",
			DarwinRunnerImage: "example/mac",
		},
	}, nil, "")
	require.NoError(t, err)

	cfg := store.Current().Resolved()
	ws := new(workspacesv1alpha1.Workspace)
	assert.Equal(t, "example/linux", cfg.ForWorkspace(ws).RunnerImage().ToValue())
	ws.Spec.OS = "darwin"
	assert.Equal(t, "example/mac", cfg.ForWorkspace(ws).RunnerImage().ToValue())
	ws.Spec.OS = corev1.Windows
	assert.False(t, cfg.ForWorkspace(ws).RunnerImage().IsSet())
	ws.Spec.Image = "example/custom"
	custom := cfg.ForWorkspace(ws)
	assert.True(t, custom.RunnerImage().IsExplicit())
	assert.Equal(t, "example/linux", custom.WorktreeInitializerImage)
}

func TestEmptyStringDefaults(t *testing.T) {
	t.Parallel()

	cfg := ManagerConfig{}
	_, decisions := cfg.ResolveForWorkspace(EvalContext{})
	assert.False(t, decisions.RunnerImage.IsSet())
	assert.True(t, decisions.LXCFSDir.IsSet())

	store, err := NewStore(cfg, nil, "")
	require.NoError(t, err)

	target := store.Current().Resolved().ForWorkspace(new(workspacesv1alpha1.Workspace))
	assert.False(t, target.RuntimeClassName().IsSet())
	assert.False(t, target.HomeStorageClass().IsSet())
	assert.Equal(t, cfval.SourceDefault, target.RunnerImage().Source())
}

func TestWorkspaceDefaultsCascade(t *testing.T) {
	t.Parallel()

	ws := new(workspacesv1alpha1.Workspace)
	store, err := NewStore(ManagerConfig{}, nil, "")
	require.NoError(t, err)

	base := store.Current().Resolved().ForWorkspace(ws)
	assert.Equal(t, "ghcr.io/nekomeowww/rc/runner:latest", base.RunnerImage().ToValue())
	assert.Equal(t, cfval.Of(false, cfval.SourceBuiltin), base.DockerEnabled())
	assert.Equal(t, cfval.Of(corev1.PersistentVolumeFilesystem, cfval.SourceBuiltin), base.HomeVolumeMode())
	assert.Equal(t, cfval.Default(""), base.Rollouts.LXCFSDir)

	const config = "runtime:\n  runnerImage: example/config\n"

	_, err = store.ReloadFromYAML([]byte(config), "1")
	require.NoError(t, err)
	assert.Equal(t, "example/config", store.Current().Resolved().ForWorkspace(ws).RunnerImage().ToValue())

	overlay := ManagerConfig{Runtime: RuntimeConfig{RunnerImage: "example/override"}}
	store, err = NewStore(overlay, []byte(config), "1")
	require.NoError(t, err)
	assert.Equal(t, "example/override", store.Current().Resolved().ForWorkspace(ws).RunnerImage().ToValue())

	const defaults = "defaults:\n  workspace:\n    image: example/workspace\n"

	_, err = store.ReloadFromYAML([]byte(config+defaults), "2")
	require.NoError(t, err)
	assert.Equal(t, "example/workspace", store.Current().Resolved().ForWorkspace(ws).RunnerImage().ToValue())

	const rollout = "rollouts:\n  runnerImage:\n    default: example/rollout\n"

	_, err = store.ReloadFromYAML([]byte(config+defaults+rollout), "3")
	require.NoError(t, err)

	cfg := store.Current().Resolved()
	assert.Equal(t, "example/rollout", cfg.ForWorkspace(ws).RunnerImage().ToValue())
	ws.Spec.Image = "example/explicit"
	image := cfg.ForWorkspace(ws).RunnerImage()
	assert.Equal(t, "example/explicit", image.ToValue())
	assert.Equal(t, []cfval.Source{cfval.SourceDefault, cfval.SourceRollout, cfval.SourceExplicit}, image.Sources())
}

// ROOT CAUSE:
// Rollout matching inherited Linux placement defaults on Windows while
// capability planning ignored them. Resolve placement once for both stages.
func TestHomePlacement(t *testing.T) {
	t.Parallel()

	store, err := NewStore(ManagerConfig{
		Defaults: DefaultsConfig{Workspace: WorkspaceDefaults{
			RuntimeClassName: "linux-default",
			Docker:           &DockerDefaults{Enabled: new(true)},
		}},
		Docker: DockerConfig{RuntimeClass: "docker-default"},
	}, nil, "")
	require.NoError(t, err)

	view := store.Current().Resolved()
	ws := new(workspacesv1alpha1.Workspace)
	ws.Spec.OS = corev1.Windows
	target := view.ForWorkspace(ws)
	assert.False(t, target.RuntimeClassName().IsSet())
	assert.False(t, target.DockerEnabled().ToValue())

	ws.Spec.RuntimeClassName = new("windows-explicit")
	assert.Equal(t, "windows-explicit", view.ForWorkspace(ws).RuntimeClassName().ToValue())
	pool := view.ForWarmPool(new(workspacesv1alpha1.WorkspaceWarmPool))
	assert.Equal(t, "docker-default", pool.RuntimeClassName().ToValue())
	assert.True(t, pool.DockerEnabled().ToValue())
}

func TestHomeSettings(t *testing.T) {
	t.Parallel()

	store, err := NewStore(ManagerConfig{}, []byte(`
runtime:
  podLevelResources: true
defaults:
  rules:
    - name: team
      matchLabels: {team: engineering}
      workspace:
        warmPoolRef: {name: team-pool}
`), "1")
	require.NoError(t, err)

	workspace := new(workspacesv1alpha1.Workspace)
	workspace.Labels = map[string]string{"team": "engineering"}
	target := store.Current().Resolved().ForWorkspace(workspace)
	check := assert.New(t)
	check.Equal("team-pool", target.DefaultWarmPool())
	check.True(target.PodLevelResources())

	next, err := store.ReloadFromYAML(nil, "2")
	require.NoError(t, err)

	pool := next.Resolved().ForWarmPool(new(workspacesv1alpha1.WorkspaceWarmPool))
	check.Empty(pool.DefaultWarmPool())
	check.False(pool.PodLevelResources())
	check.Equal("team-pool", target.DefaultWarmPool())
}

func TestRuntimeToolImages(t *testing.T) {
	t.Parallel()

	defaults := DefaultRuntimeConfig()
	snapshot := new(Snapshot)
	home := snapshot.Resolved().ForWorkspace(new(workspacesv1alpha1.Workspace))
	env := snapshot.Resolved().ForEnvironment(new(workspacesv1alpha1.WorkspaceEnvironment))
	check := assert.New(t)
	check.Equal(cfval.Of(defaults.RCKubeImage, cfval.SourceBuiltin), home.RCKubeImage())
	check.Equal(cfval.Of(defaults.EnvToolsImage, cfval.SourceBuiltin), home.EnvToolsImage())
	check.Equal(home.RCKubeImage(), env.RCKubeImage())
	check.Equal(home.EnvToolsImage(), env.EnvToolsImage())

	snapshot.Config.Runtime = RuntimeConfig{
		RCKubeImage:   "example/kube",
		EnvToolsImage: "example/tools",
	}
	home = snapshot.Resolved().ForWorkspace(new(workspacesv1alpha1.Workspace))
	env = snapshot.Resolved().ForEnvironment(new(workspacesv1alpha1.WorkspaceEnvironment))

	check.Equal("example/kube", home.RCKubeImage().ToValue())
	check.Equal([]cfval.Source{cfval.SourceBuiltin, cfval.SourceDefault}, home.RCKubeImage().Sources())
	check.Equal("example/tools", home.EnvToolsImage().ToValue())
	check.Equal([]cfval.Source{cfval.SourceBuiltin, cfval.SourceDefault}, home.EnvToolsImage().Sources())
	check.Equal(home.RCKubeImage(), env.RCKubeImage())
	check.Equal(home.EnvToolsImage(), env.EnvToolsImage())
}

func TestResolveDRA(t *testing.T) {
	t.Parallel()

	cfg := GPUConfig{DRA: &GPUDRAConfig{
		DeviceClassName:   " shared ",
		MemoryCapacityKey: "example.com/memory",
		DriverType:        DRADriverTypeVFIO,
	}}
	check := assert.New(t)
	request := cfg.ResolveDRA(" dedicated ")
	check.Equal("dedicated", request.DeviceClassName)
	check.Equal(DRADriverTypeVFIO, request.DriverType)
	check.Equal("example.com/memory", request.MemoryCapacityKey)
	check.Equal("shared", cfg.ResolveDRA("  ").DeviceClassName)
	check.Equal(" shared ", cfg.DRA.DeviceClassName)
	check.Equal(DRADriverTypeHostDevice, GPUConfig{}.ResolveDRA("").DriverType)
}

func TestAutomountServiceAccountToken(t *testing.T) {
	t.Parallel()

	t.Run("unset when omitted from cluster defaults and workspace spec", func(t *testing.T) {
		t.Parallel()

		store, err := NewStore(ManagerConfig{}, nil, "")
		require.NoError(t, err)

		view := store.Current().Resolved()
		assert.False(t, view.ForWorkspace(new(workspacesv1alpha1.Workspace)).AutomountServiceAccountToken().IsSet())
		assert.False(t, view.ForWarmPool(new(workspacesv1alpha1.WorkspaceWarmPool)).AutomountServiceAccountToken().IsSet())

		var nilHome *ResolvedHomeConfig
		assert.False(t, nilHome.AutomountServiceAccountToken().IsSet())
	})

	t.Run("honors defaults, conditional rules, explicit overrides, and isolation", func(t *testing.T) {
		t.Parallel()

		const (
			nsDev        = "dev"
			labelEnabled = "true"
			raw          = `
defaults:
  workspace:
    automountServiceAccountToken: false
  rules:
    - name: ops-namespaces
      matchNamespaces: ["ops-*"]
      workspace:
        automountServiceAccountToken: true
    - name: cel-opt-in
      when: '"rc.ayaka.io/allow-sa-token" in labels && labels["rc.ayaka.io/allow-sa-token"] == "true"'
      workspace:
        automountServiceAccountToken: true
`
		)

		store, err := NewStore(ManagerConfig{}, []byte(raw), "1")
		require.NoError(t, err)

		view := store.Current().Resolved()

		linuxWS := &workspacesv1alpha1.Workspace{}
		linuxWS.Namespace = nsDev
		linuxField := view.ForWorkspace(linuxWS).AutomountServiceAccountToken()
		assert.True(t, linuxField.IsSet())
		assert.False(t, linuxField.ToValue())
		assert.Equal(t, cfval.SourceDefault, linuxField.Source())

		winWS := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: corev1.Windows,
			},
		}
		winWS.Namespace = nsDev
		winField := view.ForWorkspace(winWS).AutomountServiceAccountToken()
		assert.True(t, winField.IsSet())
		assert.False(t, winField.ToValue())
		assert.Equal(t, cfval.SourceDefault, winField.Source())

		opsWS := &workspacesv1alpha1.Workspace{}
		opsWS.Namespace = "ops-prod"
		opsField := view.ForWorkspace(opsWS).AutomountServiceAccountToken()
		assert.True(t, opsField.IsSet())
		assert.True(t, opsField.ToValue())
		assert.Equal(t, cfval.SourceDefault, opsField.Source())

		celWS := &workspacesv1alpha1.Workspace{}
		celWS.Namespace = nsDev
		celWS.Labels = map[string]string{
			"rc.ayaka.io/allow-sa-token": labelEnabled,
		}
		celField := view.ForWorkspace(celWS).AutomountServiceAccountToken()
		assert.True(t, celField.IsSet())
		assert.True(t, celField.ToValue())
		assert.Equal(t, cfval.SourceDefault, celField.Source())

		explicitVal := true
		explicitWS := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				AutomountServiceAccountToken: &explicitVal,
			},
		}
		explicitWS.Namespace = nsDev
		resolvedExplicit := view.ForWorkspace(explicitWS)
		explicitVal = false
		explicitField := resolvedExplicit.AutomountServiceAccountToken()
		assert.True(t, explicitField.IsExplicit())
		assert.True(t, explicitField.ToValue())
		assert.Equal(t, []cfval.Source{cfval.SourceDefault, cfval.SourceExplicit}, explicitField.Sources())

		explicitFalseWS := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				AutomountServiceAccountToken: new(false),
			},
		}
		explicitFalseWS.Namespace = "ops-prod"
		explicitFalseField := view.ForWorkspace(explicitFalseWS).AutomountServiceAccountToken()
		assert.True(t, explicitFalseField.IsExplicit())
		assert.False(t, explicitFalseField.ToValue())
		assert.Equal(t, []cfval.Source{cfval.SourceDefault, cfval.SourceExplicit}, explicitFalseField.Sources())
	})

	t.Run("gates cluster default off on darwin and hyper-v vm while honoring explicit spec", func(t *testing.T) {
		t.Parallel()

		store, err := NewStore(ManagerConfig{
			Defaults: DefaultsConfig{
				Workspace: WorkspaceDefaults{
					AutomountServiceAccountToken: new(true),
				},
			},
		}, nil, "")
		require.NoError(t, err)

		view := store.Current().Resolved()

		darwinWS := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: podspec.Darwin,
			},
		}
		assert.False(t, view.ForWorkspace(darwinWS).AutomountServiceAccountToken().IsSet())

		darwinExplicitWS := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS:                           podspec.Darwin,
				AutomountServiceAccountToken: new(true),
			},
		}
		darwinExplicit := view.ForWorkspace(darwinExplicitWS).AutomountServiceAccountToken()
		assert.True(t, darwinExplicit.IsExplicit())
		assert.True(t, darwinExplicit.ToValue())
		assert.Equal(t, []cfval.Source{cfval.SourceExplicit}, darwinExplicit.Sources())

		hyperVWS := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: corev1.Windows,
				NodeSelector: map[string]string{
					podspec.VirtualKubeletProviderKey: podspec.HyperVVirtualKubeletProvider,
				},
			},
		}
		assert.False(t, view.ForWorkspace(hyperVWS).AutomountServiceAccountToken().IsSet())

		hyperVExplicitWS := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: corev1.Windows,
				NodeSelector: map[string]string{
					podspec.VirtualKubeletProviderKey: podspec.HyperVVirtualKubeletProvider,
				},
				AutomountServiceAccountToken: new(true),
			},
		}
		hyperVExplicit := view.ForWorkspace(hyperVExplicitWS).AutomountServiceAccountToken()
		assert.True(t, hyperVExplicit.IsExplicit())
		assert.True(t, hyperVExplicit.ToValue())
		assert.Equal(t, []cfval.Source{cfval.SourceExplicit}, hyperVExplicit.Sources())
	})

	t.Run("changes runtime config hash on hot reload", func(t *testing.T) {
		t.Parallel()

		store, err := NewStore(ManagerConfig{}, nil, "")
		require.NoError(t, err)

		ws := new(workspacesv1alpha1.Workspace)
		before := store.Current().Resolved().ForWorkspace(ws).Effective.RuntimeConfigHash()

		_, err = store.ReloadFromYAML([]byte("defaults:\n  workspace:\n    automountServiceAccountToken: false\n"), "1")
		require.NoError(t, err)

		after := store.Current().Resolved().ForWorkspace(ws).Effective.RuntimeConfigHash()
		assert.NotEqual(t, before, after)
	})
}

func TestHyperVDefaultToleration(t *testing.T) {
	t.Parallel()

	var cfg ManagerConfig

	cfg.Defaults.Workspace.AutomountServiceAccountToken = new(true)
	cfg.Defaults.Workspace.Tolerations = []corev1.Toleration{{
		Key:   podspec.VirtualKubeletProviderKey,
		Value: podspec.HyperVVirtualKubeletProvider,
	}}
	store, err := NewStore(cfg, nil, "")
	require.NoError(t, err)

	ws := new(workspacesv1alpha1.Workspace)
	ws.Spec.OS = corev1.Windows
	assert.False(t, store.Current().Resolved().ForWorkspace(ws).AutomountServiceAccountToken().IsSet())
}

func TestOSDefaults(t *testing.T) {
	t.Parallel()

	store, err := NewStore(ManagerConfig{}, []byte(`
defaults:
  workspace:
    storage: {storageClassName: block-sc, volumeMode: Block}
    tolerations:
      - {key: pool, operator: Exists}
  rules:
    - name: linux
      when: 'os == "linux" && workspace.os == os'
      workspace:
        runtimeClassName: kata
    - name: windows
      when: 'os == "windows" && workspace.os == os && env.os == os'
      workspace:
        storage: {storageClassName: windows-smb, volumeMode: Filesystem}
        tolerations:
          - {key: os, value: windows, effect: NoSchedule}
          - {key: maintenance, operator: Exists, effect: NoExecute, tolerationSeconds: 30}
      env:
        storage: {storageClassName: windows-smb}
    - name: clear
      when: 'name == "clear"'
      workspace:
        tolerations: []
`), "")
	require.NoError(t, err)

	view := store.Current().Resolved()

	ws := new(workspacesv1alpha1.Workspace)
	linux := view.ForWorkspace(ws)
	assert.Equal(t, "block-sc", linux.HomeStorageClass().ToValue())
	assert.Equal(t, corev1.PersistentVolumeBlock, linux.HomeVolumeMode().ToValue())
	assert.Equal(t, "kata", linux.RuntimeClassName().ToValue())
	assert.Equal(t, "kata", view.ForWarmPool(new(workspacesv1alpha1.WorkspaceWarmPool)).RuntimeClassName().ToValue())
	assert.Equal(t, []corev1.Toleration{{Key: "pool", Operator: corev1.TolerationOpExists}}, linux.ResolveTolerations(nil))

	ws.Spec.OS = corev1.Windows
	windows := view.ForWorkspace(ws)
	assert.Equal(t, "windows-smb", windows.HomeStorageClass().ToValue())
	assert.Equal(t, corev1.PersistentVolumeFilesystem, windows.HomeVolumeMode().ToValue())
	assert.Empty(t, windows.RuntimeClassName().ToValue())
	defaults := windows.ResolveTolerations(nil)
	require.Len(t, defaults, 2)

	own := corev1.Toleration{Key: "dedicated", Operator: corev1.TolerationOpExists}
	ws.Spec.Tolerations = []corev1.Toleration{
		{Key: "os", Operator: corev1.TolerationOpEqual, Value: "windows", Effect: corev1.TaintEffectNoSchedule},
		*defaults[1].DeepCopy(),
		own,
	}
	before := ws.DeepCopy()
	merged := windows.ResolveTolerations(ws.Spec.Tolerations)
	require.Equal(t, append(defaults, own), merged)
	*merged[1].TolerationSeconds = 60

	assert.Equal(t, before, ws)
	assert.Equal(t, defaults, windows.ResolveTolerations(nil))

	ws.Name = "clear"
	assert.Equal(t, ws.Spec.Tolerations, view.ForWorkspace(ws).ResolveTolerations(ws.Spec.Tolerations))

	env := new(workspacesv1alpha1.WorkspaceEnvironment)
	env.Spec.OS = corev1.Windows
	assert.Equal(t, "windows-smb", view.ForEnvironment(env).StorageClass().ToValue())
}
