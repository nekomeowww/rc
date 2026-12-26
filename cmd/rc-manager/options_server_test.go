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

package main

import (
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServerOptions(t *testing.T) {
	t.Parallel()

	t.Run("defaults max-concurrent-reconciles to 4 and validates", func(t *testing.T) {
		t.Parallel()

		fs := pflag.NewFlagSet("manager", pflag.ContinueOnError)

		var opts ServerOptions

		opts.AddFlags(fs)
		require.NoError(t, fs.Parse(nil))
		assert.Equal(t, DefaultMaxConcurrentReconciles, opts.MaxConcurrentReconciles)
		assert.Greater(t, opts.MaxConcurrentReconciles, 1)
		require.NoError(t, opts.Validate())
	})

	t.Run("accepts explicit positive max-concurrent-reconciles", func(t *testing.T) {
		t.Parallel()

		for _, raw := range []struct {
			flag string
			want int
		}{
			{flag: "1", want: 1},
			{flag: "8", want: 8},
		} {
			fs := pflag.NewFlagSet("manager", pflag.ContinueOnError)

			var opts ServerOptions

			opts.AddFlags(fs)
			require.NoError(t, fs.Parse([]string{"--max-concurrent-reconciles=" + raw.flag}))
			assert.Equal(t, raw.want, opts.MaxConcurrentReconciles)
			require.NoError(t, opts.Validate())
		}
	})

	t.Run("rejects non-positive max-concurrent-reconciles", func(t *testing.T) {
		t.Parallel()

		for _, raw := range []string{"0", "-1"} {
			fs := pflag.NewFlagSet("manager", pflag.ContinueOnError)

			var opts ServerOptions

			opts.AddFlags(fs)
			require.NoError(t, fs.Parse([]string{"--max-concurrent-reconciles=" + raw}))
			require.ErrorContains(t, opts.Validate(), "--max-concurrent-reconciles must be at least 1")
		}
	})
}
