//go:build !windows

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

package rcnode

import (
	"testing"

	"github.com/nekomeowww/rc/internal/rcnode/nodestate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewController(t *testing.T) {
	t.Parallel()

	t.Run("reloads records and detaches the mounts of Pods that went away", func(t *testing.T) {
		t.Parallel()

		m := testMount()
		env := newTestEnv(t, defaultMounts(), workspacePod(m), carrierPod("carrier-a", "carrier-uid-a", testClaim))

		_, err := env.reconcile()
		require.NoError(t, err)

		// rc-node restarts while the Pod is deleted.
		env.deletePod(testPodName)
		env.ctrl = env.newController()
		require.Contains(t, env.ctrl.records, testPodUID)
		assert.True(t, env.ctrl.claimInUse(testNamespace, testClaim), "a reloaded record keeps its claim in use")

		env.ctrl.enqueueRecords()
		assert.Equal(t, 2, env.ctrl.queue.Len(), "the Pod and the release check of its namespace are queued")

		_, err = env.reconcile()
		require.NoError(t, err)
		assert.False(t, env.mounts.IsMounted(testWorkspaceBus+"/src"))
		assert.Empty(t, env.ctrl.records)
	})
}

func TestIsWorkspacePod(t *testing.T) {
	t.Parallel()

	assert.True(t, isWorkspacePod(workspacePod()))
	assert.False(t, isWorkspacePod(carrierPod("carrier-a", "carrier-uid-a", testClaim)))
	assert.True(t, isCarrier(carrierPod("carrier-a", "carrier-uid-a", testClaim)))
}

// ROOT CAUSE:
//
// deviceAttached skipped the holder scan of a detached claim whenever any
// other attachment used the same device. Directory-backed volumes share one
// file system, so an unrelated claim on the same disk let a busy claim be
// released without a scan.
//
// sharesTree also requires that one volume root contains the other.
func TestSharesTree(t *testing.T) {
	t.Parallel()

	claim := func(device uint64, root string) *nodestate.Attachment {
		return &nodestate.Attachment{HasDevice: true, Device: device, DeviceRoot: root}
	}

	t.Run("shares the same root of one device", func(t *testing.T) {
		t.Parallel()

		assert.True(t, sharesTree(claim(1, "/pv-a"), claim(1, "/pv-a")))
	})

	t.Run("shares a root that contains the other", func(t *testing.T) {
		t.Parallel()

		assert.True(t, sharesTree(claim(1, "/"), claim(1, "/pv-a")))
		assert.True(t, sharesTree(claim(1, "/pv-a/sub"), claim(1, "/pv-a")))
	})

	t.Run("does not share sibling volumes of one file system", func(t *testing.T) {
		t.Parallel()

		assert.False(t, sharesTree(claim(1, "/pv-a"), claim(1, "/pv-b")))
		assert.False(t, sharesTree(claim(1, "/pv-a"), claim(1, "/pv-ab")))
	})

	t.Run("does not share another device", func(t *testing.T) {
		t.Parallel()

		assert.False(t, sharesTree(claim(1, "/pv-a"), claim(2, "/pv-a")))
	})
}
