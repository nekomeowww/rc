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
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/spf13/cobra"

	"github.com/nekomeowww/rc/enva/pkg/utils"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	rcshell "github.com/nekomeowww/rc/internal/rckube/shell"
	runtime "github.com/nekomeowww/rc/internal/runtime/rckube"
	"github.com/nekomeowww/rc/internal/version"
)

type envaOptions struct {
	directory string
}

func (options *envaOptions) open() (*rcshell.RuntimeEnvironments, error) {
	explicitDir := strings.TrimSpace(options.directory)
	directory := cmp.Or(explicitDir, rcshell.ActivationDirectory())

	environments, err := rcshell.OpenRuntimeEnvironments(directory)
	if err != nil {
		if explicitDir == "" && errors.Is(err, os.ErrNotExist) {
			return rcshell.NewEmptyRuntimeEnvironments(directory), nil
		}

		return nil, err
	}

	return environments, nil
}

type envaListEntry struct {
	Name    string `json:"name"`
	Prefix  string `json:"prefix,omitempty"`
	Active  bool   `json:"active"`
	Default bool   `json:"default"`
}

type envaStatusOutput struct {
	Active  []string        `json:"active"`
	Default string          `json:"default,omitempty"`
	Mounted []envaListEntry `json:"mounted"`
}

// NewEnvaCommand creates the in-Workspace environment CLI ("enva shell",
// "enva run", "enva env", "enva list", "enva status"). It is invoked either
// directly via the "enva" multi-call symlink next to rc-kube or as
// "rc-kube enva".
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
		newEnvaEnvCommand(&options),
		newEnvaListCommand(&options),
		newEnvaStatusCommand(&options),
	)

	return root
}

