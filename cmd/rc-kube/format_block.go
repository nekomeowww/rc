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
	"context"
	"errors"

	"github.com/spf13/cobra"

	"github.com/nekomeowww/rc/internal/runtime/blockdev"
)

type formatBlockOptions struct {
	blockDevice string
}

type formatBlockRunner struct {
	opts     formatBlockOptions
	formatFn func(ctx context.Context, devicePath string) error
}

// newFormatBlockCommand returns the `rc-kube format-block` subcommand.
//
// Design:
//   - Runs as a one-shot initContainer using the rc-kube image (which ships
//     e2fsprogs and util-linux) so sibling containers using minimal images
//     (such as Alpine-based docker:*-dind) receive an already-formatted ext4
//     block device and only need to mount it via syscalls.
func newFormatBlockCommand() *cobra.Command {
	var opts formatBlockOptions

	cmd := &cobra.Command{
		Use:   "format-block",
		Short: "Format a blank Block-mode PVC as ext4 without mounting it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runFormatBlock(cmd.Context(), opts)
		},
	}

	cmd.Flags().StringVar(&opts.blockDevice, "block-device", "", "Raw block device path to format as ext4 if blank")

	_ = cmd.MarkFlagRequired("block-device")

	return cmd
}

func runFormatBlock(ctx context.Context, opts formatBlockOptions) error {
	if opts.blockDevice == "" {
		return errors.New("--block-device must be set")
	}

	r := &formatBlockRunner{
		opts:     opts,
		formatFn: blockdev.FormatExt4,
	}

	return r.run(ctx)
}

func (r *formatBlockRunner) run(ctx context.Context) error {
	return r.formatFn(ctx, r.opts.blockDevice)
}
