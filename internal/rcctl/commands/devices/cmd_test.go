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

package devices_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/rcctl"
)

func TestDevicesCommandHelp(t *testing.T) {
	t.Parallel()

	t.Run("registers devices command group and subcommands", func(t *testing.T) {
		t.Parallel()

		root := rcctl.NewCommand()

		var buf bytes.Buffer
		root.SetOut(&buf)
		root.SetErr(&buf)
		root.SetArgs([]string{"devices", "--help"})

		require.NoError(t, root.Execute())

		out := buf.String()
		assert.Contains(t, out, "list-possible")
		assert.Contains(t, out, "create")
		assert.Contains(t, out, "install")
		assert.Contains(t, out, "attach")
		assert.Contains(t, out, "detach")
		assert.Contains(t, out, "port-forward")
	})

	t.Run("create command requires --definition", func(t *testing.T) {
		t.Parallel()

		root := rcctl.NewCommand()

		var buf bytes.Buffer
		root.SetOut(&buf)
		root.SetErr(&buf)
		root.SetArgs([]string{"devices", "create", "duo-1"})

		err := root.Execute()
		require.ErrorContains(t, err, "--definition is required")
	})
}
