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

package supervisor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"go.etcd.io/bbolt"

	"github.com/nekomeowww/rc/internal/common/credentials"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	rckubecreds "github.com/nekomeowww/rc/internal/rckube/credentials"
	"github.com/nekomeowww/rc/internal/rckube/osprocess"
	"golang.org/x/exp/collection/set"
)

// ErrProcessConflict reports an attempt to reuse one rc ID for another UID.
var ErrProcessConflict = errors.New("process ID belongs to another UID")

// ErrSupervisorClosed reports an attempt to start a process after Shutdown began.
var ErrSupervisorClosed = errors.New("supervisor is shutting down")

// ErrSlowClient reports an attach client that could not keep up with output.
var ErrSlowClient = errors.New("attach client was disconnected because it could not keep up with process output")

const (
	runtimeOSWindows = "windows"
	phaseStarting    = "Starting"
	phaseRunning     = "Running"
	phaseExited      = "Exited"
	phaseStopped     = "Stopped"
)

type terminalSize struct{ Rows, Cols uint16 }

// attachClient receives process output. done closes when the client leaves or
// is dropped, so senders never write to a closed channel.
//
// NOTICE: Control-plane attach intentionally retains custom fan-out rather than
// pkg/syncx.Broadcaster. Lossless clients require blocking backpressure outside
// process.mu, and lossy clients are evicted with ErrSlowClient when their buffer
// fills instead of silently dropping chunks.
type attachClient struct {
	data     chan []byte
	done     chan struct{}
	lossless bool
	// closeInputOnEOF closes the process input once this client's input ends.
	closeInputOnEOF bool
}

// removeClientLocked forgets a client once. The caller holds process.mu.
func (process *supervisedProcess) removeClientLocked(id string, client *attachClient) {
	if process.clients[id] != client {
		return
	}

	delete(process.clients, id)
	delete(process.clientSizes, id)

	if process.foregroundClient == id {
		process.foregroundClient = ""
	}

	close(client.done)

	process.state.AttachedClients = int32(len(process.clients))
}

type terminalController interface {
	Resize(columns, rows int) error
}

type supervisedProcess struct {
	mu                  sync.Mutex
	inputMu             sync.Mutex
	state               processwire.State
	native              *osprocess.Process
	input               io.WriteCloser
	terminal            terminalController
	transcript          *os.File
	transcriptPath      string
	exit                chan struct{}
	inputClosed         bool
	stopRequested       bool
	clients             map[string]*attachClient
	clientSizes         map[string]terminalSize
	nextClient          uint64
	foregroundClient    string
	transcriptMax       int64
	transcriptLen       int64
	truncated           bool
	runtimeDir          string
	credentialLinks     []string
	agentCredentialLink string
	supervisor          *Supervisor
	processID           string
	// Recorded in history.db; never environment or credential data.
	command          []string
	workingDirectory string
	tty              bool
	startedAt        *time.Time
	completedAt      *time.Time

	// Data Plane (envd) metadata, disk-backed typed replay log, and lossless subscribers.
	isDataPlane      bool
	dataPlaneTag     string
	dataPlaneConfig  *DataPlaneProcessConfig
	dataPlaneSubs    set.Set[*dataPlaneSubscriber]
	dataPlaneLogFile *os.File
	dataPlaneLogPath string
	dataPlaneLogLen  int64
}

// Supervisor owns child processes independently of attach connections.
type Supervisor struct {
	// lastActivity is the Unix nanosecond time of the last reported or
	// started work. It lives only in memory: a new runtime is fresh activity
	// to the controller anyway.
	lastActivity atomic.Int64
	// activeActivities counts in-flight operations (streaming HTTP/RPC calls,
	// SFTP sessions, SSH port forwards) that should keep the runtime active
	// even when no Data Plane child process is running.
	activeActivities atomic.Int64

	mu           sync.RWMutex
	shuttingDown bool
	stateDir     string
	homeDir      string
	workspaceDir string
	runtimeRoot  string
	stopGrace    time.Duration
	processes    map[string]*supervisedProcess
	maxLog       int64
	aliases      map[string]*credentialAlias
	logger       *slog.Logger

	historyMu sync.RWMutex
	historyDB *bbolt.DB
	// services are started by Serve and kept running until it returns.
	services        []processwire.Service
	serviceLog      io.Writer
	serviceBackoff  serviceBackoff
	serviceStatusMu sync.RWMutex
	serviceStatuses map[string]*ServiceStatus

	oomMu           sync.RWMutex
	oomTotalKills   uint64
	oomKills        []OOMKill
	oomPollInterval time.Duration
	oomReader       oomReader

	dataPlaneSeq atomic.Uint64

	// shellActivation is the activation directory whose scripts the
	// interactive shells it starts read, see ActivateShell.
	shellActivation string
}

