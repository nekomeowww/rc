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
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/docker/cli/cli/config"
	"github.com/docker/cli/cli/config/configfile"
	ggcrname "github.com/google/go-containerregistry/pkg/name"
	bkclient "github.com/moby/buildkit/client"
	"github.com/moby/buildkit/session"
	"github.com/moby/buildkit/session/auth/authprovider"
	"github.com/spf13/cobra"

	"github.com/nekomeowww/rc/pkg/envbuilder"
	"github.com/nekomeowww/rc/pkg/envspec"
)

const (
	defaultEnvBuildTerminationLog = "/dev/termination-log"
	defaultEnvBuildSpecEnvVar     = "RC_ENVSPEC_JSON"
	defaultEnvBuildKitAddress     = "tcp://buildkitd.rc-system.svc.cluster.local:1234"
)

type envBuildFlags struct {
	buildKitAddr     string
	envRepo          string
	setupRepo        string
	cacheRepo        string
	osName           string
	arch             string
	lockMode         string
	flatten          bool
	noCache          bool
	insecureRegistry bool
	push             bool
	cacheExport      bool
	cacheImport      bool
	specFile         string
	specEnv          string
	dockerConfigDir  string
	buildSecretsDir  string
	terminationLog   string
	registryCAFile   string
	cacheScope       string
	// registryHosts lists the registries this build reaches, derived from the
	// output repositories and the base image rather than set by a flag.
	registryHosts []string
}

type envBuildRuntimeDeps struct {
	newBuilder func(ctx context.Context, cfg envBuildFlags) (*envbuilder.Builder, []session.Attachable, func(), error)
}

func newEnvBuildCommand() *cobra.Command {
	return newEnvBuildCommandWithDeps(envBuildRuntimeDeps{
		newBuilder: defaultNewEnvBuilder,
	})
}

func newEnvBuildCommandWithDeps(deps envBuildRuntimeDeps) *cobra.Command {
	var flags envBuildFlags

	command := &cobra.Command{
		Use:   "envbuild",
		Short: "Compile an EnvSpec v1 recipe via rootless BuildKit and emit BuildResult termination log",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return runEnvBuild(command.Context(), flags, command.InOrStdin(), command.OutOrStdout(), deps)
		},
	}

	command.Flags().StringVar(&flags.buildKitAddr, "buildkit-addr", defaultEnvBuildKitAddress, "BuildKit daemon address")
	command.Flags().StringVar(&flags.envRepo, "env-repo", "", "Destination OCI repository for the compiled environment image")
	command.Flags().StringVar(&flags.setupRepo, "setup-repo", "", "Optional destination OCI repository prefix for WorkspaceSetup overlays")
	command.Flags().StringVar(&flags.cacheRepo, "cache-repo", "", "Optional destination OCI repository for BuildKit registry cache")
	command.Flags().StringVar(&flags.osName, "os", envspec.PlatformOSLinux, "Target OS (linux, windows, darwin)")
	command.Flags().StringVar(&flags.arch, "arch", envspec.PlatformArchAMD64, "Target CPU architecture (amd64, arm64)")
	command.Flags().StringVar(&flags.lockMode, "lock-mode", string(envspec.LockModeFloating), "Lock resolution mode (floating, frozen)")
	command.Flags().BoolVar(&flags.flatten, "flatten", false, "Fold overlays into the baked image instead of separate WorkspaceSetup artifacts")
	command.Flags().BoolVar(&flags.noCache, "no-cache", false, "Bypass registry HEAD short-circuit and BuildKit cache import")
	command.Flags().BoolVar(&flags.insecureRegistry, "insecure-registry", false, "Allow plain HTTP OCI registry connections")
	command.Flags().BoolVar(&flags.push, "push", true, "Push compiled OCI images to the target registry")
	command.Flags().BoolVar(&flags.cacheExport, "cache-export", true, "Export BuildKit registry cache (mode=max)")
	command.Flags().BoolVar(&flags.cacheImport, "cache-import", true, "Import BuildKit registry cache")
	command.Flags().StringVar(&flags.specFile, "spec-file", "", "Path to canonical EnvSpec v1 JSON file (or '-' for stdin)")
	command.Flags().StringVar(&flags.specEnv, "spec-env", defaultEnvBuildSpecEnvVar, "Environment variable containing canonical EnvSpec v1 JSON when --spec-file is unset")
	command.Flags().StringVar(&flags.dockerConfigDir, "docker-config-dir", "", "Directory containing Docker config.json for OCI registry auth")
	command.Flags().StringVar(&flags.buildSecretsDir, "build-secrets-dir", "", "Directory containing BuildKit secret files keyed by secret ID")
	command.Flags().StringVar(&flags.terminationLog, "termination-log", defaultEnvBuildTerminationLog, "Path to write bounded <=4 KiB BuildResult JSON")
	command.Flags().StringVar(&flags.cacheScope, "cache-scope", "", "Scope that keeps artifact tags, registry cache, and BuildKit cache mounts apart from other scopes")
	command.Flags().StringVar(&flags.registryCAFile, "registry-ca-file", "", "PEM CA bundle trusted in addition to the system pool for registry TLS")

	return command
}

