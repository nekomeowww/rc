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
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/rckube/dockerd"
	"github.com/nekomeowww/rc/internal/rckube/gpucdi"
	"github.com/nekomeowww/rc/internal/rckube/module"
	"github.com/nekomeowww/rc/internal/rckube/module/moduletest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// lazyDockerManifest is a lazy Docker entry, so the docker Module runs
// without starting a daemon.
func lazyDockerManifest(t *testing.T, gpu runtimedef.GPUMode) *podmanifest.Manifest {
	t.Helper()

	//nolint:usetesting // macOS t.TempDir() paths can exceed the 104-byte sun_path limit.
	dir, err := os.MkdirTemp("", "rcrun-*")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	return &podmanifest.Manifest{
		APIVersion: podmanifest.APIVersion,
		Docker: &podmanifest.Docker{
			Mode:         runtimedef.DockerModePrivileged,
			Lazy:         true,
			Socket:       filepath.Join(dir, "docker.sock"),
			DaemonSocket: filepath.Join(dir, "dockerd.sock"),
			GPU:          gpu,
		},
	}
}

// testDaemon is the daemon command the docker runner tests pass.
const testDaemon = "dockerd"

func dockerTableStates(t *testing.T, pod *moduletest.Pod, manifest *podmanifest.Manifest, cdiPath string) (map[string]podmanifest.ModuleStatus, error) {
	t.Helper()

	runner, err := newDockerRunner(manifest, []string{testDaemon}, dockerDependencies{
		host:          pod.Host(),
		cdiOutputPath: cdiPath,
		stdout:        io.Discard,
		stderr:        io.Discard,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() { done <- runner.Run(ctx) }()

	var runErr error

	require.Eventually(t, func() bool {
		select {
		case runErr = <-done:
			return true
		default:
		}

		return runner.Ready()
	}, 10*time.Second, 10*time.Millisecond)

	if runErr == nil {
		cancel()

		runErr = <-done
	}

	cancel()

	return lo.SliceToMap(runner.Report().Modules, func(s podmanifest.ModuleStatus) (string, podmanifest.ModuleStatus) {
		return s.Name, s
	}), runErr
}

func TestDockerRunner(t *testing.T) {
	t.Parallel()

	privilegedPod := func(t *testing.T) *moduletest.Pod {
		t.Helper()

		return moduletest.NewPod(t).CgroupV2().Capabilities(moduletest.PrivilegedCapabilities)
	}

	t.Run("writes no GPU CDI spec when the manifest has no GPU", func(t *testing.T) {
		t.Parallel()

		cdiPath := filepath.Join(t.TempDir(), "nvidia.yaml")
		states, err := dockerTableStates(t, privilegedPod(t).NVIDIA(), lazyDockerManifest(t, ""), cdiPath)
		require.NoError(t, err)

		assert.Equal(t, podmanifest.ModuleDisabled, states[string(gpucdi.ModuleName)].State)
		assert.Equal(t, podmanifest.ReasonNotInManifest, states[string(gpucdi.ModuleName)].Reason)
		assert.Equal(t, podmanifest.ModuleRunning, states[string(dockerd.ModuleName)].State)
		assert.NoFileExists(t, cdiPath, "the spec was written although the manifest has no GPU")
	})

	t.Run("writes the GPU CDI spec before dockerd when the manifest has a GPU", func(t *testing.T) {
		t.Parallel()

		cdiPath := filepath.Join(t.TempDir(), "nvidia.yaml")
		states, err := dockerTableStates(t, privilegedPod(t).NVIDIA(), lazyDockerManifest(t, runtimedef.GPUModeHostDevice), cdiPath)
		require.NoError(t, err)

		assert.Equal(t, podmanifest.ModuleRunning, states[string(gpucdi.ModuleName)].State)
		assert.Equal(t, podmanifest.ModuleRunning, states[string(dockerd.ModuleName)].State)
		assert.FileExists(t, cdiPath)
	})

	t.Run("ends the run when the manifest GPU has no device nodes", func(t *testing.T) {
		t.Parallel()

		cdiPath := filepath.Join(t.TempDir(), "nvidia.yaml")
		states, err := dockerTableStates(t, privilegedPod(t), lazyDockerManifest(t, runtimedef.GPUModeHostDevice), cdiPath)

		var required *module.RequiredModuleError
		require.ErrorAs(t, err, &required)
		assert.Equal(t, gpucdi.ModuleName, required.Name)

		gpu := states[string(gpucdi.ModuleName)]
		assert.Equal(t, podmanifest.ModuleUnavailable, gpu.State)
		assert.Equal(t, podmanifest.ReasonCapabilityMissing, gpu.Reason)
		assert.Equal(t, "capabilities.resources.gpu.hostDevice: no /dev/nvidia[0-9]* device node", gpu.Message)
		assert.Equal(t, podmanifest.ModuleUnavailable, states[string(dockerd.ModuleName)].State)
		assert.NoFileExists(t, cdiPath)
	})

	t.Run("needs a docker entry and a dockerd command line", func(t *testing.T) {
		t.Parallel()

		_, err := newDockerRunner(&podmanifest.Manifest{APIVersion: podmanifest.APIVersion}, []string{testDaemon}, dockerDependencies{})
		require.ErrorContains(t, err, "no docker entry")

		_, err = newDockerRunner(lazyDockerManifest(t, ""), nil, dockerDependencies{})
		require.ErrorContains(t, err, "dockerd command line")
	})
}

func TestRunCommand(t *testing.T) {
	t.Parallel()

	encoded, err := podmanifest.Encode(lazyDockerManifest(t, ""))
	require.NoError(t, err)

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "serves only the Docker sidecar", args: []string{"--container=rc-kube", "--manifest=" + encoded}, want: "serves only --container=docker"},
		{name: "rejects an invalid manifest", args: []string{"--container=docker", "--manifest=e30", "--", testDaemon}, want: "Pod Manifest"},
		{name: "needs a manifest", args: []string{"--container=docker"}, want: `"manifest" not set`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cmd := newRunCommand()
			cmd.SetArgs(tc.args)
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)

			require.ErrorContains(t, cmd.ExecuteContext(t.Context()), tc.want)
		})
	}
}