// Option changes a supervisor resource bound.
type Option func(*Supervisor)

// WithMaxTranscriptBytes bounds each durable transcript. Zero disables the
// bound; live attached clients still receive output after truncation.
func WithMaxTranscriptBytes(limit int64) Option {
	return func(supervisor *Supervisor) { supervisor.maxLog = limit }
}

// WithShellActivation makes the interactive shells the supervisor starts
// activate the environments from the scripts in directory, see rcshell.ActivateShell.
func WithShellActivation(directory string) Option {
	return func(supervisor *Supervisor) { supervisor.shellActivation = directory }
}

// WithRoots sets the native directories used to derive process-owned paths.
func WithRoots(home, workspace, runtimeRoot string) Option {
	return func(supervisor *Supervisor) {
		supervisor.homeDir = home
		supervisor.workspaceDir = workspace
		supervisor.runtimeRoot = runtimeRoot
	}
}

// WithWorkspaceAliases registers Workspace-level credential symlinks under a
// permanent owner so per-process WorkspaceExec --credential sessions never
// remove them when exiting.
func WithWorkspaceAliases(links []rckubecreds.MaterializedLink) Option {
	return func(supervisor *Supervisor) {
		for _, link := range links {
			if link.Link == "" || link.Target == "" {
				continue
			}

			supervisor.aliases[link.Link] = &credentialAlias{
				target: link.Target,
				owners: set.Of(credentials.WorkspaceAliasOwner),
			}
		}
	}
}

// WithLogger sets the structured logger used for non-fatal supervisor
// diagnostics such as history corruption recovery. Nil keeps slog.Default().
func WithLogger(logger *slog.Logger) Option {
	return func(supervisor *Supervisor) {
		if logger != nil {
			supervisor.logger = logger
		}
	}
}

// New creates a process owner whose durable records live in stateDir.
func New(stateDir string, stopGrace time.Duration, options ...Option) *Supervisor {
	supervisor := &Supervisor{
		stateDir:        stateDir,
		runtimeRoot:     filepath.Join(os.TempDir(), "rc-kube"),
		stopGrace:       stopGrace,
		processes:       make(map[string]*supervisedProcess),
		maxLog:          64 << 20,
		aliases:         make(map[string]*credentialAlias),
		logger:          slog.Default(),
		serviceLog:      io.Discard,
		serviceBackoff:  defaultServiceBackoff,
		serviceStatuses: make(map[string]*ServiceStatus),
		oomPollInterval: defaultOOMPollInterval,
		oomReader:       newPlatformOOMReader(),
	}
	for _, option := range options {
		option(supervisor)
	}

	return supervisor
}

// stopPhaseHeadroom is how long one stop phase of Server.ServeListener may
// take past the stop grace: SIGKILL to the process groups that ignored
// SIGTERM, the reap, and the durable writes (transcript sync and close, and
// the exit record committed to history.db in the state directory).
//
// NOTICE: these steps take milliseconds on a local or block-backed state
// directory; one second leaves room for a slow fsync. It does not cover a
// descendant that left the process group and keeps the output pipe open:
// the output copy then waits up to WaitDelay (the stop grace) more, and the
// Runner stops waiting for the Supervisor at the end of its share.
const stopPhaseHeadroom = time.Second

// StopTimeout returns how long the Supervisor takes to stop once the context
// of Server.ServeListener ends: it stops the resident services and then the
// processes, and each phase takes the stop grace and stopPhaseHeadroom. With
// the default 10s stop grace that is 2 * (10s + 1s) = 22s.
func (supervisor *Supervisor) StopTimeout() time.Duration {
	return 2 * (supervisor.stopGrace + stopPhaseHeadroom)
}

