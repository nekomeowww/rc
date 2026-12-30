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
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"
)

func TestOpenUserNamespace(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t, defaultMounts())

	pod := workspacePod()
	pod.Spec.HostUsers = ptr.To(false)
	pod.Status.ContainerStatuses[0].State = corev1.ContainerState{}

	_, err := env.ctrl.host.openUserNamespace(t.Context(), pod)
	assert.True(t, isWait(err), "a container that has not started is waited for")

	pod.Status.ContainerStatuses[0].State.Running = &corev1.ContainerStateRunning{}
	userNamespace, err := env.ctrl.host.openUserNamespace(t.Context(), pod)
	require.NoError(t, err)
	t.Cleanup(func() { _ = userNamespace.Close() })

	_, err = os.Stat(userNamespace.Name())
	require.NoError(t, err)
}
