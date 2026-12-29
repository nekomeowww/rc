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
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	credwire "github.com/nekomeowww/rc/internal/common/credentials"
	"github.com/nekomeowww/rc/internal/common/podlayout"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/datad/dataplane"
	lifecycleactions "github.com/nekomeowww/rc/internal/rckube/actions"
	rckubecreds "github.com/nekomeowww/rc/internal/rckube/credentials"
	"github.com/nekomeowww/rc/internal/rckube/editsession"
	"github.com/nekomeowww/rc/internal/rckube/module"
	"github.com/nekomeowww/rc/internal/rckube/opsserver"
	rcshell "github.com/nekomeowww/rc/internal/rckube/shell"
	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
)

// runtimeOptions are the flags of the core Modules of the runtime container
// (rc-kube run --container=rc-kube). They are not Pod Manifest settings:
// the manifest holds Feature entries, and these configure the Supervisor,
// the health listener, and the per-Workspace steps that run before it.
type runtimeOptions struct {
	healthListen       string
	stateDirectory     string
	transcriptScope    string
	stopGrace          time.Duration
	maxTranscriptBytes int64

	initializeActions   string
	encodedServices     string
	activationFile      string
	credentialsManifest string
	credentialsStaged   string
	editSession         bool
}

// defaultStopGrace is the default --stop-grace: how long the Supervisor
// waits for a service or process to stop before it ends the process tree.
const defaultStopGrace = 10 * time.Second

// runtimeFlagNames lists the flags of runtimeOptions, so rc-kube run can
// reject them for the other containers.
var runtimeFlagNames = []string{
	podmanifest.HealthListenFlag,
	podmanifest.StateDirectoryFlag,
	podmanifest.TranscriptScopeFlag,
	podmanifest.StopGraceFlag,
	podmanifest.MaxTranscriptBytesFlag,
	podmanifest.InitializeActionsFlag,
	podmanifest.ServicesFlag,
	processwire.ActivationFileFlag,
	credwire.ManifestFlag,
	credwire.StagedDirFlag,
	processwire.EditSessionFlag,
}

func (o *runtimeOptions) addFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.healthListen, podmanifest.HealthListenFlag, "",
		"Optional TCP address for the HTTP /healthz probe listener (for example :18080)")
	fs.StringVar(&o.transcriptScope, podmanifest.TranscriptScopeFlag, "",
		"Persistent target identity used to discard inherited transcript copies")
	fs.StringVar(&o.stateDirectory, podmanifest.StateDirectoryFlag, podlayout.Current().StateDirectory(),
		"Persistent process state directory")
	fs.DurationVar(&o.stopGrace, podmanifest.StopGraceFlag, defaultStopGrace,
		"Process stop grace period before forced tree termination")
	fs.Int64Var(&o.maxTranscriptBytes, podmanifest.MaxTranscriptBytesFlag, 64<<20,
		"Maximum durable bytes retained per process; zero disables")
	fs.StringVar(&o.initializeActions, podmanifest.InitializeActionsFlag, "",
		"Lifecycle actions run in the runtime container before readiness")
	fs.StringVar(&o.encodedServices, podmanifest.ServicesFlag, "",
		"Base64url-encoded resident services to keep running")
	fs.StringVar(&o.activationFile, processwire.ActivationFileFlag, "",
		"JSON runtime activation file whose scripts enva and new shells use")
	fs.StringVar(&o.credentialsManifest, credwire.ManifestFlag, "",
		"JSON Workspace credentials staging manifest materialized at runtime startup")
	fs.StringVar(&o.credentialsStaged, credwire.StagedDirFlag, credwire.StagedMountPath,
		"Memory-backed tmpfs directory for materialized Workspace credential copies")
	fs.BoolVar(&o.editSession, processwire.EditSessionFlag, false,
		"Snapshot the files of an environment edit session when it starts, for env propose")
}

