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

package managerconfig

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"
)

func TestExampleManagerConfigsValidate(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..")

	t.Run("config/manager/manager_config.example.yaml", func(t *testing.T) {
		t.Parallel()

		raw, err := os.ReadFile(filepath.Join(repoRoot, "config", "manager", "manager_config.example.yaml"))
		require.NoError(t, err)

		var cm corev1.ConfigMap
		require.NoError(t, yaml.Unmarshal(raw, &cm))

		cfgYAML := ExtractConfigYAML(&cm, DefaultConfigMapKey)
		require.NotEmpty(t, cfgYAML, "example ConfigMap must contain %s", DefaultConfigMapKey)

		decoded, err := DecodeYAML(cfgYAML)
		require.NoError(t, err)

		merged := Merge(DefaultConfig(), decoded)
		require.Empty(t, merged.Validate())
	})

	helmValuesFiles := []struct {
		name string
		path string
	}{
		{
			name: "charts/rc/values.yaml",
			path: filepath.Join(repoRoot, "charts", "rc", "values.yaml"),
		},
		{
			name: "charts/rc/examples/values-sysbox-dra-gpu.yaml",
			path: filepath.Join(repoRoot, "charts", "rc", "examples", "values-sysbox-dra-gpu.yaml"),
		},
	}

	for _, tc := range helmValuesFiles {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			raw, err := os.ReadFile(tc.path)
			require.NoError(t, err)

			var doc struct {
				ManagerConfig struct {
					Config map[string]any `json:"config"`
				} `json:"managerConfig"`
			}
			require.NoError(t, yaml.Unmarshal(raw, &doc))
			require.NotEmpty(t, doc.ManagerConfig.Config, "Helm values file must define managerConfig.config")

			cfgYAML, err := yaml.Marshal(doc.ManagerConfig.Config)
			require.NoError(t, err)

			decoded, err := DecodeYAML(cfgYAML)
			require.NoError(t, err)

			merged := Merge(DefaultConfig(), decoded)
			require.Empty(t, merged.Validate())
		})
	}
}
