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
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCarrierCommand(t *testing.T) {
	t.Parallel()

	t.Run("rejects a relative release file", func(t *testing.T) {
		t.Parallel()

		command := NewCommand()
		command.SetArgs([]string{"carrier", "--release-file=release"})
		command.SetOut(new(bytes.Buffer))
		command.SetErr(new(bytes.Buffer))
		require.Error(t, command.Execute())
	})
}
