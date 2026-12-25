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

package environmentctrl

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

func TestPruneRevisions(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// pruneRevisions ran in the same pass that promoted a build, on the
	// in-memory status. It collected the blank revision 1 and deleted its
	// PVC before the status write that records revision 2. When that write
	// lost a conflict to a spec update that removed spec.envSpec, the
	// persisted status still named revision 1 as current, its PVC was gone,
	// and StorageReady reported VolumeClaimLost for good.
	//
	// pruneRevisions now waits for a pass whose persisted status already
	// holds the current revision.
	t.Run("keeps the previous current PVC until the promotion is persisted", func(t *testing.T) {
		t.Parallel()

		env := newRegressionEnvironment("prune-promotion")
		withRegressionEnvSpec(env)
		current := boundClaim(t, env, env.Status.CurrentVolumeClaimName)
		built := boundClaim(t, env, volumeclaim.Name(volumeclaim.EnvironmentBuild, env.Name, 2))
		fixture := newRegressionFixture(t, env, regressionEnvSpecSource(), current, built, succeededBuildPod(t, env, built.Name))

		conflicted := false
		cached := interceptor.NewClient(fixture.server, interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				if sub == testStatusSub && !conflicted {
					conflicted = true
					// A user removes spec.envSpec while the pass runs.
					latest := new(workspacesv1alpha1.WorkspaceEnvironment)
					require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(obj), latest))
					latest.Spec.EnvSpec = nil
					require.NoError(t, c.Update(ctx, latest))
				}

				return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
			},
		})
		r := fixture.reconciler(cached)

		_ = fixture.reconcile(r)

		require.True(t, conflicted, "the status write of the promotion conflicted")
		assert.Equal(t, int64(1), fixture.environment().Status.CurrentRevision, "the promotion was not persisted")

		require.NoError(t, fixture.reconcile(r))

		assert.True(t, fixture.exists(new(corev1.PersistentVolumeClaim), current.Name), "the PVC of the persisted current revision is kept")

		storage := meta.FindStatusCondition(fixture.environment().Status.Conditions, condStorageReady)
		require.NotNil(t, storage)
		assert.NotEqual(t, workspacesv1alpha1.ReasonVolumeClaimLost, storage.Reason)
	})
}

// ROOT CAUSE:
//
// pruneRevisions read Workspace pins only from the informer cache. A
// Workspace whose status already pinned a revision, but whose update the
// cache had not delivered yet, looked unpinned, and the revision's PVC and
// ConfigMap were deleted for good.
//
// pruneRevisions now confirms the pins on the API server before it deletes
// anything.
func TestPruneRevisionsPins(t *testing.T) {
	t.Parallel()

	t.Run("keeps a revision whose pin the cache has not seen", func(t *testing.T) {
		t.Parallel()

		env := newRegressionEnvironment("prune-stale-pin")
		blank := env.Status.CurrentVolumeClaimName
		next := volumeclaim.Name(volumeclaim.EnvironmentDraft, env.Name, 2)
		env.Status.CurrentRevision = 2
		env.Status.CurrentVolumeClaimName = next
		env.Status.Revisions = append(env.Status.Revisions, workspacesv1alpha1.EnvironmentRevision{
			Revision:        2,
			VolumeClaimName: next,
		})

		workspace := &workspacesv1alpha1.Workspace{
			Name:      "pinning",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{
					{Name: env.Name},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				Environments: []workspacesv1alpha1.PinnedEnvironment{
					{Name: env.Name, Revision: 1},
				},
			},
		}
		fixture := newRegressionFixture(t, env, boundClaim(t, env, blank), boundClaim(t, env, next), workspace)

		// The cache has not delivered the Workspace yet.
		cached := interceptor.NewClient(fixture.server, interceptor.Funcs{
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				if _, ok := list.(*workspacesv1alpha1.WorkspaceList); ok {
					return nil
				}

				return c.List(ctx, list, opts...)
			},
		})

		require.NoError(t, fixture.reconcile(fixture.reconciler(cached)))

		assert.True(t, fixture.exists(new(corev1.PersistentVolumeClaim), blank), "the pinned revision keeps its PVC")
		assert.NotNil(t, workspaceobj.FindEnvironmentRevision(fixture.environment().Status, 1), "the pinned revision stays recorded")
	})
}
