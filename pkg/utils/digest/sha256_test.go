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

package digest_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/utils/digest"
)

func TestSHA256JSON(t *testing.T) {
	t.Parallel()

	t.Run("produces deterministic hex and prefix digests", func(t *testing.T) {
		t.Parallel()

		input := map[string]int{"b": 2, "a": 1}

		full, err := digest.SHA256JSONHex(input)
		require.NoError(t, err)
		assert.Len(t, full, 64)

		prefix8, err := digest.SHA256JSONHexPrefix(input, 8)
		require.NoError(t, err)
		assert.Equal(t, full[:8], prefix8)

		prefix7, err := digest.SHA256JSONHexPrefix(input, 7)
		require.NoError(t, err)
		assert.Equal(t, full[:7], prefix7)

		clamped, err := digest.SHA256JSONHexPrefix(input, 128)
		require.NoError(t, err)
		assert.Equal(t, full, clamped)

		empty, err := digest.SHA256JSONHexPrefix(input, 0)
		require.NoError(t, err)
		assert.Empty(t, empty)
	})

	t.Run("returns error on unmarshalable value", func(t *testing.T) {
		t.Parallel()

		_, err := digest.SHA256JSONHexPrefix(make(chan int), 8)
		require.Error(t, err)
	})
}
