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

package module

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNewHost(t *testing.T) {
	t.Parallel()

	t.Run("reads the running process by default", func(t *testing.T) {
		t.Parallel()

		host := NewHost()

		assert.Equal(t, "/", host.Root())
		assert.Equal(t, os.Environ(), host.Environ())
		assert.IsType(t, systemKernel{}, host.Kernel())
		assert.Equal(t, runtime.GOOS, host.goos)
	})

	t.Run("joins in-Pod paths with the root", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		host := NewHost(WithRoot(root), WithEnviron([]string{"A=1"}))

		assert.Equal(t, filepath.Join(root, "dev", "kvm"), host.path("/dev/kvm"))
		assert.Equal(t, []string{"A=1"}, host.Environ())
	})
}
