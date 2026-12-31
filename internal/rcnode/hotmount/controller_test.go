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

package hotmountctrl

import (
	"testing"

	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/rcnode/nodestate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"
)

// ROOT CAUSE:
//
// reconcile held BusLock, which the CSI node service also takes, for the
// whole pass, so a NodePublishVolume or NodeUnpublishVolume of any Pod on
// the node waited behind the pass's API reads, CRI execs, and status patch
// (up to 30 s each), and kubelet's CSI call could time out.
//
// The pass now takes BusLock only around the steps that change or read
// the mounts below a bus, and the Controller's own state has its own lock.
func TestReconcile(t *testing.T) {
	t.Parallel()

	t.Run("leaves the bus lock free while it reads the claim", func(t *testing.T) {
		t.Parallel()

		env := newTestEnv(t, defaultMounts(), workspacePod(testMount()), carrierPod("carrier-a", "carrier-uid-a", testClaim))
		started, release := make(chan struct{}), make(chan struct{})
		env.client.PrependReactor("get", "persistentvolumeclaims", func(k8stesting.Action) (bool, runtime.Object, error) {
			close(started)
			<-release

			return false, nil, nil
		})

		assertBusLockFreeWhileBlocked(t, env, started, release)
	})

	t.Run("does not attach below a bus unpublished while it reads the claim", func(t *testing.T) {
		t.Parallel()

		m := testMount()
		env := newTestEnv(t, defaultMounts(), workspacePod(m), carrierPod("carrier-a", "carrier-uid-a", testClaim))
		env.client.PrependReactor("get", "persistentvolumeclaims", func(k8stesting.Action) (bool, runtime.Object, error) {
			env.mounts.Unmount(testWorkspaceBus)

			return false, nil, nil
		})

		_, err := env.reconcile()
		require.NoError(t, err)
		assert.False(t, env.mounts.IsMounted(testWorkspaceBus+"/src"))
		assert.NotContains(t, env.loadRecords(), testPodUID, "nothing is recorded for the mount")

		condition, _ := env.condition(m)
		assert.Equal(t, hotmount.ReasonAttaching, condition.Reason)
		assert.Contains(t, condition.Message, "bus volume to be published")
	})

	t.Run("leaves the bus lock free while it revalidates", func(t *testing.T) {
		t.Parallel()

		m := testMount()
		env := newTestEnv(t, defaultMounts(), workspacePod(m), carrierPod("carrier-a", "carrier-uid-a", testClaim))

		_, err := env.reconcile()
		require.NoError(t, err)

		m.Detach = true
		env.setDesired(m)

		started, release := make(chan struct{}), make(chan struct{})
		env.cri.block = func() {
			close(started)
			<-release
		}

		assertBusLockFreeWhileBlocked(t, env, started, release)
	})
}

// assertBusLockFreeWhileBlocked runs a reconcile that blocks once, checks
// that the CSI node service could take BusLock meanwhile, and lets it end.
func assertBusLockFreeWhileBlocked(t *testing.T, env *testEnv, started <-chan struct{}, release chan<- struct{}) {
	t.Helper()

	done := make(chan error, 1)

	go func() {
		_, err := env.ctrl.reconcile(t.Context(), queueKey{kind: keyWorkspace, namespace: testNamespace, name: testPodName})
		done <- err
	}()

	<-started

	locked := env.ctrl.host.busLock.TryLock()
	if locked {
		env.ctrl.host.busLock.Unlock()
	}

	close(release)
	require.NoError(t, <-done)
	assert.True(t, locked, "the CSI node service can take BusLock while the pass waits")
}

func TestNewController(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// A node reboot leaves the attachment record on disk but clears the
	// mount table. The controller trusted Attached and reported the mount
	// ready even before kubelet republished the bus. It now checks the
	// recorded mount point on restart and restores only missing mounts.
	t.Run("rechecks recorded mounts after a restart", func(t *testing.T) {
		t.Parallel()

		m := testMount()
		env := newTestEnv(t, defaultMounts(), workspacePod(m), carrierPod("carrier-a", "carrier-uid-a", testClaim))

		_, err := env.reconcile()
		require.NoError(t, err)

		target := testWorkspaceBus + "/" + m.Path
		require.True(t, env.mounts.IsMounted(target))

		// Restarting rc-node alone leaves the mount in place.
		env.ctrl = env.newController()
		_, err = env.reconcile()
		require.NoError(t, err)
		assert.Equal(t, 1, env.mounts.Attaches, "do not stack mounts")

		// After a node reboot the carrier returns before the bus.
		env.mounts = defaultMounts()
		env.mounts.Unmount(testWorkspaceBus)
		env.ctrl = env.newController()
		recheck, err := env.reconcile()
		require.NoError(t, err)
		assert.True(t, recheck, "wait for kubelet to publish the bus")

		condition, ok := env.condition(m)
		require.True(t, ok)
		assert.Equal(t, hotmount.ReasonAttaching, condition.Reason)
		assert.Empty(t, env.loadRecords(), "the missing mount no longer has an Attached record")

		env.mounts.Mount(testWorkspaceBus)
		recheck, err = env.reconcile()
		require.NoError(t, err)
		assert.False(t, recheck)
		assert.True(t, env.mounts.IsMounted(target))
		condition, ok = env.condition(m)
		require.True(t, ok)
		assert.Equal(t, hotmount.ReasonAttached, condition.Reason)
	})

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

		env.ctrl.EnqueueRecords()
		assert.Equal(t, 2, env.ctrl.queue.Len(), "the Pod and the release check of its namespace are queued")

		_, err = env.reconcile()
		require.NoError(t, err)
		assert.False(t, env.mounts.IsMounted(testWorkspaceBus+"/src"))
		assert.Empty(t, env.ctrl.records)
	})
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
