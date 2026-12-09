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

package command

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func TestParsePositiveSize(t *testing.T) {
	t.Parallel()

	t.Run("parses valid positive quantities", func(t *testing.T) {
		t.Parallel()

		for _, raw := range []string{"10Gi", " 500Mi ", "1", "250m"} {
			quantity, err := ParsePositiveSize(raw)
			require.NoError(t, err, "accept %q", raw)
			assert.Positive(t, quantity.Sign())
		}

		quantity, err := ParsePositiveSize("20Gi")
		require.NoError(t, err)
		assert.Equal(t, resource.MustParse("20Gi"), quantity)
	})

	t.Run("rejects empty, zero, negative, and malformed values", func(t *testing.T) {
		t.Parallel()

		for _, raw := range []string{"", "   ", "0", "0Gi", "-5Gi", "nope"} {
			_, err := ParsePositiveSize(raw)
			require.Error(t, err, "reject %q", raw)
			assert.EqualError(t, err, "value must be a positive Kubernetes quantity")
		}
	})
}

func TestParseAccessModes(t *testing.T) {
	t.Parallel()

	t.Run("returns nil for empty input", func(t *testing.T) {
		t.Parallel()

		modes, err := ParseAccessModes(nil)
		require.NoError(t, err)
		assert.Nil(t, modes)
	})

	t.Run("parses supported access modes", func(t *testing.T) {
		t.Parallel()

		modes, err := ParseAccessModes([]string{"ReadWriteOnce", "ReadOnlyMany"})
		require.NoError(t, err)
		assert.Equal(t, []corev1.PersistentVolumeAccessMode{
			corev1.ReadWriteOnce,
			corev1.ReadOnlyMany,
		}, modes)
	})

	t.Run("rejects unsupported access mode", func(t *testing.T) {
		t.Parallel()

		_, err := ParseAccessModes([]string{"InvalidMode"})
		require.ErrorContains(t, err, `unsupported --access-mode "InvalidMode"`)
	})
}
