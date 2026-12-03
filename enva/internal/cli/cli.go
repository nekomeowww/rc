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

package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/nekomeowww/rc/enva/pkg/registry"
	"github.com/nekomeowww/rc/enva/pkg/report"

	"github.com/spf13/cobra"

	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/fslayer"
)

const (
	defaultEnvaTerminationLog = "/dev/termination-log"
	defaultEnvaWorkDir        = "/var/run/rc/setup"
	envaPrepareFile           = "prepare.json"
	envaRunFile               = "run.json"
	// envaPreparedDir and envaOutputDir sit under the work dir.
	// The controller mounts them as separate volumes: prepared is read-only
	// in the run stage, which runs user code as root.
	envaPreparedDir = "prepared"
	envaOutputDir   = "output"
)

type envaFlags struct {
	workDir          string
	envRepo          string
	setupRepo        string
	toolsDir         string
	lockMode         string
	noCache          bool
	insecureRegistry bool
	specFile         string
	dockerConfigDir  string
	buildSecretsDir  string
	terminationLog   string
	registryCAFile   string
	cacheScope       string
	root             string
	skipMounts       bool
}

// envaRegistry reads from and pushes to OCI registries.
type envaRegistry interface {
	builder.RegistryClient
	builder.ImagePusher
}

type envaRuntimeDeps struct {
	newRegistry func(flags envaFlags) (envaRegistry, error)
	runStep     builder.StepRunner
}

// NewCommand returns the enva command, whose subcommands are the
// stages of a WorkspaceSetupJob Pod.
func NewCommand() *cobra.Command {
	return newEnvaCommandWithDeps(envaRuntimeDeps{
		newRegistry: defaultEnvaRegistry,
		runStep:     builder.ShellStepRunner,
	})
}

// newEnvaCommandWithDeps builds `enva`, whose subcommands are the
// stages of a WorkspaceSetupJob Pod. Each stage runs in its own container and
// passes its results to the next through the shared work dir, so the user's
// setup steps never share a container with registry credentials.
func newEnvaCommandWithDeps(deps envaRuntimeDeps) *cobra.Command {
	var flags envaFlags

	command := &cobra.Command{
		Use:   "enva",
		Short: "Build an EnvSpec v1 recipe in place and push it as one layer on its base image",
		Args:  cobra.NoArgs,
	}
	command.PersistentFlags().StringVar(&flags.workDir, "work-dir", defaultEnvaWorkDir,
		"Directory holding the prepared/ and output/ directories the stages share")
	command.PersistentFlags().StringVar(&flags.specFile, "spec-file", "", "Path to canonical EnvSpec v1 JSON file (or '-' for stdin)")

	registryFlags := func(c *cobra.Command) {
		c.Flags().StringVar(&flags.envRepo, "env-repo", "", "Destination OCI repository for the environment image")
		c.Flags().BoolVar(&flags.insecureRegistry, "insecure-registry", false, "Allow plain HTTP OCI registry connections")
		c.Flags().StringVar(&flags.dockerConfigDir, "docker-config-dir", "", "Directory containing Docker config.json for OCI registry auth")
		c.Flags().StringVar(&flags.registryCAFile, "registry-ca-file", "", "PEM CA bundle trusted in addition to the system pool for registry TLS")
	}

	prepare := &cobra.Command{
		Use:   "prepare",
		Short: "Resolve the build key, look the image up in the registry, and pre-fetch features",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return runEnvaPrepare(command, flags, deps)
		},
	}
	registryFlags(prepare)
	prepare.Flags().StringVar(&flags.lockMode, "lock-mode", string(envspec.LockModeFloating), "Lock resolution mode (floating, frozen)")
	prepare.Flags().BoolVar(&flags.noCache, "no-cache", false, "Build even when the registry already holds the image")
	prepare.Flags().StringVar(&flags.cacheScope, "cache-scope", "", "Scope that keeps artifact tags apart from other scopes")
	prepare.Flags().StringVar(&flags.setupRepo, "setup-repo", "", "Repository prefix built overlays are pushed under (default <env-repo prefix>/setups)")
	prepare.Flags().StringVar(&flags.toolsDir, "tools-dir", builder.DefaultToolsDir, "Directory holding the pixi and proto binaries that build overlays")

	run := &cobra.Command{
		Use:   "run",
		Short: "Run the setup steps as root in this container and capture what they changed",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return runEnvaRun(command, flags, deps)
		},
	}
	run.Flags().StringVar(&flags.buildSecretsDir, "build-secrets-dir", "", "Directory containing build secret files keyed by secret ID")
	run.Flags().StringVar(&flags.root, "root", "/", "Root filesystem the steps change")
	run.Flags().BoolVar(&flags.skipMounts, "skip-mounts", true, "Skip the mount points in /proc/self/mountinfo when capturing")
	_ = run.Flags().MarkHidden("root")
	_ = run.Flags().MarkHidden("skip-mounts")

	publish := &cobra.Command{
		Use:   "publish",
		Short: "Push the captured layer on the base image and write the BuildResult termination log",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return runEnvaPublish(command, flags, deps)
		},
	}
	registryFlags(publish)
	publish.Flags().StringVar(&flags.terminationLog, "termination-log", defaultEnvaTerminationLog, "Path to write bounded <=4 KiB BuildResult JSON")

	install := &cobra.Command{
		Use:   "install DIRECTORY",
		Short: "Copy this enva into DIRECTORY for a container whose image lacks it",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, arguments []string) error {
			return installSelf(arguments[0])
		},
	}

	command.AddCommand(prepare, run, publish, install)

	return command
}

