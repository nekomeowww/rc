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
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	goruntime "runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/fsproposal"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/rckube/editsession"
)

// newBaseline snapshots home as an editor Pod's rc-kube does when the edit
// session starts and returns the baseline file.
func newBaseline(t *testing.T, home string, prefix string) string {
	t.Helper()
	baseline := filepath.Join(t.TempDir(), "baseline.gob")
	require.NoError(t, editsession.PrepareSessionBaseline(baseline, editsession.NewSessionTracking(home, editsession.WithTrackedPrefix(prefix))))

	return baseline
}

func writeTestFile(t *testing.T, path string, content string) {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func runEnvPropose(t *testing.T, root string, stdin string, args ...string) (*processwire.EnvironmentProposal, error) {
	t.Helper()

	output := new(bytes.Buffer)
	command := newEnvProposeCommand(root)
	command.SetArgs(args)
	command.SetIn(bytes.NewBufferString(stdin))
	command.SetOut(output)
	command.SetErr(output)

	err := command.ExecuteContext(context.Background())
	if err != nil {
		return nil, err
	}

	proposal := new(processwire.EnvironmentProposal)
	require.NoError(t, json.Unmarshal(output.Bytes(), proposal), output.String())

	return proposal, nil
}

func TestEnvPropose(t *testing.T) {
	// No pixi on PATH, so the test never runs a pixi of the host.
	t.Setenv("PATH", t.TempDir())

	t.Run("proposes the files the session changed and declares the changed manifests", func(t *testing.T) {
		if goruntime.GOOS == envspec.OSWindows.String() {
			// TODO: Windows editor Pods take no baseline yet (see
			// EnvironmentEditorPod), and a proposal's paths are slash paths.
			t.Skip("only Linux and macOS editor Pods take a baseline")
		}

		home, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		writeTestFile(t, filepath.Join(home, ".vimrc"), "set number\n")
		prefix, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		t.Setenv(processwire.PrefixVariable, prefix)
		baseline := newBaseline(t, home, prefix)
		writeTestFile(t, filepath.Join(home, ".vimrc"), "set number\nset hlsearch\n")
		writeTestFile(t, filepath.Join(home, ".config", "mise.toml"), "[tools]\nnode = \"22\"\n")

		proposal, err := runEnvPropose(t, "/", "",
			"--baseline", baseline,
			"--base-image", "registry.example.com/runner:latest",
			"--home", home,
		)
		require.NoError(t, err)

		assert.Equal(t, []fsproposal.Entry{
			{
				Path:        "~/.config/mise.toml",
				Kind:        fsproposal.ChangeKindCreate,
				Reason:      fsproposal.ReasonFile,
				Declaration: "tool node 22",
			},
			{
				Path:   "~/.vimrc",
				Kind:   fsproposal.ChangeKindModify,
				Reason: fsproposal.ReasonFile,
			},
		}, proposal.Entries)
		assert.Equal(t, map[string]string{"node": "22"}, proposal.Spec.UserSpace.Tools)
		assert.Equal(t, prefix, proposal.EmptyPrefix, "nothing was installed into the prefix")
	})

	t.Run("derives the activation of the declared mise tools", func(t *testing.T) {
		if goruntime.GOOS == envspec.OSWindows.String() {
			t.Skip("only Linux and macOS editor Pods take a baseline, and the fake mise is a shell script")
		}

		home, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		baseline := newBaseline(t, home, "")
		binDir := t.TempDir()
		fakeMise := filepath.Join(binDir, "mise")
		writeTestFile(t, fakeMise, `#!/bin/sh
echo "{\"PATH\":\"$HOME/.local/share/mise/installs/node/22/bin:$PATH\",\"ARGS\":\"$*\"}"
`)
		require.NoError(t, os.Chmod(fakeMise, 0o755))
		writeTestFile(t, filepath.Join(home, ".config", "mise.toml"), "[tools]\nnode = \"22\"\n")
		t.Setenv("HOME", home)
		t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

		proposal, err := runEnvPropose(t, "/", "",
			"--baseline", baseline,
			"--base-image", "registry.example.com/runner:latest",
			"--home", home,
		)
		require.NoError(t, err)

		assert.Equal(t, map[string]string{"node": "22"}, proposal.Spec.UserSpace.Tools)
		assert.Empty(t, proposal.Warnings)
		assert.Equal(t, workspacesv1alpha1.EnvironmentActivation{
			Env: []workspacesv1alpha1.EnvironmentVariable{
				{
					Name:  "ARGS",
					Value: "env --json node@22",
				},
			},
			PathPrepend: []string{
				filepath.Join(home, ".local", "share", "mise", "installs", "node", "22", "bin"),
			},
		}, proposal.Activation)
	})

	t.Run("warns about mise tools without mise", func(t *testing.T) {
		current := `schemaVersion: envspec/v1
platform:
  arch: amd64
base:
  image: registry.example.com/runner:latest
userSpace:
  tools:
    node: "22"
`
		home := t.TempDir()
		t.Setenv("PATH", t.TempDir())

		proposal, err := runEnvPropose(t, t.TempDir(), current,
			"--baseline", newBaseline(t, home, ""),
			"--current", "-",
			"--home", home,
		)
		require.NoError(t, err)

		require.Len(t, proposal.Warnings, 1)
		assert.Contains(t, proposal.Warnings[0], "userSpace.tools: mise is not in")
		assert.Empty(t, proposal.Activation.PathPrepend)
	})

	t.Run("declares a pixi overlay in the prefix", func(t *testing.T) {
		if goruntime.GOOS == envspec.OSWindows.String() {
			t.Skip("only Linux and macOS editor Pods take a baseline")
		}
		// NOTICE: the environment lives under a root of its own, because
		// overlays may not be mounted under /tmp or /var, where t.TempDir
		// puts directories.
		root, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)

		const (
			home   = "/home/user"
			prefix = "/opt/rc/envs/py"
		)

		require.NoError(t, os.MkdirAll(filepath.Join(root, home), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(root, prefix), 0o755))
		t.Setenv(processwire.PrefixVariable, prefix)
		baseline := newBaseline(t, filepath.Join(root, home), filepath.Join(root, prefix))
		writeTestFile(t, filepath.Join(root, prefix, "pixi.toml"), "[workspace]\nname = \"py\"\n")
		writeTestFile(t, filepath.Join(root, prefix, "pixi.lock"), "version: 6\n")

		proposal, err := runEnvPropose(t, root, "",
			"--baseline", baseline,
			"--base-image", "registry.example.com/runner:latest",
			"--home", home,
		)
		require.NoError(t, err)

		require.Len(t, proposal.Spec.Overlays, 1)
		assert.Equal(t, envspec.OverlayKindPixi, proposal.Spec.Overlays[0].Kind)
		assert.Equal(t, prefix, proposal.Spec.Overlays[0].MountPath)
		assert.Equal(t, []fsproposal.Entry{
			{Path: prefix + "/pixi.lock", Kind: fsproposal.ChangeKindCreate, Reason: fsproposal.ReasonDeclared, Declaration: "pixi overlay py"},
			{Path: prefix + "/pixi.toml", Kind: fsproposal.ChangeKindCreate, Reason: fsproposal.ReasonDeclared, Declaration: "pixi overlay py"},
		}, proposal.Entries)
		assert.Empty(t, proposal.EmptyPrefix)
		// pixi is not on PATH here, so its activation is a warning.
		require.Len(t, proposal.Warnings, 1)
		assert.Contains(t, proposal.Warnings[0], "pixi shell-hook")
	})

	t.Run("needs the baseline of the session", func(t *testing.T) { //nolint:paralleltest // parent test mutates process state
		_, err := runEnvPropose(t, t.TempDir(), "",
			"--baseline", filepath.Join(t.TempDir(), "baseline.gob"),
			"--base-image", "registry.example.com/runner:latest",
		)
		require.ErrorContains(t, err, "has no baseline")
	})

	t.Run("derives the activation of installed overlays of the current EnvSpec", func(t *testing.T) { //nolint:paralleltest // parent test mutates process state
		root := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(root, "opt", "rc", "envs", "node", "tools", "node", "22.0.0", "bin"), 0o755))

		current := `schemaVersion: envspec/v1
platform:
  arch: amd64
base:
  image: registry.example.com/runner:latest
overlays:
  - name: node
    kind: proto
    files:
      .prototools: |
        node = "22.0.0"
`

		proposal, err := runEnvPropose(t, root, current,
			"--baseline", newBaseline(t, t.TempDir(), ""),
			"--home", t.TempDir(),
			"--current", "-",
		)
		require.NoError(t, err)

		prefix := filepath.Join(root, "opt", "rc", "envs", "node")

		assert.Empty(t, proposal.Entries)
		assert.Empty(t, proposal.Warnings)
		assert.Equal(t, workspacesv1alpha1.EnvironmentActivation{
			Env: []workspacesv1alpha1.EnvironmentVariable{
				{
					Name:  "PROTO_HOME",
					Value: prefix,
				},
			},
			PathPrepend: []string{
				filepath.Join(prefix, "bin"),
				filepath.Join(prefix, "tools", "node", "22.0.0", "bin"),
			},
		}, proposal.Activation)
	})

	t.Run("warns about an overlay that is not installed", func(t *testing.T) { //nolint:paralleltest // parent test mutates process state
		current := `schemaVersion: envspec/v1
platform:
  arch: amd64
base:
  image: registry.example.com/runner:latest
overlays:
  - name: node
    kind: proto
    files:
      .prototools: |
        node = "22.0.0"
`
		proposal, err := runEnvPropose(t, t.TempDir(), current,
			"--baseline", newBaseline(t, t.TempDir(), ""),
			"--home", t.TempDir(),
			"--current", "-",
		)
		require.NoError(t, err)

		require.Len(t, proposal.Warnings, 1)
		assert.Contains(t, proposal.Warnings[0], "overlay node")
	})

	t.Run("requires a base image without a current EnvSpec", func(t *testing.T) { //nolint:paralleltest // parent test mutates process state
		_, err := runEnvPropose(t, t.TempDir(), "")
		require.ErrorContains(t, err, "--base-image")
	})

	t.Run("rejects an output format other than json", func(t *testing.T) { //nolint:paralleltest // parent test mutates process state
		_, err := runEnvPropose(t, t.TempDir(), "",
			"--base-image", "registry.example.com/runner:latest",
			"--output", "yaml",
		)
		require.ErrorContains(t, err, "unsupported output format")
	})
}

// ROOT CAUSE:
//
// relativeToRoot previously stripped root with strings.TrimPrefix, so a path
// in a sibling directory sharing the same string prefix (/mnt/env2/x under
// root /mnt/env) was corrupted into "2/x" instead of left outside the root.
//
// It now uses filepath.Rel + filepath.IsLocal for segment-aware containment.
func TestRelativeToRoot(t *testing.T) {
	t.Parallel()

	changes := []fsproposal.Change{
		{Path: "/mnt/env/home/agent/.bashrc"},
		{Path: "/mnt/env2/x"},
		{Path: "/mnt/env"},
		{Path: "/etc/hosts"},
	}

	got := relativeToRoot("/mnt/env", changes)
	assert.Equal(t, []fsproposal.Change{
		{Path: "/home/agent/.bashrc"},
		{Path: "/mnt/env2/x"},
		{Path: "/"},
		{Path: "/etc/hosts"},
	}, got)
}
