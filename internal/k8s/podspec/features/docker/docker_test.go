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

package docker

import (
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	testDataRoot = "/run/rc/docker-storage/data"
	testMirror   = "https://mirror.example.com"
	testGroupArg = "--group=1000"
)

// testInit is the start of the dockerd command line in every mode.
var testInit = []string{
	"docker-init",
	"--",
	"dockerd",
	"--shutdown-timeout=10",
}

func TestRender(t *testing.T) {
	t.Parallel()

	for _, mode := range []runtimedef.DockerMode{
		runtimedef.DockerModeUnprivileged,
		runtimedef.DockerModePrivileged,
		runtimedef.DockerModeUnsafePrivileged,
	} {
		for _, lazy := range []bool{false, true} {
			for _, block := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s lazy=%t block=%t", mode, lazy, block), func(t *testing.T) {
					t.Parallel()

					intent := Intent{
						Lazy:           lazy,
						RegistryMirror: testMirror,
						Group:          1000,
					}
					if block {
						intent.DataRoot = testDataRoot
					}

					patch, entry, err := Render(runtimedef.EnabledFeature{Name: runtimedef.FeatureDocker, Mode: string(mode)}, intent)
					if mode == runtimedef.DockerModeUnprivileged && block {
						require.ErrorContains(t, err, "unprivileged docker sidecar cannot use block-mode storage volumes")

						return
					}

					require.NoError(t, err)

					want := &podmanifest.Docker{
						Mode:   mode,
						Lazy:   lazy,
						Socket: SocketPath,
					}
					wantDaemon := slices.Concat(testInit, []string{"--host=" + HostEnvValue, testGroupArg})

					if lazy {
						want.DaemonSocket = DaemonSocketPath
						want.Group = 1000
						wantDaemon = slices.Concat(testInit, []string{"--host=unix://" + DaemonSocketPath, testGroupArg})
					}

					if block {
						want.DataRoot = testDataRoot
						want.BlockVolume = true

						wantDaemon = append(wantDaemon, "--data-root="+testDataRoot)
					}

					wantDaemon = append(wantDaemon, "--registry-mirror="+testMirror)

					assert.Equal(t, want, entry)
					assert.Equal(t, wantDaemon, patch.Daemon)
					assert.Equal(t, lazy, patch.StartupProbe == nil, "only eager Docker waits for dockerd before rc-kube starts")
					assert.Equal(t, mode != runtimedef.DockerModeUnprivileged, ptr.Deref(patch.SecurityContext.Privileged, false))
					assert.Equal(t, ptr.To[int64](0), patch.SecurityContext.RunAsUser)
				})
			}
		}
	}

	// ROOT CAUSE:
	//
	// Eager mode ran dockerd through dockerd-entrypoint.sh, the ENTRYPOINT
	// of the docker:dind images. Its dind script retries the cgroup v2
	// nesting step forever when a controller cannot be enabled, so dockerd
	// never started, the startup probe failed, and the sidecar restarted
	// into the same loop. The script also bound an unauthenticated
	// tcp://0.0.0.0:2375 listener, because the sidecar sets
	// DOCKER_TLS_CERTDIR empty.
	//
	// Eager mode now runs `docker-init -- dockerd` like lazy mode, and the
	// docker Module nests the cgroup itself with bounded retries before it
	// starts dockerd.
	t.Run("runs dockerd without dockerd-entrypoint.sh in eager mode", func(t *testing.T) {
		t.Parallel()

		patch, _, err := Render(runtimedef.EnabledFeature{Name: runtimedef.FeatureDocker, Mode: string(runtimedef.DockerModePrivileged)}, Intent{Group: 1000})
		require.NoError(t, err)

		assert.Equal(t, slices.Concat(testInit, []string{"--host=" + HostEnvValue, testGroupArg}), patch.Daemon)
		assert.NotContains(t, patch.Daemon, "dockerd-entrypoint.sh")
		assert.NotNil(t, patch.StartupProbe, "eager Docker still waits for dockerd before rc-kube starts")
	})

	t.Run("rejects a mode it does not render", func(t *testing.T) {
		t.Parallel()

		for _, mode := range []runtimedef.DockerMode{runtimedef.DockerModeUnset, runtimedef.DockerModeDisabled} {
			_, _, err := Render(runtimedef.EnabledFeature{Name: runtimedef.FeatureDocker, Mode: string(mode)}, Intent{})
			require.ErrorContains(t, err, "unsupported Docker mode", mode)
		}
	})

	t.Run("rejects another Feature", func(t *testing.T) {
		t.Parallel()

		_, _, err := Render(runtimedef.EnabledFeature{Name: runtimedef.FeatureGPU, Mode: "HostDevice"}, Intent{})
		require.ErrorContains(t, err, `Feature "gpu" is not "docker"`)
	})
}
