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

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/rckube/blockmount"
)

// newMountBlockCommand returns the `rc-kube mount-block` subcommand. The
// runner lives in internal/rckube/blockmount.
func newMountBlockCommand() *cobra.Command {
	opts := blockmount.MountOptions{
		UID: -1,
		GID: -1,
	}

	cmd := &cobra.Command{
		Use:   podmanifest.MountBlockSubcommand,
		Short: "Format, mount, and hold a Block-mode PVC until shutdown",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return blockmount.Mount(cmd.Context(), opts)
		},
	}

	cmd.Flags().StringVar(&opts.BlockDevice, "block-device", "", "Raw block device path to format (if empty) and mount")
	cmd.Flags().StringVar(&opts.MountPath, "mount-path", "", "Mount point inside the Bidirectional shared mount parent")
	cmd.Flags().StringVar(&opts.ReadyFile, "ready-file", "", "Optional marker file created once --mount-path is mounted")
	cmd.Flags().StringVar(&opts.InstallDir, "install-dir", "", "Optional directory to install rc-kube and tini into before signaling readiness")
	cmd.Flags().IntVar(&opts.UID, "uid", opts.UID, "Optional UID to chown --mount-path to when writable")
	cmd.Flags().IntVar(&opts.GID, "gid", opts.GID, "Optional GID to chown --mount-path to when writable")
	cmd.Flags().BoolVar(&opts.ReadOnly, "read-only", false, "Mount the block device read-only without formatting or resizing")

	_ = cmd.MarkFlagRequired("block-device")
	_ = cmd.MarkFlagRequired("mount-path")

	return cmd
}
