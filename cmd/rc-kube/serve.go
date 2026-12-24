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
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/nekomeowww/rc/internal/common/podlayout"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/datad/dataplane"
	lifecycleactions "github.com/nekomeowww/rc/internal/rckube/actions"
	"github.com/nekomeowww/rc/internal/rckube/editsession"
	"github.com/nekomeowww/rc/internal/rckube/module"
	"github.com/nekomeowww/rc/internal/rckube/opsserver"
	rcshell "github.com/nekomeowww/rc/internal/rckube/shell"
	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
)

// Supported `rc-kube serve` feature flag groups:
//   - Supervisor (serve_supervisor.go): --socket, --health-listen, --state-dir, --transcript-scope, --stop-grace, --max-transcript-bytes
//   - Runtime    (serve_runtime.go):    --initialize-actions, --services, --activation-file, --edit-session
//   - DataPlane  (internal/datad/dataplane): --execd-listen, --data-plane-listen, --ssh-listen, --spiffe-socket, --spiffe-credential-dir, --gateway-spiffe-id, --data-plane-insecure
//   - Modules:  --manifest (owns the DataPlane flags), --termination-message-path
type serveOptions struct {
	supervisor supervisorOptions
	runtime    runtimeOptions
	dataPlane  dataplane.Options

	manifest               string
	terminationMessagePath string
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
	opts.addFlags(command.Flags())

	return command
}

func (o *serveOptions) addFlags(flags *pflag.FlagSet) {
	o.supervisor.addFlags(flags)
	o.runtime.addFlags(flags)
	o.dataPlane.AddFlags(flags)
	flags.StringVar(&o.manifest, podmanifest.ManifestFlag, "",
		"Base64url-encoded Pod Manifest; it is the only source of the Data Plane settings and cannot be combined with the Data Plane flags")
	flags.StringVar(&o.terminationMessagePath, "termination-message-path", podmanifest.TerminationMessagePath,
		"File the Module table is written to on every Module state change; nothing is written when the file does not exist")
}

// resolveManifest returns the Pod Manifest of --manifest, or the one the
// legacy flags describe. The two never mix: there is no silent precedence.
func (o *serveOptions) resolveManifest(flags *pflag.FlagSet) (*podmanifest.Manifest, error) {
	if o.manifest == "" {
		manifest := &podmanifest.Manifest{APIVersion: podmanifest.APIVersion}
		o.dataPlane.AddToManifest(manifest)

		return manifest, nil
	}

	if owned := dataplane.ChangedFlags(flags); len(owned) > 0 {
		return nil, fmt.Errorf("--%s owns the Data Plane settings; remove %s", podmanifest.ManifestFlag, strings.Join(owned, ", "))
	}

	return podmanifest.Decode(o.manifest)
}

func runServe(command *cobra.Command, opts serveOptions) error {
	err := ensureContainerInit()
	if err != nil {
		return err
	}

	manifest, err := opts.resolveManifest(command.Flags())
	if err != nil {
		return err
	}
	// NOTICE: PrepareServices is not a Module. It must run before anything
	// else, so no other process inherits the service values Kubernetes
	// placed in the environment, and its result configures the Supervisor
	// that the Supervisor and Data Plane Modules share.
	services, err := rcsupervisor.PrepareServices(opts.runtime.encodedServices)
	if err != nil {
		return err
	}

	err = os.MkdirAll(podlayout.Current().Workspace, 0o755)
	if err != nil {
		return fmt.Errorf("mkdir all: %w", err)
	}

	runner, err := newServeRunner(opts, manifest, serveDependencies{
		services: services,
		stdout:   command.OutOrStdout(),
		stderr:   command.ErrOrStderr(),
	})
	if err != nil {
		return err
	}

	return runner.Run(command.Context())
}

// serveDependencies are the process-level inputs of the serve Modules.
type serveDependencies struct {
	services []processwire.Service
	stdout   io.Writer
	stderr   io.Writer
}

