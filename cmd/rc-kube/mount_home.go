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
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

const defaultMountHomeShutdownTimeout = 15 * time.Second

type mountHomeOptions struct {
	blockDevice string
	mountPath   string
	readyFile   string
	uid         int
	gid         int
	readOnly    bool
}

type mountHomeRunner struct {
	opts       mountHomeOptions
	mountFn    func(ctx context.Context, opts mountHomeOptions) error
	unmountFn  func(mountPath string) error
	removeFile func(path string) error
}

// newMountHomeCommand returns the `rc-kube mount-home` subcommand.
//
// Design:
//   - Runs as a Kubernetes Native Sidecar (`restartPolicy: Always`) in Linux
//     Workspace Pods and archive/restore Jobs whose home PVC uses
//     `volumeMode: Block`.
//   - Formats the raw block device as ext4 on first use (unless --read-only),
//     mounts it at --mount-path inside a shared guest-tmpfs parent directory
//     (MountPropagation: Bidirectional), runs online `resize2fs` so expanded
//     PVCs grow automatically, ensures root ownership (--uid/--gid), and writes
//     --ready-file so the Pod's startupProbe unblocks subsequent init and main
//     containers.
//   - Blocks until SIGTERM/SIGINT, then removes --ready-file, flushes buffers,
//     and cleanly unmounts --mount-path.
func newMountHomeCommand() *cobra.Command {
	opts := mountHomeOptions{
		uid: -1,
		gid: -1,
	}

	cmd := &cobra.Command{
		Use:   "mount-home",
		Short: "Format, mount, and hold a Block-mode home PVC until shutdown",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runMountHome(cmd.Context(), opts)
		},
	}

	cmd.Flags().StringVar(&opts.blockDevice, "block-device", "", "Raw block device path to format (if empty) and mount")
	cmd.Flags().StringVar(&opts.mountPath, "mount-path", "", "Mount point inside the Bidirectional shared mount parent")
	cmd.Flags().StringVar(&opts.readyFile, "ready-file", "", "Optional marker file created once --mount-path is mounted")
	cmd.Flags().IntVar(&opts.uid, "uid", opts.uid, "Optional UID to chown --mount-path to when writable")
	cmd.Flags().IntVar(&opts.gid, "gid", opts.gid, "Optional GID to chown --mount-path to when writable")
	cmd.Flags().BoolVar(&opts.readOnly, "read-only", false, "Mount the block device read-only without formatting or resizing")

	_ = cmd.MarkFlagRequired("block-device")
	_ = cmd.MarkFlagRequired("mount-path")

	return cmd
}

func runMountHome(ctx context.Context, opts mountHomeOptions) error {
	if opts.blockDevice == "" || opts.mountPath == "" {
		return errors.New("--block-device and --mount-path must be set")
	}

	r := &mountHomeRunner{
		opts:       opts,
		mountFn:    prepareHomeBlockDevice,
		unmountFn:  unmountHomePath,
		removeFile: os.Remove,
	}

	return r.run(ctx)
}

func (r *mountHomeRunner) run(ctx context.Context) error {
	err := r.mountFn(ctx, r.opts)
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

func prepareHomeBlockDevice(ctx context.Context, opts mountHomeOptions) error {
	if isExt4MountPoint(opts.mountPath) {
		return nil
	}

	err := os.MkdirAll(opts.mountPath, 0o755)
	if err != nil {
		return fmt.Errorf("mkdir %s: %w", opts.mountPath, err)
	}

	formattedFresh := false

	if !opts.readOnly {
		blkidOut, _ := exec.CommandContext(ctx, "blkid", opts.blockDevice).CombinedOutput()
		if !bytes.Contains(blkidOut, []byte("TYPE=")) {
			mkfsOut, mkfsErr := exec.CommandContext(
				ctx,
				"mkfs.ext4",
				"-F",
				"-q",
				"-E",
				"nodiscard,lazy_itable_init=1,lazy_journal_init=1",
				opts.blockDevice,
			).CombinedOutput()
			if mkfsErr != nil {
				return fmt.Errorf("mkfs.ext4 %s: %w (%s)", opts.blockDevice, mkfsErr, strings.TrimSpace(string(mkfsOut)))
			}

			formattedFresh = true
		}
	}

	mountArgs := []string{"-t", "ext4"}
	if opts.readOnly {
		mountArgs = append(mountArgs, "-o", "ro,noload")
	}

	mountArgs = append(mountArgs, opts.blockDevice, opts.mountPath)

	mountOut, mountErr := exec.CommandContext(ctx, "mount", mountArgs...).CombinedOutput()
	if mountErr != nil {
		return fmt.Errorf("mount %s on %s: %w (%s)", opts.blockDevice, opts.mountPath, mountErr, strings.TrimSpace(string(mountOut)))
	}

	if !opts.readOnly {
		// Online-grow ext4 when the underlying Block PVC has been expanded.
		if !formattedFresh {
			resizePath, lookErr := exec.LookPath("resize2fs")
			if lookErr == nil {
				_, _ = exec.CommandContext(ctx, resizePath, opts.blockDevice).CombinedOutput()
			}
		}

		if opts.uid >= 0 || opts.gid >= 0 {
			err = os.Chown(opts.mountPath, opts.uid, opts.gid)
			if err != nil {
				_ = unmountHomePath(opts.mountPath)
				return fmt.Errorf("chown %s to %d:%d: %w", opts.mountPath, opts.uid, opts.gid, err)
			}
		}
	}

	return nil
}

func unmountHomePath(mountPath string) error {
	if !isExt4MountPoint(mountPath) {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), defaultMountHomeShutdownTimeout)
	defer cancel()

	// Best-effort sync before unmount so dirty pages hit the block device.
	syncPath, lookErr := exec.LookPath("sync")
	if lookErr == nil {
		_ = exec.CommandContext(ctx, syncPath).Run()
	}

	err := exec.CommandContext(ctx, "umount", mountPath).Run()
	if err != nil {
		// Fall back to lazy unmount if a terminating sibling still holds an open FD.
		lazyErr := exec.CommandContext(ctx, "umount", "-l", mountPath).Run()
		if lazyErr != nil {
			return fmt.Errorf("umount %s: %w (lazy fallback: %w)", mountPath, err, lazyErr)
		}
	}

	return nil
}