// runRuntimeContainer runs the Modules of the runtime container: the
// Supervisor and its core Modules, and the Data Plane Modules of the
// manifest. The Supervisor serves the Module table on its own socket.
func runRuntimeContainer(cmd *cobra.Command, opts runOptions, manifest *podmanifest.Manifest, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("rc-kube run --%s=%s takes no arguments after --", podmanifest.ContainerFlag, podmanifest.RuntimeContainerName)
	}

	err := ensureContainerInit()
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

	native := podlayout.Current()

	var workspaceAliases []rckubecreds.MaterializedLink

	if opts.runtime.credentialsManifest != "" {
		stagedManifest, stageErr := rckubecreds.LoadManifest(opts.runtime.credentialsManifest)
		if stageErr != nil {
			return stageErr
		}

		workspaceAliases, stageErr = rckubecreds.Stage(native.Home, opts.runtime.credentialsStaged, stagedManifest)
		if stageErr != nil {
			return stageErr
		}
	} else {
		_ = rckubecreds.PruneStale(native.Home)
	}

	runner, err := newRuntimeRunner(opts, manifest, runtimeDependencies{
		services:         services,
		workspaceAliases: workspaceAliases,
		stdout:           cmd.OutOrStdout(),
		stderr:           cmd.ErrOrStderr(),
	})
	if err != nil {
		return err
	}

	return runner.Run(cmd.Context())
}

// runtimeDependencies are the process-level inputs of the runtime container
// Modules.
type runtimeDependencies struct {
	services         []processwire.Service
	workspaceAliases []rckubecreds.MaterializedLink
	stdout           io.Writer
	stderr           io.Writer
}

