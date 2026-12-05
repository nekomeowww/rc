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

package v1alpha1

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWorkspaceEnvironmentEditorImage(t *testing.T) {
	t.Parallel()

	environment := &WorkspaceEnvironment{
		Spec:   WorkspaceEnvironmentSpec{Image: "registry.example.com/runner:custom"},
		Status: WorkspaceEnvironmentStatus{CurrentImage: "registry.example.com/runner:default"},
	}
	assert.Equal(t, "registry.example.com/runner:custom", environment.EditorImage())

	environment.Spec.Image = ""
	assert.Equal(t, "registry.example.com/runner:default", environment.EditorImage(), "the image the controller resolved")
}

func TestEnvironmentScopeValid(t *testing.T) {
	t.Parallel()

	assert.True(t, EnvironmentScopeHome.Valid())
	assert.True(t, EnvironmentScopePrefix.Valid())
	assert.False(t, EnvironmentScope("home").Valid())
	assert.False(t, EnvironmentScope("").Valid())
}
