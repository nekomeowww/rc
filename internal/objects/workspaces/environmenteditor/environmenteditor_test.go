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

package environmenteditor_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/environmenteditor"
)

func TestDetectChange(t *testing.T) {
	t.Parallel()

	env := &workspacesv1alpha1.WorkspaceEnvironment{
		Name:       "env",
		Namespace:  "default",
		Generation: 2,
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			Image: "registry.example.com/workspace:v1",
		},
		Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
			ObservedGeneration: 2,
		},
	}

	editor, err := workspaceobj.NewEditorPod(env, "env-draft-2", env.EditorImage(), "registry.example.com/rc-kube:v1")
	require.NoError(t, err)

	t.Run("keeps an editor rendered from the spec", func(t *testing.T) {
		t.Parallel()

		change, err := environmenteditor.DetectChange(env, editor)
		require.NoError(t, err)
		assert.Equal(t, environmenteditor.Unchanged, change)
	})

	t.Run("replaces an editor after an image change", func(t *testing.T) {
		t.Parallel()

		changed := env.DeepCopy()
		changed.Spec.Image = "registry.example.com/workspace:v2"

		change, err := environmenteditor.DetectChange(changed, editor)
		require.NoError(t, err)
		assert.Equal(t, environmenteditor.RuntimeChanged, change)
	})

	t.Run("replaces an editor without a topology once the spec moved on", func(t *testing.T) {
		t.Parallel()

		legacy := editor.DeepCopy()
		delete(legacy.Annotations, workspaceobj.EnvironmentEditorTopologyAnnotation)

		change, err := environmenteditor.DetectChange(env, legacy)
		require.NoError(t, err)
		assert.Equal(t, environmenteditor.Unchanged, change, "status observed the current generation")

		moved := env.DeepCopy()
		moved.Generation = 3

		change, err = environmenteditor.DetectChange(moved, legacy)
		require.NoError(t, err)
		assert.Equal(t, environmenteditor.RuntimeChanged, change)
	})
}

func TestIdleDeadline(t *testing.T) {
	t.Parallel()

	completed := metav1.NewTime(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	later := metav1.NewTime(completed.Add(time.Minute))
	env := &workspacesv1alpha1.WorkspaceEnvironment{
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			EditorIdleTimeout: &metav1.Duration{Duration: time.Hour},
		},
		Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
			LastExecutionCompletedAt: &completed,
		},
	}
	process := func(phase workspacesv1alpha1.WorkspaceExecPhase, completedAt *metav1.Time) workspacesv1alpha1.WorkspaceExec {
		exec := workspacesv1alpha1.WorkspaceExec{}
		exec.Status.Phase = phase
		exec.Status.CompletedAt = completedAt

		return exec
	}

	t.Run("stops an idle timeout after the last completed process", func(t *testing.T) {
		t.Parallel()

		deadline, idle := environmenteditor.IdleDeadline(env, []workspacesv1alpha1.WorkspaceExec{
			process(workspacesv1alpha1.WorkspaceExecPhaseSucceeded, &later),
		})
		require.True(t, idle)
		assert.Equal(t, later.Add(time.Hour), deadline)
	})

	t.Run("does not stop while a process runs", func(t *testing.T) {
		t.Parallel()

		_, idle := environmenteditor.IdleDeadline(env, []workspacesv1alpha1.WorkspaceExec{
			process(workspacesv1alpha1.WorkspaceExecPhaseRunning, nil),
		})
		assert.False(t, idle)
	})

	t.Run("does not stop without an idle timeout or a completed process", func(t *testing.T) {
		t.Parallel()

		noTimeout := env.DeepCopy()
		noTimeout.Spec.EditorIdleTimeout = nil
		_, idle := environmenteditor.IdleDeadline(noTimeout, nil)
		assert.False(t, idle)

		neverRan := env.DeepCopy()
		neverRan.Status.LastExecutionCompletedAt = nil
		_, idle = environmenteditor.IdleDeadline(neverRan, nil)
		assert.False(t, idle)
	})
}
