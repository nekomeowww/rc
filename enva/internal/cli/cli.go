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
	"github.com/nekomeowww/rc/enva/pkg/utils"

	"github.com/spf13/cobra"

	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/fslayer"
)

const (
	defaultTerminationLog = "/dev/termination-log"
	defaultWorkDir        = "/var/run/rc/setup"
	prepareFile           = "prepare.json"
	runFile               = "run.json"
	// preparedDir and outputDir sit under the work dir.
	// The controller mounts them as separate volumes: prepared is read-only
	// in the run stage, which runs user code as root.
	preparedDir = "prepared"
	outputDir   = "output"
)

type flagValues struct {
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

// registryClient reads from and pushes to OCI registries.
type registryClient interface {
	builder.RegistryClient
	builder.ImagePusher
}

type runtimeDeps struct {
	newRegistry func(flags flagValues) (registryClient, error)
	runStep     builder.StepRunner
}

// NewCommand returns the enva command, whose subcommands are the
// stages of a WorkspaceSetupJob Pod.
func NewCommand() *cobra.Command {
	return newCommand(runtimeDeps{
		newRegistry: newRegistryClient,
		runStep:     builder.RunShellStep,
	})
}

// newCommand builds `enva`, whose subcommands are the
// stages of a WorkspaceSetupJob Pod. Each stage runs in its own container and
// passes its results to the next through the shared work dir, so the user's
// setup steps never share a container with registry credentials.
func newCommand(deps runtimeDeps) *cobra.Command {
	var flags flagValues

	command := &cobra.Command{
		Use:   "enva",
		Short: "Build an EnvSpec v1 recipe in place and push it as one layer on its base image",
		Args:  cobra.NoArgs,
	}
	command.PersistentFlags().StringVar(&flags.workDir, "work-dir", defaultWorkDir,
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
			return runPrepareStage(command, flags, deps)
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
			return runRunStage(command, flags, deps)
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
			return runPublishStage(command, flags, deps)
		},
	}
	registryFlags(publish)
	publish.Flags().StringVar(&flags.terminationLog, "termination-log", defaultTerminationLog, "Path to write bounded <=4 KiB BuildResult JSON")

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

// runPrepareStage records its result, including a failure, in the work dir
// and returns an error only when it cannot write it.
func runPrepareStage(command *cobra.Command, flags flagValues, deps runtimeDeps) error {
	prepared, err := prepareBuild(command, flags, deps)
	if err != nil && prepared == nil {
		prepared = &builder.PrepareResult{
			Error: err.Error(),
		}
	}
	if err != nil {
		_, _ = fmt.Fprintf(command.ErrOrStderr(), "prepare failed: %v\n", err)
	}

	return writeStageFile(preparedPath(flags, prepareFile), prepared)
}

func prepareBuild(command *cobra.Command, flags flagValues, deps runtimeDeps) (*builder.PrepareResult, error) {
	spec, err := readEnvSpec(flags, command.InOrStdin())
	if err != nil {
		return nil, err
	}
	opts, err := builderOptions(flags, spec, command)
	if err != nil {
		return nil, err
	}
	reg, err := deps.newRegistry(flags)
	if err != nil {
		return nil, err
	}

	return builder.New(reg, reg).Prepare(command.Context(), opts)
}

// runRunStage records its result, including a failing step, in the work
// dir and returns an error only when it cannot write it.
func runRunStage(command *cobra.Command, flags flagValues, deps runtimeDeps) error {
	var prepared builder.PrepareResult
	if err := readStageFile(preparedPath(flags, prepareFile), &prepared); err != nil {
		return err
	}
	if !prepared.NeedsRun() {
		return nil
	}

	run, err := runBuild(command, flags, deps, &prepared)
	if err != nil && run == nil {
		run = &builder.RunResult{
			Error: err.Error(),
		}
	}
	if err != nil {
		_, _ = fmt.Fprintf(command.ErrOrStderr(), "setup failed: %v\n", err)
	}

	return writeStageFile(outputPath(flags, runFile), run)
}

func runBuild(
	command *cobra.Command,
	flags flagValues,
	deps runtimeDeps,
	prepared *builder.PrepareResult,
) (*builder.RunResult, error) {
	spec, err := readEnvSpec(flags, command.InOrStdin())
	if err != nil {
		return nil, err
	}
	opts, err := builderOptions(flags, spec, command)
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

	// The run stage holds no registry credentials and needs none.
	return builder.New(nil, nil).Run(command.Context(), opts, prepared)
}

func runPublishStage(command *cobra.Command, flags flagValues, deps runtimeDeps) error {
	outcome, err := publishBuild(command, flags, deps)
	res := report.BuildResult{
		Outcome: report.OutcomeFailed,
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

func publishBuild(command *cobra.Command, flags flagValues, deps runtimeDeps) (*builder.PublishResult, error) {
	var prepared builder.PrepareResult
	if err := readStageFile(preparedPath(flags, prepareFile), &prepared); err != nil {
		return nil, err
	}
	// run.json comes from output/, which the root run stage controls, so it is
	// opened like the layers: only as a regular file inside output/.
	run, err := readRunResult(outputPath(flags, ""))
	if err != nil {
		return nil, err
	}

	spec, err := readEnvSpec(flags, command.InOrStdin())
	if err != nil {
		return nil, err
	}
	opts, err := builderOptions(flags, spec, command)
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

func builderOptions(flags flagValues, spec *envspec.EnvSpec, command *cobra.Command) (builder.Options, error) {
	opts := builder.Options{
		Spec:            spec,
		LockMode:        envspec.LockMode(flags.lockMode),
		NoCache:         flags.noCache,
		CacheScope:      flags.cacheScope,
		PreparedDir:     filepath.Join(flags.workDir, preparedDir),
		OutputDir:       filepath.Join(flags.workDir, outputDir),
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

func newRegistryClient(flags flagValues) (registryClient, error) {
	var opts []registry.Option
	if flags.dockerConfigDir != "" {
		opts = append(opts, registry.WithDockerConfigDir(flags.dockerConfigDir))
	}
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

func readEnvSpec(flags flagValues, stdin io.Reader) (*envspec.EnvSpec, error) {
	raw, err := readEnvSpecPayload(flags.specFile, stdin)
	if err != nil {
		return nil, err
	}

	return envspec.ParseJSON(raw)
}

func preparedPath(flags flagValues, name string) string {
	return filepath.Join(flags.workDir, preparedDir, name)
}

func outputPath(flags flagValues, name string) string {
	return filepath.Join(flags.workDir, outputDir, name)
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

// readRunResult reads run.json from the output dir, or returns nil when the
// run stage never wrote it.
func readRunResult(outputDir string) (*builder.RunResult, error) {
	f, err := builder.OpenOutputFile(outputDir, runFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s from the previous stage: %w", runFile, err)
	}
	defer func() {
		_ = f.Close()
	}()

	run := new(builder.RunResult)
	if err := json.NewDecoder(f).Decode(run); err != nil {
		return nil, fmt.Errorf("decode %s: %w", runFile, err)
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
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	if err := utils.CopyFile(filepath.Join(dir, "enva"), executable, 0o755); err != nil {
		return fmt.Errorf("copy enva into %s: %w", dir, err)
	}

	return nil
}
