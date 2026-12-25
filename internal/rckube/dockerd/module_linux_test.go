//go:build linux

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

package dockerd

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/rckube/module"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestModuleProbeBlockVolume(t *testing.T) {
	t.Parallel()

	const dataRoot = "/run/rc/docker-storage/data"

	blockPod := func(t *testing.T, mountInfo string) *dockerPod {
		t.Helper()

		p := newDockerPod(t, runtimedef.DockerModePrivileged, false)
		p.config.DataRoot, p.config.BlockVolume = dataRoot, true
		p.pod.File("/proc/self/mountinfo", "22 1 0:21 / / rw - overlay rootfs rw\n"+mountInfo)

		return p
	}

	t.Run("confirms a data root on a block device", func(t *testing.T) {
		t.Parallel()

		p := blockPod(t, "40 22 253:4 / "+dataRoot+" rw - ext4 /dev/rc-docker-data rw\n")
		runner := p.runner("serve")
		start(t, runner)

		require.Eventually(t, runner.Ready, settle, 10*time.Millisecond)
	})

	t.Run("reports a data root that is not mounted", func(t *testing.T) {
		t.Parallel()

		err := blockPod(t, "").runner("serve").Run(t.Context())

		var required *module.RequiredModuleError
		require.ErrorAs(t, err, &required)
		assert.Equal(t, podmanifest.ReasonCapabilityMissing, required.Reason)
		assert.Equal(t, "capabilities.storage.volume.modes[Block]: no filesystem is mounted at "+dataRoot, required.Message)
	})
}
