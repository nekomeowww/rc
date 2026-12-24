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
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/rckube/module"
)

func runModulesCommand(t *testing.T, args ...string) (string, error) {
	t.Helper()

	output := new(bytes.Buffer)
	command := NewCommand()
	command.SetArgs(append([]string{"modules"}, args...))
	command.SetOut(output)
	command.SetErr(output)

	err := command.ExecuteContext(t.Context())

	return output.String(), err
}

func writeClaimsFile(t *testing.T, name, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))

	return path
}

func TestModulesCommand(t *testing.T) {
	t.Parallel()

	t.Run("fails to list Modules without a running rc-kube serve", func(t *testing.T) {
		t.Parallel()

		_, err := runModulesCommand(t, "--socket", filepath.Join(t.TempDir(), "missing.sock"))

		assert.ErrorContains(t, err, "list Modules")
	})

	t.Run("rejects probe flags without --probe", func(t *testing.T) {
		t.Parallel()

		_, err := runModulesCommand(t, "--spiffe-dir", "/spiffe-workload-api")

		assert.ErrorContains(t, err, "need --probe")
	})

	t.Run("prints every probe as JSON and succeeds whatever they find", func(t *testing.T) {
		t.Parallel()

		out, err := runModulesCommand(t, "--probe", "-o", "json")
		require.NoError(t, err)

		report := new(probeReport)
		require.NoError(t, json.Unmarshal([]byte(out), report), out)
		assert.Len(t, report.Probes, len(module.NewProbes()))
		assert.Empty(t, report.Claims, "claims are compared only with --runtime-definition")
	})

	t.Run("compares the claims of a Resolved Runtime", func(t *testing.T) {
		t.Parallel()

		path := writeClaimsFile(t, "runtime.json", `{"fingerprint":"0f","features":[{"name":"gpu","mode":"NVProxy"},{"name":"dataPlane","mode":"CSI"}]}`)

		out, err := runModulesCommand(t, "--probe", "--runtime-definition", path, "-o", "yaml")
		require.NoError(t, err)
		assert.Contains(t, out, "claim: capabilities.resources.gpu.nvproxy")
		assert.Contains(t, out, "claim: capabilities.trust.spiffe.modes[CSI]")
	})

	t.Run("prints the probe and claim tables", func(t *testing.T) {
		t.Parallel()

		path := writeClaimsFile(t, "runtime.json", `{"features":[{"name":"gpu","mode":"HostDevice"}]}`)

		out, err := runModulesCommand(t, "--probe", "--runtime-definition", path)
		require.NoError(t, err)
		assert.Contains(t, out, "PROBE")
		assert.Contains(t, out, "spiffe-podcertificate")
		assert.Contains(t, out, "VERDICT")
		assert.Contains(t, out, "capabilities.resources.gpu.hostDevice")
	})

	t.Run("rejects an unsupported output format", func(t *testing.T) {
		t.Parallel()

		_, err := runModulesCommand(t, "--probe", "-o", "wide")

		assert.Error(t, err)
	})
}

func TestReadClaims(t *testing.T) {
	t.Parallel()

	t.Run("reads the capabilities of a Runtime Definition", func(t *testing.T) {
		t.Parallel()

		path := writeClaimsFile(t, "definition.yaml", "capabilities:\n  docker:\n    unprivileged: {}\n  resources:\n    gpu:\n      hostDevice: {}\n")

		claims, err := readClaims(path)
		require.NoError(t, err)
		assert.Equal(t, []module.Claim{module.ClaimDockerUnprivileged, module.ClaimGPUHostDevice}, claims)
	})

	t.Run("reads the features of a Resolved Runtime", func(t *testing.T) {
		t.Parallel()

		path := writeClaimsFile(t, "runtime.json", `{"definition":{"name":"gvisor"},"features":[{"name":"gpu","mode":"NVProxy"}]}`)

		claims, err := readClaims(path)
		require.NoError(t, err)
		assert.Equal(t, []module.Claim{module.ClaimGPUNVProxy}, claims)
	})

	t.Run("rejects a file without capabilities or features", func(t *testing.T) {
		t.Parallel()

		_, err := readClaims(writeClaimsFile(t, "empty.json", `{"fingerprint":"0f"}`))

		assert.ErrorContains(t, err, "neither capabilities nor features")
	})

	t.Run("rejects a missing file", func(t *testing.T) {
		t.Parallel()

		_, err := readClaims(filepath.Join(t.TempDir(), "missing.json"))

		assert.Error(t, err)
	})
}

func TestSummarizeFacts(t *testing.T) {
	t.Parallel()

	summary := summarizeFacts(module.Facts{
		Flags:      []string{"writable"},
		Attributes: map[string]string{"b": "2", "a": "1"},
		Instances:  []map[string]string{{"path": "/dev/vdb"}},
	})

	assert.Equal(t, "writable a=1 b=2 instances=1", summary)
	assert.Empty(t, summarizeFacts(module.Facts{}))
}
