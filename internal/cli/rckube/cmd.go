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
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nekomeowww/bo"
	"github.com/spf13/cobra"
	"github.com/spiffe/go-spiffe/v2/spiffeid"

	"github.com/nekomeowww/rc/enva/pkg/fspath"
	envdconnectrpc "github.com/nekomeowww/rc/internal/datad/sandbox/protocol/envd/connectrpc"
	execdhttp "github.com/nekomeowww/rc/internal/datad/sandbox/protocol/execd/http"
	datadssh "github.com/nekomeowww/rc/internal/datad/sandbox/protocol/ssh"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/filecopy"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
	"github.com/nekomeowww/rc/internal/lifecycle"
	runtime "github.com/nekomeowww/rc/internal/rckube"
	"github.com/nekomeowww/rc/internal/rcnative"
	"github.com/nekomeowww/rc/internal/version"
)

// lifecycleCommandName is the subcommand that runs Workspace lifecycle actions.
const lifecycleCommandName = "lifecycle"

// NewCommand creates the in-Pod runtime and bridge command tree.
func NewCommand() *cobra.Command {
	var hideKubernetesEnvironment bool
	root := &cobra.Command{
		Use:           "rc-kube",
		Short:         "Supervise rc Workspace processes",
		Version:       version.Version,
		SilenceErrors: true,
		SilenceUsage:  true,
		// Before any subcommand runs, so every process that serve or lifecycle
		// starts inherits this PATH and none inherits the removed variables.
		PersistentPreRunE: func(_ *cobra.Command, _ []string) error {
			if err := addExecutableDirectoryToPath(); err != nil {
				return err
			}
			if !hideKubernetesEnvironment {
				return nil
			}

			return runtime.HideKubernetesEnvironment()
		},
	}
	root.PersistentFlags().BoolVar(&hideKubernetesEnvironment, processruntime.HideKubernetesEnvironmentFlag, false, "Remove the KUBERNETES_* variables from the environment of started processes")
	root.AddCommand(newServeCommand(), newProcessCommand(), newLifecycleCommand(), newHealthCommand(), newTranscriptCommand(), newCopyFromCommand(), newCopyToCommand(), newInstallCommand(), newEnvCommand(), NewEnvaCommand())

	return root
}

var (
	containerWorkspaceAbs = fspath.MustNewAbs("/workspace")
	containerHomeAbs      = fspath.MustNewAbs("/home/agent")
)

// copyPath resolves a copy path against the current native runtime: an OS
// absolute path stays as it is, a container slash-absolute path such as
// /workspace/x or /home/agent/out maps under the native Workspace, Home, or
// volume root instead of joining under Workspace, and a relative path resolves
// against the Workspace directory.
func copyPath(name string) (string, error) {
	return resolveCopyPath(rcnative.Current(), name)
}

func resolveCopyPath(native rcnative.Runtime, name string) (string, error) {
	if filepath.IsAbs(name) {
		return name, nil
	}
	if strings.HasPrefix(name, "/") {
		abs, err := fspath.NewAbs(path.Clean(name))
		if err != nil {
			return "", fmt.Errorf("invalid container path %q: %w", name, err)
		}
		return localizeContainerPath(native, abs)
	}

	return filepath.Join(native.Workspace, filepath.FromSlash(name)), nil
}

func localizeContainerPath(native rcnative.Runtime, abs fspath.Abs) (string, error) {
	if rel, err := containerWorkspaceAbs.Rel(abs); err == nil {
		return rel.Localize(native.Workspace)
	}
	if rel, err := containerHomeAbs.Rel(abs); err == nil {
		return rel.Localize(native.Home)
	}
	root := filepath.VolumeName(native.Workspace) + string(filepath.Separator)

	return abs.Localize(root)
}

func newInstallCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "install DIRECTORY",
		Short: "Copy this rc-kube and the tini next to it into DIRECTORY",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, arguments []string) error {
			executable, err := os.Executable()
			if err != nil {
				return fmt.Errorf("resolve rc-kube executable: %w", err)
			}

			return runtime.Install(executable, arguments[0])
		},
	}
}

func newCopyFromCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "copy-from PATH",
		Short: "Write a file or directory to standard output as a tar stream",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, arguments []string) error {
			target, err := copyPath(arguments[0])
			if err != nil {
				return err
			}

			return filecopy.Pack(command.OutOrStdout(), target)
		},
	}
}

func newCopyToCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "copy-to PATH",
		Short: "Unpack a tar stream from standard input at PATH",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, arguments []string) error {
			target, err := copyPath(arguments[0])
			if err == nil {
				err = filecopy.Unpack(command.InOrStdin(), target)
			}
			if err != nil {
				// Read the rest of the stream so the sender's Pod exec can finish
				// and report this error instead of blocking on unread input.
				_, _ = io.Copy(io.Discard, command.InOrStdin())
			}
			return err
		},
	}
}

// defaultEndpoint is the endpoint a client command reaches: the one rc-kube
// serve gave a service, or the platform default.
func defaultEndpoint() string {
	if endpoint := os.Getenv(runtime.EndpointVariable); endpoint != "" {
		return endpoint
	}

	return rcnative.Current().Endpoint
}

func newLifecycleCommand() *cobra.Command {
	var encodedActions string
	command := &cobra.Command{
		Use:   lifecycleCommandName,
		Short: "Run ordered Workspace lifecycle actions",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			actions, err := lifecycle.Decode(encodedActions)
			if err != nil {
				return err
			}

			return lifecycle.Run(command.Context(), actions, command.InOrStdin(), command.OutOrStdout(), command.ErrOrStderr())
		},
	}
	command.Flags().StringVar(&encodedActions, "actions", "", "Base64url-encoded lifecycle action list")
	_ = command.MarkFlagRequired("actions")

	return command
}

