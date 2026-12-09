//go:build !windows

package osprocess

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"

	"github.com/creack/pty"
)

type processTree struct{ pid int }

func invalidExecutable(err error) bool { return errors.Is(err, syscall.ENOEXEC) }

type unixTerminal struct {
	*os.File

	mu     sync.Mutex
	closed bool
}

func (terminal *unixTerminal) Resize(columns, rows int) error {
	terminal.mu.Lock()
	defer terminal.mu.Unlock()

	if terminal.closed {
		return os.ErrClosed
	}

	wrapErr := pty.Setsize(terminal.File, &pty.Winsize{Rows: uint16(rows), Cols: uint16(columns)})
	if wrapErr != nil {
		return fmt.Errorf("setsize: %w", wrapErr)
	}

	return nil
}

func (terminal *unixTerminal) Close() error {
	terminal.mu.Lock()
	defer terminal.mu.Unlock()

	if terminal.closed {
		return nil
	}

	terminal.closed = true

	wrapErr := terminal.File.Close()
	if wrapErr != nil {
		return fmt.Errorf("close: %w", wrapErr)
	}

	return nil
}

func prepareChild(command *exec.Cmd, tty bool) {
	if !tty {
		command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
}

func startTerminal(command *exec.Cmd) (terminal, error) {
	file, err := pty.StartWithSize(command, &pty.Winsize{Rows: 24, Cols: 80})
	if err != nil {
		return nil, fmt.Errorf("start with size: %w", err)
	}

	return &unixTerminal{File: file}, nil
}

func claimChild(command *exec.Cmd) (*processTree, error) {
	return &processTree{pid: command.Process.Pid}, nil
}

func (tree *processTree) stop(force bool) error {
	signal := syscall.SIGTERM
	if force {
		signal = syscall.SIGKILL
	}

	err := syscall.Kill(-tree.pid, signal)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("kill: %w", err)
	}

	return nil
}

func (*processTree) close() {}

func waitCommand(command *exec.Cmd, _ terminal) error {
	err := command.Wait()
	if err != nil {
		return fmt.Errorf("wait: %w", err)
	}

	return nil
}

func finishTerminal(processTerminal terminal, outputDone <-chan struct{}) {
	if outputDone != nil {
		<-outputDone
	}

	_ = processTerminal.Close()
}
