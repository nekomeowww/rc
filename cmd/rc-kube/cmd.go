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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/nekomeowww/rc/enva/pkg/fspath"
	"github.com/nekomeowww/rc/internal/common/lifecycle"
	"github.com/nekomeowww/rc/internal/common/podlayout"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	lifecycleactions "github.com/nekomeowww/rc/internal/rckube/actions"
	"github.com/nekomeowww/rc/internal/rckube/install"
	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
	"github.com/nekomeowww/rc/internal/version"
	"github.com/nekomeowww/rc/pkg/filecopy"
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
			err := addExecutableDirectoryToPath()
			if err != nil {
				return err
			}

			if !hideKubernetesEnvironment {
				return nil
			}

			return rcsupervisor.HideKubernetesEnvironment()
		},
	}
	root.PersistentFlags().BoolVar(&hideKubernetesEnvironment, processwire.HideKubernetesEnvironmentFlag, false, "Remove the KUBERNETES_* variables from the environment of started processes")
	root.AddCommand(
		newServeCommand(),
		newServeDeviceCommand(),
		newProcessCommand(),
		newLifecycleCommand(),
		newHealthCommand(),
		newDiagnosticsCommand(),
		newTranscriptCommand(),
		newCopyFromCommand(),
		newCopyToCommand(),
		newInstallCommand(),
		newEnvCommand(),
		NewEnvaCommand(),
		newDockerLazyCommand(),
		newRunCommand(),
		newFormatBlockCommand(),
		newMountBlockCommand(),
		newModulesCommand(),
	)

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
	return resolveCopyPath(podlayout.Current(), name)
}

func resolveCopyPath(native podlayout.Runtime, name string) (string, error) {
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

func localizeContainerPath(native podlayout.Runtime, abs fspath.Abs) (string, error) {
	rel, err := containerWorkspaceAbs.Rel(abs)
	if err == nil {
		return rel.Localize(native.Workspace)
	}

	rel, err = containerHomeAbs.Rel(abs)
	if err == nil {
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

			return install.Install(executable, arguments[0])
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
	if endpoint := os.Getenv(rcsupervisor.EndpointVariable); endpoint != "" {
		return endpoint
	}

	return podlayout.Current().Endpoint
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

			return lifecycleactions.Run(command.Context(), actions, command.InOrStdin(), command.OutOrStdout(), command.ErrOrStderr())
		},
	}
	command.Flags().StringVar(&encodedActions, "actions", "", "Base64url-encoded lifecycle action list")
	_ = command.MarkFlagRequired("actions")

	return command
}

func newProcessCommand() *cobra.Command {
	command := &cobra.Command{Use: podmanifest.ProcessCommandGroup, Short: "Bridge one request to the local supervisor"}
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
			request := processwire.StartRequest{}

			err := json.NewDecoder(command.InOrStdin()).Decode(&request)
			if err != nil {
				return fmt.Errorf("decode start request: %w", err)
			}

			state, err := rcsupervisor.NewClient(socketPath).Start(command.Context(), request)
			if err != nil {
				return err
			}

			return json.NewEncoder(command.OutOrStdout()).Encode(state)
		},
	}
	command.Flags().StringVar(&socketPath, podmanifest.SocketFlag, defaultEndpoint(), "Local Unix socket or Windows named pipe")

	return command
}

func newListCommand() *cobra.Command {
	var socketPath string

	command := &cobra.Command{
		Use:   "list",
		Short: "List recorded processes as JSON, newest first",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			entries, err := rcsupervisor.NewClient(socketPath).List(command.Context())
			if err != nil {
				return err
			}

			return json.NewEncoder(command.OutOrStdout()).Encode(entries)
		},
	}
	command.Flags().StringVar(&socketPath, podmanifest.SocketFlag, defaultEndpoint(), "Local Unix socket or Windows named pipe")

	return command
}

func newPruneHistoryCommand() *cobra.Command {
	var (
		socketPath string
		policy     processwire.HistoryPolicy
	)

	command := &cobra.Command{
		Use:   "prune-history",
		Short: "Apply a retention policy to finished process records",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			err := rcsupervisor.NewClient(socketPath).PruneHistory(command.Context(), policy)
			if err != nil {
				return err
			}

			return json.NewEncoder(command.OutOrStdout()).Encode(processwire.State{})
		},
	}
	command.Flags().StringVar(&socketPath, podmanifest.SocketFlag, defaultEndpoint(), "Local Unix socket or Windows named pipe")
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
			err := rcsupervisor.NewClient(socketPath).Touch(command.Context())
			if err != nil {
				return err
			}

			return json.NewEncoder(command.OutOrStdout()).Encode(processwire.State{})
		},
	}
	command.Flags().StringVar(&socketPath, podmanifest.SocketFlag, defaultEndpoint(), "Local Unix socket or Windows named pipe")

	return command
}

