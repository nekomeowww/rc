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

package rckube

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	processruntime "github.com/nekomeowww/rc/internal/execution"
)

func TestMaterializeRuntimeEnv(t *testing.T) {
	t.Parallel()

	runtimeRoot := t.TempDir()
	homeDir := filepath.Join(t.TempDir(), "home-agent")
	hookScript := filepath.Join(t.TempDir(), "setup-hook.sh")
	require.NoError(t, os.WriteFile(hookScript, []byte("export HOOK_SOURCED=yes\n"), 0o644))

	merged, err := MaterializeRuntimeEnv(
		runtimeRoot,
		homeDir,
		[]string{"HOME=/", "PATH=/usr/bin:/bin"},
		RuntimeActivation{
			Env: map[string]string{
				"SETUP_LAYER": "cuda-setup",
				"APP_MODE":    "from-setup",
			},
			PathPrepend: []string{"/opt/rc/setups/cuda/bin"},
			ShellHooks:  []string{hookScript},
		},
		RuntimeActivation{
			Env: map[string]string{
				"APP_MODE":  "from-workspace",
				"MULTILINE": "line1\nline2",
			},
		},
	)
	require.NoError(t, err)

	t.Run("fills the non-root defaults", func(t *testing.T) {
		t.Parallel()

		// Baseline non-root defaults must be populated (including overriding HOME="/").
		assert.Equal(t, defaultRuntimeUser, merged["USER"])
		assert.Equal(t, defaultRuntimeUser, merged["LOGNAME"])
		assert.Equal(t, homeDir, merged["HOME"])
		assert.NotEmpty(t, merged["XDG_CACHE_HOME"])
		assert.NotEmpty(t, merged["PYTHONPYCACHEPREFIX"])
		assert.NotEmpty(t, merged["TRITON_CACHE_DIR"])
		assert.NotEmpty(t, merged["TORCHINDUCTOR_CACHE_DIR"])
		assert.NotEmpty(t, merged["PIXI_CACHE_DIR"])
	})

	t.Run("lets the Workspace env override setup activation", func(t *testing.T) {
		t.Parallel()

		// Activation precedence: Workspace.Spec.Env overrides setup activation.
		assert.Equal(t, "cuda-setup", merged["SETUP_LAYER"])
		assert.Equal(t, "from-workspace", merged["APP_MODE"])
		assert.Equal(t, "line1\nline2", merged["MULTILINE"])
		assert.True(t, strings.HasPrefix(merged["PATH"], "/opt/rc/setups/cuda/bin"+string(os.PathListSeparator)))
	})

	t.Run("writes only the shell hooks file", func(t *testing.T) {
		t.Parallel()

		entries, err := os.ReadDir(RuntimeEnvDir(runtimeRoot))
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, ShellHooksFileName, entries[0].Name())
	})

	t.Run("keeps the shell hooks file private", func(t *testing.T) {
		t.Parallel()

		if runtime.GOOS == runtimeOSWindows {
			t.Skip("POSIX file modes")
		}
		// The hooks export Workspace env values, which can come from Secrets.
		info, err := os.Stat(ShellHooksPath(runtimeRoot))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	})

	t.Run("writes hooks that POSIX sh can source", func(t *testing.T) {
		if runtime.GOOS == runtimeOSWindows {
			t.Skip("uses POSIX /bin/sh")
		}
		t.Parallel()

		// 10-hooks.sh must execute cleanly in POSIX /bin/sh and source hookScript.
		hooksPath := ShellHooksPath(runtimeRoot)
		cmd := exec.Command("/bin/sh", "-c", `. "$1" && printf '%s|%s|%s|%s|%s' "$USER" "$APP_MODE" "$SETUP_LAYER" "$HOOK_SOURCED" "$PATH"`, "_", hooksPath)
		cmd.Env = []string{"PATH=/usr/bin:/bin"}
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		parts := strings.Split(string(out), "|")
		require.Len(t, parts, 5)
		assert.Equal(t, defaultRuntimeUser, parts[0])
		assert.Equal(t, "from-workspace", parts[1])
		assert.Equal(t, "cuda-setup", parts[2])
		assert.Equal(t, "yes", parts[3])
		assert.True(t, strings.HasPrefix(parts[4], "/opt/rc/setups/cuda/bin:"))
	})
}

