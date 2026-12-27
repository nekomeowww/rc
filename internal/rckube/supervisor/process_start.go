package supervisor

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/rckube/osprocess"
	rcshell "github.com/nekomeowww/rc/internal/rckube/shell"
)

// processStart owns resources until either a running process or a recorded
// failure is committed. Its methods run synchronously under supervisor.mu.
type processStart struct {
	supervisor *Supervisor
	process    *supervisedProcess
	ownerPath  string
}

func (attempt *processStart) runLocked(ctx context.Context, request processwire.StartRequest) (processwire.State, error) {
	command, err := attempt.prepare(ctx, request)
	if err != nil {
		return attempt.failLocked(err, 125)
	}

	return attempt.launchLocked(ctx, request, command)
}

func (attempt *processStart) launchLocked(ctx context.Context, request processwire.StartRequest, command *exec.Cmd) (processwire.State, error) {
	err := ctx.Err()
	if err != nil {
		return attempt.failLocked(err, 125)
	}
	// The start context governs preparation, not the lifetime of a launched
	// child. Attach disconnects must not kill a supervisor-owned process.
	process := attempt.process

	startOptions := osprocess.Options{
		TTY:    request.TTY,
		Output: processOutput{process: process, kind: DataPlaneStreamStdout},
	}

	if request.TTY {
		startOptions.Output = processOutput{process: process, kind: DataPlaneStreamPTY}
	} else if process.isDataPlane {
		startOptions.Stderr = processOutput{process: process, kind: DataPlaneStreamStderr}
	}

	_ = attempt.supervisor.ensureHistoryOpen()

	native, err := osprocess.Start(command, startOptions)
	if err != nil {
		exitCode := int32(125)
		if code, known := commandStartFailureExitCode(err); known {
			exitCode = code
		}

		return attempt.failLocked(fmt.Errorf("start native process: %w", err), exitCode)
	}

	process.native = native

	process.input = native.Input()

	if !request.TTY && !request.Stdin {
		// Like a process started without -i, read end of file at once rather
		// than wait forever on input that no client will send.
		_ = process.closeInputLocked()
	}

	if native.Terminal() {
		process.terminal = native
	}

	process.mu.Lock()
	process.state.Phase = phaseRunning
	process.state.PID = native.PID()
	startedAt := time.Now().UTC()
	process.startedAt = &startedAt
	_ = process.recordLocked()
	started := cloneState(process.state)
	process.mu.Unlock()

	attempt.supervisor.processes[request.ID] = process

	go process.wait()

	return started, nil
}

func (attempt *processStart) failLocked(cause error, exitCode int32) (processwire.State, error) {
	if attempt.process.transcript == nil || errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded) {
		return processwire.State{}, errors.Join(cause, attempt.rollbackLocked())
	}

	state, err := attempt.supervisor.recordCommandStartFailureLocked(attempt.process, cause, exitCode)
	if err != nil {
		return processwire.State{}, errors.Join(cause, err, attempt.rollbackLocked())
	}
	// A recorded failure owns its identity just like a running command.
	return state, attempt.releaseResourcesLocked()
}

func (attempt *processStart) rollbackLocked() error {
	cleanupErr := attempt.releaseResourcesLocked()
	return errors.Join(cleanupErr, os.Remove(attempt.ownerPath))
}

func (attempt *processStart) releaseResourcesLocked() error {
	process := attempt.process
	attempt.supervisor.releaseCredentialAliasesLocked(process.processID, process.credentialLinks, process.agentCredentialLink)

	var closeErr error
	if process.transcript != nil {
		closeErr = process.transcript.Close()
		process.transcript = nil
	}

	if process.dataPlaneLogFile != nil {
		closeErr = errors.Join(closeErr, process.dataPlaneLogFile.Close())
		process.dataPlaneLogFile = nil
	}

	return errors.Join(closeErr, os.RemoveAll(process.runtimeDir))
}

type processCredentials struct {
	root           string
	sshConfigLinks []string
	agentHome      string
}

