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
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/nekomeowww/rc/internal/common/podlayout"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/rckube/dockerd"
	"github.com/nekomeowww/rc/internal/rckube/gpucdi"
	"github.com/nekomeowww/rc/internal/rckube/module"
	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
)

type runOptions struct {
	container              string
	manifest               string
	socketPath             string
	terminationMessagePath string
}

// newRunCommand returns the rc-kube run subcommand: the entrypoint that runs
// the Modules of one container from the Pod Manifest (design section 6).
//
// TODO: run serves only the Docker sidecar. The runtime container keeps
// rc-kube serve and Device Pods keep serve-device until slice M5 switches
// their entrypoints to run and deletes the old subcommands.
func newRunCommand() *cobra.Command {
	var opts runOptions

	cmd := &cobra.Command{
		Use:   "run --container=NAME --manifest=MANIFEST [-- DAEMON ARGS...]",
		Short: "Run the Modules of one container from the Pod Manifest",
		Long: `Run the Modules that the Pod Manifest turns on for --container, and serve
their table to rc-kube modules on the local endpoint.

For --container=docker, the arguments after "--" are the dockerd command
line. The docker Module checks the decided Docker mode, runs dockerd (at once,
or on the first client connection in lazy mode), and restarts it when it
exits. The command exits non-zero when a Module cannot start.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runModulesOf(cmd, opts, args)
		},
	}

	cmd.Flags().StringVar(&opts.container, podmanifest.ContainerFlag, "", "Pod container whose Modules run")
	cmd.Flags().StringVar(&opts.manifest, podmanifest.ManifestFlag, "", "Base64url-encoded Pod Manifest")
	cmd.Flags().StringVar(&opts.socketPath, "socket", podlayout.Current().Endpoint, "Local Unix socket that serves the Module table")
	cmd.Flags().StringVar(&opts.terminationMessagePath, "termination-message-path", podmanifest.TerminationMessagePath,
		"File the Module table is written to on every Module state change; nothing is written when the file does not exist")

	_ = cmd.MarkFlagRequired(podmanifest.ContainerFlag)
	_ = cmd.MarkFlagRequired(podmanifest.ManifestFlag)

	return cmd
}

func runModulesOf(cmd *cobra.Command, opts runOptions, args []string) error {
	if opts.container != podmanifest.DockerContainerName {
		return fmt.Errorf("rc-kube run serves only --%s=%s; rc-kube serve runs the runtime container", podmanifest.ContainerFlag, podmanifest.DockerContainerName)
	}

	manifest, err := podmanifest.Decode(opts.manifest)
	if err != nil {
		return err
	}

	runner, err := newDockerRunner(manifest, args, dockerDependencies{
		stdout:                 cmd.OutOrStdout(),
		stderr:                 cmd.ErrOrStderr(),
		terminationMessagePath: opts.terminationMessagePath,
	})
	if err != nil {
		return err
	}

	err = ensureTiniInit()
	if err != nil {
		return err
	}

	listener, err := rcsupervisor.Listen(opts.socketPath)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(cmd.Context())
	listed := make(chan error, 1)

	// NOTICE: the listing is not a Module. It only shows the table, so a
	// container without a Supervisor serves it beside the Runner.
	go func() { listed <- rcsupervisor.ServeModules(ctx, listener, runner.Report) }()

	err = runner.Run(cmd.Context())

	cancel()

	return errors.Join(err, <-listed)
}

// dockerDependencies are the process-level inputs of the Docker sidecar
// Modules. Tests replace the Probe Host and the CDI spec path.
type dockerDependencies struct {
	host                   *module.Host
	cdiOutputPath          string
	stdout                 io.Writer
	stderr                 io.Writer
	terminationMessagePath string
}

// newDockerRunner builds the Module table of the Docker sidecar and its
// Runner. It starts nothing.
func newDockerRunner(manifest *podmanifest.Manifest, daemon []string, deps dockerDependencies) (*module.Runner, error) {
	if manifest.Docker == nil {
		return nil, errors.New("the Pod Manifest has no docker entry for the Docker sidecar")
	}

	if len(daemon) == 0 {
		return nil, errors.New("rc-kube run --container=docker needs the dockerd command line after --")
	}

	table := []module.Registration{
		{
			Name:      gpucdi.ModuleName,
			Container: podmanifest.DockerContainerName,
			Enabled: func(m *podmanifest.Manifest) bool {
				return m.Docker != nil && m.Docker.GPU != ""
			},
			New: func(env module.Env) (module.Module, error) {
				return gpucdi.NewModule()(gpucdi.NewModuleParams{
					Mode:       env.Manifest.Docker.GPU,
					OutputPath: deps.cdiOutputPath,
				})
			},
		},
		{
			Name:      dockerd.ModuleName,
			Container: podmanifest.DockerContainerName,
			Requires:  []module.Name{gpucdi.ModuleName},
			Enabled:   func(m *podmanifest.Manifest) bool { return m.Docker != nil },
			// The Module restarts dockerd itself (decision R7), so a
			// dockerd crash never ends the sidecar run.
			AfterRunning: module.FailureReported,
			// The Module bounds the first dockerd start by its ready
			// timeout; this only catches a Module that hangs.
			StartTimeout: 2 * dockerd.DefaultReadyTimeout,
			New: func(env module.Env) (module.Module, error) {
				return dockerd.NewModule()(dockerd.NewModuleParams{
					Config: env.Manifest.Docker,
					Daemon: daemon,
					Health: env.ReportHealth,
					Stdout: deps.stdout,
					Stderr: deps.stderr,
				})
			},
		},
	}

	opts := []module.RunnerOption{module.WithTerminationMessagePath(deps.terminationMessagePath)}
	if deps.host != nil {
		opts = append(opts, module.WithProbeHost(deps.host))
	}

	runner, err := module.NewRunner(podmanifest.DockerContainerName, manifest, table, opts...)
	if err != nil {
		return nil, fmt.Errorf("build the Docker sidecar Module table: %w", err)
	}

	return runner, nil
}
