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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
)

func TestRetentionReconcilerReadsHotReloadedStartTimeout(t *testing.T) {
	t.Parallel()

	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, nil, "rv-1")
	require.NoError(t, err)

	rec := &WorkspaceRetentionReconciler{Config: store}

	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	workspace := &workspacesv1alpha1.Workspace{
		CreationTimestamp: metav1.NewTime(created),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			IdleTimeout:  &metav1.Duration{Duration: time.Minute},
		},
		Status: workspacesv1alpha1.WorkspaceStatus{
			LastActivityTime: &metav1.Time{Time: created},
		},
	}

	d1 := lifecycleDeadlinesWithTimeouts(workspace, workspaceProcesses{}, rec.lifecycleTimeouts())
	require.NotNil(t, d1.idleSuspendAt)
	assert.Equal(t, created.Add(time.Hour), *d1.idleSuspendAt, "default start timeout is 1h")

	_, err = store.ReloadFromYAML([]byte("lifecycle:\n  workspaceStartTimeout: 2h\n"), "rv-2")
	require.NoError(t, err)

	d2 := lifecycleDeadlinesWithTimeouts(workspace, workspaceProcesses{}, rec.lifecycleTimeouts())
	require.NotNil(t, d2.idleSuspendAt)
	assert.Equal(t, created.Add(2*time.Hour), *d2.idleSuspendAt, "hot reload updates start timeout immediately")
}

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

	assert.False(t, podRuntimeConfigOutdated(pod, initialHash))

	_, err = store.ReloadFromYAML([]byte("runtime:\n  rcKubeImage: registry.example.com/rc/rc-kube:next\n"), "rv-2")
	require.NoError(t, err)

	updatedHash := store.Current().RuntimeConfigHash
	assert.NotEqual(t, initialHash, updatedHash)
	assert.True(t, podRuntimeConfigOutdated(pod, updatedHash), "changing runtime defaults marks running Pod as outdated")
}