// runEnvaPrepare records its result, including a failure, in the work dir
// and returns an error only when it cannot write it.
func runEnvaPrepare(command *cobra.Command, flags envaFlags, deps envaRuntimeDeps) error {
	prepared, err := prepareEnva(command, flags, deps)
	if err != nil && prepared == nil {
		prepared = &builder.PreparedBuild{
			Error: err.Error(),
		}
	}
	if err != nil {
		_, _ = fmt.Fprintf(command.ErrOrStderr(), "prepare failed: %v\n", err)
	}

	return writeStageFile(preparedPath(flags, envaPrepareFile), prepared)
}

func prepareEnva(command *cobra.Command, flags envaFlags, deps envaRuntimeDeps) (*builder.PreparedBuild, error) {
	spec, err := readEnvSpec(flags, command.InOrStdin())
	if err != nil {
		return nil, err
	}
	opts, err := inPlaceOptions(flags, spec, command)
	if err != nil {
		return nil, err
	}
	reg, err := deps.newRegistry(flags)
	if err != nil {
		return nil, err
	}

	return builder.New(reg, reg).Prepare(command.Context(), opts)
}

// runEnvaRun records its result, including a failing step, in the work
// dir and returns an error only when it cannot write it.
func runEnvaRun(command *cobra.Command, flags envaFlags, deps envaRuntimeDeps) error {
	var prepared builder.PreparedBuild
	if err := readStageFile(preparedPath(flags, envaPrepareFile), &prepared); err != nil {
		return err
	}
	if !prepared.NeedsRun() {
		return nil
	}

	run, err := runEnvaSteps(command, flags, deps, &prepared)
	if err != nil && run == nil {
		run = &builder.SetupRun{
			Error: err.Error(),
		}
	}
	if err != nil {
		_, _ = fmt.Fprintf(command.ErrOrStderr(), "setup failed: %v\n", err)
	}

	return writeStageFile(outputPath(flags, envaRunFile), run)
}

func runEnvaSteps(
	command *cobra.Command,
	flags envaFlags,
	deps envaRuntimeDeps,
	prepared *builder.PreparedBuild,
) (*builder.SetupRun, error) {
	spec, err := readEnvSpec(flags, command.InOrStdin())
	if err != nil {
		return nil, err
	}
	opts, err := inPlaceOptions(flags, spec, command)
	if err != nil {
		return nil, err
	}
	opts.Secrets, err = readBuildSecretsDir(flags.buildSecretsDir)
	if err != nil {
		return nil, err
	}
	opts.Root = flags.root
	opts.RunStep = deps.runStep
	opts.StepEnv = os.Environ()
	opts.LogWriter = command.ErrOrStderr()
	if flags.skipMounts {
		opts.Skip, err = mountPointsToSkip()
		if err != nil {
			return nil, err
		}
	}

	return builder.RunSetup(command.Context(), opts, prepared)
}

