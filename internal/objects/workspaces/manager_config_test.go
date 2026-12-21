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

package workspaces

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/internal/managerconfig"
)

func TestPodRuntimeConfigOutdatedDetection(t *testing.T) {
	t.Parallel()

	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, nil, "rv-1")
	require.NoError(t, err)

	initialHash := store.Current().RuntimeConfigHash
	require.NotEmpty(t, initialHash)

	pod := &corev1.Pod{
		Annotations: map[string]string{
			workspaceRuntimeConfigHashAnnotation: initialHash,
		},
	}

	assert.False(t, PodRuntimeConfigOutdated(pod, initialHash))

	_, err = store.ReloadFromYAML([]byte("runtime:\n  rcKubeImage: registry.example.com/rc/rc-kube:next\n"), "rv-2")
	require.NoError(t, err)

	updatedHash := store.Current().RuntimeConfigHash
	assert.NotEqual(t, initialHash, updatedHash)
	assert.True(t, PodRuntimeConfigOutdated(pod, updatedHash), "changing runtime defaults marks running Pod as outdated")
}
