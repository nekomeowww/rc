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

package worktree

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
)

func TestParseAndPendingBootstrapRetry(t *testing.T) {
	t.Parallel()

	t.Run("parses checkout and reclone tokens", func(t *testing.T) {
		t.Parallel()

		checkoutVal := FormatBootstrapRetry("tok-1", false)
		assert.Equal(t, "tok-1", checkoutVal)

		wt := &repositoriesv1alpha1.Worktree{
			Annotations: map[string]string{
				BootstrapRetryAnnotation: checkoutVal,
			},
		}

		parsed, ok := ParseBootstrapRetry(wt)
		require.True(t, ok)
		assert.Equal(t, "tok-1", parsed.Raw)
		assert.Equal(t, "tok-1", parsed.Token)
		assert.False(t, parsed.Reclone)

		pending, ok := PendingBootstrapRetry(wt)
		require.True(t, ok)
		assert.Equal(t, parsed, pending)

		wt.Status.ObservedBootstrapRetry = checkoutVal
		_, ok = PendingBootstrapRetry(wt)
		assert.False(t, ok)

		recloneVal := FormatBootstrapRetry("tok-2", true)
		assert.Equal(t, "reclone:tok-2", recloneVal)
		wt.Annotations[BootstrapRetryAnnotation] = recloneVal

		parsed, ok = ParseBootstrapRetry(wt)
		require.True(t, ok)
		assert.Equal(t, "reclone:tok-2", parsed.Raw)
		assert.Equal(t, "tok-2", parsed.Token)
		assert.True(t, parsed.Reclone)

		pending, ok = PendingBootstrapRetry(wt)
		require.True(t, ok)
		assert.True(t, pending.Reclone)
	})

	t.Run("ignores blank or prefix-only annotations", func(t *testing.T) {
		t.Parallel()

		for _, raw := range []string{"", "   ", "reclone:", "reclone:   "} {
			wt := &repositoriesv1alpha1.Worktree{
				Annotations: map[string]string{
					BootstrapRetryAnnotation: raw,
				},
			}
			_, ok := ParseBootstrapRetry(wt)
			assert.False(t, ok, "raw=%q", raw)
		}
	})
}