// Touch records work happening inside the runtime, such as an agent tool call
// served by a resident service. It never moves the activity time backward.
func (supervisor *Supervisor) Touch(now time.Time) {
	value := now.UnixNano()

	for {
		current := supervisor.lastActivity.Load()
		if current >= value || supervisor.lastActivity.CompareAndSwap(current, value) {
			return
		}
	}
}

// BeginActivity marks an in-flight runtime operation (such as a streaming
// request, SFTP session, or SSH port forward) as active until the returned
// release function is called. The release function is idempotent.
func (supervisor *Supervisor) BeginActivity() func() {
	supervisor.activeActivities.Add(1)
	supervisor.Touch(time.Now())

	var once sync.Once

	return func() {
		once.Do(func() {
			supervisor.Touch(time.Now())
			supervisor.activeActivities.Add(-1)
		})
	}
}

// LastActivity returns the last recorded activity, or the zero time when
// nothing was recorded since the supervisor started. While any Data Plane
// process or in-flight activity is running, it reports the current time so
// idle suspension waits.
func (supervisor *Supervisor) LastActivity() time.Time {
	if supervisor.hasRunningDataPlaneProcess() || supervisor.activeActivities.Load() > 0 {
		now := time.Now()
		supervisor.Touch(now)

		return now
	}

	value := supervisor.lastActivity.Load()
	if value == 0 {
		return time.Time{}
	}

	return time.Unix(0, value)
}

// Shutdown stops owned processes concurrently so one slow child cannot consume
// the entire Pod termination grace period before other trees receive a stop.
// Once Shutdown starts, new Start and StartDataPlaneProcess calls are rejected
// with ErrSupervisorClosed so no state files can be created after cleanup.
func (supervisor *Supervisor) Shutdown() {
	supervisor.mu.Lock()
	supervisor.shuttingDown = true

	ids := make([]string, 0, len(supervisor.processes))

	for id := range supervisor.processes {
		ids = append(ids, id)
	}
	supervisor.mu.Unlock()

	var pending sync.WaitGroup
	for _, id := range ids {
		pending.Go(func() { _, _ = supervisor.Stop(id) })
	}

	pending.Wait()

	_ = supervisor.CloseHistory()
}

// Start launches a command once for the (ID, UID) identity and records the
// start as activity.
// ctx governs preparation; launched children remain owned by the supervisor.
// The protocol server passes its service context, so client disconnection does
// not cancel an accepted start. Shutdown must run after pending starts finish.
func (supervisor *Supervisor) Start(ctx context.Context, request processwire.StartRequest) (processwire.State, error) {
	return supervisor.start(ctx, request, true)
}

// Resize updates a PTY's canonical size. Non-terminal processes reject it.
func (supervisor *Supervisor) Resize(id string, clientID string, rows uint16, columns uint16) error {
	process, err := supervisor.process(id)
	if err != nil {
		return err
	}

	process.mu.Lock()
	defer process.mu.Unlock()

	if process.terminal == nil {
		return errors.New("process does not own a PTY")
	}

	if clientID != "" {
		if process.clientSizes == nil {
			process.clientSizes = make(map[string]terminalSize)
		}

		process.clientSizes[clientID] = terminalSize{Rows: rows, Cols: columns}
		if process.foregroundClient == "" {
			process.foregroundClient = clientID
		}

		if process.foregroundClient != clientID {
			return nil
		}
	}

	return process.terminal.Resize(int(columns), int(rows))
}

// Inspect returns the latest state retained by this supervisor instance, or a
// finished state that a previous instance recorded.
func (supervisor *Supervisor) Inspect(id string) (processwire.State, error) {
	process, err := supervisor.process(id)
	if errors.Is(err, processwire.ErrNotFound) {
		return supervisor.inspectRecord(id)
	}

	if err != nil {
		return processwire.State{}, err
	}

	process.mu.Lock()
	defer process.mu.Unlock()

	return cloneState(process.state), nil
}

