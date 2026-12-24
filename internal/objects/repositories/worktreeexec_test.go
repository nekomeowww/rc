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

package repositories

import (
	"testing"

	"github.com/stretchr/testify/assert"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
)

func TestBuildWorktreeExecJob(t *testing.T) {
	t.Parallel()

	t.Run("runs the exact argv in the native Worktree child volume", func(t *testing.T) {
		t.Parallel()

		exec := &repositoriesv1alpha1.WorktreeExec{
			Name: "feature-exec", Namespace: "default",
			Spec: repositoriesv1alpha1.WorktreeExecSpec{
				WorktreeRef: repositoriesv1alpha1.WorktreeReference{Name: "feature"},
				Command:     []string{"git", "status", "--short"},
			},
		}
		worktree := &repositoriesv1alpha1.Worktree{
			Name: "feature", Namespace: "default",
			Status: repositoriesv1alpha1.WorktreeStatus{
				VolumeClaimName: "feature-pvc",
				WorktreePath:    "/repository/worktree/feature",
			},
		}

		job := BuildWorktreeExecJob(exec, worktree, "runner:test")
		container := job.Spec.Template.Spec.Containers[0]
		assert.Equal(t, []string{"git"}, container.Command)
		assert.Equal(t, []string{"status", "--short"}, container.Args)
		assert.Equal(t, worktreeobj.NativeWorktreeMountPath(worktree.Name), container.WorkingDir)
		assert.Equal(t, worktreeobj.VolumeRootMountPath(worktree.Name), container.VolumeMounts[0].MountPath)
		assert.Equal(t, "feature-pvc", job.Spec.Template.Spec.Volumes[0].PersistentVolumeClaim.ClaimName)
	})

	t.Run("uses the volume root for an in-place generated Worktree", func(t *testing.T) {
		t.Parallel()

		exec := &repositoriesv1alpha1.WorktreeExec{Spec: repositoriesv1alpha1.WorktreeExecSpec{Command: []string{"pwd"}}}
		worktree := &repositoriesv1alpha1.Worktree{
			Name:   "generated",
			Status: repositoriesv1alpha1.WorktreeStatus{WorktreePath: WorkerMountPath},
		}

		job := BuildWorktreeExecJob(exec, worktree, "runner:test")
		assert.Equal(t, worktreeobj.VolumeRootMountPath(worktree.Name), job.Spec.Template.Spec.Containers[0].WorkingDir)
	})
}
