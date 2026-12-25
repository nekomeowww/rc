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
	"io"
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/rckube/dockerd"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestStopBudget(t *testing.T) {
	t.Parallel()

	t.Run("fits the Workspace Pod grace period", func(t *testing.T) {
		t.Parallel()

		// The sidecars stop one after another, after the runtime
		// container, so their budgets add up: the docker sidecar and two
		// mount sidecars.
		total := podmanifest.RuntimeStopBudget + podmanifest.DockerStopBudget + 2*podmanifest.BlockUnmountBudget
		assert.LessOrEqual(t, total, podmanifest.TerminationGracePeriod)
	})

	t.Run("fits the Module shares into the runtime budget", func(t *testing.T) {
		t.Parallel()

		newRunner := func(args ...string) error {
			var opts runOptions

			flags := pflag.NewFlagSet("run", pflag.ContinueOnError)
			opts.runtime.addFlags(flags)
			require.NoError(t, flags.Parse(args))

			_, err := newRuntimeRunner(opts, &podmanifest.Manifest{APIVersion: podmanifest.APIVersion}, runtimeDependencies{
				stdout: io.Discard,
				stderr: io.Discard,
			})

			return err
		}

		require.NoError(t, newRunner(), "the default --stop-grace fits")
		require.ErrorContains(t, newRunner("--stop-grace=30s"), "over the stop timeout 40s",
			"the Supervisor share follows --stop-grace")
	})

	t.Run("fits the Module shares into the docker budget", func(t *testing.T) {
		t.Parallel()

		manifest := &podmanifest.Manifest{
			APIVersion: podmanifest.APIVersion,
			Docker: &podmanifest.Docker{
				Mode: runtimedef.DockerModePrivileged,
			},
		}

		_, err := newDockerRunner(manifest, []string{testDaemon}, dockerDependencies{
			stdout: io.Discard,
			stderr: io.Discard,
		})
		require.NoError(t, err)
	})

	t.Run("fits the Module shares into the Device Pod grace period", func(t *testing.T) {
		t.Parallel()

		manifest := &podmanifest.Manifest{
			APIVersion: podmanifest.APIVersion,
			Device:     new(podmanifest.Device),
		}

		_, err := newDeviceRunner(manifest, nil, deviceDependencies{output: io.Discard})
		require.NoError(t, err)
	})

	t.Run("kills dockerd after its own shutdown timeout", func(t *testing.T) {
		t.Parallel()

		ownShutdown := max(podmanifest.DockerShutdownTimeout, dockerd.DefaultContainerStopTimeout+dockerd.ShutdownGrace)
		assert.Greater(t, dockerd.DefaultStopTimeout, ownShutdown)
	})
}
