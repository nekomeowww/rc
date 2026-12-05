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
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/fslayer"
	"github.com/nekomeowww/rc/enva/pkg/registry"
	"github.com/nekomeowww/rc/enva/pkg/report"
	"github.com/nekomeowww/rc/enva/pkg/utils"
	"github.com/nekomeowww/rc/internal/execution"
)

// errEmptyPrefix is returned by checkPrefix when a replay left the directory
// of a Prefix environment empty.
var errEmptyPrefix = errors.New("the EnvSpec left the Prefix environment's directory empty")

// applyResultFile is where `env apply` writes its result, next to the
// config, unless --result names another file or --termination-log is set.
const applyResultFile = "apply-result.json"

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
		Use:    "env",
		Short:  "Apply, build, and propose Workspace environments",
		Hidden: true,
	}
	registries := remoteRegistries{}
	command.AddCommand(
		newEnvApplyCommand(registries),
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
	var configFile string
	var resultFile string
	var terminationLog string
	var prefix string
	command := &cobra.Command{
		Use:   "apply",
		Short: "Replay the EnvSpec of a builder config on this host",
		Long: "Replay the EnvSpec of a builder config on this host, printing the progress of every step " +
			"as JSON lines and writing the result, with the derived activation, as JSON.",
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			cfg, err := readBuilderConfig(configFile)
			if err != nil {
				return err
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
				opts.StepEnv = utils.MergeEnv(os.Environ(), map[string]string{execution.PrefixVariable: prefix})
			}
			result, err := b.Apply(command.Context(), opts)
			if err == nil && prefix != "" {
				if err = checkPrefix(prefix); err != nil {
					if errors.Is(err, errEmptyPrefix) {
						result.FailureReason = report.ApplyFailureReasonEmptyPrefix
					}
					result.Error = err.Error()
				}
			}
			if result != nil {
				// A build Pod mounts the config read-only and reads the result
				// from the termination log, so the default file is only
				// written without one.
				if resultFile != "" || terminationLog == "" {
					path := cmp.Or(resultFile, filepath.Join(filepath.Dir(configFile), applyResultFile))
					if writeErr := writeJSONFile(path, result); writeErr != nil {
						return errors.Join(err, writeErr)
					}
				}
				if terminationLog != "" {
					applyReport := result.Report()
					if writeErr := report.WriteApplyTerminationLog(terminationLog, applyReport); writeErr != nil {
						return errors.Join(err, writeErr)
					}
					// The whole result ends the output, which the controller
					// reads when the termination log could not hold the
					// activation. Nothing is printed after it.
					if writeErr := report.WriteApplyResultRecord(command.OutOrStdout(), applyReport); writeErr != nil {
						return errors.Join(err, writeErr)
					}
				}
			}

			return err
		},
	}
	command.Flags().StringVar(&configFile, execution.EnvConfigFlag, "", "Path to the builder config JSON")
	command.Flags().StringVar(&resultFile, execution.EnvResultFlag, "", "Path to write the result JSON (default "+applyResultFile+" next to the config, unless --termination-log is set)")
	command.Flags().StringVar(&terminationLog, execution.EnvTerminationLogFlag, "", "Path to also write the result JSON without the overlays, at most 4 KiB, such as "+defaultTerminationLog+
		"; the whole result then ends the output, and an activation too large for the termination log is only there")
	command.Flags().StringVar(&prefix, execution.EnvPrefixFlag, "", "Directory of the Prefix environment, exported to the steps as "+execution.PrefixVariable+", which the replay must not leave empty")
	_ = command.MarkFlagRequired(execution.EnvConfigFlag)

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
	if err := decoder.Decode(cfg); err != nil {
		return nil, fmt.Errorf("decode builder config %s: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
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
			return nil, fmt.Errorf("registry.pushCredentialsFile %s: must be named config.json", cfg.Registry.PushCredentialsFile)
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
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}

	return nil
}
