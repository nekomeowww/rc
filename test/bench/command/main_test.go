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
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMeasure(t *testing.T) {
	t.Parallel()
	t.Run("runs four commands after each transition", func(t *testing.T) {
		t.Parallel()

		commands, starts := 0, 0
		err := measure("example", "runner", func(args ...string) error {
			if slices.Contains(args, "exec") {
				commands++
			}
			if slices.Contains(args, "start") {
				starts++
			}

			return nil
		})
		require.NoError(t, err)
		require.Equal(t, 12, commands)
		require.Equal(t, 2, starts)
	})
	t.Run("cleans up after a failed command", func(t *testing.T) {
		t.Parallel()

		failure := errors.New("exec failed")

		var last []string

		err := measure("example", "runner", func(args ...string) error {
			last = args
			if slices.Contains(args, "exec") {
				return failure
			}

			return nil
		})
		require.ErrorIs(t, err, failure)
		require.Contains(t, last, "delete")
	})
}
