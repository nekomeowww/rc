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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/internal/common/hotmount"
)

func releaseFile() string {
	return testKubeletDir + "/pods/carrier-uid-a" + "/volumes/kubernetes.io~empty-dir/" + hotmount.ControlVolume + "/" + hotmount.ReleaseFileName
}

func terminate(pod *corev1.Pod) {
	now := metav1.Now()
	pod.DeletionTimestamp = &now
	pod.Finalizers = []string{"example.com/hold"}
}

func TestReleaseCarriers(t *testing.T) {
	t.Parallel()

	t.Run("releases a terminating carrier whose claims are unused", func(t *testing.T) {
		t.Parallel()

		carrier := carrierPod("carrier-a", "carrier-uid-a", testClaim)
		terminate(carrier)
		env := newTestEnv(t, defaultMounts(), carrier)

		require.NoError(t, env.release())
		assert.Contains(t, env.mounts.Files, releaseFile())
	})

	t.Run("keeps the last carrier of a claim a mount uses", func(t *testing.T) {
		t.Parallel()

		m := testMount()
		env := newTestEnv(t, defaultMounts(), workspacePod(m), carrierPod("carrier-a", "carrier-uid-a", testClaim))

		_, err := env.reconcile()
		require.NoError(t, err)

		env.updatePod("carrier-a", terminate)
		require.NoError(t, env.release())
		assert.NotContains(t, env.mounts.Files, releaseFile())

		m.Detach = true
		env.setDesired(m)

		_, err = env.reconcile()
		require.NoError(t, err)
		require.NoError(t, env.release())
		assert.Contains(t, env.mounts.Files, releaseFile(), "a released mount frees the carrier")
	})

	t.Run("releases an old carrier once a running carrier publishes its claims", func(t *testing.T) {
		t.Parallel()

		m := testMount()
		newCarrier := carrierPod("carrier-b", "carrier-uid-b", testClaim)
		newCarrier.Status.Phase = corev1.PodPending
		env := newTestEnv(t, defaultMounts(), workspacePod(m), carrierPod("carrier-a", "carrier-uid-a", testClaim), newCarrier)

		_, err := env.reconcile()
		require.NoError(t, err)

		env.updatePod("carrier-a", terminate)
		require.NoError(t, env.release())
		assert.NotContains(t, env.mounts.Files, releaseFile(), "a carrier that is not running does not count")

		env.updatePod("carrier-b", func(pod *corev1.Pod) {
			pod.Status.Phase = corev1.PodRunning
		})
		require.NoError(t, env.release())
		assert.Contains(t, env.mounts.Files, releaseFile())
	})
}
