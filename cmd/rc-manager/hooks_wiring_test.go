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
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestReconcileHooksWiring checks that every controller package that builds
// a reconcilex Reconciler takes the hooks runManager attaches to the manager,
// so no controller is left out of tracing and metering.
func TestReconcileHooksWiring(t *testing.T) {
	t.Parallel()

	builds := map[string]bool{}
	wired := map[string]bool{}

	root := filepath.Join("..", "..", "internal", "controllers")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}

		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		pkg := filepath.Dir(path)
		if strings.Contains(string(src), "reconcilex.New(") {
			builds[pkg] = true
		}

		if strings.Contains(string(src), "reconcilex.WithManagerHooks(mgr)") {
			wired[pkg] = true
		}

		return nil
	})
	require.NoError(t, err)
	require.NotEmpty(t, builds)

	for pkg := range builds {
		assert.True(t, wired[pkg], "%s builds a reconcilex Reconciler without reconcilex.WithManagerHooks(mgr)", pkg)
	}
}
