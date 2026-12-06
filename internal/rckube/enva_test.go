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

package rckube

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/utils"
	processruntime "github.com/nekomeowww/rc/internal/execution"
)

func TestRuntimeEnvironments(t *testing.T) {
	t.Parallel()

	const (
		pyEnvName   = "enva-py"
		nodeEnvName = "enva-node"
		pyPrefix    = "/opt/rc/envs/enva-py"
		nodePrefix  = "/opt/rc/envs/enva-node"
		pyBin       = pyPrefix + "/bin"
		nodeBin     = nodePrefix + "/bin"
		sharedKey   = "ENVA_SHARED"
		basePath    = "PATH=/usr/local/bin:/usr/bin"
		baseShared  = sharedKey + "=original"
	)

	environments := &RuntimeEnvironments{
		directory: t.TempDir(),
		activation: processruntime.RuntimeActivation{
			Default: pyEnvName,
			Environments: []processruntime.EnvironmentActivation{
				{
					Name:   pyEnvName,
					Prefix: pyPrefix,
					Activation: processruntime.Activation{
						PathPrepend: []string{pyBin},
						Env: []processruntime.ActivationVariable{
							{
								Name:  "VIRTUAL_ENV",
								Value: pyPrefix,
							},
							{
								Name:  sharedKey,
								Value: "from-py",
							},
						},
					},
				},
				{
					Name:   nodeEnvName,
					Prefix: nodePrefix,
					Activation: processruntime.Activation{
						PathPrepend: []string{nodeBin},
						Env: []processruntime.ActivationVariable{
							{
								Name:  "NODE_ENV",
								Value: "development",
							},
							{
								Name:  sharedKey,
								Value: "from-node",
							},
						},
					},
				},
			},
		},
	}

	envValue := func(environ []string, name string) (string, bool) {
		_, value, ok := utils.LookupEnv(environ, name)

		return value, ok
	}

	t.Run("activates target environment on clean base", func(t *testing.T) {
		t.Parallel()

		got, err := environments.BuildEnvironment([]string{
			basePath,
			baseShared,
		}, pyEnvName)
		require.NoError(t, err)

		assert.Equal(t, pyEnvName, ActiveEnvironment(got))
		value, _ := envValue(got, processruntime.PrefixVariable)
		assert.Equal(t, pyPrefix, value)
		value, _ = envValue(got, "VIRTUAL_ENV")
		assert.Equal(t, pyPrefix, value)
		value, _ = envValue(got, sharedKey)
		assert.Equal(t, "from-py", value)
		value, _ = envValue(got, savedVariablePrefix+sharedKey)
		assert.Equal(t, "original", value)
		value, _ = envValue(got, "PATH")
		assert.Equal(t, pyBin+string(os.PathListSeparator)+"/usr/local/bin:/usr/bin", value)
	})

	t.Run("switches cleanly from active environment without leaking variables or PATH", func(t *testing.T) {
		t.Parallel()

		afterPy, err := environments.BuildEnvironment([]string{
			basePath,
			baseShared,
		}, pyEnvName)
		require.NoError(t, err)

		afterNode, err := environments.BuildEnvironment(afterPy, nodeEnvName)
		require.NoError(t, err)

		assert.Equal(t, nodeEnvName, ActiveEnvironment(afterNode))
		value, _ := envValue(afterNode, processruntime.PrefixVariable)
		assert.Equal(t, nodePrefix, value)
		value, _ = envValue(afterNode, "NODE_ENV")
		assert.Equal(t, "development", value)
		value, _ = envValue(afterNode, sharedKey)
		assert.Equal(t, "from-node", value)
		value, _ = envValue(afterNode, savedVariablePrefix+sharedKey)
		assert.Equal(t, "original", value)
		_, hasVirtualEnv := envValue(afterNode, "VIRTUAL_ENV")
		assert.False(t, hasVirtualEnv, "py-only variable must be removed when switching to node")
		value, _ = envValue(afterNode, "PATH")
		assert.Equal(t, nodeBin+string(os.PathListSeparator)+"/usr/local/bin:/usr/bin", value)
	})

	t.Run("defaults to activation default when name is empty", func(t *testing.T) {
		t.Parallel()

		target, err := environments.Resolve("")
		require.NoError(t, err)
		assert.Equal(t, pyEnvName, target.Name)
	})

	t.Run("rejects unknown environment", func(t *testing.T) {
		t.Parallel()

		_, err := environments.Resolve("missing")
		require.ErrorContains(t, err, `unknown environment "missing"`)
	})

	t.Run("opens metadata written by prepare", func(t *testing.T) {
		t.Parallel()

		directory := t.TempDir()
		want := processruntime.RuntimeActivation{
			Default: "enva-load",
			Environments: []processruntime.EnvironmentActivation{
				{
					Name:   "enva-load",
					Prefix: "/opt/rc/envs/enva-load",
					Activation: processruntime.Activation{
						PathPrepend: []string{"/opt/rc/envs/enva-load/bin"},
					},
				},
			},
		}

		require.NoError(t, writeActivationScripts(directory, want))
		opened, err := OpenRuntimeEnvironments(directory)
		require.NoError(t, err)
		assert.Equal(t, want.Default, opened.Default())
		assert.Equal(t, want.Environments, opened.Environments())

		_, err = os.Stat(filepath.Join(directory, ActivationMetadataFileName))
		require.NoError(t, err)
	})
}
