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
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	charmssh "charm.land/ssh"

	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
)

// bashPath is the shell of interactive sessions, when the image has it.
const bashPath = "/bin/bash"

func (s *Server) handleSession(sess charmssh.Session) {
	if s.supervisor == nil {
		_ = sess.Exit(1)
		return
	}

	s.supervisor.Touch(time.Now())

	var (
		cmd  string
		args []string
	)

	if rawCmd := strings.TrimSpace(sess.RawCommand()); rawCmd != "" {
		cmd, args = s.remoteCommand(rawCmd)
	} else {
		cmd, args = s.defaultShellCommand()
	}

	envs := parseSessionEnv(sess.Environ())
	ptyReq, hasPTY := sess.Context().Value(ctxKeyPTYReq).(charmssh.Pty)
	winCh, _ := sess.Context().Value(ctxKeyWinCh).(<-chan charmssh.Window)

	var (
		ptyCols uint16 = 80
		ptyRows uint16 = 24
	)

	if hasPTY {
		if ptyReq.Window.Width > 0 {
			ptyCols = uint16(min(ptyReq.Window.Width, 65535))
		}

		if ptyReq.Window.Height > 0 {
			ptyRows = uint16(min(ptyReq.Window.Height, 65535))
		}

		if ptyReq.Term != "" {
			envs[envTerm] = ptyReq.Term
		} else if envs[envTerm] == "" {
			envs[envTerm] = "xterm-256color"
		}
	}

	sessCtx, sessCancel := context.WithCancel(sess.Context())
	defer sessCancel()

	info, sub, err := s.supervisor.StartDataPlaneProcess(sessCtx, rcsupervisor.DataPlaneProcessConfig{
		Cmd:   cmd,
		Args:  args,
		Envs:  envs,
		Cwd:   s.env.WorkspaceDir,
		PTY:   hasPTY,
		Cols:  ptyCols,
		Rows:  ptyRows,
		Stdin: true,
	})
	if err != nil {
		_, _ = fmt.Fprintf(sess.Stderr(), "start process: %v\n", err)
		_ = sess.Exit(127)

		return
	}
	defer sub.Close()

	sigCh := make(chan charmssh.Signal, 4)

	sess.Signals(sigCh)

	defer sess.Signals(nil)

	go s.watchSessionControl(sessCtx, info.PID, winCh, sigCh, hasPTY)
	go s.copySessionInput(sess, info.PID, hasPTY)

	for _, chunk := range sub.Replay() {
		writeErr := writeSessionChunk(sess, chunk, hasPTY)
		if writeErr != nil {
			_, _ = s.supervisor.Stop(info.ID)
			return
		}
	}

	for {
		select {
		case <-sessCtx.Done():
			_, _ = s.supervisor.Stop(info.ID)
			return
		case chunk, ok := <-sub.Chunks():
			if !ok {
				_ = sess.Exit(normalizeExitCode(sub.Outcome().ExitCode))
				return
			}

			writeErr := writeSessionChunk(sess, chunk, hasPTY)
			if writeErr != nil {
				_, _ = s.supervisor.Stop(info.ID)
				return
			}
		case <-sub.Exit():
			drainSessionChunks(sess, sub.Chunks(), hasPTY)
			s.supervisor.Touch(time.Now())

			_ = sess.Exit(normalizeExitCode(sub.Outcome().ExitCode))

			return
		}
	}
}

func (s *Server) watchSessionControl(
	ctx context.Context,
	pid uint32,
	winCh <-chan charmssh.Window,
	sigCh <-chan charmssh.Signal,
	hasPTY bool,
) {
	for {
		select {
		case <-ctx.Done():
			return
		case win, ok := <-winCh:
			if !ok {
				winCh = nil
				continue
			}

			if hasPTY && win.Width > 0 && win.Height > 0 {
				cols := uint16(min(win.Width, 65535))
				rows := uint16(min(win.Height, 65535))
				_ = s.supervisor.ResizeDataPlanePTY(pid, "", cols, rows)
			}
		case sig, ok := <-sigCh:
			if !ok {
				sigCh = nil
				continue
			}

			if force, valid := mapSSHSignal(string(sig)); valid {
				_ = s.supervisor.SendDataPlaneSignal(pid, "", force)
			}
		}
	}
}

func (s *Server) copySessionInput(sess charmssh.Session, pid uint32, hasPTY bool) {
	buf := make([]byte, 32*1024)

	for {
		n, readErr := sess.Read(buf)
		if n > 0 {
			s.supervisor.Touch(time.Now())

			writeErr := s.supervisor.SendDataPlaneInput(pid, "", buf[:n])
			if writeErr != nil {
				return
			}
		}

		if readErr != nil {
			if !hasPTY {
				_ = s.supervisor.CloseDataPlaneStdin(pid, "")
			}

			return
		}
	}
}

func writeSessionChunk(sess charmssh.Session, chunk *rcsupervisor.DataPlaneChunk, hasPTY bool) error {
	if chunk == nil || len(chunk.Data) == 0 {
		return nil
	}

	if chunk.Kind == rcsupervisor.DataPlaneStreamStderr && !hasPTY {
		_, err := sess.Stderr().Write(chunk.Data)
		if err != nil {
			return fmt.Errorf("write: %w", err)
		}

		return nil
	}

	_, err := sess.Write(chunk.Data)
	if err != nil {
		return fmt.Errorf("write: %w", err)
	}

	return nil
}

func drainSessionChunks(sess charmssh.Session, chunks <-chan *rcsupervisor.DataPlaneChunk, hasPTY bool) {
	for {
		select {
		case chunk, ok := <-chunks:
			if !ok {
				return
			}

			err := writeSessionChunk(sess, chunk, hasPTY)
			if err != nil {
				return
			}
		default:
			return
		}
	}
}

func parseSessionEnv(entries []string) map[string]string {
	envs := make(map[string]string, len(entries))

	for _, entry := range entries {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || !isValidEnvVar(name, value) {
			continue
		}

		envs[name] = value
	}

	return envs
}

func isValidEnvVar(name, value string) bool {
	return name != "" && !strings.ContainsAny(name, "=\x00") && !strings.ContainsRune(value, '\x00')
}

// remoteCommand returns the shell invocation that runs a client's command.
// Like sshd, it uses the login shell: the SHELL of the rc-kube environment,
// which sessions inherit and clients choose their syntax from. Without a usable
// SHELL, it uses the shell of interactive sessions.
func (s *Server) remoteCommand(command string) (string, []string) {
	if runtime.GOOS == osWindows {
		return s.env.ExecShellCommand(command)
	}

	shell := os.Getenv("SHELL")
	if filepath.IsAbs(shell) {
		_, err := exec.LookPath(shell)
		if err == nil {
			return shell, []string{"-c", command}
		}
	}

	shell, _ = s.defaultShellCommand()

	return shell, []string{"-c", command}
}

func (s *Server) defaultShellCommand() (string, []string) {
	if runtime.GOOS == osWindows {
		return s.env.DefaultShell(), nil
	}

	_, err := os.Stat(bashPath)
	if err == nil {
		return bashPath, []string{"-l"}
	}

	return s.env.DefaultShell(), nil
}

func mapSSHSignal(name string) (bool, bool) {
	switch name {
	case "KILL":
		return true, true
	case "TERM", "INT", "HUP", "QUIT":
		return false, true
	default:
		return false, false
	}
}

func normalizeExitCode(code int32) int {
	if code < 0 {
		return 255
	}

	return int(code)
}
