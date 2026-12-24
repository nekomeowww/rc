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

package blockmount

import (
	"context"
	"errors"

	"github.com/nekomeowww/rc/pkg/blockdev"
)

// FormatOptions configures Format.
type FormatOptions struct {
	// BlockDevice is the raw block device path to format as ext4 if blank.
	BlockDevice string
}

type formatRunner struct {
	opts     FormatOptions
	formatFn func(ctx context.Context, devicePath string) error
}

// Format formats a blank block device as ext4 without mounting it.
//
// Design:
//   - Runs as a one-shot initContainer using the rc-kube image (which ships
//     e2fsprogs and util-linux) so sibling containers using minimal images
//     (such as Alpine-based docker:*-dind) receive an already-formatted ext4
//     block device and only need to mount it via syscalls.
func Format(ctx context.Context, opts FormatOptions) error {
	if opts.BlockDevice == "" {
		return errors.New("--block-device must be set")
	}

	r := &formatRunner{
		opts:     opts,
		formatFn: blockdev.FormatExt4,
	}

	return r.run(ctx)
}

func (r *formatRunner) run(ctx context.Context) error {
	return r.formatFn(ctx, r.opts.BlockDevice)
}
