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

package worktrees

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

const (
	testConsumer   = "consumer"
	testChild      = "child"
	annotationTrue = "true"
	testNamespace  = "test"
)

func TestHolds(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{Name: testConsumer, Namespace: testNamespace, UID: testConsumer + "-uid"}
	withHolders := func(t *testing.T, holders ...holdset.Holder) *repositoriesv1alpha1.Worktree {
		t.Helper()

		worktree := &repositoriesv1alpha1.Worktree{Name: testChild, Namespace: testNamespace, UID: testChild + "-uid"}
		require.NoError(t, EncodeHolds(worktree, holdset.State{Holders: holders}))

		return worktree
	}

	t.Run("reports a holder recorded with the requested mode", func(t *testing.T) {
		t.Parallel()

		assert.True(t, Holds(withHolders(t, WorkspaceHolder(workspace, Write)), WorkspaceHolder(workspace, Write)))
	})

	t.Run("does not report a holder recorded with another mode", func(t *testing.T) {
		t.Parallel()

		assert.False(t, Holds(withHolders(t, WorkspaceHolder(workspace, Read)), WorkspaceHolder(workspace, Write)))
	})

	t.Run("does not report another incarnation of the same name", func(t *testing.T) {
		t.Parallel()

		replacement := workspace.DeepCopy()
		replacement.UID = "replacement-uid"

		assert.False(t, Holds(withHolders(t, WorkspaceHolder(workspace, Write)), WorkspaceHolder(replacement, Write)))
	})

	t.Run("fails closed on an unreadable hold set", func(t *testing.T) {
		t.Parallel()

		worktree := &repositoriesv1alpha1.Worktree{Name: testChild, Namespace: testNamespace}
		worktree.Annotations = map[string]string{HoldersAnnotation: "{"}

		assert.False(t, Holds(worktree, WorkspaceHolder(workspace, Read)))
	})
}

func TestEncodeHolds(t *testing.T) {
	t.Parallel()

	t.Run("drops the pre-holdset annotations", func(t *testing.T) {
		t.Parallel()

		worktree := &repositoriesv1alpha1.Worktree{Name: testChild, Namespace: testNamespace, CreationTimestamp: metaNow()}
		worktree.Annotations = map[string]string{
			legacyMountHoldersAnnotation: `{"consumer-uid/consumer":true}`,
			legacyMountsClosedAnnotation: annotationTrue,
		}

		state, err := Decode(worktree)
		require.NoError(t, err)
		require.NoError(t, EncodeHolds(worktree, state))

		assert.NotContains(t, worktree.Annotations, legacyMountHoldersAnnotation)
		assert.NotContains(t, worktree.Annotations, legacyMountsClosedAnnotation)

		again, err := Decode(worktree)
		require.NoError(t, err)
		assert.True(t, again.Closed, "the fence survives the migration")
		assert.Len(t, again.Holders, 1, "the legacy mount survives the migration")
	})
}

func metaNow() metav1.Time {
	return metav1.Now()
}
