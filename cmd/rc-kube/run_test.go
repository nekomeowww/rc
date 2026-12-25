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
	"runtime"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/datad/deviceserver"
	"github.com/nekomeowww/rc/internal/rckube/dockerd"
	"github.com/nekomeowww/rc/internal/rckube/gpucdi"
	"github.com/nekomeowww/rc/internal/rckube/module"
	"github.com/nekomeowww/rc/internal/rckube/module/moduletest"
	"github.com/nekomeowww/rc/internal/testutil/nettest"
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

	manifest := &podmanifest.Manifest{
		APIVersion: podmanifest.APIVersion,
		Docker: &podmanifest.Docker{
			Mode:         runtimedef.DockerModePrivileged,
			Lazy:         true,
			Socket:       filepath.Join(dir, "docker.sock"),
			DaemonSocket: filepath.Join(dir, "dockerd.sock"),
		},
	}
	if gpu != runtimedef.GPUModeUnset {
		manifest.GPU = &podmanifest.GPU{
			Mode:      gpu,
			DockerCDI: true,
		}
	}

	return manifest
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

	t.Run("writes no GPU CDI spec for a GPU the sidecar does not receive", func(t *testing.T) {
		t.Parallel()

		manifest := lazyDockerManifest(t, "")
		manifest.GPU = &podmanifest.GPU{Mode: runtimedef.GPUModeHostDevice}

		cdiPath := filepath.Join(t.TempDir(), "nvidia.yaml")
		states, err := dockerTableStates(t, privilegedPod(t).NVIDIA(), manifest, cdiPath)
		require.NoError(t, err)

		assert.Equal(t, podmanifest.ModuleDisabled, states[string(gpucdi.ModuleName)].State)
		assert.Equal(t, podmanifest.ModuleRunning, states[string(dockerd.ModuleName)].State)
		assert.NoFileExists(t, cdiPath)
	})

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

// deviceManifest is a Device entry that serves only DeviceLifecycleService on
// a leased loopback socket.
func deviceManifest(t *testing.T, listeners *nettest.Listeners) *podmanifest.Manifest {
	t.Helper()

	token := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(token, []byte("internal-secret\n"), 0o600))

	return &podmanifest.Manifest{
		APIVersion:  podmanifest.APIVersion,
		Fingerprint: "3f2a9c",
		Device: &podmanifest.Device{
			InternalListen:    listeners.Bind(t),
			InternalTokenFile: token,
			X86Sim:            &podmanifest.DeviceX86Sim{Model: "iPhone 17"},
		},
	}
}

func TestDeviceRunner(t *testing.T) {
	t.Parallel()

	t.Run("lists the device Module as Running", func(t *testing.T) {
		t.Parallel()

		listeners := nettest.New(t)
		manifest := deviceManifest(t, listeners)
		messagePath := filepath.Join(t.TempDir(), "termination-log")
		require.NoError(t, os.WriteFile(messagePath, nil, 0o600))

		runner, err := newDeviceRunner(manifest, nil, deviceDependencies{
			listen:                 listeners.Listen,
			output:                 io.Discard,
			terminationMessagePath: messagePath,
		})
		require.NoError(t, err)

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)

		go func() { done <- runner.Run(ctx) }()

		require.Eventually(t, runner.Ready, 10*time.Second, 10*time.Millisecond)

		report := runner.Report()
		assert.Equal(t, "3f2a9c", report.Fingerprint)
		require.Len(t, report.Modules, 1)
		assert.Equal(t, string(deviceserver.ModuleName), report.Modules[0].Name)
		assert.Equal(t, podmanifest.DeviceContainerName, report.Modules[0].Container)
		assert.True(t, report.Modules[0].Required)
		assert.Equal(t, podmanifest.ModuleRunning, report.Modules[0].State)

		cancel()
		require.NoError(t, <-done)
	})

	t.Run("writes the failed device Module to the termination message", func(t *testing.T) {
		t.Parallel()

		manifest := deviceManifest(t, nettest.New(t))
		manifest.Device.InternalTokenFile = filepath.Join(t.TempDir(), "missing-token")
		messagePath := filepath.Join(t.TempDir(), "termination-log")
		require.NoError(t, os.WriteFile(messagePath, nil, 0o600))

		runner, err := newDeviceRunner(manifest, nil, deviceDependencies{
			output:                 io.Discard,
			terminationMessagePath: messagePath,
		})
		require.NoError(t, err)

		var required *module.RequiredModuleError
		require.ErrorAs(t, runner.Run(t.Context()), &required)

		message, err := os.ReadFile(messagePath)
		require.NoError(t, err)

		line, table := podmanifest.DescribeTermination(1, string(message))
		assert.True(t, table)
		assert.Contains(t, line, "Module device is Failed (StartFailed): read lifecycle token file")
	})

	t.Run("needs a device entry and no arguments", func(t *testing.T) {
		t.Parallel()

		_, err := newDeviceRunner(&podmanifest.Manifest{APIVersion: podmanifest.APIVersion}, nil, deviceDependencies{})
		require.ErrorContains(t, err, "no device entry")

		_, err = newDeviceRunner(deviceManifest(t, nettest.New(t)), []string{"x86sim"}, deviceDependencies{})
		require.ErrorContains(t, err, "takes no arguments")
	})
}

func TestRunCommand(t *testing.T) {
	t.Parallel()

	// NOTICE: the Pod Manifest carries in-Pod Linux paths, so it rejects the
	// Windows temporary directory the fixture uses for its sockets.
	if runtime.GOOS == goosWindows {
		t.Skip("the Pod Manifest only accepts Linux socket paths")
	}

	encoded, err := podmanifest.Encode(lazyDockerManifest(t, ""))
	require.NoError(t, err)

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "serves only the rc-kube containers of a Pod", args: []string{"--container=sidecar", "--manifest=" + encoded}, want: "serves only --container=rc-kube, --container=docker, or --container=device"},
		{name: "needs a device entry for the Device container", args: []string{"--container=device", "--manifest=" + encoded}, want: "no device entry"},
		{name: "rejects an invalid manifest", args: []string{"--container=" + podmanifest.DockerContainerName, "--manifest=e30", "--", testDaemon}, want: "Pod Manifest"},
		{name: "needs a manifest", args: []string{"--container=" + podmanifest.DockerContainerName}, want: `"manifest" not set`},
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
