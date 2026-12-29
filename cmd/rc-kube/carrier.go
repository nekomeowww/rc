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
	"github.com/spf13/cobra"

	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/rckube/carrier"
)

// newCarrierCommand returns the `rc-kube carrier` subcommand that a Worktree
// hot-mount carrier Pod runs. The runner lives in internal/rckube/carrier.
func newCarrierCommand() *cobra.Command {
	var releaseFile string

	cmd := &cobra.Command{
		Use:   hotmount.CarrierSubcommand,
		Short: "Hold the volumes of a hot-mount carrier Pod until rc-node releases it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return carrier.Wait(cmd.Context(), releaseFile, carrier.WithLogOutput(cmd.ErrOrStderr()))
		},
	}

	cmd.Flags().StringVar(&releaseFile, hotmount.ReleaseFileFlag, hotmount.ReleaseFilePath, "File whose existence after SIGTERM lets the carrier exit")

	return cmd
}
