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

// Package blockmount runs the rc-kube format-block and mount-block
// subcommands: it formats a raw Block PVC as ext4, or formats, mounts, and
// holds it until shutdown.
package blockmount

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/rckube/install"
	"github.com/nekomeowww/rc/pkg/blockdev"
)

// MountOptions configures Mount.
type MountOptions struct {
	// BlockDevice is the raw block device path to format (if empty) and mount.
	BlockDevice string
	// MountPath is the mount point inside the Bidirectional shared mount parent.
	MountPath string
	// ReadyFile, when set, is created once MountPath is mounted.
	ReadyFile string
	// InstallDir, when set, receives rc-kube and tini before readiness is signaled.
	InstallDir string
	// UID and GID chown MountPath when writable; -1 leaves the owner unchanged.
	UID int
	GID int
	// ReadOnly mounts the block device read-only without formatting or resizing.
	ReadOnly bool
}

type mountRunner struct {
	opts       MountOptions
	installFn  func(targetDir string) error
	mountFn    func(ctx context.Context, opts blockdev.Ext4Options) error
	unmountFn  func(mountPath string) error
	removeFile func(path string) error
}

// Mount formats (if blank), mounts, and holds the block device until ctx is
// done, then removes the ready file and unmounts.
//
// Design:
//   - Runs as a Kubernetes Native Sidecar (`restartPolicy: Always`) in Linux
//     Pods that attach any raw Block PVC (such as virtio-blk under Kata).
//   - Delegates ext4 format/mount/resize/chown to pkg/blockdev,
//     writes the ready file so the Pod's startupProbe unblocks sibling
//     containers, and cleanly syncs + unmounts on SIGTERM/SIGINT.
func Mount(ctx context.Context, opts MountOptions) error {
	if opts.BlockDevice == "" || opts.MountPath == "" {
		return errors.New("--block-device and --mount-path must be set")
	}

	r := &mountRunner{
		opts: opts,
		installFn: func(targetDir string) error {
			executable, err := os.Executable()
			if err != nil {
				return fmt.Errorf("resolve rc-kube executable: %w", err)
			}

			return install.Install(executable, targetDir)
		},
		mountFn: blockdev.PrepareExt4,
		unmountFn: func(mountPath string) error {
			return blockdev.UnmountExt4(mountPath, podmanifest.BlockUnmountBudget)
		},
		removeFile: os.Remove,
	}

	return r.run(ctx)
}

func (r *mountRunner) run(ctx context.Context) error {
	if r.opts.InstallDir != "" && r.installFn != nil {
		err := r.installFn(r.opts.InstallDir)
		if err != nil {
			return fmt.Errorf("install rc-kube into %s: %w", r.opts.InstallDir, err)
		}
	}

	err := r.mountFn(ctx, blockdev.Ext4Options{
		DevicePath: r.opts.BlockDevice,
		MountPath:  r.opts.MountPath,
		UID:        r.opts.UID,
		GID:        r.opts.GID,
		ReadOnly:   r.opts.ReadOnly,
	})
	if err != nil {
		return err
	}

	if r.opts.ReadyFile != "" {
		err = os.MkdirAll(filepath.Dir(r.opts.ReadyFile), 0o755)
		if err != nil {
			_ = r.unmountFn(r.opts.MountPath)
			return fmt.Errorf("create ready file directory: %w", err)
		}

		err = os.WriteFile(r.opts.ReadyFile, []byte("ready\n"), 0o644)
		if err != nil {
			_ = r.unmountFn(r.opts.MountPath)
			return fmt.Errorf("write ready file %s: %w", r.opts.ReadyFile, err)
		}
	}

	<-ctx.Done()

	if r.opts.ReadyFile != "" {
		_ = r.removeFile(r.opts.ReadyFile)
	}

	return r.unmountFn(r.opts.MountPath)
}
