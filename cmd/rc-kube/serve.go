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
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/nekomeowww/bo"
	"github.com/spf13/cobra"

	"github.com/nekomeowww/rc/internal/common/lifecycle"
	"github.com/nekomeowww/rc/internal/common/podlayout"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/datad/dataplane"
	lifecycleactions "github.com/nekomeowww/rc/internal/rckube/actions"
	"github.com/nekomeowww/rc/internal/rckube/editsession"
	rcshell "github.com/nekomeowww/rc/internal/rckube/shell"
	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
	"github.com/nekomeowww/rc/pkg/opshttp"
)

// Supported `rc-kube serve` feature flag groups:
//   - Supervisor (serve_supervisor.go): --socket, --health-listen, --state-dir, --transcript-scope, --stop-grace, --max-transcript-bytes
//   - Runtime    (serve_runtime.go):    --initialize-actions, --services, --activation-file, --edit-session
//   - DataPlane  (serve_dataplane.go):  --execd-listen, --data-plane-listen, --ssh-listen, --spiffe-socket, --gateway-spiffe-id, --data-plane-insecure
type serveOptions struct {
	supervisor supervisorOptions
	runtime    runtimeOptions
	dataPlane  dataplane.Options
}

func newServeCommand() *cobra.Command {
	var opts serveOptions

	command := &cobra.Command{
		Use:   "serve",
		Short: "Run the Workspace process supervisor",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return runServe(command, opts)
		},
	}
	flags := command.Flags()
	opts.supervisor.addFlags(flags)
	opts.runtime.addFlags(flags)
	opts.dataPlane.AddFlags(flags)

	return command
}

func runServe(command *cobra.Command, opts serveOptions) error {
	err := ensureContainerInit()
	if err != nil {
		return err
	}
	// Before anything else runs, so no other process inherits the
	// service values Kubernetes placed in the environment.
	services, err := rcsupervisor.PrepareServices(opts.runtime.encodedServices)
	if err != nil {
		return err
	}
	// Before the initialize actions and the supervisor, so every
	// process started without a shell inherits the Home and default
	// activations.
	activationDirectory := filepath.Join(podlayout.Current().Run, rcshell.ActivationDirectoryName)

	if opts.runtime.activationFile != "" {
		executableDir, err := resolveExecutableDir()
		if err != nil {
			return err
		}

		var activationOptions []rcshell.ActivationOption
		if executableDir != "" {
			activationOptions = append(activationOptions, rcshell.WithRCPath(executableDir))
		}

		err = rcshell.PrepareActivation(opts.runtime.activationFile, activationDirectory, activationOptions...)
		if err != nil {
			return err
		}
	}
	// An edit session starts from a snapshot of its files, which
	// `env propose` compares with its end.
	if opts.runtime.editSession {
		tracking := editsession.NewSessionTracking(
			podlayout.Current().Home,
			editsession.WithTrackedPrefix(os.Getenv(processwire.PrefixVariable)),
		)

		err := editsession.PrepareSessionBaseline(editsession.BaselineFile(), tracking)
		if err != nil {
			return err
		}
	}

	err = os.MkdirAll(podlayout.Current().Workspace, 0o755)
	if err != nil {
		return fmt.Errorf("mkdir all: %w", err)
	}

	if opts.runtime.initializeActions != "" {
		actions, err := lifecycle.Decode(opts.runtime.initializeActions)
		if err != nil {
			return err
		}

		err = lifecycleactions.Run(command.Context(), actions, nil, command.OutOrStdout(), command.ErrOrStderr())
		if err != nil {
			return err
		}
	}

	err = rcsupervisor.PrepareTranscriptScope(opts.supervisor.stateDirectory, opts.supervisor.transcriptScope)
	if err != nil {
		return err
	}

	native := podlayout.Current()

	supervisorOptions := []rcsupervisor.Option{
		rcsupervisor.WithRoots(native.Home, native.Workspace, native.Run),
		rcsupervisor.WithMaxTranscriptBytes(opts.supervisor.maxTranscriptBytes),
		rcsupervisor.WithServices(services, command.ErrOrStderr()),
	}
	if opts.runtime.activationFile != "" {
		supervisorOptions = append(supervisorOptions, rcsupervisor.WithShellActivation(activationDirectory))
	}

	supervisor := rcsupervisor.New(opts.supervisor.stateDirectory, opts.supervisor.stopGrace, supervisorOptions...)

	err = supervisor.RecoverHistory(time.Now())
	if err != nil {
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

	cleanupDataPlane, err := opts.dataPlane.Register(command.Context(), supervisor, native, addServer)
	if err != nil {
		return err
	}
	defer cleanupDataPlane()

	supervisorServer := rcsupervisor.NewServer(supervisor)

	if opts.supervisor.healthListen != "" {
		opsServer := opshttp.New(
			opts.supervisor.healthListen,
			opshttp.WithReadinessCheck(supervisorServer.Ready),
		)

		addServer(opsServer.Start)
	}

	addServer(func(ctx context.Context) error {
		return supervisorServer.Serve(ctx, opts.supervisor.socketPath)
	})

	app.Start()
	serveErrMu.Lock()
	err = serveErr
	serveErrMu.Unlock()

	return err
}
