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

package x86sim

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseRuntimeList(t *testing.T) {
	t.Parallel()

	t.Run("decodes schema 1 runtimes", func(t *testing.T) {
		t.Parallel()

		runtimes, err := ParseRuntimeList([]byte(`{"schema":1,"runtimes":[` +
			`{"version":"27.2","build":"24B8117","name":"iOS 27.2 Simulator Runtime","gb":8.3,"platform":"ios","beta":false,"alt_of":"","downloaded":false},` +
			`{"version":"27.3","build":"24C5000a","name":"iOS 27.3 beta Simulator Runtime","gb":8.4,"platform":"ios","beta":true,"alt_of":"24C4000","downloaded":true}` +
			`]}`))
		require.NoError(t, err)

		assert.Equal(t, []Runtime{
			{
				Version:    "27.2",
				Build:      "24B8117",
				Name:       "iOS 27.2 Simulator Runtime",
				SizeGB:     8.3,
				Platform:   PlatformIOS,
				Beta:       false,
				AltOf:      "",
				Downloaded: false,
			},
			{
				Version:    "27.3",
				Build:      "24C5000a",
				Name:       "iOS 27.3 beta Simulator Runtime",
				SizeGB:     8.4,
				Platform:   PlatformIOS,
				Beta:       true,
				AltOf:      "24C4000",
				Downloaded: true,
			},
		}, runtimes)
	})

	t.Run("ignores unknown fields", func(t *testing.T) {
		t.Parallel()

		runtimes, err := ParseRuntimeList([]byte(`{"schema":1,"generated":"later","runtimes":[{"build":"24B8117","downloaded":true,"sha256":"abc"}]}`))
		require.NoError(t, err)
		require.Len(t, runtimes, 1)
		assert.Equal(t, "24B8117", runtimes[0].Build)
		assert.True(t, runtimes[0].Downloaded)
	})

	t.Run("decodes an empty list", func(t *testing.T) {
		t.Parallel()

		runtimes, err := ParseRuntimeList([]byte(`{"schema":1,"runtimes":[]}`))
		require.NoError(t, err)
		assert.Empty(t, runtimes)
	})

	t.Run("rejects an unknown or missing schema", func(t *testing.T) {
		t.Parallel()

		_, err := ParseRuntimeList([]byte(`{"schema":2,"runtimes":[]}`))
		require.ErrorIs(t, err, ErrUnsupportedSchema)
		assert.Contains(t, err.Error(), "schema 2")

		_, err = ParseRuntimeList([]byte(`{"runtimes":[]}`))
		require.ErrorIs(t, err, ErrUnsupportedSchema)
	})

	t.Run("rejects output that is not JSON", func(t *testing.T) {
		t.Parallel()

		_, err := ParseRuntimeList([]byte("iOS 27.2 (24B8117) 8.3 GB\n"))
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrUnsupportedSchema)
	})
}
