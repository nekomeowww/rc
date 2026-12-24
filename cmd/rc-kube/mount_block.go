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
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/rckube/install"
	"github.com/nekomeowww/rc/pkg/blockdev"
)

type mountBlockOptions struct {
	blockDevice string
	mountPath   string
	readyFile   string
	installDir  string
	uid         int
	gid         int
	readOnly    bool
}

type mountBlockRunner struct {
	opts       mountBlockOptions
	installFn  func(targetDir string) error
	mountFn    func(ctx context.Context, opts blockdev.Ext4Options) error
	unmountFn  func(mountPath string) error
	removeFile func(path string) error
}

// newMountBlockCommand returns the `rc-kube mount-block` subcommand.
//
// Design:
//   - Runs as a Kubernetes Native Sidecar (`restartPolicy: Always`) in Linux
//     Pods that attach any raw Block PVC (such as virtio-blk under Kata).
//   - Delegates ext4 format/mount/resize/chown to pkg/blockdev,
//     writes --ready-file so the Pod's startupProbe unblocks sibling
//     containers, and cleanly syncs + unmounts on SIGTERM/SIGINT.
func newMountBlockCommand() *cobra.Command {
	opts := mountBlockOptions{
		uid: -1,
		gid: -1,
	}

	cmd := &cobra.Command{
		Use:   podmanifest.MountBlockSubcommand,
		Short: "Format, mount, and hold a Block-mode PVC until shutdown",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runMountBlock(cmd.Context(), opts)
		},
	}

	cmd.Flags().StringVar(&opts.blockDevice, "block-device", "", "Raw block device path to format (if empty) and mount")
	cmd.Flags().StringVar(&opts.mountPath, "mount-path", "", "Mount point inside the Bidirectional shared mount parent")
	cmd.Flags().StringVar(&opts.readyFile, "ready-file", "", "Optional marker file created once --mount-path is mounted")
	cmd.Flags().StringVar(&opts.installDir, "install-dir", "", "Optional directory to install rc-kube and tini into before signaling readiness")
	cmd.Flags().IntVar(&opts.uid, "uid", opts.uid, "Optional UID to chown --mount-path to when writable")
	cmd.Flags().IntVar(&opts.gid, "gid", opts.gid, "Optional GID to chown --mount-path to when writable")
	cmd.Flags().BoolVar(&opts.readOnly, "read-only", false, "Mount the block device read-only without formatting or resizing")

	_ = cmd.MarkFlagRequired("block-device")
	_ = cmd.MarkFlagRequired("mount-path")

	return cmd
}

func runMountBlock(ctx context.Context, opts mountBlockOptions) error {
	if opts.blockDevice == "" || opts.mountPath == "" {
		return errors.New("--block-device and --mount-path must be set")
	}

	r := &mountBlockRunner{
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
			return blockdev.UnmountExt4(mountPath, blockdev.DefaultUnmountTimeout)
		},
		removeFile: os.Remove,
	}

	return r.run(ctx)
}

func (r *mountBlockRunner) run(ctx context.Context) error {
	if r.opts.installDir != "" && r.installFn != nil {
		err := r.installFn(r.opts.installDir)
		if err != nil {
			return fmt.Errorf("install rc-kube into %s: %w", r.opts.installDir, err)
		}
	}

	err := r.mountFn(ctx, blockdev.Ext4Options{
		DevicePath: r.opts.blockDevice,
		MountPath:  r.opts.mountPath,
		UID:        r.opts.uid,
		GID:        r.opts.gid,
		ReadOnly:   r.opts.readOnly,
	})
	if err != nil {
		return err
	}

	if r.opts.readyFile != "" {
		err = os.MkdirAll(filepath.Dir(r.opts.readyFile), 0o755)
		if err != nil {
			_ = r.unmountFn(r.opts.mountPath)
			return fmt.Errorf("create ready file directory: %w", err)
		}

		err = os.WriteFile(r.opts.readyFile, []byte("ready\n"), 0o644)
		if err != nil {
			_ = r.unmountFn(r.opts.mountPath)
			return fmt.Errorf("write ready file %s: %w", r.opts.readyFile, err)
		}
	}

	<-ctx.Done()

	if r.opts.readyFile != "" {
		_ = r.removeFile(r.opts.readyFile)
	}

	return r.unmountFn(r.opts.mountPath)
}