// prepare checks cancellation between dependent filesystem operations. Cleanup
// deliberately runs without the cancelled context so temporary credentials are
// still released before the caller receives an outcome.
func (attempt *processStart) prepare(ctx context.Context, request processwire.StartRequest) (*exec.Cmd, error) {
	err := attempt.openTranscript(ctx, request)
	if err != nil {
		return nil, err
	}

	credentials, err := attempt.prepareCredentials(ctx, request)
	if err != nil {
		return nil, err
	}

	return attempt.prepareCommand(ctx, request, credentials)
}

func (attempt *processStart) openTranscript(ctx context.Context, request processwire.StartRequest) error {
	supervisor, process := attempt.supervisor, attempt.process

	err := ctx.Err()
	if err != nil {
		return fmt.Errorf("open transcript: %w", err)
	}

	runtimeDirectory := filepath.Join(supervisor.runtimeRoot, "processes", request.ID)

	process.runtimeDir = runtimeDirectory

	err = os.MkdirAll(runtimeDirectory, 0o700)
	if err != nil {
		return fmt.Errorf("create temporary process runtime directory: %w", err)
	}

	transcriptPath := filepath.Join(filepath.Dir(attempt.ownerPath), "transcript.log")

	err = os.MkdirAll(filepath.Dir(transcriptPath), 0o700)
	if err != nil {
		return fmt.Errorf("create transcript directory: %w", err)
	}

	transcript, err := os.OpenFile(transcriptPath, os.O_CREATE|os.O_APPEND|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("open process transcript: %w", err)
	}

	process.transcript, process.transcriptPath = transcript, transcriptPath

	if process.isDataPlane {
		dataPlaneLogPath := filepath.Join(filepath.Dir(attempt.ownerPath), dataPlaneLogFileName)

		dataPlaneLogFile, err := os.OpenFile(dataPlaneLogPath, os.O_CREATE|os.O_APPEND|os.O_RDWR, 0o600)
		if err != nil {
			return fmt.Errorf("open data plane log: %w", err)
		}

		process.dataPlaneLogFile, process.dataPlaneLogPath = dataPlaneLogFile, dataPlaneLogPath
	}

	err = ctx.Err()
	if err != nil {
		return fmt.Errorf("open transcript: %w", err)
	}

	return nil
}

func (attempt *processStart) prepareCredentials(ctx context.Context, request processwire.StartRequest) (processCredentials, error) {
	supervisor, process := attempt.supervisor, attempt.process
	runtimeDirectory := process.runtimeDir

	err := ctx.Err()
	if err != nil {
		return processCredentials{}, fmt.Errorf("prepare process credentials: %w", err)
	}

	err = writeCredentialFiles(runtimeDirectory, request.CredentialFiles)
	if err != nil {
		return processCredentials{}, err
	}

	credentialsRoot := ""
	if request.ExposeCredentials || len(request.SSHConfigFragments) > 0 {
		credentialsRoot = filepath.Join(supervisor.runtimeRoot, "credentials")
	}

	err = ctx.Err()
	if err != nil {
		return processCredentials{}, fmt.Errorf("prepare process credentials: %w", err)
	}

	links, err := supervisor.prepareCredentialAliases(request.ID, runtimeDirectory, credentialsRoot, request.CredentialFiles)
	if err != nil {
		return processCredentials{}, err
	}

	process.credentialLinks = append(process.credentialLinks, links...)

	err = ctx.Err()
	if err != nil {
		return processCredentials{}, fmt.Errorf("prepare process credentials: %w", err)
	}

	links, err = supervisor.prepareCredentialMounts(request.ID, runtimeDirectory, request.CredentialMounts)
	if err != nil {
		return processCredentials{}, err
	}

	process.credentialLinks = append(process.credentialLinks, links...)

	sshConfigPath := ""
	if len(request.SSHConfigFragments) > 0 && supervisor.homeDir != "" {
		sshConfigPath = filepath.Join(supervisor.homeDir, ".ssh", "config")
	}

	err = ctx.Err()
	if err != nil {
		return processCredentials{}, fmt.Errorf("prepare process credentials: %w", err)
	}

	sshConfigLinks, err := supervisor.prepareSSHConfig(request.ID, runtimeDirectory, credentialsRoot, sshConfigPath, request.SSHConfigFragments)
	if err != nil {
		return processCredentials{}, err
	}

	process.credentialLinks = append(process.credentialLinks, sshConfigLinks...)
	agentHome := ""

	if request.Agent != nil && request.Agent.Type != "" && supervisor.homeDir != "" {
		credential := request.Agent.Credential
		if credential == "" {
			credential = "default"
		}

		agentHome = filepath.Join(supervisor.homeDir, ".rc", "agents", request.Agent.Type, credential)
	}

	err = ctx.Err()
	if err != nil {
		return processCredentials{}, fmt.Errorf("prepare process credentials: %w", err)
	}

	agentLink, err := supervisor.prepareAgentHome(request.ID, runtimeDirectory, agentHome, request.CredentialFiles)
	if err != nil {
		return processCredentials{}, err
	}

	process.agentCredentialLink = agentLink

	return processCredentials{root: credentialsRoot, sshConfigLinks: sshConfigLinks, agentHome: agentHome}, nil
}

