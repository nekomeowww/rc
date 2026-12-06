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
	"cmp"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	runtime "github.com/nekomeowww/rc/internal/rckube"
	"github.com/nekomeowww/rc/internal/version"
)

type envaOptions struct {
	directory string
}

func (options *envaOptions) open() (*runtime.RuntimeEnvironments, error) {
	directory := cmp.Or(strings.TrimSpace(options.directory), runtime.ActivationDirectory())

	return runtime.OpenRuntimeEnvironments(directory)
}

// NewEnvaCommand creates the in-Workspace environment CLI ("enva shell",
// "enva run", "enva list", "enva status"). It is invoked either directly via
// the "enva" multi-call symlink next to rc-kube or as "rc-kube enva".
func NewEnvaCommand() *cobra.Command {
	var options envaOptions
	root := &cobra.Command{
		Use:           runtime.EnvaName,
		Short:         "Enter or run commands in mounted Workspace environments",
		Version:       version.Version,
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.PersistentFlags().StringVar(&options.directory, "dir", "", "Activation directory containing activation.json (defaults to $RC_ENV_DIR or the runtime default)")
	root.AddCommand(
		newEnvaShellCommand(&options),
		newEnvaRunCommand(&options),
		newEnvaListCommand(&options),
		newEnvaStatusCommand(&options),
	)

	return root
}

func newEnvaShellCommand(options *envaOptions) *cobra.Command {
	command := &cobra.Command{
		Use:   "shell [NAME] [-- SHELL [ARG...]]",
		Short: "Start a subshell with a mounted environment active (exit to leave)",
		RunE: func(command *cobra.Command, arguments []string) error {
			environments, err := options.open()
			if err != nil {
				return err
			}
			name, shellArguments := parseEnvaShellArguments(arguments, command.ArgsLenAtDash())
			argv, childEnv, err := environments.PrepareShell(os.Environ(), name, shellArguments)
			if err != nil {
				return err
			}

			return runEnvaChild(command, argv, childEnv)
		},
	}
	command.Flags().SetInterspersed(false)

	return command
}

func newEnvaRunCommand(options *envaOptions) *cobra.Command {
	command := &cobra.Command{
		Use:   "run NAME [--] COMMAND [ARG...]",
		Short: "Run a single command inside a mounted environment",
		Args:  cobra.MinimumNArgs(2),
		RunE: func(command *cobra.Command, arguments []string) error {
			environments, err := options.open()
			if err != nil {
				return err
			}
			argv := arguments[1:]
			if len(argv) > 0 && argv[0] == "--" {
				argv = argv[1:]
			}
			if len(argv) == 0 {
				return fmt.Errorf("missing command after environment name %q", arguments[0])
			}
			childEnv, err := environments.BuildEnvironment(os.Environ(), arguments[0])
			if err != nil {
				return err
			}

			return runEnvaChild(command, argv, childEnv)
		},
	}
	command.Flags().SetInterspersed(false)

	return command
}

func newEnvaListCommand(options *envaOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List mounted Prefix environments",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			environments, err := options.open()
			if err != nil {
				return err
			}
			active := runtime.ActiveEnvironment(os.Environ())
			var output strings.Builder
			for _, environment := range environments.Environments() {
				marker := "  "
				if environment.Name == active {
					marker = "* "
				}
				fmt.Fprintf(&output, "%s%s\n", marker, environment.Name)
			}
			_, err = io.WriteString(command.OutOrStdout(), output.String())

			return err
		},
	}
}

func newEnvaStatusCommand(options *envaOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the active and mounted environments",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			environments, err := options.open()
			if err != nil {
				return err
			}
			active := runtime.ActiveEnvironment(os.Environ())
			var output strings.Builder
			fmt.Fprintf(&output, "Active:  %s\n", cmp.Or(active, "(none)"))
			fmt.Fprintf(&output, "Default: %s\n", cmp.Or(environments.Default(), "(none)"))

			mounted := environments.Environments()
			if len(mounted) == 0 {
				output.WriteString("Mounted: (none)\n")
			} else {
				output.WriteString("Mounted:\n")
				for _, environment := range mounted {
					marker := "  "
					if environment.Name == active {
						marker = "* "
					}
					if environment.Prefix != "" {
						fmt.Fprintf(&output, "%s%s (%s)\n", marker, environment.Name, environment.Prefix)
					} else {
						fmt.Fprintf(&output, "%s%s\n", marker, environment.Name)
					}
				}
			}
			_, err = io.WriteString(command.OutOrStdout(), output.String())

			return err
		},
	}
}

func runEnvaChild(command *cobra.Command, argv, childEnv []string) error {
	process := exec.CommandContext(command.Context(), argv[0], argv[1:]...)
	process.Env = childEnv
	process.Stdin = command.InOrStdin()
	process.Stdout = command.OutOrStdout()
	process.Stderr = command.ErrOrStderr()

	return process.Run()
}

func parseEnvaShellArguments(arguments []string, dash int) (string, []string) {
	if dash == 0 {
		return "", arguments
	}
	if dash > 0 {
		return arguments[0], arguments[dash:]
	}
	if len(arguments) == 0 {
		return "", nil
	}
	if arguments[0] == "--" {
		return "", arguments[1:]
	}
	rest := arguments[1:]
	if len(rest) > 0 && rest[0] == "--" {
		rest = rest[1:]
	}

	return arguments[0], rest
}