func TestSupervisorRuntimeEnv(t *testing.T) {
	if runtime.GOOS == runtimeOSWindows {
		t.Skip("uses POSIX /bin/sh")
	}

	manifest := WorkspaceEnvManifest{
		Env: map[string]string{
			"WORKSPACE_LITERAL": "hello-literal",
		},
		EnvFrom: map[string]string{
			"WORKSPACE_SECRET": WorkspaceEnvPrefix + "0",
		},
	}
	encoded, err := EncodeWorkspaceEnvManifest(manifest)
	require.NoError(t, err)

	t.Setenv(WorkspaceEnvManifestVar, encoded)
	t.Setenv(WorkspaceEnvPrefix+"0", "resolved-secret-value")

	stateDir := t.TempDir()
	homeDir := t.TempDir()
	workspaceDir := t.TempDir()
	runtimeRoot := t.TempDir()

	supervisor := NewSupervisor(
		stateDir,
		2*time.Second,
		WithRoots(homeDir, workspaceDir, runtimeRoot),
		WithRuntimeActivation(RuntimeActivation{
			Env: map[string]string{
				"SETUP_VAR": "from-setup",
			},
		}),
	)
	defer supervisor.Shutdown()

	ctx := context.Background()

	t.Run("removes transport variables from the supervisor process", func(t *testing.T) {
		// Internal transport variables must be removed from the supervisor process.
		_, manifestPresent := os.LookupEnv(WorkspaceEnvManifestVar)
		assert.False(t, manifestPresent)
		_, secretPresent := os.LookupEnv(WorkspaceEnvPrefix + "0")
		assert.False(t, secretPresent)
	})

	t.Run("materializes the shell hooks file", func(t *testing.T) {
		// 10-hooks.sh must be materialized under runtimeRoot/env.
		_, err := os.Stat(ShellHooksPath(runtimeRoot))
		require.NoError(t, err)
	})

	t.Run("passes the env to WorkspaceExec processes", func(t *testing.T) {
		// 1. WorkspaceExec path (supervisor.Start)
		_, err := supervisor.Start(ctx, processruntime.StartRequest{
			ID:      "exec-env-check",
			UID:     "exec-env-check",
			Command: []string{"/bin/sh", "-c", `printf '%s|%s|%s|%s|%s' "$WORKSPACE_LITERAL" "$WORKSPACE_SECRET" "$SETUP_VAR" "$TRITON_CACHE_DIR" "${RC_WORKSPACE_ENV_0:-unset}"`},
		})
		require.NoError(t, err)

		proc, err := supervisor.process("exec-env-check")
		require.NoError(t, err)
		<-proc.exit
		var execLogs bytes.Buffer
		require.NoError(t, supervisor.Logs("exec-env-check", &execLogs))
		execParts := strings.Split(strings.TrimSpace(execLogs.String()), "|")
		require.Len(t, execParts, 5)
		assert.Equal(t, "hello-literal", execParts[0])
		assert.Equal(t, "resolved-secret-value", execParts[1])
		assert.Equal(t, "from-setup", execParts[2])
		assert.NotEmpty(t, execParts[3])
		assert.Equal(t, "unset", execParts[4], "internal transport variable must not leak to child processes")
	})

	t.Run("passes the env to Data Plane processes", func(t *testing.T) {
		// 2. Data Plane path (execd / envd / SSH all launch via StartDataPlaneProcess)
		_, sub, err := supervisor.StartDataPlaneProcess(ctx, DataPlaneProcessConfig{
			Cmd:  "/bin/sh",
			Args: []string{"-c", `printf '%s|%s|%s|%s|%s' "$WORKSPACE_LITERAL" "$WORKSPACE_SECRET" "$SETUP_VAR" "$PIXI_CACHE_DIR" "$PER_CMD"`},
			Envs: map[string]string{"PER_CMD": "override-ok"},
			Cwd:  workspaceDir,
		})
		require.NoError(t, err)
		defer sub.Close()

		var dpOut bytes.Buffer
		for {
			select {
			case chunk, ok := <-sub.Chunks():
				if !ok {
					goto done
				}
				dpOut.Write(chunk.Data)
			case <-sub.Exit():
				for {
					select {
					case chunk, ok := <-sub.Chunks():
						if !ok {
							goto done
						}
						dpOut.Write(chunk.Data)
					default:
						goto done
					}
				}
			}
		}
	done:
		dpParts := strings.Split(strings.TrimSpace(dpOut.String()), "|")
		require.Len(t, dpParts, 5)
		assert.Equal(t, "hello-literal", dpParts[0])
		assert.Equal(t, "resolved-secret-value", dpParts[1])
		assert.Equal(t, "from-setup", dpParts[2])
		assert.NotEmpty(t, dpParts[3])
		assert.Equal(t, "override-ok", dpParts[4])
	})
}

func TestLoginShellProfileActivation(t *testing.T) {
	t.Parallel()

	profile := filepath.Join(t.TempDir(), "zz-rc-env.sh")
	require.NoError(t, os.WriteFile(profile, []byte("true\n"), 0o644))

	t.Run("points interactive sh at the profile", func(t *testing.T) {
		t.Parallel()

		// sh and dash read ENV, not /etc/profile.d, in non-login interactive
		// shells such as the rc terminal.
		activation, ok := loginShellProfileActivation([]string{"PATH=/usr/bin"}, profile)
		require.True(t, ok)
		assert.Equal(t, map[string]string{"ENV": profile}, activation.Env)
	})

	t.Run("keeps an ENV the image sets", func(t *testing.T) {
		t.Parallel()

		_, ok := loginShellProfileActivation([]string{"ENV=/etc/shrc"}, profile)
		assert.False(t, ok)
	})

	t.Run("does nothing without the mounted profile", func(t *testing.T) {
		t.Parallel()

		_, ok := loginShellProfileActivation(nil, filepath.Join(t.TempDir(), "missing.sh"))
		assert.False(t, ok)
	})
}