func runEnvBuild(
	ctx context.Context,
	flags envBuildFlags,
	stdin io.Reader,
	stdout io.Writer,
	deps envBuildRuntimeDeps,
) error {
	writeFailure := func(err error, outcome *envbuilder.BuildOutcome) error {
		var res envbuilder.BuildResult
		if outcome != nil {
			res = outcome.BuildResult
		}
		if res.Phase == "" {
			if ctx.Err() != nil {
				res.Phase = envbuilder.BuildPhaseCancelled
			} else {
				res.Phase = envbuilder.BuildPhaseFailed
			}
		}
		if res.Error == "" && err != nil {
			res.Error = err.Error()
		}
		if flags.terminationLog != "" {
			_ = envbuilder.WriteTerminationLog(flags.terminationLog, res)
		}
		return err
	}

	rawSpec, err := readEnvSpecPayload(flags.specFile, flags.specEnv, stdin)
	if err != nil {
		return writeFailure(err, nil)
	}
	spec, err := envspec.ParseJSON(rawSpec)
	if err != nil {
		return writeFailure(err, nil)
	}

	registryPrefix, repoName, err := splitEnvRepository(flags.envRepo)
	if err != nil {
		return writeFailure(err, nil)
	}

	secrets, err := readBuildSecretsDir(flags.buildSecretsDir)
	if err != nil {
		return writeFailure(err, nil)
	}

	flags.registryHosts = registryHostsForBuild(flags, spec)

	builder, sess, cleanup, err := deps.newBuilder(ctx, flags)
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		return writeFailure(err, nil)
	}

	outcome, buildErr := builder.Build(ctx, envbuilder.BuildOptions{
		Spec: spec,
		Target: envspec.CompileTarget{
			OS:       flags.osName,
			Arch:     flags.arch,
			Flatten:  flags.flatten,
			LockMode: envspec.LockMode(flags.lockMode),
		},
		RegistryPrefix: registryPrefix,
		RepoName:       repoName,
		NoCache:        flags.noCache,
		Push:           flags.push,
		CacheExport:    flags.cacheExport,
		CacheImport:    flags.cacheImport,
		CacheScope:     flags.cacheScope,
		Secrets:        secrets,
		Session:        sess,
		ProgressWriter: stdout,
	})
	if buildErr != nil {
		return writeFailure(buildErr, outcome)
	}

	if flags.terminationLog != "" && outcome != nil {
		if err := envbuilder.WriteTerminationLog(flags.terminationLog, outcome.BuildResult); err != nil {
			return fmt.Errorf("write termination log: %w", err)
		}
	}

	return nil
}

