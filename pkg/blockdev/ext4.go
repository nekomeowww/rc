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

// Package blockdev formats, mounts, resizes, and unmounts ext4 filesystems on
// raw Block PVCs (such as virtio-blk devices inside Kata microVMs).
package blockdev

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"strings"
	"time"

	"github.com/siderolabs/go-blockdevice/v2/blkid"
	"k8s.io/apimachinery/pkg/api/resource"
)

const (
	// ext4FSType is the Linux filesystem type name for ext4 volumes.
	ext4FSType = "ext4"
)

// ext4ResizeSlack tolerates minor stripe/block-group alignment rounding between
// the raw block device and ext4's formatted block count while still catching
// any PVC expansion.
var ext4ResizeSlack = resource.MustParse("4Mi")

// DefaultUnmountTimeout bounds sync and umount on container shutdown.
const DefaultUnmountTimeout = 15 * time.Second

// Ext4Options configures PrepareExt4.
type Ext4Options struct {
	DevicePath string
	MountPath  string
	// UID and GID chown MountPath when >= 0 and ReadOnly is false.
	UID      int
	GID      int
	ReadOnly bool
}

// FormatExt4 ensures devicePath carries a filesystem, formatting blank block
// devices as ext4 without mounting them.
//
// Existing filesystems (ext4 via in-process blkid probe, or any filesystem
// reported by blkid) are left untouched, and devices carrying non-filesystem
// signatures (such as a partition table) are rejected before formatting.
func FormatExt4(ctx context.Context, devicePath string) error {
	if devicePath == "" {
		return errors.New("device path must be set")
	}

	_, _, err := ensureExt4Formatted(ctx, devicePath)

	return err
}

// PrepareExt4 ensures DevicePath is formatted as ext4 (unless ReadOnly) and
// mounted at MountPath.
//
// Safety and performance invariants:
//   - Checks /proc/self/mountinfo specifically for fstype "ext4" so anonymous
//     virtiofs VOLUME pre-mounts under Kata do not mask the real block device.
//   - Refuses to format if blkid reports no filesystem but wipefs detects an
//     existing non-filesystem signature (such as a partition table).
//   - Uses -E nodiscard,lazy_itable_init=1,lazy_journal_init=1 on fresh
//     formatting to avoid full-device BLKDISCARD on thin LVs.
//   - Runs online resize2fs on already-formatted writable volumes so expanded
//     Block PVCs grow automatically.
func PrepareExt4(ctx context.Context, opts Ext4Options) error {
	if opts.DevicePath == "" || opts.MountPath == "" {
		return errors.New("device path and mount path must be set")
	}

	if IsExt4MountPoint(opts.MountPath) {
		return nil
	}

	err := os.MkdirAll(opts.MountPath, 0o755)
	if err != nil {
		return fmt.Errorf("mkdir %s: %w", opts.MountPath, err)
	}

	var (
		probeInfo      *blkid.Info
		formattedFresh bool
	)

	if !opts.ReadOnly {
		probeInfo, formattedFresh, err = ensureExt4Formatted(ctx, opts.DevicePath)
		if err != nil {
			return err
		}
	}

	err = mountExt4(ctx, opts.DevicePath, opts.MountPath, opts.ReadOnly)
	if err != nil {
		return err
	}

	if !opts.ReadOnly {
		if !formattedFresh && ext4NeedsResize(opts.DevicePath, probeInfo) {
			resizePath, lookErr := exec.LookPath("resize2fs")
			if lookErr == nil {
				_, _ = exec.CommandContext(ctx, resizePath, opts.DevicePath).CombinedOutput()
			}
		}

		if opts.UID >= 0 || opts.GID >= 0 {
			err = os.Chown(opts.MountPath, opts.UID, opts.GID)
			if err != nil {
				_ = UnmountExt4(opts.MountPath, DefaultUnmountTimeout)
				return fmt.Errorf("chown %s to %d:%d: %w", opts.MountPath, opts.UID, opts.GID, err)
			}
		}
	}

	return nil
}

// ensureExt4Formatted checks whether devicePath already holds a filesystem and
// formats it as ext4 when blank, returning any probed ext4 metadata and whether
// a fresh mkfs.ext4 was performed.
//
// NOTICE: Fast-path in-process filesystem probe via siderolabs/go-blockdevice
// skips spawning blkid completely on warm wakes of already-formatted ext4
// volumes and reuses the probed device/filesystem sizes for the resize check.
// When the probe fails or detects a non-ext4 filesystem, we fall back to the
// blkid CLI so non-ext4 volumes (such as XFS) are detected and never
// accidentally formatted.
// Reference: https://github.com/siderolabs/go-blockdevice/blob/v2.0.37/blkid/blkid.go
func ensureExt4Formatted(ctx context.Context, devicePath string) (*blkid.Info, bool, error) {
	info, err := probeBlockDevice(devicePath)
	if err == nil && info.Name == ext4FSType {
		return info, false, nil
	}

	// NOTICE: BusyBox blkid prints nothing (and exits 0) for unformatted
	// block devices, while util-linux blkid exits 2; checking for "TYPE="
	// handles both implementations consistently.
	blkidOut, _ := exec.CommandContext(ctx, "blkid", devicePath).CombinedOutput()
	if bytes.Contains(blkidOut, []byte("TYPE=")) {
		return nil, false, nil
	}

	err = verifyNoUnexpectedSignature(ctx, devicePath)
	if err != nil {
		return nil, false, err
	}

	mkfsOut, mkfsErr := exec.CommandContext(
		ctx,
		"mkfs.ext4",
		"-F",
		"-q",
		"-E",
		"nodiscard,lazy_itable_init=1,lazy_journal_init=1",
		devicePath,
	).CombinedOutput()
	if mkfsErr != nil {
		return nil, false, fmt.Errorf("mkfs.ext4 %s: %w (%s)", devicePath, mkfsErr, strings.TrimSpace(string(mkfsOut)))
	}

	return nil, true, nil
}