// Stop terminates the whole child process group, escalating after stopGrace.
func (supervisor *Supervisor) Stop(id string) (processwire.State, error) {
	process, err := supervisor.process(id)
	if err != nil {
		return processwire.State{}, err
	}

	process.mu.Lock()
	if process.state.Phase != phaseRunning && process.state.Phase != phaseStarting {
		state := cloneState(process.state)
		process.mu.Unlock()

		return state, nil
	}

	process.stopRequested = true
	native := process.native
	exit := process.exit
	process.mu.Unlock()

	err = native.Stop(false)
	if err != nil && !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) && !errors.Is(err, syscall.EPERM) {
		return processwire.State{}, fmt.Errorf("request process tree stop: %w", err)
	}

	timer := time.NewTimer(supervisor.stopGrace)
	defer timer.Stop()

	select {
	case <-exit:
	case <-timer.C:
		err := native.Stop(true)
		if err != nil && !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) {
			return processwire.State{}, fmt.Errorf("terminate process tree: %w", err)
		}

		<-exit
	}

	return supervisor.Inspect(id)
}

// Logs copies the durable transcript without requiring a live process.
func (supervisor *Supervisor) Logs(id string, output io.Writer) error {
	process, err := supervisor.process(id)
	if err != nil {
		path := filepath.Join(supervisor.stateDir, id, "transcript.log")

		file, openErr := os.Open(path)
		if openErr != nil {
			if errors.Is(openErr, os.ErrNotExist) {
				return processwire.ErrNotFound
			}

			return fmt.Errorf("open persisted transcript: %w", openErr)
		}

		defer func() { _ = file.Close() }()

		_, copyErr := io.Copy(output, file)
		if copyErr != nil {
			return fmt.Errorf("copy: %w", copyErr)
		}

		return nil
	}

	process.mu.Lock()
	data, err := process.readTranscriptLocked()
	process.mu.Unlock()

	if err != nil {
		return err
	}

	_, err = output.Write(data)
	if err != nil {
		return fmt.Errorf("write: %w", err)
	}

	return nil
}

// TranscriptAvailable validates a logs request before the streaming protocol
// sends a success response.
func (supervisor *Supervisor) TranscriptAvailable(id string) error {
	if filepath.Base(id) != id || id == "." || id == ".." {
		return processwire.ErrNotFound
	}

	_, err := supervisor.process(id)
	if err == nil {
		return nil
	}

	_, err = os.Stat(filepath.Join(supervisor.stateDir, id, "transcript.log"))
	if errors.Is(err, os.ErrNotExist) {
		return processwire.ErrNotFound
	}

	if err != nil {
		return fmt.Errorf("stat: %w", err)
	}

	return nil
}

// Attach replays the raw transcript and then follows the raw PTY output. Input
// is shared with every other attached client. A lossless client receives every
// byte: the process waits for it instead of dropping it when it falls behind.
func (supervisor *Supervisor) Attach(ctx context.Context, id string, clientID string, input io.Reader, output io.Writer, options processwire.AttachOptions) error {
	session, _, err := supervisor.openAttach(id, clientID, options)
	if err != nil {
		return err
	}

	return session.stream(ctx, input, output)
}

func (supervisor *Supervisor) log() *slog.Logger {
	if supervisor.logger != nil {
		return supervisor.logger
	}

	return slog.Default()
}