func runEnvaPublish(command *cobra.Command, flags envaFlags, deps envaRuntimeDeps) error {
	outcome, err := publishEnva(command, flags, deps)
	res := report.BuildResult{
		Phase: report.BuildPhaseFailed,
	}
	if outcome != nil {
		res = outcome.BuildResult
	}
	if err != nil && res.Error == "" {
		res.Error = err.Error()
	}
	if flags.terminationLog != "" {
		if writeErr := report.WriteTerminationLog(flags.terminationLog, res); writeErr != nil {
			return errors.Join(err, fmt.Errorf("write termination log: %w", writeErr))
		}
	}

	return err
}

func publishEnva(command *cobra.Command, flags envaFlags, deps envaRuntimeDeps) (*builder.BuildOutcome, error) {
	var prepared builder.PreparedBuild
	if err := readStageFile(preparedPath(flags, envaPrepareFile), &prepared); err != nil {
		return nil, err
	}
	// run.json comes from output/, which the root run stage controls, so it is
	// opened like the layers: only as a regular file inside output/.
	run, err := readSetupRun(outputPath(flags, ""))
	if err != nil {
		return nil, err
	}

	spec, err := readEnvSpec(flags, command.InOrStdin())
	if err != nil {
		return nil, err
	}
	opts, err := inPlaceOptions(flags, spec, command)
	if err != nil {
		return nil, err
	}
	var b *builder.Builder
	if prepared.NeedsRun() {
		reg, err := deps.newRegistry(flags)
		if err != nil {
			return nil, err
		}
		b = builder.New(reg, reg)
	}

	return b.Publish(command.Context(), opts, &prepared, run)
}

func inPlaceOptions(flags envaFlags, spec *envspec.EnvSpec, command *cobra.Command) (builder.Options, error) {
	opts := builder.Options{
		Spec:            spec,
		LockMode:        envspec.LockMode(flags.lockMode),
		NoCache:         flags.noCache,
		CacheScope:      flags.cacheScope,
		PreparedDir:     filepath.Join(flags.workDir, envaPreparedDir),
		OutputDir:       filepath.Join(flags.workDir, envaOutputDir),
		SetupRepository: flags.setupRepo,
		ToolsDir:        flags.toolsDir,
		ProgressWriter:  command.OutOrStdout(),
	}
	if strings.TrimSpace(flags.envRepo) != "" {
		prefix, repo, err := splitEnvRepository(flags.envRepo)
		if err != nil {
			return opts, err
		}
		opts.RegistryPrefix = prefix
		opts.RepoName = repo
	}

	return opts, nil
}

func defaultEnvaRegistry(flags envaFlags) (envaRegistry, error) {
	if flags.dockerConfigDir != "" {
		if err := os.Setenv("DOCKER_CONFIG", flags.dockerConfigDir); err != nil {
			return nil, fmt.Errorf("set DOCKER_CONFIG: %w", err)
		}
	}

	var opts []registry.Option
	if flags.insecureRegistry {
		opts = append(opts, registry.WithInsecure())
	}
	if strings.TrimSpace(flags.registryCAFile) != "" {
		opts = append(opts, registry.WithCAFile(flags.registryCAFile))
	}

	return registry.New(opts...), nil
}

// mountPointsToSkip lists this container's mount points, which hold kernel
// filesystems, Kubernetes-managed files, rc-kube, the work dir, and secrets
// rather than what the setup installed.
//
// NOTICE: what a step writes under a mount point is lost, including files
// the kubelet mounts over the image such as /etc/hosts, /etc/resolv.conf,
// and /etc/hostname; the built image keeps the base image's version.
func mountPointsToSkip() ([]string, error) {
	return fslayer.MountPoints()
}

func readEnvSpec(flags envaFlags, stdin io.Reader) (*envspec.EnvSpec, error) {
	raw, err := readEnvSpecPayload(flags.specFile, stdin)
	if err != nil {
		return nil, err
	}

	return envspec.ParseJSON(raw)
}