func newServeCommand() *cobra.Command {
	var socketPath string
	var stateDirectory string
	var transcriptScope string
	var stopGrace time.Duration
	var maxTranscriptBytes int64
	var initializeActions string
	var encodedServices string
	var activationFile string
	var editSession bool
	var execdListen string
	var dataPlaneListen string
	var sshListen string
	var spiffeSocket string
	var gatewaySPIFFEID string
	var dataPlaneInsecure bool
	command := &cobra.Command{
		Use:   "serve",
		Short: "Run the Workspace process supervisor",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			if err := ensureContainerInit(); err != nil {
				return err
			}
			// Before anything else runs, so no other process inherits the
			// service values Kubernetes placed in the environment.
			services, err := runtime.PrepareServices(encodedServices)
			if err != nil {
				return err
			}
			// Before the initialize actions and the supervisor, so every
			// process started without a shell inherits the Home and default
			// activations.
			activationDirectory := filepath.Join(rcnative.Current().Run, runtime.ActivationDirectoryName)
			if activationFile != "" {
				executableDir, err := resolveExecutableDir()
				if err != nil {
					return err
				}
				var activationOptions []runtime.ActivationOption
				if executableDir != "" {
					activationOptions = append(activationOptions, runtime.WithRCPath(executableDir))
				}
				if err := runtime.PrepareActivation(activationFile, activationDirectory, activationOptions...); err != nil {
					return err
				}
			}
			// An edit session starts from a snapshot of its files, which
			// `env propose` compares with its end.
			if editSession {
				tracking := runtime.NewSessionTracking(rcnative.Current().Home, runtime.WithTrackedPrefix(os.Getenv(processruntime.PrefixVariable)))
				if err := runtime.PrepareSessionBaseline(runtime.BaselineFile(), tracking); err != nil {
					return err
				}
			}
			if err := os.MkdirAll(rcnative.Current().Workspace, 0o755); err != nil {
				return err
			}
			if initializeActions != "" {
				actions, err := lifecycle.Decode(initializeActions)
				if err != nil {
					return err
				}
				if err := lifecycle.Run(command.Context(), actions, nil, command.OutOrStdout(), command.ErrOrStderr()); err != nil {
					return err
				}
			}
			if err := runtime.PrepareTranscriptScope(stateDirectory, transcriptScope); err != nil {
				return err
			}
			native := rcnative.Current()
			supervisorOptions := []runtime.SupervisorOption{
				runtime.WithRoots(native.Home, native.Workspace, native.Run),
				runtime.WithMaxTranscriptBytes(maxTranscriptBytes),
				runtime.WithServices(services, command.ErrOrStderr()),
			}
			if activationFile != "" {
				supervisorOptions = append(supervisorOptions, runtime.WithShellActivation(activationDirectory))
			}
			supervisor := runtime.NewSupervisor(stateDirectory, stopGrace, supervisorOptions...)
			if err := supervisor.RecoverHistory(time.Now()); err != nil {
				return fmt.Errorf("recover process history: %w", err)
			}
			app := bo.New()
			var (
				serveErrMu sync.Mutex
				serveErr   error
			)
			recordErr := func(err error) error {
				if err != nil {
					serveErrMu.Lock()
					if serveErr == nil {
						serveErr = err
					}
					serveErrMu.Unlock()
				}
				return err
			}
			addServer := func(serve func(context.Context) error) {
				app.Add(func(_ context.Context, lc bo.LifeCycle) error {
					srvCtx, srvCancel := context.WithCancel(command.Context())
					done := make(chan struct{})
					lc.Append(bo.Hook{
						OnStart: func(_ context.Context) error {
							defer close(done)
							return recordErr(serve(srvCtx))
						},
						OnStop: func(stopCtx context.Context) error {
							srvCancel()
							select {
							case <-done:
								return nil
							case <-stopCtx.Done():
								return stopCtx.Err()
							}
						},
					})
					return nil
				})
			}

			var (
				spiffeSource    providerspiffe.X509Source
				allowedClientID spiffeid.ID
			)
			hasDataPlaneListener := execdListen != "" || dataPlaneListen != "" || sshListen != ""
			if hasDataPlaneListener && !dataPlaneInsecure {
				parsedID, parseErr := spiffeid.FromString(strings.TrimSpace(gatewaySPIFFEID))
				if parseErr != nil {
					return fmt.Errorf("parse --gateway-spiffe-id: %w", parseErr)
				}
				srcCtx, srcCancel := context.WithTimeout(command.Context(), 30*time.Second)
				src, srcErr := providerspiffe.NewX509Source(srcCtx, spiffeSocket)
				srcCancel()
				if srcErr != nil {
					return srcErr
				}
				defer func() { _ = src.Close() }()
				spiffeSource = src
				allowedClientID = parsedID
			}

			addServer(func(ctx context.Context) error {
				return runtime.NewServer(supervisor).Serve(ctx, socketPath)
			})
			if execdListen != "" {
				execdServer := execdhttp.NewServer(supervisor, native.Home, native.Workspace, "")
				execdCfg := execdhttp.Config{
					ListenAddr:            execdListen,
					SPIFFESource:          spiffeSource,
					AllowedClientSPIFFEID: allowedClientID,
					Insecure:              dataPlaneInsecure,
					HomeDir:               native.Home,
					WorkspaceDir:          native.Workspace,
				}
				addServer(func(ctx context.Context) error {
					return execdServer.Serve(ctx, execdCfg)
				})
			}
			if dataPlaneListen != "" {
				dpServer := envdconnectrpc.NewServer(supervisor, native.Home, "")
				dpCfg := envdconnectrpc.Config{
					ListenAddr:            dataPlaneListen,
					SPIFFESource:          spiffeSource,
					AllowedClientSPIFFEID: allowedClientID,
					Insecure:              dataPlaneInsecure,
					HomeDir:               native.Home,
				}
				addServer(func(ctx context.Context) error {
					return dpServer.Serve(ctx, dpCfg)
				})
			}
			if sshListen != "" {
				sshServer := datadssh.NewServer(supervisor, native.Home, native.Workspace)
				sshCfg := datadssh.Config{
					ListenAddr:            sshListen,
					SPIFFESource:          spiffeSource,
					AllowedClientSPIFFEID: allowedClientID,
					Insecure:              dataPlaneInsecure,
					HomeDir:               native.Home,
					WorkspaceDir:          native.Workspace,
				}
				addServer(func(ctx context.Context) error {
					return sshServer.Serve(ctx, sshCfg)
				})
			}

			app.Start()
			serveErrMu.Lock()
			err = serveErr
			serveErrMu.Unlock()
			return err
		},
	}
	command.Flags().StringVar(&socketPath, "socket", rcnative.Current().Endpoint, "Local Unix socket or Windows named pipe")
	command.Flags().StringVar(&transcriptScope, "transcript-scope", "", "Persistent target identity used to discard inherited transcript copies")
	command.Flags().StringVar(&stateDirectory, "state-dir", rcnative.Current().StateDirectory(), "Persistent process state directory")
	command.Flags().StringVar(&initializeActions, "initialize-actions", "", "Lifecycle actions run in the runtime container before readiness")
	command.Flags().StringVar(&encodedServices, "services", "", "Base64url-encoded resident services to keep running")
	command.Flags().StringVar(&activationFile, processruntime.ActivationFileFlag, "", "JSON runtime activation file whose scripts enva and new shells use")
	command.Flags().BoolVar(&editSession, processruntime.EditSessionFlag, false, "Snapshot the files of an environment edit session when it starts, for env propose")
	command.Flags().DurationVar(&stopGrace, "stop-grace", 10*time.Second, "Process stop grace period before forced tree termination")
	command.Flags().Int64Var(&maxTranscriptBytes, "max-transcript-bytes", 64<<20, "Maximum durable bytes retained per process; zero disables")
	command.Flags().StringVar(&execdListen, "execd-listen", "", "Optional TCP address for the OpenSandbox execd Data Plane (for example :44772)")
	command.Flags().StringVar(&dataPlaneListen, "data-plane-listen", "", "Optional TCP address for the E2B envd-compatible Data Plane (for example :49983)")
	command.Flags().StringVar(&sshListen, "ssh-listen", "", "Optional TCP address for the mTLS SSH Data Plane (for example :2222)")
	command.Flags().StringVar(&spiffeSocket, "spiffe-socket", providerspiffe.DefaultSocketAddr, "SPIFFE Workload API socket URI for Data Plane mTLS")
	command.Flags().StringVar(&gatewaySPIFFEID, "gateway-spiffe-id", "", "Expected SPIFFE ID of the Data Plane Gateway allowed to connect over mTLS")
	command.Flags().BoolVar(&dataPlaneInsecure, "data-plane-insecure", false, "Serve the Workspace Data Plane without mTLS (for local testing or exec bridges only)")

	return command
}