// start launches a command once. Only requested work records activity: a
// resident service starting or restarting is not work, or a crash loop would
// keep the Workspace awake.
func (supervisor *Supervisor) start(ctx context.Context, request processwire.StartRequest, activity bool) (processwire.State, error) {
	err := ctx.Err()
	if err != nil {
		return processwire.State{}, fmt.Errorf("start process: %w", err)
	}

	if request.ID == "" || request.UID == "" {
		return processwire.State{}, errors.New("process ID and UID are required")
	}

	if filepath.Base(request.ID) != request.ID || request.ID == "." || request.ID == ".." {
		return processwire.State{}, errors.New("process ID must be one safe path segment")
	}

	if len(request.Command) == 0 || request.Command[0] == "" {
		return processwire.State{}, errors.New("process command is required")
	}

	if activity {
		supervisor.Touch(time.Now())
	}

	supervisor.mu.Lock()
	defer supervisor.mu.Unlock()

	if supervisor.shuttingDown {
		return processwire.State{}, ErrSupervisorClosed
	}

	err = ctx.Err()
	if err != nil {
		return processwire.State{}, fmt.Errorf("start process: %w", err)
	}

	if existing := supervisor.processes[request.ID]; existing != nil {
		existing.mu.Lock()
		defer existing.mu.Unlock()

		if existing.state.UID != request.UID {
			return processwire.State{}, ErrProcessConflict
		}

		return cloneState(existing.state), nil
	}

	stateDirectory := filepath.Join(supervisor.stateDir, request.ID)

	err = os.MkdirAll(stateDirectory, 0o700)
	if err != nil {
		return processwire.State{}, fmt.Errorf("create persistent process state directory: %w", err)
	}

	ownerPath := filepath.Join(stateDirectory, "owner.uid")

	ownerUID, err := os.ReadFile(ownerPath)
	if err == nil {
		if string(ownerUID) != request.UID {
			return processwire.State{}, ErrProcessConflict
		}

		return processwire.State{}, processwire.ErrNotFound
	} else if !errors.Is(err, os.ErrNotExist) {
		return processwire.State{}, fmt.Errorf("read persistent process ownership: %w", err)
	}

	err = writeOwnerUID(supervisor.stateDir, request.ID, request.UID)
	if err != nil {
		return processwire.State{}, fmt.Errorf("record persistent process ownership: %w", err)
	}

	attempt := &processStart{
		supervisor: supervisor,
		ownerPath:  ownerPath,
		process: &supervisedProcess{
			state:            processwire.State{ID: request.ID, UID: request.UID, Phase: phaseStarting},
			exit:             make(chan struct{}),
			clients:          make(map[string]*attachClient),
			clientSizes:      make(map[string]terminalSize),
			transcriptMax:    supervisor.maxLog,
			supervisor:       supervisor,
			processID:        request.ID,
			command:          slices.Clone(request.Command),
			workingDirectory: request.WorkingDirectory,
			tty:              request.TTY,
		},
	}

	return attempt.runLocked(ctx, request)
}

func (supervisor *Supervisor) recordCommandStartFailureLocked(process *supervisedProcess, startErr error, exitCode int32) (processwire.State, error) {
	message := fmt.Appendf(nil, "rc-kube: command could not start: %v\n", startErr)

	_, err := (processOutput{process: process}).Write(message)
	if err != nil {
		return processwire.State{}, fmt.Errorf("record command start failure: %w", err)
	}

	err = process.transcript.Sync()
	if err != nil {
		return processwire.State{}, fmt.Errorf("sync command start failure: %w", err)
	}

	err = process.transcript.Close()
	if err != nil {
		return processwire.State{}, fmt.Errorf("close command start failure transcript: %w", err)
	}

	process.transcript = nil
	process.state.Phase = phaseExited
	process.state.ExitCode = &exitCode
	process.state.Reason = startErr.Error()
	now := time.Now().UTC()
	process.startedAt, process.completedAt = &now, &now
	_ = process.recordLocked()
	close(process.exit)
	supervisor.processes[process.processID] = process

	return cloneState(process.state), nil
}

func commandStartFailureExitCode(err error) (int32, bool) {
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		return 127, true
	}

	if errors.Is(err, os.ErrPermission) || osprocess.InvalidExecutable(err) {
		return 126, true
	}

	return 0, false
}

// attachSession is one registered client. Its replay and the state returned
// with it come from the same locked read, so a client always learns whether
// the replay it receives is complete.
type attachSession struct {
	process  *supervisedProcess
	client   *attachClient
	clientID string
	replay   []byte
	exit     chan struct{}
	input    io.Writer
}

