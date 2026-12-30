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

package main

import (
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/managerconfig"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
)

func TestBuildExplicitOverlayOnlyOverridesPassedFlags(t *testing.T) {
	t.Parallel()

	var opts Options

	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	opts.AddFlags(fs)
	assert.Equal(t, managerconfig.DefaultRuntimeConfig().RunnerImage, opts.Runtime.RunnerImage)

	err := fs.Parse([]string{"--rc-kube-image=registry.example.com/rc/rc-kube:explicit"})
	require.NoError(t, err)

	overlay, err := BuildExplicitOverlay(fs, opts)
	require.NoError(t, err)

	assert.Equal(t, "registry.example.com/rc/rc-kube:explicit", overlay.Runtime.RCKubeImage)
	assert.Empty(t, overlay.Runtime.RunnerImage, "unpassed flags must stay empty so ConfigMap values win")

	store, err := managerconfig.NewStore(
		overlay,
		[]byte("runtime:\n  runnerImage: registry.example.com/rc/runner:from-cm\n  rcKubeImage: registry.example.com/rc/rc-kube:from-cm\n"),
		"rv-1",
	)
	require.NoError(t, err)

	snap := store.Current()
	assert.Equal(t, "registry.example.com/rc/runner:from-cm", snap.Config.Runtime.RunnerImage)
	assert.Equal(t, "registry.example.com/rc/rc-kube:explicit", snap.Config.Runtime.RCKubeImage)
}

func TestNeedyOverlay(t *testing.T) {
	t.Parallel()

	var opts Options

	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	opts.AddFlags(fs)
	require.NoError(t, fs.Parse([]string{"--needy-daemon-kvm=true", "--needy-kvm-group=104", "--needy-image=registry.example.com/needy:explicit", "--needy-controller-namespace=manager-system"}))
	overlay, err := BuildExplicitOverlay(fs, opts)
	require.NoError(t, err, "a KVM resource may come from the ConfigMap")
	store, err := managerconfig.NewStore(overlay, []byte("needy:\n  image: registry.example.com/needy:configmap\n  kvmResource: example.com/kvm\n"), "1")
	require.NoError(t, err)

	effective := store.Current().Config.Needy
	assert.Equal(t, "registry.example.com/needy:explicit", effective.Image)
	assert.Equal(t, "example.com/kvm", effective.KVMResource)
	require.NotNil(t, effective.KVMGroup)
	assert.Equal(t, int64(104), *effective.KVMGroup)
	assert.Equal(t, "manager-system", effective.ControllerNamespace)

	_, err = managerconfig.NewStore(overlay, nil, "2")
	require.Error(t, err, "validate the effective configuration rather than flags alone")
}

// ROOT CAUSE:
//
// applyExplicitNeedy previously assigned dst.ControllerNamespace unconditionally
// from built.ControllerNamespace, which defaulted to os.Getenv("POD_NAMESPACE").
// Because BuildExplicitOverlay is applied on top of ConfigMap YAML, POD_NAMESPACE
// silently overwrote an explicit needy.controllerNamespace in the ConfigMap.
//
// BuildExplicitOverlay now only overlays ControllerNamespace when
// --needy-controller-namespace is explicitly passed, and DefaultConfig uses
// POD_NAMESPACE as the base default so ConfigMap values win over POD_NAMESPACE.
func TestNeedyControllerNamespacePrecedence(t *testing.T) {
	t.Setenv("POD_NAMESPACE", "pod-ns")

	t.Run("ConfigMap wins over POD_NAMESPACE when flag is not passed", func(t *testing.T) { //nolint:paralleltest // parent uses t.Setenv
		var opts Options

		fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
		opts.AddFlags(fs)
		require.NoError(t, fs.Parse(nil))

		overlay, err := BuildExplicitOverlay(fs, opts)
		require.NoError(t, err)
		assert.Empty(t, overlay.Needy.ControllerNamespace)

		store, err := managerconfig.NewStore(
			overlay,
			[]byte("needy:\n  controllerNamespace: cm-ns\n"),
			"rv-1",
		)
		require.NoError(t, err)
		assert.Equal(t, "cm-ns", store.Current().Config.Needy.ControllerNamespace)
	})

	t.Run("POD_NAMESPACE is used as base default when ConfigMap and flag omit controllerNamespace", func(t *testing.T) { //nolint:paralleltest // parent uses t.Setenv
		var opts Options

		fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
		opts.AddFlags(fs)
		require.NoError(t, fs.Parse(nil))

		overlay, err := BuildExplicitOverlay(fs, opts)
		require.NoError(t, err)

		store, err := managerconfig.NewStore(overlay, nil, "rv-1")
		require.NoError(t, err)
		assert.Equal(t, "pod-ns", store.Current().Config.Needy.ControllerNamespace)
	})

	t.Run("explicit CLI flag overrides both POD_NAMESPACE and ConfigMap", func(t *testing.T) { //nolint:paralleltest // parent uses t.Setenv
		var opts Options

		fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
		opts.AddFlags(fs)
		require.NoError(t, fs.Parse([]string{"--needy-controller-namespace=flag-ns"}))

		overlay, err := BuildExplicitOverlay(fs, opts)
		require.NoError(t, err)
		assert.Equal(t, "flag-ns", overlay.Needy.ControllerNamespace)

		store, err := managerconfig.NewStore(
			overlay,
			[]byte("needy:\n  controllerNamespace: cm-ns\n"),
			"rv-1",
		)
		require.NoError(t, err)
		assert.Equal(t, "flag-ns", store.Current().Config.Needy.ControllerNamespace)
	})
}

func TestArchiveEnvOverlay(t *testing.T) {
	t.Setenv("RC_ARCHIVE_S3_DISABLE_TLS", "false")

	env := archiveEnvironment(archiveobj.Config{DisableTLS: false})
	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte("storageArchive:\n  disableTLS: true\n"), "1", managerconfig.WithEnvironment(env))
	require.NoError(t, err)
	assert.Equal(t, new(false), store.Current().Config.StorageArchive.DisableTLS)
	assert.Equal(t, []managerconfig.Origin{managerconfig.Builtin, managerconfig.Document, managerconfig.Environment}, store.Current().Sources("storageArchive.disableTLS"))
}

func TestStartupInputs(t *testing.T) {
	t.Setenv("RC_ARCHIVE_KOPIA_CONTENT_CACHE_MB", "0")
	t.Setenv("RC_ARCHIVE_S3_DISABLE_TLS", "false")

	var opts Options

	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	opts.AddFlags(fs)
	require.NoError(t, fs.Parse([]string{"--enable-pod-level-resources=false", "--enable-hot-mounts", "--docker-lazy=false", "--needy-kvm-group=0"}))
	flags, err := BuildExplicitOverlay(fs, opts)
	require.NoError(t, err)

	env := archiveEnvironment(archiveobj.Config{})
	check := assert.New(t)
	check.Equal(new(false), flags.Runtime.PodLevelResources)
	check.Equal(new(true), flags.Runtime.HotMounts)
	check.Equal(new(false), flags.Docker.Lazy)
	check.Equal(new(int64(0)), flags.Needy.KVMGroup)
	check.Nil(flags.Docker.DefaultStorage)
	check.Empty(flags.GPU.Resource)
	check.Equal(new(false), env.StorageArchive.DisableTLS)
	require.NotNil(t, env.StorageArchive.Kopia)
	check.Equal(new(0), env.StorageArchive.Kopia.ContentCacheMB)
}