// newRuntimeRunner builds the Module table of the runtime container and its
// Runner. It starts nothing.
func newRuntimeRunner(opts runOptions, manifest *podmanifest.Manifest, deps runtimeDependencies) (*module.Runner, error) {
	native := podlayout.Current()
	activationDirectory := filepath.Join(native.Run, rcshell.ActivationDirectoryName)
	runtime := opts.runtime

	supervisorOptions := []rcsupervisor.Option{
		rcsupervisor.WithRoots(native.Home, native.Workspace, native.Run),
		rcsupervisor.WithMaxTranscriptBytes(runtime.maxTranscriptBytes),
		rcsupervisor.WithServices(deps.services, deps.stderr),
		rcsupervisor.WithWorkspaceAliases(deps.workspaceAliases),
	}
	if runtime.activationFile != "" {
		supervisorOptions = append(supervisorOptions, rcsupervisor.WithShellActivation(activationDirectory))
	}

	supervisor := rcsupervisor.New(runtime.stateDirectory, runtime.stopGrace, supervisorOptions...)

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
			StopTimeout: dataPlaneStopShare,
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
	// FailureEndsRun: a failure after Running ends the run and the kubelet
	// restarts the container, as rc-kube did before Modules. The Data Plane
	// listeners are Feature Modules but keep it too, because they have no
	// restart of their own; FailureReported is for Feature Modules that
	// restart their daemon, such as Docker.
	//
	// The table order is the start order wherever Requires leaves a choice.
	// It keeps the order rc-kube had before Modules: activation, edit
	// session baseline, initialize actions, the Data Plane identity, the
	// Supervisor, the Data Plane listeners, and the health listener.
	table := []module.Registration{
		{
			Name:        rcshell.ModuleName,
			Container:   podmanifest.RuntimeContainerName,
			StopTimeout: startOnlyStopShare,
			Core:        true,
			Required:    true,
			Enabled:     func(*podmanifest.Manifest) bool { return runtime.activationFile != "" },
			New: func(module.Env) (module.Module, error) {
				executableDir, err := resolveExecutableDir()
				if err != nil {
					return nil, err
				}

				return rcshell.NewModule()(rcshell.NewModuleParams{
					ActivationFile: runtime.activationFile,
					Directory:      activationDirectory,
					RCPath:         executableDir,
				})
			},
		},
		{
			Name:        editsession.ModuleName,
			Container:   podmanifest.RuntimeContainerName,
			StopTimeout: startOnlyStopShare,
			Core:        true,
			Required:    true,
			Enabled:     func(*podmanifest.Manifest) bool { return runtime.editSession },
			New: func(module.Env) (module.Module, error) {
				return editsession.NewModule()(editsession.NewModuleParams{
					Home:          native.Home,
					TrackedPrefix: os.Getenv(processwire.PrefixVariable),
				})
			},
		},
		{
			Name:        lifecycleactions.ModuleName,
			Container:   podmanifest.RuntimeContainerName,
			StopTimeout: startOnlyStopShare,
			Requires:    []module.Name{rcshell.ModuleName, editsession.ModuleName},
			Core:        true,
			Required:    true,
			// NOTICE: no start timeout. Initialize actions run user work of
			// unknown length, and rc-kube never bounded them.
			Enabled: func(*podmanifest.Manifest) bool { return runtime.initializeActions != "" },
			New: func(module.Env) (module.Module, error) {
				return lifecycleactions.NewModule()(lifecycleactions.NewModuleParams{
					EncodedActions: runtime.initializeActions,
					Stdout:         deps.stdout,
					Stderr:         deps.stderr,
				})
			},
		},
		{
			Name:        dataplane.IdentityModuleName,
			Container:   podmanifest.RuntimeContainerName,
			StopTimeout: startOnlyStopShare,
			Enabled: func(m *podmanifest.Manifest) bool {
				return m.DataPlane != nil && !m.InsecureDataPlane()
			},
			New: func(env module.Env) (module.Module, error) {
				return dataplane.NewIdentityModule()(dataplane.NewIdentityModuleParams{Config: env.Manifest.DataPlane})
			},
		},
		{
			Name:        rcsupervisor.ModuleName,
			Container:   podmanifest.RuntimeContainerName,
			StopTimeout: supervisor.StopTimeout(),
			Requires:    []module.Name{lifecycleactions.ModuleName},
			Core:        true,
			Required:    true,
			New: func(module.Env) (module.Module, error) {
				return rcsupervisor.NewModule()(rcsupervisor.NewModuleParams{
					Supervisor:      supervisor,
					SocketPath:      opts.socketPath,
					StateDirectory:  runtime.stateDirectory,
					TranscriptScope: runtime.transcriptScope,
					Modules:         func() podmanifest.ModuleReport { return runner.Report() },
				})
			},
		},
		dataPlaneListener(dataplane.ExecdModuleName, func(d *podmanifest.DataPlane) string { return d.ExecdListen }, dataplane.NewExecdModule),
		dataPlaneListener(dataplane.EnvdModuleName, func(d *podmanifest.DataPlane) string { return d.EnvdListen }, dataplane.NewEnvdModule),
		dataPlaneListener(dataplane.SSHModuleName, func(d *podmanifest.DataPlane) string { return d.SSHListen }, dataplane.NewSSHModule),
		{
			Name:        opsserver.ModuleName,
			Container:   podmanifest.RuntimeContainerName,
			StopTimeout: opsServerStopShare,
			Core:        true,
			Required:    true,
			Enabled:     func(*podmanifest.Manifest) bool { return runtime.healthListen != "" },
			New: func(module.Env) (module.Module, error) {
				return opsserver.NewModule()(opsserver.NewModuleParams{
					Address: runtime.healthListen,
					Ready:   func() bool { return runner.Ready() },
				})
			},
		},
	}

	var err error

	runner, err = module.NewRunner(podmanifest.RuntimeContainerName, manifest, table,
		module.WithTerminationMessagePath(opts.terminationMessagePath),
		module.WithStopTimeout(podmanifest.RuntimeStopBudget))
	if err != nil {
		return nil, fmt.Errorf("build the runtime container Module table: %w", err)
	}

	return runner, nil
}
