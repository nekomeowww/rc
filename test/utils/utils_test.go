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

package utils

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnvEnabled(t *testing.T) {
	t.Setenv("RC_TEST_FLAG_ONE", "1")
	t.Setenv("RC_TEST_FLAG_TRUE", "true")
	t.Setenv("RC_TEST_FLAG_FALSE", "false")
	t.Setenv("RC_TEST_FLAG_EMPTY", "")

	assert.True(t, EnvEnabled("RC_TEST_FLAG_ONE"))
	assert.True(t, EnvEnabled("RC_TEST_FLAG_TRUE"))
	assert.False(t, EnvEnabled("RC_TEST_FLAG_FALSE"))
	assert.False(t, EnvEnabled("RC_TEST_FLAG_EMPTY"))
	assert.False(t, EnvEnabled("RC_TEST_FLAG_UNSET"))
}

func TestLoadImagesToKindCluster(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX stub script test requires Unix /bin/sh")
	}

	require.NoError(t, LoadImagesToKindCluster())

	tmpDir := t.TempDir()
	argsFile := filepath.Join(tmpDir, "kind.args")
	stubKind := filepath.Join(tmpDir, "kind")
	stubScript := "#!/bin/sh\nprintf '%s\\n' \"$*\" > \"" + argsFile + "\"\n"
	require.NoError(t, os.WriteFile(stubKind, []byte(stubScript), 0o755))

	t.Setenv("KIND", stubKind)
	t.Setenv("KIND_CLUSTER", "test-cluster")

	err := LoadImagesToKindCluster("example.com/a:1", "example.com/b:1", "example.com/c:1")
	require.NoError(t, err)

	got, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	assert.Equal(t, "load docker-image example.com/a:1 example.com/b:1 example.com/c:1 --name test-cluster", strings.TrimSpace(string(got)))
}