// openAttach registers a client and captures its replay. A finished process
// returns a session that only writes the replay.
func (supervisor *Supervisor) openAttach(id string, clientID string, options processwire.AttachOptions) (*attachSession, processwire.State, error) {
	process, err := supervisor.process(id)
	if err != nil {
		return nil, processwire.State{}, err
	}

	process.mu.Lock()
	defer process.mu.Unlock()

	replay, err := process.readTranscriptLocked()
	if err != nil {
		return nil, processwire.State{}, err
	}

	state := cloneState(process.state)
	if process.state.Phase != phaseRunning && process.state.Phase != phaseStarting {
		return &attachSession{replay: replay}, state, nil
	}

	if clientID == "" {
		clientID = fmt.Sprintf("client-%d", process.nextClient)
		process.nextClient++
	}

	if _, exists := process.clients[clientID]; exists {
		return nil, processwire.State{}, errors.New("attach client ID is already connected")
	}

	client := &attachClient{data: make(chan []byte, 128), done: make(chan struct{}), lossless: options.Lossless, closeInputOnEOF: options.CloseInputOnEOF}

	process.clients[clientID] = client
	if process.foregroundClient == "" {
		process.foregroundClient = clientID
	}

	if options.Rows > 0 && options.Columns > 0 {
		size := terminalSize{Rows: options.Rows, Cols: options.Columns}

		process.clientSizes[clientID] = size

		if process.foregroundClient == clientID && process.terminal != nil {
			err := process.terminal.Resize(int(size.Cols), int(size.Rows))
			if err != nil {
				process.removeClientLocked(clientID, client)
				return nil, processwire.State{}, fmt.Errorf("set initial PTY size: %w", err)
			}
		}
	}

	process.state.AttachedClients = int32(len(process.clients))
	state.AttachedClients = process.state.AttachedClients

	return &attachSession{process: process, client: client, clientID: clientID, replay: replay, exit: process.exit, input: process.input}, state, nil
}

// stream writes the replay, forwards input, and follows output until the
// process exits, the client falls behind, or ctx ends.
func (session *attachSession) stream(ctx context.Context, input io.Reader, output io.Writer) error {
	if session.client == nil {
		_, err := output.Write(session.replay)
		if err != nil {
			return fmt.Errorf("write: %w", err)
		}

		return nil
	}

	process, client := session.process, session.client

	defer func() {
		process.mu.Lock()
		process.removeClientLocked(session.clientID, client)
		process.mu.Unlock()
	}()

	_, err := output.Write(session.replay)
	if err != nil {
		return fmt.Errorf("write: %w", err)
	}

	if input != nil {
		go func() {
			_, err := io.Copy(foregroundWriter{process: process, clientID: session.clientID, target: session.input}, input)
			// Every byte before the end is written first, so a pipe never loses
			// its tail. A failed copy is a disconnect, not end of input.
			if err == nil && client.closeInputOnEOF {
				_ = process.closeInput()
			}
		}()
	}

	for {
		select {
		case data := <-client.data:
			_, err := output.Write(data)
			if err != nil {
				return fmt.Errorf("write: %w", err)
			}
		case <-client.done:
			return ErrSlowClient
		case <-session.exit:
			// Output stops before exit closes, so everything sent is buffered.
			for {
				select {
				case data := <-client.data:
					_, err := output.Write(data)
					if err != nil {
						return fmt.Errorf("write: %w", err)
					}
				default:
					return nil
				}
			}
		case <-ctx.Done():
			return fmt.Errorf("stream attach session: %w", ctx.Err())
		}
	}
}

// closeInput ends a non-TTY process's standard input, as closing a pipe does.
// Repeated requests are safe.
func (process *supervisedProcess) closeInput() error {
	process.inputMu.Lock()
	defer process.inputMu.Unlock()

	process.mu.Lock()
	defer process.mu.Unlock()

	if process.terminal != nil {
		return errors.New("process owns a terminal; its input cannot be closed")
	}

	return process.closeInputLocked()
}

// closeInputLocked closes standard input once. The caller holds process.mu.
func (process *supervisedProcess) closeInputLocked() error {
	if process.inputClosed || process.input == nil {
		return nil
	}

	process.inputClosed = true

	wrapErr := process.input.Close()
	if wrapErr != nil {
		return fmt.Errorf("close: %w", wrapErr)
	}

	return nil
}

func (supervisor *Supervisor) process(id string) (*supervisedProcess, error) {
	supervisor.mu.RLock()
	defer supervisor.mu.RUnlock()

	process := supervisor.processes[id]
	if process == nil {
		return nil, processwire.ErrNotFound
	}

	return process, nil
}

