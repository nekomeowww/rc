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

package worktreectrl

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repotest"
)

const (
	podWatchNamespace = "team"
	podWatchWorktree  = "clone"
)

// ROOT CAUSE:
//
// Clone admission reserves the Repository and then waits for every Pod that
// mounts the parent volume to stop. The Worktree controller mapped Pod events
// only to the Worktrees whose child volume a Pod mounts, so the stop of a Pod
// on the parent volume woke no Worktree: the clone waited, and its
// reservation blocked writers, until an unrelated event.
//
// A Pod on a Repository's parent volume now also wakes the Worktrees that
// clone that Repository.
func TestWorktreesForPod(t *testing.T) {
	t.Parallel()

	t.Run("wakes a Worktree that clones the Repository whose volume the Pod mounts", func(t *testing.T) {
		t.Parallel()

		repository := &repositoriesv1alpha1.Repository{Name: "parent", Namespace: podWatchNamespace, Status: repositoriesv1alpha1.RepositoryStatus{VolumeClaimName: "parent-volume"}}
		worktree := &repositoriesv1alpha1.Worktree{Name: podWatchWorktree, Namespace: podWatchNamespace, Spec: repositoriesv1alpha1.WorktreeSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: "parent"}}}
		pod := &corev1.Pod{Name: "direct", Namespace: podWatchNamespace, Spec: corev1.PodSpec{Volumes: []corev1.Volume{{
			Name:                  "repository",
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "parent-volume"},
		}}}}
		c := repotest.FakeBuilder(t, repository, worktree, pod).Build()

		requests := worktreesForPod(c)(t.Context(), pod)
		assert.Contains(t, requests, reconcile.Request{Namespace: podWatchNamespace, Name: podWatchWorktree})
	})
}
