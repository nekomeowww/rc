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
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/fslayer"
	"github.com/nekomeowww/rc/enva/pkg/registry"
	"github.com/nekomeowww/rc/enva/pkg/report"
	"github.com/nekomeowww/rc/enva/pkg/utils"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/pkg/filecopy"
)

// errEmptyPrefix is returned by checkPrefix when a replay left the directory
// of a Prefix environment empty.
var errEmptyPrefix = errors.New("the EnvSpec left the Prefix environment's directory empty")

// applyResultFile is where `env apply` writes its result, next to the
// config, unless --result names another file or --termination-log is set.
const applyResultFile = "apply-result.json"

// seedMarker is the file, relative to the target, that records that
// `env seed` has seeded it.
const seedMarker = ".rc/seeded"

// envRegistry reads from and pushes to OCI registries.
type envRegistry interface {
	builder.RegistryClient
	builder.ImagePusher
}

// envRegistries opens the OCI registries of builder configs: the network
// boundary of the env commands.
type envRegistries interface {
	// Open returns a client that authenticates with the default keychain.
	Open(cfg *builder.Config) (envRegistry, error)
	// OpenToPush returns a client that authenticates with the push
	// credentials of cfg.Registry, for the capture stages that push.
	OpenToPush(cfg *builder.Config) (envRegistry, error)
}

func newEnvCommand() *cobra.Command {
	command := &cobra.Command{
		Use:    podmanifest.EnvSubcommand,
		Short:  "Apply, build, and propose Workspace environments",
		Hidden: true,
	}
	registries := remoteRegistries{}
	command.AddCommand(
		newEnvApplyCommand(registries),
		newEnvSeedCommand(),
		newEnvProposeCommand("/"),
		// The run stage owns its container and stops what a step leaves.
		// NOTICE: what a step writes under a mount point is lost, including
		// files the kubelet mounts over the image such as /etc/hosts and
		// /etc/resolv.conf; the built image keeps the base image's version.
		newEnvBuildCommand(registries, builder.RunShellStep, fslayer.MountPoints),
	)

	return command
}

func newEnvApplyCommand(registries envRegistries) *cobra.Command {
	var (
		configFile     string
		resultFile     string
		terminationLog string
		markerFile     string
		prefix         string
	)

	command := &cobra.Command{
		Use:   "apply",
		Short: "Replay the EnvSpec of a builder config on this host",
		Long: "Replay the EnvSpec of a builder config on this host, printing the progress of every step " +
			"as JSON lines and writing the result, with the derived activation, as JSON. " +
			"With --marker, a replay that succeeded once is not run again.",
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			if markerFile != "" {
				_, err := os.Stat(markerFile)
				if err == nil {
					return nil
				}
			}

			cfg, err := readBuilderConfig(configFile)
			if err != nil {
				return err
			}
			// A config may name a scratch home, such as for an environment
			// that keeps no writes outside its own directory.
			if cfg.HomeDir != "" {
				err := os.MkdirAll(cfg.HomeDir, 0o755)
				if err != nil {
					return fmt.Errorf("create home %s: %w", cfg.HomeDir, err)
				}
			}

			opts := builder.NewOptionsFromConfig(cfg)

			opts.Secrets, err = cfg.ReadBuildSecrets()
			if err != nil {
				return err
			}
			// Apply runs where rc-kube serves, so a step must not stop the
			// processes of the Workspace.
			opts.RunStep = builder.RunHostStep
			opts.ProgressWriter = command.OutOrStdout()
			opts.LogWriter = command.ErrOrStderr()
			// Apply only fetches Dev Container Features, so it never reads
			// the push credentials of the capture stages.
			reg, err := registries.Open(cfg)
			if err != nil {
				return err
			}

			b, err := builder.New(reg, nil)
			if err != nil {
				return err
			}

			// Steps find the directory of a Prefix environment in
			// RC_ENV_PREFIX, wherever the replay runs.
			if prefix != "" {
				opts.StepEnv = utils.MergeEnv(os.Environ(), map[string]string{processwire.PrefixVariable: prefix})
			}

			result, err := b.Apply(command.Context(), opts)
			if err == nil && prefix != "" {
				err = checkPrefix(prefix)
				if err != nil {
					if errors.Is(err, errEmptyPrefix) {
						result.FailureReason = report.ApplyFailureReasonEmptyPrefix
					}

					result.Error = err.Error()
				}
			}

			if result != nil { //nolint:nestif // legacy multi-step branch
				// A build Pod mounts the config read-only and reads the result
				// from the termination log, so the default file is only
				// written without one.
				if resultFile != "" || terminationLog == "" {
					path := cmp.Or(resultFile, filepath.Join(filepath.Dir(configFile), applyResultFile))

					writeErr := writeJSONFile(path, result)
					if writeErr != nil {
						return errors.Join(err, writeErr)
					}
				}

				if terminationLog != "" {
					applyReport := result.Report()

					writeErr := report.WriteApplyTerminationLog(terminationLog, applyReport)
					if writeErr != nil {
						return errors.Join(err, writeErr)
					}
					// The whole result ends the output, which the controller
					// reads when the termination log could not hold the
					// activation. Nothing is printed after it.
					writeErr = report.WriteApplyResultRecord(command.OutOrStdout(), applyReport)
					if writeErr != nil {
						return errors.Join(err, writeErr)
					}
				}
			}

			if err != nil || markerFile == "" {
				return err
			}

			return writeMarker(markerFile)
		},
	}
	command.Flags().StringVar(&configFile, processwire.EnvConfigFlag, "", "Path to the builder config JSON")
	command.Flags().StringVar(&resultFile, processwire.EnvResultFlag, "", "Path to write the result JSON (default "+applyResultFile+" next to the config, unless --termination-log is set)")
	command.Flags().StringVar(&terminationLog, processwire.EnvTerminationLogFlag, "", "Path to also write the result JSON without the overlays, at most 4 KiB, such as "+defaultTerminationLog+
		"; the whole result then ends the output, and an activation too large for the termination log is only there")
	command.Flags().StringVar(&prefix, processwire.EnvPrefixFlag, "", "Directory of the Prefix environment, exported to the steps as "+processwire.PrefixVariable+", which the replay must not leave empty")
	command.Flags().StringVar(&markerFile, processwire.EnvMarkerFlag, "", "File that records a successful replay; the replay is skipped while it exists")
	_ = command.MarkFlagRequired(processwire.EnvConfigFlag)

	return command
}

