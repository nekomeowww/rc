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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"
)

func TestWorkspaceSetupJobHelpers(t *testing.T) {
	t.Parallel()

	spec := WorkspaceSetupJobSpec{
		EnvSpecJSON: `{"schemaVersion":"envspec/v1"}`,
		Output: WorkspaceSetupJobOutput{
			EnvRepository: "registry.example.com/envs/demo",
		},
	}
	assert.Equal(t, corev1.Linux, spec.EffectiveOS())
	assert.Equal(t, "amd64", spec.EffectiveArch())
	assert.Equal(t, "floating", spec.EffectiveLockMode())
	assert.Equal(t, DefaultSetupJobActiveDeadlineSeconds, spec.EffectiveActiveDeadlineSeconds())
	assert.Equal(t, DefaultSetupJobTTLSecondsAfterFinished, spec.EffectiveTTLSecondsAfterFinished())

	deadline := int64(900)
	ttl := int32(120)
	spec.Target.OS = corev1.Windows
	spec.Target.Arch = "arm64"
	spec.Target.LockMode = "frozen"
	spec.ActiveDeadlineSeconds = &deadline
	spec.TTLSecondsAfterFinished = &ttl
	assert.Equal(t, corev1.Windows, spec.EffectiveOS())
	assert.Equal(t, "arm64", spec.EffectiveArch())
	assert.Equal(t, "frozen", spec.EffectiveLockMode())
	assert.Equal(t, int64(900), spec.EffectiveActiveDeadlineSeconds())
	assert.Equal(t, int32(120), spec.EffectiveTTLSecondsAfterFinished())

	assert.False(t, WorkspaceSetupJobPhasePending.IsTerminal())
	assert.False(t, WorkspaceSetupJobPhaseBuilding.IsTerminal())
	assert.True(t, WorkspaceSetupJobPhaseSucceeded.IsTerminal())
	assert.True(t, WorkspaceSetupJobPhaseFailed.IsTerminal())
	assert.True(t, WorkspaceSetupJobPhaseCancelled.IsTerminal())
}

func TestWorkspaceSetupJobCRDSchemaBoundedAndImmutable(t *testing.T) {
	t.Parallel()

	crdPath := filepath.Join("..", "..", "..", "..", "config", "crd", "bases", "workspaces.rc.ayaka.io_workspacesetupjobs.yaml")
	data, err := os.ReadFile(crdPath)
	require.NoError(t, err)

	var crd apiextensionsv1.CustomResourceDefinition
	require.NoError(t, yaml.Unmarshal(data, &crd))
	require.Len(t, crd.Spec.Versions, 1)

	root := crd.Spec.Versions[0].Schema.OpenAPIV3Schema
	require.NotNil(t, root)

	specSchema := root.Properties["spec"]
	assertSchemaBounded(t, "spec", specSchema)
	assertSchemaBounded(t, "status", root.Properties["status"])

	var hasImmutabilityRule bool
	for _, rule := range specSchema.XValidations {
		if rule.Rule == "self == oldSelf" {
			hasImmutabilityRule = true
			break
		}
	}
	assert.True(t, hasImmutabilityRule, "WorkspaceSetupJob spec must enforce CEL immutability (self == oldSelf)")
}
