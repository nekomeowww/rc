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
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/report"
	processwire "github.com/nekomeowww/rc/internal/common/process"
)

const (
	// defaultTerminationLog is where Kubernetes reads a container's
	// termination message.
	defaultTerminationLog = corev1.TerminationMessagePathDefault
	// prepareFile is the result of the prepare stage, in the prepared dir.
	prepareFile = "prepare.json"
	// runFile is the result of the run stage, in the output dir.
	runFile = "run.json"
)

// newEnvBuildCommand returns the stages of a capture build Pod. Each stage
// runs in its own container and hands its result to the next through the
// prepared and output dirs of the config, so the user's steps never share
// a container with registry credentials. A stage that fails records the
// failure for publish, which reports it in the termination log.
func newEnvBuildCommand(registries envRegistries, runStep builder.StepRunner, mountPoints func() ([]string, error)) *cobra.Command {
	command := &cobra.Command{
		Use:   "build",
		Short: "Capture an EnvSpec into an image in the stages of a build Pod",
	}
	command.AddCommand(
		newEnvBuildPrepareCommand(registries),
		newEnvBuildRunCommand(runStep, mountPoints),
		newEnvBuildPublishCommand(registries),
	)

	return command
}

func newEnvBuildPrepareCommand(registries envRegistries) *cobra.Command {
	var configFile string

	command := &cobra.Command{
		Use:   "prepare",
		Short: "Resolve the build key, look the image up in the registry, and fetch features",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			cfg, err := readBuildConfig(configFile)
			if err != nil {
				return err
			}

			opts := builder.NewOptionsFromConfig(cfg)
			opts.ProgressWriter = command.OutOrStdout()

			reg, err := registries.OpenToPush(cfg)
			if err != nil {
				return err
			}

			b, err := builder.New(reg, reg)
			if err != nil {
				return err
			}

			prepared, err := b.Prepare(command.Context(), opts)
			if err != nil {
				_, _ = fmt.Fprintf(command.ErrOrStderr(), "prepare failed: %v\n", err)
				if prepared == nil {
					prepared = &builder.PrepareResult{
						Error: err.Error(),
					}
				}
			}

			return writeJSONFile(filepath.Join(cfg.PreparedDir, prepareFile), prepared)
		},
	}
	command.Flags().StringVar(&configFile, processwire.EnvConfigFlag, "", "Path to the builder config JSON")
	_ = command.MarkFlagRequired(processwire.EnvConfigFlag)

	return command
}

func newEnvBuildRunCommand(runStep builder.StepRunner, mountPoints func() ([]string, error)) *cobra.Command {
	var configFile string

	command := &cobra.Command{
		Use:   "run",
		Short: "Run the steps as root in this container and capture what they changed",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			cfg, err := readBuildConfig(configFile)
			if err != nil {
				return err
			}

			var prepared builder.PrepareResult

			err = readJSONFile(filepath.Join(cfg.PreparedDir, prepareFile), &prepared)
			if err != nil {
				return err
			}

			if !prepared.NeedsRun() {
				return nil
			}

			opts := builder.NewOptionsFromConfig(cfg)

			opts.Secrets, err = cfg.ReadBuildSecrets()
			if err != nil {
				return err
			}

			mounts, err := mountPoints()
			if err != nil {
				return err
			}

			opts.Skip = append(opts.Skip, mounts...)
			opts.RunStep = runStep
			opts.StepEnv = os.Environ()
			opts.ProgressWriter = command.OutOrStdout()
			opts.LogWriter = command.ErrOrStderr()
			// The run stage holds no registry credentials and needs none.
			b, err := builder.New(nil, nil)
			if err != nil {
				return err
			}

			run, err := b.Run(command.Context(), opts, &prepared)
			if err != nil {
				_, _ = fmt.Fprintf(command.ErrOrStderr(), "run failed: %v\n", err)
			}

			return writeJSONFile(filepath.Join(cfg.OutputDir, runFile), run)
		},
	}
	command.Flags().StringVar(&configFile, processwire.EnvConfigFlag, "", "Path to the builder config JSON")
	_ = command.MarkFlagRequired(processwire.EnvConfigFlag)

	return command
}

func newEnvBuildPublishCommand(registries envRegistries) *cobra.Command {
	var (
		configFile     string
		terminationLog string
	)

	command := &cobra.Command{
		Use:   "publish",
		Short: "Push the captured layers and write the BuildResult termination log",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			res := report.BuildResult{
				Outcome: report.OutcomeFailed,
			}

			published, err := publishBuild(command, registries, configFile)
			if published != nil {
				res = published.BuildResult
			}

			if err != nil && res.Error == "" {
				res.Error = err.Error()
			}

			if terminationLog != "" {
				writeErr := report.WriteTerminationLog(terminationLog, res)
				if writeErr != nil {
					return errors.Join(err, fmt.Errorf("write termination log: %w", writeErr))
				}
			}

			return err
		},
	}
	command.Flags().StringVar(&configFile, processwire.EnvConfigFlag, "", "Path to the builder config JSON")
	command.Flags().StringVar(&terminationLog, processwire.EnvTerminationLogFlag, defaultTerminationLog, "Path to write the BuildResult JSON, at most 4 KiB")
	_ = command.MarkFlagRequired(processwire.EnvConfigFlag)

	return command
}

// publishBuild publishes what the prepare and run stages recorded.
func publishBuild(command *cobra.Command, registries envRegistries, configFile string) (*builder.PublishResult, error) {
	cfg, err := readBuildConfig(configFile)
	if err != nil {
		return nil, err
	}

	var prepared builder.PrepareResult

	err = readJSONFile(filepath.Join(cfg.PreparedDir, prepareFile), &prepared)
	if err != nil {
		return nil, err
	}
	// The run stage runs user code as root and owns the output dir, so
	// run.json is opened like the layers: only as a regular file in it.
	var run *builder.RunResult

	f, err := builder.OpenOutputFile(cfg.OutputDir, runFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// The run stage had nothing to build.
	case err != nil:
		return nil, fmt.Errorf("read %s from the run stage: %w", runFile, err)
	default:
		run = new(builder.RunResult)
		err := json.NewDecoder(f).Decode(run) //nolint:musttag // RunResult preserves Go field names in run.json
		_ = f.Close()

		if err != nil {
			return nil, fmt.Errorf("decode %s: %w", runFile, err)
		}
	}

	opts := builder.NewOptionsFromConfig(cfg)
	opts.ProgressWriter = command.OutOrStdout()

	reg, err := registries.OpenToPush(cfg)
	if err != nil {
		return nil, err
	}

	b, err := builder.New(reg, reg)
	if err != nil {
		return nil, err
	}

	return b.Publish(command.Context(), opts, &prepared, run)
}

// readBuildConfig reads the builder config of a build stage, which needs
// the prepared and output dirs the stages share.
func readBuildConfig(path string) (*builder.Config, error) {
	cfg, err := readBuilderConfig(path)
	if err != nil {
		return nil, err
	}

	if cfg.PreparedDir == "" || cfg.OutputDir == "" {
		return nil, errors.New("builder config " + path + ": preparedDir and outputDir must be set for a build stage")
	}

	return cfg, nil
}

// readJSONFile decodes the JSON file at path, written by an earlier stage,
// into v.
func readJSONFile(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s from the previous stage: %w", filepath.Base(path), err)
	}

	err = json.Unmarshal(data, v)
	if err != nil {
		return fmt.Errorf("decode %s: %w", filepath.Base(path), err)
	}

	return nil
}