func newEnvaShellCommand(options *envaOptions) *cobra.Command {
	command := &cobra.Command{
		Use:   "shell [NAME[,NAME...]] [-- SHELL [ARG...]]",
		Short: "Start a subshell with one or more mounted environments active (exit to leave)",
		RunE: func(command *cobra.Command, arguments []string) error {
			environments, err := options.open()
			if err != nil {
				return err
			}

			spec, shellArguments := parseEnvaShellArguments(arguments, command.ArgsLenAtDash())

			argv, childEnv, err := environments.PrepareShell(os.Environ(), spec, shellArguments)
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
		Use:   "run NAME[,NAME...] [--] COMMAND [ARG...]",
		Short: "Run a single command inside one or more mounted environments",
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

func newEnvaEnvCommand(options *envaOptions) *cobra.Command {
	var (
		shell  string
		asJSON bool
	)

	command := &cobra.Command{
		Use:   "env [NAME[,NAME...]]",
		Short: "Print environment variable changes to activate one or more environments",
		Long: "Print the variable exports and unsets required to activate one or more mounted Prefix environments\n" +
			"(comma-separated to stack, later names layer on top of earlier ones). Use with eval, fish source,\n" +
			"PowerShell Invoke-Expression, or --json for scripts and agents.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(command *cobra.Command, arguments []string) error {
			environments, err := options.open()
			if err != nil {
				return err
			}

			var spec string
			if len(arguments) == 1 {
				spec = arguments[0]
			}

			diff, err := environments.ComputeDiff(os.Environ(), spec)
			if err != nil {
				return err
			}

			if asJSON {
				return writeEnvaJSON(command.OutOrStdout(), diff)
			}

			format, err := rcshell.ParseShellFormat(shell)
			if err != nil {
				return err
			}

			_, err = io.WriteString(command.OutOrStdout(), diff.Format(format))
			if err != nil {
				return fmt.Errorf("write string: %w", err)
			}

			return nil
		},
	}
	command.Flags().StringVar(&shell, "shell", string(rcshell.FormatPOSIX), "Shell syntax for exports: posix (sh/bash/zsh), fish, or pwsh")
	command.Flags().BoolVar(&asJSON, "json", false, "Output environment changes as JSON")

	return command
}

func newEnvaListCommand(options *envaOptions) *cobra.Command {
	var asJSON bool

	command := &cobra.Command{
		Use:   "list",
		Short: "List mounted Prefix environments",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			environments, err := options.open()
			if err != nil {
				return err
			}

			active := rcshell.ActiveEnvironments(os.Environ())
			if asJSON {
				return writeEnvaJSON(command.OutOrStdout(), buildEnvaListEntries(environments, active))
			}

			var output strings.Builder

			for _, environment := range environments.Environments() {
				marker := "  "
				if slices.Contains(active, environment.Name) {
					marker = "* "
				}

				fmt.Fprintf(&output, "%s%s\n", marker, environment.Name)
			}

			_, err = io.WriteString(command.OutOrStdout(), output.String())
			if err != nil {
				return fmt.Errorf("write string: %w", err)
			}

			return nil
		},
	}
	command.Flags().BoolVar(&asJSON, "json", false, "Output mounted environments as JSON")

	return command
}

func newEnvaStatusCommand(options *envaOptions) *cobra.Command {
	var asJSON bool

	command := &cobra.Command{
		Use:   "status",
		Short: "Show the active and mounted environments",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			environments, err := options.open()
			if err != nil {
				return err
			}

			active := rcshell.ActiveEnvironments(os.Environ())
			if asJSON {
				if active == nil {
					active = []string{}
				}

				return writeEnvaJSON(command.OutOrStdout(), envaStatusOutput{
					Active:  active,
					Default: environments.Default(),
					Mounted: buildEnvaListEntries(environments, active),
				})
			}

			var output strings.Builder
			fmt.Fprintf(&output, "Active:  %s\n", cmp.Or(strings.Join(active, ","), "(none)"))
			fmt.Fprintf(&output, "Default: %s\n", cmp.Or(environments.Default(), "(none)"))

			mounted := environments.Environments()
			if len(mounted) == 0 {
				output.WriteString("Mounted: (none)\n")
			} else {
				output.WriteString("Mounted:\n")

				for _, environment := range mounted {
					marker := "  "
					if slices.Contains(active, environment.Name) {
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
			if err != nil {
				return fmt.Errorf("write string: %w", err)
			}

			return nil
		},
	}
	command.Flags().BoolVar(&asJSON, "json", false, "Output status as JSON")

	return command
}

func buildEnvaListEntries(environments *rcshell.RuntimeEnvironments, active []string) []envaListEntry {
	defaultName := environments.Default()

	return lo.Map(environments.Environments(), func(environment processwire.EnvironmentActivation, _ int) envaListEntry {
		return envaListEntry{
			Name:    environment.Name,
			Prefix:  environment.Prefix,
			Active:  slices.Contains(active, environment.Name),
			Default: environment.Name == defaultName,
		}
	})
}

func writeEnvaJSON(writer io.Writer, value any) error {
	encoder := json.NewEncoder(writer)
	encoder.SetIndent("", "  ")

	wrapErr := encoder.Encode(value)
	if wrapErr != nil {
		return fmt.Errorf("encode: %w", wrapErr)
	}

	return nil
}

func runEnvaChild(command *cobra.Command, argv, childEnv []string) error {
	executable, err := resolveEnvaExecutable(argv[0], childEnv)
	if err != nil {
		return fmt.Errorf("run: %w", err)
	}

	process := exec.CommandContext(command.Context(), executable, argv[1:]...)
	process.Env = childEnv
	process.Stdin = command.InOrStdin()
	process.Stdout = command.OutOrStdout()
	process.Stderr = command.ErrOrStderr()

	wrapErr := process.Run()
	if wrapErr != nil {
		return fmt.Errorf("run: %w", wrapErr)
	}

	return nil
}

func resolveEnvaExecutable(name string, childEnv []string) (string, error) {
	if strings.ContainsRune(name, filepath.Separator) || (filepath.Separator != '/' && strings.ContainsRune(name, '/')) {
		return name, nil
	}

	_, pathList, _ := utils.LookupEnv(childEnv, "PATH")
	for _, dir := range filepath.SplitList(pathList) {
		if dir == "" {
			continue
		}

		candidate, err := exec.LookPath(filepath.Join(dir, name))
		if err == nil {
			return candidate, nil
		}
	}

	return "", &exec.Error{
		Name: name,
		Err:  exec.ErrNotFound,
	}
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
