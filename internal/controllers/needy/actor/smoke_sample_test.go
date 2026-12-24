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

package actorctrl

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/needypod"
	"github.com/nekomeowww/rc/pkg/needy"
	"github.com/nekomeowww/rc/pkg/needy/profile"
)

// ROOT CAUSE:
// The interactive Actor sample referenced a Workspace that did not enable its
// executor or initialize the project directory. The paired smoke sample owns
// those prerequisites and exercises routing without model credentials.
func TestPairedSmokeSample(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile("../../../../config/samples/workspaces_v1alpha1_needy_smoke.yaml")
	require.NoError(t, err)

	normalized := strings.ReplaceAll(string(data), "\r\n", "\n")
	documents := strings.Split(normalized, "\n---\n")
	require.Len(t, documents, 2)

	var workspace workspacesv1alpha1.Workspace
	require.NoError(t, yaml.UnmarshalStrict([]byte(documents[0]), &workspace))

	var actor workspacesv1alpha1.Actor
	require.NoError(t, yaml.UnmarshalStrict([]byte(documents[1]), &actor))
	require.NotNil(t, workspace.Spec.Needy)
	require.NotNil(t, workspace.Spec.Needy.Executor)
	require.Len(t, actor.Spec.Executors, 1)
	assert.Equal(t, workspace.Name, actor.Spec.Executors[0].WorkspaceRef.Name)
	assert.NotEmpty(t, workspace.Spec.Lifecycle.Initialize)
	assert.Empty(t, actor.Spec.Env)
	profiles, err := needy.NewLaunchProfilesFromString(
		actor.Spec.Profile.Inline,
		needy.WithActorRunner("actor-smoke"),
		needy.WithExecutors(map[string]needy.ExecutorBinding{
			"dev": {Runner: needypod.WorkspaceRunnerName(workspace.Name)},
		}),
	)
	require.NoError(t, err)
	decoded, err := profile.Decode([]byte(profiles.RunYAML))
	require.NoError(t, err)
	assert.Nil(t, decoded.Actor.Image, "the smoke path uses the base image without feature builds")
}