func newActivityCommand() *cobra.Command {
	var socketPath string

	command := &cobra.Command{
		Use:   "activity",
		Short: "Print the last recorded activity as JSON",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			last, err := rcsupervisor.NewClient(socketPath).LastActivity(command.Context())
			if err != nil {
				return err
			}

			activity := processwire.Activity{}
			if !last.IsZero() {
				activity.LastActivity = &last
			}

			return json.NewEncoder(command.OutOrStdout()).Encode(activity)
		},
	}
	command.Flags().StringVar(&socketPath, podmanifest.SocketFlag, defaultEndpoint(), "Local Unix socket or Windows named pipe")

	return command
}

func newStateCommand(action string) *cobra.Command {
	var socketPath string

	command := &cobra.Command{
		Use:   action + " ID",
		Short: action + " one supervised process",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, arguments []string) error {
			client := rcsupervisor.NewClient(socketPath)

			var (
				state processwire.State
				err   error
			)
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
	command.Flags().StringVar(&socketPath, podmanifest.SocketFlag, defaultEndpoint(), "Local Unix socket or Windows named pipe")

	return command
}

func newAttachCommand() *cobra.Command {
	var (
		socketPath string
		clientID   string
		options    processwire.AttachOptions
	)

	command := &cobra.Command{
		Use:   "attach ID",
		Short: "Attach stdin and stdout to a supervised process",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, arguments []string) error {
			return rcsupervisor.NewClient(socketPath).Attach(command.Context(), arguments[0], clientID, command.InOrStdin(), command.OutOrStdout(), options)
		},
	}
	command.Flags().StringVar(&socketPath, podmanifest.SocketFlag, defaultEndpoint(), "Local Unix socket or Windows named pipe")
	command.Flags().StringVar(&clientID, podmanifest.ClientIDFlag, "", "Stable identity for foreground terminal arbitration")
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
			return rcsupervisor.NewClient(socketPath).Logs(command.Context(), arguments[0], command.OutOrStdout())
		},
	}
	command.Flags().StringVar(&socketPath, podmanifest.SocketFlag, defaultEndpoint(), "Local Unix socket or Windows named pipe")

	return command
}

func newResizeCommand() *cobra.Command {
	var (
		socketPath string
		rows       uint16
		columns    uint16
		clientID   string
	)

	command := &cobra.Command{
		Use:   "resize ID",
		Short: "Resize a supervised PTY",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, arguments []string) error {
			return rcsupervisor.NewClient(socketPath).Resize(command.Context(), arguments[0], clientID, rows, columns)
		},
	}
	command.Flags().StringVar(&socketPath, podmanifest.SocketFlag, defaultEndpoint(), "Local Unix socket or Windows named pipe")
	command.Flags().Uint16Var(&rows, "rows", 0, "Terminal rows")
	command.Flags().Uint16Var(&columns, "columns", 0, "Terminal columns")
	command.Flags().StringVar(&clientID, podmanifest.ClientIDFlag, "", "Attach client controlling the shared viewport")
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

			return rcsupervisor.NewClient(address).Ping(ctx)
		}}
	command.Flags().StringVar(&address, "socket", defaultEndpoint(), "Local supervisor endpoint")

	return command
}

func newDiagnosticsCommand() *cobra.Command {
	var address string

	command := &cobra.Command{
		Use:   "diagnostics",
		Short: "Print local supervisor service health and OOM telemetry as JSON",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(command.Context(), 2*time.Second)
			defer cancel()

			diagnostics, err := rcsupervisor.NewClient(address).Diagnostics(ctx)
			if err != nil {
				return err
			}

			encoder := json.NewEncoder(command.OutOrStdout())
			encoder.SetIndent("", "  ")

			err = encoder.Encode(diagnostics)
			if err != nil {
				return fmt.Errorf("encode diagnostics: %w", err)
			}

			return nil
		},
	}
	command.Flags().StringVar(&address, "socket", defaultEndpoint(), "Local supervisor endpoint")

	return command
}

// Read a transcript without exposing a general home-directory file reader.
func newTranscriptCommand() *cobra.Command {
	return &cobra.Command{Use: "transcript PROCESS-ID", Short: "Read a retained process transcript", Args: cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, arguments []string) error {
			processID := arguments[0]
			if filepath.Base(processID) != processID || processID == "." || processID == ".." {
				return errors.New("process ID must be one safe path segment")
			}

			root, err := os.OpenRoot(podlayout.Current().StateDirectory())
			if err != nil {
				return fmt.Errorf("open root: %w", err)
			}

			defer func() { _ = root.Close() }()

			file, err := root.Open(filepath.Join(processID, "transcript.log"))
			if err != nil {
				return fmt.Errorf("open: %w", err)
			}

			defer func() { _ = file.Close() }()

			_, err = io.Copy(command.OutOrStdout(), file)
			if err != nil {
				return fmt.Errorf("copy: %w", err)
			}

			return nil
		}}
}