func (attempt *processStart) prepareCommand(ctx context.Context, request processwire.StartRequest, credentials processCredentials) (*exec.Cmd, error) {
	err := ctx.Err()
	if err != nil {
		return nil, fmt.Errorf("prepare process command: %w", err)
	}

	supervisor, process := attempt.supervisor, attempt.process
	runtimeDirectory, credentialsRoot := process.runtimeDir, credentials.root
	sshConfigLinks, agentHome := credentials.sshConfigLinks, credentials.agentHome
	argv, requestEnvironment := request.Command, request.Environment
	// An interactive shell activates the environments from rc-kube's
	// scripts, so it needs no rc file in the image.
	if request.TTY && supervisor.shellActivation != "" {
		argv, requestEnvironment = rcshell.ActivateShell(supervisor.shellActivation, argv, requestEnvironment)
	}

	command := exec.CommandContext(context.Background(), argv[0], argv[1:]...)
	command.WaitDelay = supervisor.stopGrace

	command.Dir = request.WorkingDirectory

	if command.Dir == "" {
		switch request.DefaultDirectory {
		case processwire.DefaultDirectoryHome:
			command.Dir = supervisor.homeDir
		case processwire.DefaultDirectoryWorkspace:
			command.Dir = supervisor.workspaceDir
		}
	}

	processEnvironment := maps.Clone(requestEnvironment)
	if processEnvironment == nil {
		processEnvironment = make(map[string]string)
	}

	if runtime.GOOS == runtimeOSWindows {
		err := configureWindowsGitSSH(processEnvironment, runtimeDirectory, sshConfigLinks)
		if err != nil {
			return nil, err
		}
	}

	if agentHome != "" {
		if _, exists := processEnvironment["RC_AGENT_HOME"]; !exists {
			processEnvironment["RC_AGENT_HOME"] = agentHome
		}

		if request.Agent != nil && request.Agent.Type == "codex" {
			if _, exists := processEnvironment["CODEX_HOME"]; !exists {
				processEnvironment["CODEX_HOME"] = agentHome
			}
		}
	}

	if request.ExposeCredentials {
		if _, exists := processEnvironment["RC_CREDENTIALS_DIR"]; !exists {
			processEnvironment["RC_CREDENTIALS_DIR"] = credentialsRoot
		}
	}

	if request.TTY {
		if _, configured := processEnvironment["TERM"]; !configured {
			processEnvironment["TERM"] = "xterm-256color"
		}
	}

	commandEnvironment, err := mergedEnvironment(processEnvironment)
	if err != nil {
		return nil, err
	}

	command.Env = commandEnvironment

	transcriptInfo, err := process.transcript.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat process transcript: %w", err)
	}

	process.transcriptLen = transcriptInfo.Size()

	return command, nil
}
