//go:build !windows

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

package sshserver

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
)

func TestSessionCommandShell(t *testing.T) {
	// ROOT CAUSE:
	//
	// handleSession ran every remote command with /bin/sh -c, while the
	// session's SHELL named bash. sshd runs remote commands with the user's
	// login shell, so clients pick their syntax from SHELL. Warp's ssh wrapper
	// sends a script with a process substitution that way, and dash rejected
	// it: `Syntax error: "(" unexpected`.
	//
	// Remote commands now run with SHELL.
	t.Run("runs bash syntax when SHELL is bash", func(t *testing.T) {
		requireBash(t)
		t.Setenv("SHELL", bashPath)

		assert.Equal(t, "from-substitution\n", runSessionCommand(t, "cat <(echo from-substitution)"))
	})

	t.Run("passes the command to a custom SHELL as one -c argument", func(t *testing.T) {
		shell := filepath.Join(t.TempDir(), "login-shell")
		require.NoError(t, os.WriteFile(shell, []byte("#!/bin/sh\nprintf '[%s]' \"$@\"\n"), 0o755)) //nolint:gosec // the test executes it
		t.Setenv("SHELL", shell)

		assert.Equal(t, "[-c][echo 'a  b' | cat]", runSessionCommand(t, "echo 'a  b' | cat"))
	})

	notExecutable := filepath.Join(t.TempDir(), "not-executable")
	require.NoError(t, os.WriteFile(notExecutable, nil, 0o600))

	for name, shell := range map[string]string{
		"SHELL is empty":          "",
		"SHELL is missing":        filepath.Join(t.TempDir(), "missing"),
		"SHELL is not executable": notExecutable,
		"SHELL is a directory":    t.TempDir(),
		"SHELL is not absolute":   "bash",
	} {
		t.Run("uses the interactive session's shell when "+name, func(t *testing.T) {
			requireBash(t)
			t.Setenv("SHELL", shell)

			assert.Equal(t, "from-substitution\n", runSessionCommand(t, "cat <(echo from-substitution)"))
		})
	}
}

func requireBash(t *testing.T) {
	t.Helper()

	_, err := os.Stat(bashPath)
	if err != nil {
		t.Skip("needs " + bashPath)
	}
}

// runSessionCommand runs command in a new SSH session and returns its stdout.
func runSessionCommand(t *testing.T, command string) string {
	t.Helper()

	tmp := t.TempDir()
	supervisor := rcsupervisor.New(filepath.Join(tmp, "state"), 2*time.Second, rcsupervisor.WithRoots(tmp, tmp, filepath.Join(tmp, "run")))
	t.Cleanup(supervisor.Shutdown)

	srv := NewServer(supervisor, tmp, tmp)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)

	go func() {
		errCh <- srv.ServeListener(ctx, ln, Config{
			Insecure:         true,
			HomeDir:          tmp,
			WorkspaceDir:     tmp,
			HandshakeTimeout: 2 * time.Second,
		})
	}()

	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-errCh)
	})

	client, err := ssh.Dial("tcp", ln.Addr().String(), &ssh.ClientConfig{
		User:            "agent",
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // test
		Timeout:         2 * time.Second,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })

	session, err := client.NewSession()
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })

	var stderr bytes.Buffer

	session.Stderr = &stderr

	stdout, err := session.Output(command)
	require.NoError(t, err, "stderr: %s", &stderr)

	return string(stdout)
}
