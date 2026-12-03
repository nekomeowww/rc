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

func TestWorkspaceSetupHelpers(t *testing.T) {
	t.Parallel()

	spec := WorkspaceSetupSpec{
		Image: "registry.example.com/setups/python@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
	assert.Equal(t, int64(1), spec.EffectiveRevision())
	assert.Equal(t, corev1.Linux, spec.EffectiveOS())
	assert.Equal(t, "/opt/rc/setups/py312", spec.EffectiveMountPath("py312"))

	spec.Revision = 4
	spec.Platform.OS = corev1.Windows
	spec.MountPath = "/opt/custom/py312"
	assert.Equal(t, int64(4), spec.EffectiveRevision())
	assert.Equal(t, corev1.Windows, spec.EffectiveOS())
	assert.Equal(t, "/opt/custom/py312", spec.EffectiveMountPath("py312"))
}

func TestWorkspaceSetupCRDSchema(t *testing.T) {
	t.Parallel()

	crdPath := filepath.Join("..", "..", "..", "..", "config", "crd", "bases", "workspaces.rc.ayaka.io_workspacesetups.yaml")
	data, err := os.ReadFile(crdPath)
	require.NoError(t, err)

	var crd apiextensionsv1.CustomResourceDefinition
	require.NoError(t, yaml.Unmarshal(data, &crd))
	require.Len(t, crd.Spec.Versions, 1)

	root := crd.Spec.Versions[0].Schema.OpenAPIV3Schema
	require.NotNil(t, root)
	t.Run("bounds every spec and status field", func(t *testing.T) {
		t.Parallel()

		assertSchemaBounded(t, "spec", root.Properties["spec"])
		assertSchemaBounded(t, "status", root.Properties["status"])
	})
}

func assertSchemaBounded(t *testing.T, fieldPath string, prop apiextensionsv1.JSONSchemaProps) {
	t.Helper()

	switch prop.Type {
	case "string":
		if prop.Format == "date-time" {
			return
		}
		assert.True(t, prop.MaxLength != nil || len(prop.Enum) > 0, "string field %s must set maxLength or enum", fieldPath)
	case "array":
		assert.NotNil(t, prop.MaxItems, "array field %s must set maxItems", fieldPath)
		if prop.Items != nil && prop.Items.Schema != nil {
			assertSchemaBounded(t, fieldPath+"[]", *prop.Items.Schema)
		}
	case "object":
		if prop.AdditionalProperties != nil && prop.AdditionalProperties.Schema != nil {
			assert.NotNil(t, prop.MaxProperties, "map field %s must set maxProperties", fieldPath)
		}
		for name, child := range prop.Properties {
			assertSchemaBounded(t, fieldPath+"."+name, child)
		}
	}
}