func preparedPath(flags envaFlags, name string) string {
	return filepath.Join(flags.workDir, envaPreparedDir, name)
}

func outputPath(flags envaFlags, name string) string {
	return filepath.Join(flags.workDir, envaOutputDir, name)
}

func writeStageFile(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode %s: %w", filepath.Base(path), err)
	}
	// The next stage may run as another user.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}

	return nil
}

func readStageFile(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s from the previous stage: %w", filepath.Base(path), err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("decode %s: %w", filepath.Base(path), err)
	}

	return nil
}

// readSetupRun reads run.json from the output dir, or returns nil when the
// run stage never wrote it.
func readSetupRun(outputDir string) (*builder.SetupRun, error) {
	f, err := builder.OpenOutputFile(outputDir, envaRunFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s from the previous stage: %w", envaRunFile, err)
	}
	defer func() {
		_ = f.Close()
	}()

	run := new(builder.SetupRun)
	if err := json.NewDecoder(f).Decode(run); err != nil {
		return nil, fmt.Errorf("decode %s: %w", envaRunFile, err)
	}

	return run, nil
}

func readEnvSpecPayload(specFile string, stdin io.Reader) ([]byte, error) {
	switch specFile {
	case "":
		return nil, errors.New("envspec JSON is required via --spec-file")
	case "-":
		data, err := io.ReadAll(stdin)
		if err != nil {
			return nil, fmt.Errorf("read envspec from stdin: %w", err)
		}
		return data, nil
	default:
		data, err := os.ReadFile(specFile)
		if err != nil {
			return nil, fmt.Errorf("read envspec file %q: %w", specFile, err)
		}
		return data, nil
	}
}

func splitEnvRepository(envRepo string) (string, string, error) {
	trimmed := strings.Trim(strings.TrimSpace(envRepo), "/")
	if trimmed == "" {
		return "", "", errors.New("--env-repo must not be empty")
	}
	if prefix, repo, ok := strings.Cut(trimmed, "/envs/"); ok && prefix != "" && repo != "" {
		return prefix, repo, nil
	}
	lastSlash := strings.LastIndex(trimmed, "/")
	if lastSlash <= 0 || lastSlash == len(trimmed)-1 {
		return "", "", fmt.Errorf("--env-repo %q must include registry host and repository name", envRepo)
	}

	return trimmed[:lastSlash], trimmed[lastSlash+1:], nil
}

func readBuildSecretsDir(dir string) (map[string][]byte, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, nil
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read build secrets directory %q: %w", dir, err)
	}
	secrets := make(map[string][]byte, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		// NOTICE: a Kubernetes Secret volume holds each key as a symlink
		// into ..data, itself a symlink to a hidden timestamped directory.
		// Skipping dot names and following links with os.Stat reads each
		// key once. Reference:
		// https://github.com/kubernetes/kubernetes/blob/v1.31.0/pkg/volume/util/atomic_writer.go
		if strings.HasPrefix(name, ".") {
			continue
		}
		fullPath := filepath.Join(dir, name)
		info, err := os.Stat(fullPath)
		if err != nil {
			return nil, fmt.Errorf("stat build secret %q: %w", name, err)
		}
		if info.IsDir() {
			continue
		}
		data, err := os.ReadFile(fullPath)
		if err != nil {
			return nil, fmt.Errorf("read build secret %q: %w", name, err)
		}
		secrets[name] = data
	}

	return secrets, nil
}

// installSelf copies the running enva into dir. The run stage executes
// in the user's base image, which has no enva of its own.
func installSelf(dir string) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve enva executable: %w", err)
	}
	src, err := os.Open(executable)
	if err != nil {
		return fmt.Errorf("open %s: %w", executable, err)
	}
	defer func() {
		_ = src.Close()
	}()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	dst, err := os.OpenFile(filepath.Join(dir, "enva"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return fmt.Errorf("create enva in %s: %w", dir, err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return fmt.Errorf("copy enva: %w", err)
	}

	return dst.Close()
}