// newServeRunner builds the Module table of the runtime container and its
// Runner. It starts nothing.
func newServeRunner(opts serveOptions, manifest *podmanifest.Manifest, deps serveDependencies) (*module.Runner, error) {
	native := podlayout.Current()
	activationDirectory := filepath.Join(native.Run, rcshell.ActivationDirectoryName)

	supervisorOptions := []rcsupervisor.Option{
		rcsupervisor.WithRoots(native.Home, native.Workspace, native.Run),
		rcsupervisor.WithMaxTranscriptBytes(opts.supervisor.maxTranscriptBytes),
		rcsupervisor.WithServices(deps.services, deps.stderr),
	}
	if opts.runtime.activationFile != "" {
		supervisorOptions = append(supervisorOptions, rcsupervisor.WithShellActivation(activationDirectory))
	}

	supervisor := rcsupervisor.New(opts.supervisor.stateDirectory, opts.supervisor.stopGrace, supervisorOptions...)

	// runner is set before Run, which is the first caller of these closures.
	var runner *module.Runner

	dataPlaneListener := func(name module.Name, address func(*podmanifest.DataPlane) string, newModule func() func(dataplane.NewListenerModuleParams) (*dataplane.ListenerModule, error)) module.Registration {
		return module.Registration{
			Name:      name,
			Container: podmanifest.RuntimeContainerName,
			Requires:  []module.Name{rcsupervisor.ModuleName, dataplane.IdentityModuleName},
			Enabled: func(m *podmanifest.Manifest) bool {
				return m.DataPlane != nil && address(m.DataPlane) != ""
			},
			New: func(env module.Env) (module.Module, error) {
				identity, _ := module.Dependency[*dataplane.IdentityModule](env, dataplane.IdentityModuleName)

				return newModule()(dataplane.NewListenerModuleParams{
					Address:    address(env.Manifest.DataPlane),
					Identity:   identity,
					Insecure:   env.Manifest.InsecureDataPlane(),
					Supervisor: supervisor,
					Layout:     native,
				})
			},
		}
	}

	// NOTICE: every Module here keeps the zero AfterRunning policy,
	// FailureEndsRun: a failure after Running ends serve and the kubelet
	// restarts the container, as rc-kube serve did before Modules. The Data
	// Plane listeners are Feature Modules but keep it too, because they have
	// no restart of their own; FailureReported is for Feature Modules that
	// restart their daemon, such as Docker (slice M3).
	//
	// The table order is the start order wherever Requires leaves a choice.
	// It keeps the order rc-kube serve had before Modules: activation, edit
	// session baseline, initialize actions, the Data Plane identity, the
	// Supervisor, the Data Plane listeners, and the health listener.
	table := []module.Registration{
		{
			Name:      rcshell.ModuleName,
			Container: podmanifest.RuntimeContainerName,
			Core:      true,
			Required:  true,
			Enabled:   func(*podmanifest.Manifest) bool { return opts.runtime.activationFile != "" },
			New: func(module.Env) (module.Module, error) {
				executableDir, err := resolveExecutableDir()
				if err != nil {
					return nil, err
				}

				return rcshell.NewModule()(rcshell.NewModuleParams{
					ActivationFile: opts.runtime.activationFile,
					Directory:      activationDirectory,
					RCPath:         executableDir,
				})
			},
		},
		{
			Name:      editsession.ModuleName,
			Container: podmanifest.RuntimeContainerName,
			Core:      true,
			Required:  true,
			Enabled:   func(*podmanifest.Manifest) bool { return opts.runtime.editSession },
			New: func(module.Env) (module.Module, error) {
				return editsession.NewModule()(editsession.NewModuleParams{
					Home:          native.Home,
					TrackedPrefix: os.Getenv(processwire.PrefixVariable),
				})
			},
		},
		{
			Name:      lifecycleactions.ModuleName,
			Container: podmanifest.RuntimeContainerName,
			Requires:  []module.Name{rcshell.ModuleName, editsession.ModuleName},
			Core:      true,
			Required:  true,
			// NOTICE: no start timeout. Initialize actions run user work of
			// unknown length, and rc-kube serve never bounded them.
			Enabled: func(*podmanifest.Manifest) bool { return opts.runtime.initializeActions != "" },
			New: func(module.Env) (module.Module, error) {
				return lifecycleactions.NewModule()(lifecycleactions.NewModuleParams{
					EncodedActions: opts.runtime.initializeActions,
					Stdout:         deps.stdout,
					Stderr:         deps.stderr,
				})
			},
		},
		{
			Name:      dataplane.IdentityModuleName,
			Container: podmanifest.RuntimeContainerName,
			Enabled: func(m *podmanifest.Manifest) bool {
				return m.DataPlane != nil && !m.InsecureDataPlane()
			},
			New: func(env module.Env) (module.Module, error) {
				return dataplane.NewIdentityModule()(dataplane.NewIdentityModuleParams{Config: env.Manifest.DataPlane})
			},
		},
		{
			Name:      rcsupervisor.ModuleName,
			Container: podmanifest.RuntimeContainerName,
			Requires:  []module.Name{lifecycleactions.ModuleName},
			Core:      true,
			Required:  true,
			New: func(module.Env) (module.Module, error) {
				return rcsupervisor.NewModule()(rcsupervisor.NewModuleParams{
					Supervisor:      supervisor,
					SocketPath:      opts.supervisor.socketPath,
					StateDirectory:  opts.supervisor.stateDirectory,
					TranscriptScope: opts.supervisor.transcriptScope,
					Modules:         func() podmanifest.ModuleReport { return runner.Report() },
				})
			},
		},
		dataPlaneListener(dataplane.ExecdModuleName, func(d *podmanifest.DataPlane) string { return d.ExecdListen }, dataplane.NewExecdModule),
		dataPlaneListener(dataplane.EnvdModuleName, func(d *podmanifest.DataPlane) string { return d.EnvdListen }, dataplane.NewEnvdModule),
		dataPlaneListener(dataplane.SSHModuleName, func(d *podmanifest.DataPlane) string { return d.SSHListen }, dataplane.NewSSHModule),
		{
			Name:      opsserver.ModuleName,
			Container: podmanifest.RuntimeContainerName,
			Core:      true,
			Required:  true,
			Enabled:   func(*podmanifest.Manifest) bool { return opts.supervisor.healthListen != "" },
			New: func(module.Env) (module.Module, error) {
				return opsserver.NewModule()(opsserver.NewModuleParams{
					Address: opts.supervisor.healthListen,
					Ready:   func() bool { return runner.Ready() },
				})
			},
		},
	}

	var err error

	runner, err = module.NewRunner(podmanifest.RuntimeContainerName, manifest, table,
		module.WithTerminationMessagePath(opts.terminationMessagePath))
	if err != nil {
		return nil, fmt.Errorf("build the rc-kube serve Module table: %w", err)
	}

	return runner, nil
}