func newProcessCommand() *cobra.Command {
	command := &cobra.Command{Use: "process", Short: "Bridge one request to the local supervisor"}
	command.AddCommand(newStartCommand(), newStateCommand("inspect"), newStateCommand("stop"), newListCommand(), newPruneHistoryCommand(), newTouchCommand(), newActivityCommand(), newAttachCommand(), newLogsCommand(), newResizeCommand())

	return command
}

func newStartCommand() *cobra.Command {
	var socketPath string
	command := &cobra.Command{
		Use:   "start",
		Short: "Start an idempotent process from a JSON request on stdin",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			request := processruntime.StartRequest{}
			if err := json.NewDecoder(command.InOrStdin()).Decode(&request); err != nil {
				return fmt.Errorf("decode start request: %w", err)
			}
			state, err := runtime.NewClient(socketPath).Start(command.Context(), request)
			if err != nil {
				return err
			}

			return json.NewEncoder(command.OutOrStdout()).Encode(state)
		},
	}
	command.Flags().StringVar(&socketPath, "socket", defaultEndpoint(), "Local Unix socket or Windows named pipe")

	return command
}

func newListCommand() *cobra.Command {
	var socketPath string
	command := &cobra.Command{
		Use:   "list",
		Short: "List recorded processes as JSON, newest first",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			entries, err := runtime.NewClient(socketPath).List(command.Context())
			if err != nil {
				return err
			}

			return json.NewEncoder(command.OutOrStdout()).Encode(entries)
		},
	}
	command.Flags().StringVar(&socketPath, "socket", defaultEndpoint(), "Local Unix socket or Windows named pipe")

	return command
}

func newPruneHistoryCommand() *cobra.Command {
	var socketPath string
	var policy processruntime.HistoryPolicy
	command := &cobra.Command{
		Use:   "prune-history",
		Short: "Apply a retention policy to finished process records",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			if err := runtime.NewClient(socketPath).PruneHistory(command.Context(), policy); err != nil {
				return err
			}

			return json.NewEncoder(command.OutOrStdout()).Encode(processruntime.State{})
		},
	}
	command.Flags().StringVar(&socketPath, "socket", defaultEndpoint(), "Local Unix socket or Windows named pipe")
	command.Flags().DurationVar(&policy.TTLAfterFinished, "ttl-after-finished", 0, "Remove a finished record after this age; zero disables")
	command.Flags().IntVar(&policy.MaxEntries, "max-entries", 0, "Keep at most this many finished records; zero disables")
	command.Flags().DurationVar(&policy.TranscriptTTL, "transcript-ttl", 0, "Remove a finished transcript after this age; zero disables")

	return command
}

func newTouchCommand() *cobra.Command {
	var socketPath string
	command := &cobra.Command{
		Use:   "touch",
		Short: "Report work in progress, so idle suspension waits",
		Long: "Report work in progress inside the Workspace, such as a tool call served by a resident agent.\n" +
			"The controller reads the last report before an idle suspension and postpones it when the report is newer.",
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			if err := runtime.NewClient(socketPath).Touch(command.Context()); err != nil {
				return err
			}

			return json.NewEncoder(command.OutOrStdout()).Encode(processruntime.State{})
		},
	}
	command.Flags().StringVar(&socketPath, "socket", defaultEndpoint(), "Local Unix socket or Windows named pipe")

	return command
}

func newActivityCommand() *cobra.Command {
	var socketPath string
	command := &cobra.Command{
		Use:   "activity",
		Short: "Print the last recorded activity as JSON",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			last, err := runtime.NewClient(socketPath).LastActivity(command.Context())
			if err != nil {
				return err
			}
			activity := processruntime.Activity{}
			if !last.IsZero() {
				activity.LastActivity = &last
			}

			return json.NewEncoder(command.OutOrStdout()).Encode(activity)
		},
	}
	command.Flags().StringVar(&socketPath, "socket", defaultEndpoint(), "Local Unix socket or Windows named pipe")

	return command
}