func defaultNewEnvBuilder(
	ctx context.Context,
	flags envBuildFlags,
) (*envbuilder.Builder, []session.Attachable, func(), error) {
	if flags.dockerConfigDir != "" {
		if err := os.Setenv("DOCKER_CONFIG", flags.dockerConfigDir); err != nil {
			return nil, nil, nil, fmt.Errorf("set DOCKER_CONFIG: %w", err)
		}
	}

	var craneOpts []envbuilder.CraneOption
	if flags.insecureRegistry {
		craneOpts = append(craneOpts, envbuilder.WithInsecureRegistry())
	}
	if strings.TrimSpace(flags.registryCAFile) != "" {
		craneOpts = append(craneOpts, envbuilder.WithRegistryCAFile(flags.registryCAFile))
	}
	reg := envbuilder.NewCraneRegistryClient(craneOpts...)

	bk, err := bkclient.New(ctx, flags.buildKitAddr)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("connect to buildkitd %q: %w", flags.buildKitAddr, err)
	}

	authCfg, err := newDockerAuthProviderConfig(flags.dockerConfigDir, flags.registryCAFile, flags.registryHosts)
	if err != nil {
		_ = bk.Close()
		return nil, nil, nil, err
	}

	sess := []session.Attachable{authprovider.NewDockerAuthProvider(authCfg)}

	cleanup := func() {
		_ = bk.Close()
	}

	return envbuilder.NewBuilder(reg, envbuilder.NewBuildKitSolver(bk)), sess, cleanup, nil
}

func newDockerAuthProviderConfig(
	dockerConfigDir string,
	registryCAFile string,
	registryHosts []string,
) (authprovider.DockerAuthProviderConfig, error) {
	var cfg *configfile.ConfigFile
	if strings.TrimSpace(dockerConfigDir) != "" {
		loaded, err := config.Load(dockerConfigDir)
		if err != nil {
			return authprovider.DockerAuthProviderConfig{}, fmt.Errorf("load docker config from %q: %w", dockerConfigDir, err)
		}
		cfg = loaded
	} else {
		cfg = config.LoadDefaultConfigFile(os.Stderr)
	}

	authCfg := authprovider.DockerAuthProviderConfig{
		AuthConfigProvider: authprovider.LoadAuthConfig(cfg),
	}
	// BuildKit asks this session for registry tokens, so the token requests
	// must trust the same private CA as the daemon's own registry traffic.
	if strings.TrimSpace(registryCAFile) != "" && len(registryHosts) > 0 {
		authCfg.TLSConfigs = make(map[string]*authprovider.AuthTLSConfig, len(registryHosts))
		for _, host := range registryHosts {
			authCfg.TLSConfigs[host] = &authprovider.AuthTLSConfig{
				RootCAs: []string{registryCAFile},
			}
		}
	}

	return authCfg, nil
}

func readEnvSpecPayload(specFile, specEnv string, stdin io.Reader) ([]byte, error) {
	if specFile != "" {
		if specFile == "-" {
			data, err := io.ReadAll(stdin)
			if err != nil {
				return nil, fmt.Errorf("read envspec from stdin: %w", err)
			}
			return data, nil
		}
		data, err := os.ReadFile(specFile)
		if err != nil {
			return nil, fmt.Errorf("read envspec file %q: %w", specFile, err)
		}
		return data, nil
	}

	if specEnv != "" {
		if val := strings.TrimSpace(os.Getenv(specEnv)); val != "" {
			return []byte(val), nil
		}
	}

	return nil, errors.New("envspec JSON is required via --spec-file or --spec-env")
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

func registryHostsForBuild(flags envBuildFlags, spec *envspec.EnvSpec) []string {
	refs := []string{
		flags.envRepo,
		flags.setupRepo,
		flags.cacheRepo,
	}
	if spec != nil {
		refs = append(refs, spec.Base.Image)
	}

	seen := make(map[string]struct{}, len(refs))
	for _, ref := range refs {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			continue
		}
		parsed, err := ggcrname.ParseReference(ref)
		if err != nil {
			continue
		}
		seen[parsed.Context().RegistryStr()] = struct{}{}
	}

	return slices.Sorted(maps.Keys(seen))
}
