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

	"github.com/nekomeowww/rc/internal/rckube/blockmount"
)

// newFormatBlockCommand returns the `rc-kube format-block` subcommand. The
// runner lives in internal/rckube/blockmount.
func newFormatBlockCommand() *cobra.Command {
	var opts blockmount.FormatOptions

	cmd := &cobra.Command{
		Use:   "format-block",
		Short: "Format a blank Block-mode PVC as ext4 without mounting it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return blockmount.Format(cmd.Context(), opts)
		},
	}

	cmd.Flags().StringVar(&opts.BlockDevice, "block-device", "", "Raw block device path to format as ext4 if blank")

	_ = cmd.MarkFlagRequired("block-device")

	return cmd
}