func (process *supervisedProcess) wait() {
	err := process.native.Wait()
	process.cleanupCredentials()

	exitCode := int32(-1)
	if process.native.ProcessState() != nil {
		exitCode = int32(process.native.ProcessState().ExitCode())
	}

	process.mu.Lock()

	process.state.ExitCode = &exitCode
	if process.stopRequested {
		process.state.Phase = phaseStopped
		process.state.Reason = phaseStopped
	} else {
		process.state.Phase = phaseExited
		if err != nil {
			process.state.Reason = err.Error()
		}
	}

	if process.transcript != nil {
		_ = process.transcript.Sync()
		_ = process.transcript.Close()
		process.transcript = nil
	}

	if process.dataPlaneLogFile != nil {
		_ = process.dataPlaneLogFile.Sync()
		_ = process.dataPlaneLogFile.Close()
		process.dataPlaneLogFile = nil
	}

	completed := time.Now().UTC()
	process.completedAt = &completed
	_ = process.recordLocked()
	// NOTICE: Data Plane subscriber chunk channels are intentionally not closed
	// here. DataPlaneSubscription callers observe process termination via Exit()
	// and drain Chunks() with a non-blocking select loop without checking channel
	// closure; closing subscriber channels on exit would cause those loops to
	// spin on zero-value chunks. Each subscriber unsubscribes via Close().
	close(process.exit)
	process.mu.Unlock()
}

// readTranscriptLocked returns the recorded output. After truncation it stops
// at the limit, so a replay never carries the truncation notice as output.
func (process *supervisedProcess) readTranscriptLocked() ([]byte, error) {
	data, err := process.readWholeTranscriptLocked()
	if err != nil || !process.truncated || int64(len(data)) <= process.transcriptLen {
		return data, err
	}

	return data[:process.transcriptLen], nil
}

func (process *supervisedProcess) readWholeTranscriptLocked() ([]byte, error) {
	if process.transcript == nil {
		data, err := os.ReadFile(process.transcriptPath)
		if err != nil {
			return nil, fmt.Errorf("read persisted process transcript: %w", err)
		}

		return data, nil
	}

	_, err := process.transcript.Seek(0, io.SeekStart)
	if err != nil {
		return nil, fmt.Errorf("seek process transcript: %w", err)
	}

	data, err := io.ReadAll(process.transcript)
	if err != nil {
		return nil, fmt.Errorf("read process transcript: %w", err)
	}

	_, err = process.transcript.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, fmt.Errorf("restore process transcript position: %w", err)
	}

	return data, nil
}

type processOutput struct {
	process *supervisedProcess
	kind    DataPlaneStreamKind
}

func (output processOutput) Write(data []byte) (int, error) {
	copyOfData := append([]byte(nil), data...)

	lossless, dataPlaneSubs, dataPlaneChunk, err := output.distribute(data, copyOfData)
	if err != nil {
		return 0, err
	}
	// One goroutine per stream copies process output, so these blocking sends
	// keep their order and apply OS pipe backpressure instead of silently
	// dropping bytes. They run without process.mu so Inspect and Stop never wait
	// for a slow client; closing a client/subscription closes done and unblocks.
	for _, client := range lossless {
		select {
		case client.data <- copyOfData:
		case <-client.done:
		}
	}

	for _, sub := range dataPlaneSubs {
		select {
		case sub.chunks <- dataPlaneChunk:
		case <-sub.done:
		}
	}

	return len(data), nil
}