func newStateCommand(action string) *cobra.Command {
	var socketPath string
	command := &cobra.Command{
		Use:   action + " ID",
		Short: action + " one supervised process",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, arguments []string) error {
			client := runtime.NewClient(socketPath)
			var state processruntime.State
			var err error
			if action == "inspect" {
				state, err = client.Inspect(command.Context(), arguments[0])
			} else {
				state, err = client.Stop(command.Context(), arguments[0])
			}
			if err != nil {
				return err
			}

			return json.NewEncoder(command.OutOrStdout()).Encode(state)
		},
	}
	command.Flags().StringVar(&socketPath, "socket", defaultEndpoint(), "Local Unix socket or Windows named pipe")

	return command
}

func newAttachCommand() *cobra.Command {
	var socketPath string
	var clientID string
	var options processruntime.AttachOptions
	command := &cobra.Command{
		Use:   "attach ID",
		Short: "Attach stdin and stdout to a supervised process",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, arguments []string) error {
			return runtime.NewClient(socketPath).Attach(command.Context(), arguments[0], clientID, command.InOrStdin(), command.OutOrStdout(), options)
		},
	}
	command.Flags().StringVar(&socketPath, "socket", defaultEndpoint(), "Local Unix socket or Windows named pipe")
	command.Flags().StringVar(&clientID, "client-id", "", "Stable identity for foreground terminal arbitration")
	command.Flags().Uint16Var(&options.Rows, "rows", 0, "Initial terminal rows")
	command.Flags().Uint16Var(&options.Columns, "columns", 0, "Initial terminal columns")
	command.Flags().BoolVar(&options.Lossless, "lossless", false, "Make the process wait for this client instead of dropping it when it falls behind")
	command.Flags().BoolVar(&options.CloseInputOnEOF, "close-input-on-eof", false, "Close the process's standard input when this client's input ends")

	return command
}

func newLogsCommand() *cobra.Command {
	var socketPath string
	command := &cobra.Command{
		Use:   "logs ID",
		Short: "Read a supervised process transcript",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, arguments []string) error {
			return runtime.NewClient(socketPath).Logs(command.Context(), arguments[0], command.OutOrStdout())
		},
	}
	command.Flags().StringVar(&socketPath, "socket", defaultEndpoint(), "Local Unix socket or Windows named pipe")

	return command
}

func newResizeCommand() *cobra.Command {
	var socketPath string
	var rows uint16
	var columns uint16
	var clientID string
	command := &cobra.Command{
		Use:   "resize ID",
		Short: "Resize a supervised PTY",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, arguments []string) error {
			return runtime.NewClient(socketPath).Resize(command.Context(), arguments[0], clientID, rows, columns)
		},
	}
	command.Flags().StringVar(&socketPath, "socket", defaultEndpoint(), "Local Unix socket or Windows named pipe")
	command.Flags().Uint16Var(&rows, "rows", 0, "Terminal rows")
	command.Flags().Uint16Var(&columns, "columns", 0, "Terminal columns")
	command.Flags().StringVar(&clientID, "client-id", "", "Attach client controlling the shared viewport")
	_ = command.MarkFlagRequired("rows")
	_ = command.MarkFlagRequired("columns")

	return command
}

func newHealthCommand() *cobra.Command {
	var address string
	command := &cobra.Command{Use: "health", Short: "Check local supervisor readiness", Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(command.Context(), 2*time.Second)
			defer cancel()
			return runtime.NewClient(address).Ping(ctx)
		}}
	command.Flags().StringVar(&address, "socket", defaultEndpoint(), "Local supervisor endpoint")
	return command
}

// Read a transcript without exposing a general home-directory file reader.
func newTranscriptCommand() *cobra.Command {
	return &cobra.Command{Use: "transcript PROCESS-ID", Short: "Read a retained process transcript", Args: cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, arguments []string) error {
			processID := arguments[0]
			if filepath.Base(processID) != processID || processID == "." || processID == ".." {
				return fmt.Errorf("process ID must be one safe path segment")
			}
			root, err := os.OpenRoot(rcnative.Current().StateDirectory())
			if err != nil {
				return err
			}
			defer func() { _ = root.Close() }()
			file, err := root.Open(filepath.Join(processID, "transcript.log"))
			if err != nil {
				return err
			}
			defer func() { _ = file.Close() }()
			_, err = io.Copy(command.OutOrStdout(), file)
			return err
		}}
}
