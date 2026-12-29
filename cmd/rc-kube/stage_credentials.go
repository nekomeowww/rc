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
	"errors"

	"github.com/spf13/cobra"

	credwire "github.com/nekomeowww/rc/internal/common/credentials"
	"github.com/nekomeowww/rc/internal/common/podlayout"
	rckubecreds "github.com/nekomeowww/rc/internal/rckube/credentials"
)

func newStageCredentialsCommand() *cobra.Command {
	var (
		manifestPath string
		stagedDir    string
		homeDir      string
	)

	cmd := &cobra.Command{
		Use:   credwire.StageSubcommand,
		Short: "Materialize Workspace credentials into memory-backed tmpfs with strict permissions",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			if manifestPath == "" {
				return errors.New("--" + credwire.ManifestFlag + " is required")
			}

			manifest, err := rckubecreds.LoadManifest(manifestPath)
			if err != nil {
				return err
			}

			_, err = rckubecreds.Stage(homeDir, stagedDir, manifest)

			return err
		},
	}

	cmd.Flags().StringVar(&manifestPath, credwire.ManifestFlag, "", "Path to JSON Workspace credentials staging manifest")
	cmd.Flags().StringVar(&stagedDir, credwire.StagedDirFlag, credwire.StagedMountPath, "Memory-backed tmpfs directory for materialized credential copies")
	cmd.Flags().StringVar(&homeDir, credwire.HomeFlag, podlayout.Current().Home, "Workspace home directory")

	return cmd
}