// verifyNoUnexpectedSignature checks wipefs --no-act when available and refuses
// to format a device that carries an existing non-filesystem signature (for
// example a partition table), preventing accidental data loss.
func verifyNoUnexpectedSignature(ctx context.Context, devicePath string) error {
	wipefsPath, lookErr := exec.LookPath("wipefs")
	if lookErr != nil {
		return nil //nolint:nilerr // wipefs is optional in minimal images
	}

	out, err := exec.CommandContext(ctx, wipefsPath, "--no-act", "--noheadings", "--output", "TYPE", devicePath).Output()
	if err != nil {
		return nil //nolint:nilerr // best-effort probe; unreadable/unsupported wipefs falls through to mkfs.ext4
	}

	if sig := parseWipefsSignatures(string(out)); sig != "" {
		return fmt.Errorf("refusing to format %s: detected existing non-filesystem signature %q", devicePath, sig)
	}

	return nil
}

func parseWipefsSignatures(output string) string {
	var sigs []string

	for line := range strings.SplitSeq(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			sigs = append(sigs, trimmed)
		}
	}

	return strings.Join(sigs, ",")
}

// UnmountExt4 flushes dirty buffers and unmounts MountPath if it is currently
// an ext4 mount point, falling back to lazy unmount (umount -l) if a
// terminating sibling container still holds an open descriptor.
func UnmountExt4(mountPath string, timeout time.Duration) error {
	if !IsExt4MountPoint(mountPath) {
		return nil
	}

	if timeout <= 0 {
		timeout = DefaultUnmountTimeout
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	syncPath, lookErr := exec.LookPath("sync")
	if lookErr == nil {
		_ = exec.CommandContext(ctx, syncPath).Run()
	}

	err := exec.CommandContext(ctx, "umount", mountPath).Run()
	if err != nil {
		lazyErr := exec.CommandContext(ctx, "umount", "-l", mountPath).Run()
		if lazyErr != nil {
			return fmt.Errorf("umount %s: %w (lazy fallback: %w)", mountPath, err, lazyErr)
		}
	}

	return nil
}

// IsExt4MountPoint reports whether mountPath currently has an ext4 filesystem
// mounted on it by inspecting /proc/self/mountinfo.
func IsExt4MountPoint(mountPath string) bool {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return false
	}

	return parseMountInfoExt4(string(data), mountPath)
}

// Source: https://www.kernel.org/doc/html/v6.12/filesystems/proc.html#proc-pid-mountinfo-information-about-mounts
// Reference: proc_pid_mountinfo(5) — field 5 (index 4) is the mount point,
// optional tagged fields start at index 6 and terminate at "-", followed by
// filesystem type, mount source, and super options.
func parseMountInfoExt4(mountInfo, mountPath string) bool {
	clean := path.Clean(mountPath)

	for line := range strings.SplitSeq(mountInfo, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || fields[4] != clean {
			continue
		}

		// In /proc/self/mountinfo, fields after the "-" separator are:
		// fstype, mount source, super options.
		for i := 6; i < len(fields)-1; i++ {
			if fields[i] == "-" {
				if fields[i+1] == ext4FSType {
					return true
				}

				break
			}
		}
	}

	return false
}

// ext4NeedsResize reports whether devicePath is larger than its ext4
// filesystem and therefore needs online resize2fs. Any probe failure defaults
// to true so volume expansions are never missed.
func ext4NeedsResize(devicePath string, info *blkid.Info) bool {
	if info == nil {
		var err error

		info, err = probeBlockDevice(devicePath)
		if err != nil {
			return true
		}
	}

	if info.Name != ext4FSType || info.Size == 0 || info.ProbedSize == 0 {
		return true
	}

	return deviceExceedsFilesystem(info.Size, info.ProbedSize, uint64(info.FilesystemBlockSize))
}

func deviceExceedsFilesystem(deviceBytes, fsBytes, blockSize uint64) bool {
	if deviceBytes <= fsBytes {
		return false
	}

	slack := max(blockSize, uint64(ext4ResizeSlack.Value()))

	return deviceBytes-fsBytes > slack
}
