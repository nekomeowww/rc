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

package environmentrevision_test

import (
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/exp/collection/set"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/environmentrevision"
)

func built(revision int64, claim string) workspacesv1alpha1.EnvironmentRevision {
	return workspacesv1alpha1.EnvironmentRevision{
		Revision:        revision,
		VolumeClaimName: claim,
		EnvSpecDigest:   "digest",
		EnvSpecRef: &workspacesv1alpha1.LocalReference{
			Name: "env-revision",
		},
	}
}

func revisions(entries []workspacesv1alpha1.EnvironmentRevision) []int64 {
	return lo.Map(entries, func(entry workspacesv1alpha1.EnvironmentRevision, _ int) int64 {
		return entry.Revision
	})
}

func TestSelectCollected(t *testing.T) {
	t.Parallel()

	t.Run("keeps the newest three and the current revision", func(t *testing.T) {
		t.Parallel()

		status := workspacesv1alpha1.WorkspaceEnvironmentStatus{
			CurrentRevision:        2,
			CurrentVolumeClaimName: "claim-2",
			Revisions: []workspacesv1alpha1.EnvironmentRevision{
				built(2, "claim-2"),
				built(3, "claim-3"),
				built(4, "claim-4"),
				built(5, "claim-5"),
				built(6, "claim-6"),
			},
		}

		require.True(t, environmentrevision.HasCandidates(status))

		collection := environmentrevision.SelectCollected(status, nil)
		assert.Equal(t, []int64{3}, revisions(collection.Collected))
		assert.Equal(t, []int64{6, 5, 4, 2}, revisions(collection.Kept))
		assert.True(t, collection.DeletesClaim(collection.Collected[0]))
	})

	t.Run("keeps a revision a Workspace pins", func(t *testing.T) {
		t.Parallel()

		status := workspacesv1alpha1.WorkspaceEnvironmentStatus{
			CurrentRevision: 5,
			Revisions: []workspacesv1alpha1.EnvironmentRevision{
				built(1, "claim-1"),
				built(2, "claim-2"),
				built(3, "claim-3"),
				built(4, "claim-4"),
				built(5, "claim-5"),
			},
		}

		collection := environmentrevision.SelectCollected(status, set.Of[int64](1))
		assert.Equal(t, []int64{2}, revisions(collection.Collected))
	})

	t.Run("collects the blank revision once it is not current", func(t *testing.T) {
		t.Parallel()

		blank := workspacesv1alpha1.EnvironmentRevision{
			Revision:        1,
			VolumeClaimName: "claim-1",
		}
		status := workspacesv1alpha1.WorkspaceEnvironmentStatus{
			CurrentRevision: 2,
			Revisions: []workspacesv1alpha1.EnvironmentRevision{
				blank,
				built(2, "claim-2"),
			},
		}

		collection := environmentrevision.SelectCollected(status, nil)
		assert.Equal(t, []int64{1}, revisions(collection.Collected))

		status.CurrentRevision = 1
		assert.False(t, environmentrevision.HasCandidates(status), "the current blank revision stays")
	})

	t.Run("keeps a PVC that a kept revision or the draft shares", func(t *testing.T) {
		t.Parallel()

		status := workspacesv1alpha1.WorkspaceEnvironmentStatus{
			CurrentRevision:      5,
			DraftVolumeClaimName: "claim-draft",
			Revisions: []workspacesv1alpha1.EnvironmentRevision{
				built(1, "claim-draft"),
				built(2, "claim-shared"),
				built(3, "claim-shared"),
				built(4, "claim-4"),
				built(5, "claim-5"),
			},
		}

		collection := environmentrevision.SelectCollected(status, nil)
		require.Equal(t, []int64{2, 1}, revisions(collection.Collected))
		assert.False(t, collection.DeletesClaim(collection.Collected[0]), "revision 3 is kept on the same PVC")
		assert.False(t, collection.DeletesClaim(collection.Collected[1]), "the draft uses the PVC")
	})
}

func TestRender(t *testing.T) {
	t.Parallel()

	env := &workspacesv1alpha1.WorkspaceEnvironment{
		Name:      "env",
		Namespace: "default",
	}

	t.Run("records only activation without an EnvSpec", func(t *testing.T) {
		t.Parallel()

		entry, configMap, err := environmentrevision.Render(env, 1, "claim-1", workspaceobj.EnvironmentRevisionContent{})
		require.NoError(t, err)
		assert.Nil(t, configMap)
		assert.Nil(t, entry.EnvSpecRef)
		assert.Equal(t, "claim-1", entry.VolumeClaimName)
	})

	t.Run("stores the EnvSpec and captured image in an immutable ConfigMap", func(t *testing.T) {
		t.Parallel()

		content := workspaceobj.EnvironmentRevisionContent{
			EnvSpec: []byte("schemaVersion: 1\n"),
			Image:   "registry.example.com/envs/env:rev2",
		}

		entry, configMap, err := environmentrevision.Render(env, 2, "claim-2", content)
		require.NoError(t, err)
		require.NotNil(t, configMap)
		assert.Equal(t, workspaceobj.EnvironmentRevisionConfigMapName(env.Name, 2), configMap.Name)
		assert.Equal(t, "2", configMap.Labels[environmentrevision.Label])
		assert.Equal(t, content.Image, configMap.Annotations[environmentrevision.ImageAnnotation])
		assert.True(t, *configMap.Immutable)
		require.NotNil(t, entry.EnvSpecRef)
		assert.Equal(t, configMap.Name, entry.EnvSpecRef.Name)
		assert.Equal(t, workspacesv1alpha1.ComputeEnvSpecDigest(content.EnvSpec), entry.EnvSpecDigest)
		assert.True(t, environmentrevision.SameContent(configMap, configMap.DeepCopy()))
	})
}