// distribute records data in the transcript and hands it to clients that drop
// output when they fall behind. It returns the lossless control-plane and data-
// plane subscribers, which the caller serves without holding process.mu.
func (output processOutput) distribute(data, copyOfData []byte) ([]*attachClient, []*dataPlaneSubscriber, *DataPlaneChunk, error) {
	output.process.mu.Lock()
	defer output.process.mu.Unlock()

	if !output.process.truncated { //nolint:nestif // legacy multi-step branch
		toWrite := data

		if output.process.transcriptMax > 0 {
			remaining := output.process.transcriptMax - output.process.transcriptLen
			if remaining < int64(len(toWrite)) {
				if remaining < 0 {
					remaining = 0
				}

				toWrite = toWrite[:remaining]
			}
		}

		if len(toWrite) > 0 {
			written, err := output.process.transcript.Write(toWrite)
			output.process.transcriptLen += int64(written)

			if err != nil {
				return nil, nil, nil, fmt.Errorf("write: %w", err)
			}
		}

		if output.process.transcriptMax > 0 && len(toWrite) < len(data) {
			_, err := output.process.transcript.WriteString("\n[rc-kube transcript truncated]\n")
			if err != nil {
				return nil, nil, nil, fmt.Errorf("write string: %w", err)
			}

			output.process.truncated = true
			output.process.state.TranscriptTruncated = true
		}
	}

	var (
		dataPlaneSubs  []*dataPlaneSubscriber
		dataPlaneChunk *DataPlaneChunk
	)

	if output.process.isDataPlane && len(copyOfData) > 0 {
		kind := output.kind
		if kind == 0 {
			if output.process.tty {
				kind = DataPlaneStreamPTY
			} else {
				kind = DataPlaneStreamStdout
			}
		}

		dataPlaneChunk = NewDataPlaneChunk(kind, copyOfData)

		err := output.process.writeDataPlaneChunkLocked(dataPlaneChunk)
		if err != nil {
			return nil, nil, nil, err
		}

		if len(output.process.dataPlaneSubs) > 0 {
			dataPlaneSubs = make([]*dataPlaneSubscriber, 0, len(output.process.dataPlaneSubs))
			for sub := range output.process.dataPlaneSubs {
				dataPlaneSubs = append(dataPlaneSubs, sub)
			}
		}
	}

	var lossless []*attachClient
	for id, client := range output.process.clients {
		if client.lossless {
			lossless = append(lossless, client)
			continue
		}

		select {
		case client.data <- copyOfData:
		default:
			output.process.removeClientLocked(id, client)
		}
	}

	return lossless, dataPlaneSubs, dataPlaneChunk, nil
}

type foregroundWriter struct {
	process  *supervisedProcess
	clientID string
	target   io.Writer
}

func (writer foregroundWriter) Write(data []byte) (int, error) {
	writer.process.inputMu.Lock()
	defer writer.process.inputMu.Unlock()

	writer.process.mu.Lock()
	writer.process.foregroundClient = writer.clientID
	size, hasSize := writer.process.clientSizes[writer.clientID]
	terminal := writer.process.terminal
	writer.process.mu.Unlock()

	if hasSize && terminal != nil {
		_ = terminal.Resize(int(size.Cols), int(size.Rows))
	}

	return writer.target.Write(data) //nolint:wrapcheck // direct io.Writer adapter
}

func mergedEnvironment(overrides map[string]string) ([]string, error) {
	values := make(map[string]string)

	for _, entry := range os.Environ() {
		for index := range len(entry) {
			if entry[index] == '=' {
				name := entry[:index]
				if runtime.GOOS == runtimeOSWindows {
					name = strings.ToUpper(name)
				}

				values[name] = entry[index+1:]

				break
			}
		}
	}

	overrideNames := make([]string, 0, len(overrides))
	for name := range overrides {
		overrideNames = append(overrideNames, name)
	}

	slices.Sort(overrideNames)

	seenOverrides := make(map[string]string, len(overrides))

	for _, originalName := range overrideNames {
		name := originalName
		if runtime.GOOS == runtimeOSWindows {
			name = strings.ToUpper(name)
		}

		if previous, exists := seenOverrides[name]; exists {
			return nil, fmt.Errorf("environment variables %s and %s differ only by case", previous, originalName)
		}

		seenOverrides[name] = originalName
		values[name] = overrides[originalName]
	}

	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}

	slices.Sort(names)

	environment := make([]string, 0, len(names))
	for _, name := range names {
		environment = append(environment, name+"="+values[name])
	}

	return environment, nil
}

func cloneState(state processwire.State) processwire.State {
	clone := state

	if state.ExitCode != nil {
		exitCode := *state.ExitCode
		clone.ExitCode = &exitCode
	}

	return clone
}