// checkPrefix returns errEmptyPrefix when the directory of a Prefix
// environment holds nothing but the bookkeeping of a volume and of rc:
// lost+found and .rc.
func checkPrefix(prefix string) error {
	entries, err := os.ReadDir(prefix)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read prefix %s: %w", prefix, err)
	}

	for _, entry := range entries {
		if entry.Name() != "lost+found" && entry.Name() != ".rc" {
			return nil
		}
	}

	return fmt.Errorf("%w: %s", errEmptyPrefix, prefix)
}

func newEnvSeedCommand() *cobra.Command {
	var (
		source string
		target string
	)

	command := &cobra.Command{
		Use:   "seed",
		Short: "Copy the home of an image into an empty home volume once",
		Long: "Copy the contents of --from into --to and write " + seedMarker + " under --to. " +
			"A target with the marker is never seeded again, so later changes to the home are kept.",
		Args: cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			marker := filepath.Join(target, filepath.FromSlash(seedMarker))

			_, err := os.Stat(marker)
			if err == nil {
				return nil
			}

			entries, err := os.ReadDir(source)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("read seed source: %w", err)
			}

			for _, entry := range entries {
				err := copyEntry(filepath.Join(source, entry.Name()), target)
				if err != nil {
					return fmt.Errorf("seed %s: %w", entry.Name(), err)
				}
			}

			return writeMarker(marker)
		},
	}
	command.Flags().StringVar(&source, processwire.EnvSeedSourceFlag, "", "Directory to copy from, such as the home of the image")
	command.Flags().StringVar(&target, processwire.EnvSeedTargetFlag, "", "Directory to copy into, such as the mounted home volume")
	_ = command.MarkFlagRequired(processwire.EnvSeedSourceFlag)
	_ = command.MarkFlagRequired(processwire.EnvSeedTargetFlag)

	return command
}

// copyEntry copies the file or directory tree at source into the existing
// directory target, keeping modes and symbolic links.
func copyEntry(source, target string) error {
	reader, writer := io.Pipe()
	go func() {
		writer.CloseWithError(filecopy.Pack(writer, source))
	}()

	err := filecopy.Unpack(reader, target)
	_ = reader.CloseWithError(err)

	return err
}

// writeMarker creates the empty marker file at path and its directory.
func writeMarker(path string) error {
	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}

	err = os.WriteFile(path, nil, 0o644)
	if err != nil {
		return fmt.Errorf("write marker %s: %w", path, err)
	}

	return nil
}

// readBuilderConfig reads and validates the builder config at path.
// Unknown fields fail, so a misspelled field is not silently ignored.
func readBuilderConfig(path string) (*builder.Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read builder config: %w", err)
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	cfg := new(builder.Config)

	err = decoder.Decode(cfg)
	if err != nil {
		return nil, fmt.Errorf("decode builder config %s: %w", path, err)
	}

	err = cfg.Validate()
	if err != nil {
		return nil, fmt.Errorf("builder config %s: %w", path, err)
	}

	return cfg, nil
}

// remoteRegistries opens the registries a builder config names.
//
// TODO: trust a registry CA and allow plain HTTP registries once
// builder.RegistryConfig carries them, when the Environment controller
// renders distribution.image.caBundleRef into the config.
type remoteRegistries struct{}

func (remoteRegistries) Open(*builder.Config) (envRegistry, error) {
	return registry.New()
}

func (remoteRegistries) OpenToPush(cfg *builder.Config) (envRegistry, error) {
	var opts []registry.Option

	if cfg.Registry != nil && cfg.Registry.PushCredentialsFile != "" {
		// NOTICE: registry.WithDockerConfigDir reads config.json in a
		// directory, as the Docker CLI does, so the credentials file must
		// be mounted under that name.
		if name := filepath.Base(cfg.Registry.PushCredentialsFile); name != "config.json" {
			return nil, errors.New("registry.pushCredentialsFile " + cfg.Registry.PushCredentialsFile + ": must be named config.json")
		}

		opts = append(opts, registry.WithDockerConfigDir(filepath.Dir(cfg.Registry.PushCredentialsFile)))
	}

	return registry.New(opts...)
}

// writeJSONFile writes v to path as JSON, creating its directory.
func writeJSONFile(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode %s: %w", filepath.Base(path), err)
	}
	// The next stage may run as another user.
	err = os.MkdirAll(filepath.Dir(path), 0o755)
	if err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}

	err = os.WriteFile(path, data, 0o644)
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}

	return nil
}
