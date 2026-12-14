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
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"strings"
	"time"
)

const (
	// ext4SuperblockOffset and ext4SuperblockSize locate the primary ext4
	// superblock on disk.
	ext4SuperblockOffset = 1024
	ext4SuperblockSize   = 1024
	ext4SuperblockMagic  = 0xEF53
	// ext4FeatureIncompat64Bit indicates s_blocks_count_hi holds the upper 32
	// bits of the filesystem block count.
	ext4FeatureIncompat64Bit = 0x80
	// ext4MaxLogBlockSize caps block sizes at 64 KiB (1024 << 6).
	ext4MaxLogBlockSize = 6
	// ext4ResizeSlackBytes tolerates minor stripe/block-group alignment
	// rounding between the raw block device and ext4's formatted block count
	// while still catching any PVC expansion.
	ext4ResizeSlackBytes = 4 << 20
)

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

	formattedFresh := false

	if !opts.ReadOnly {
		// NOTICE: BusyBox blkid prints nothing (and exits 0) for unformatted
		// block devices, while util-linux blkid exits 2; checking for "TYPE="
		// handles both implementations consistently.
		blkidOut, _ := exec.CommandContext(ctx, "blkid", opts.DevicePath).CombinedOutput()
		if !bytes.Contains(blkidOut, []byte("TYPE=")) {
			err = verifyNoUnexpectedSignature(ctx, opts.DevicePath)
			if err != nil {
				return err
			}

			mkfsOut, mkfsErr := exec.CommandContext(
				ctx,
				"mkfs.ext4",
				"-F",
				"-q",
				"-E",
				"nodiscard,lazy_itable_init=1,lazy_journal_init=1",
				opts.DevicePath,
			).CombinedOutput()
			if mkfsErr != nil {
				return fmt.Errorf("mkfs.ext4 %s: %w (%s)", opts.DevicePath, mkfsErr, strings.TrimSpace(string(mkfsOut)))
			}

			formattedFresh = true
		}
	}

	mountArgs := []string{"-t", "ext4"}
	if opts.ReadOnly {
		mountArgs = append(mountArgs, "-o", "ro,noload")
	}

	mountArgs = append(mountArgs, opts.DevicePath, opts.MountPath)

	mountOut, mountErr := exec.CommandContext(ctx, "mount", mountArgs...).CombinedOutput()
	if mountErr != nil {
		return fmt.Errorf("mount %s on %s: %w (%s)", opts.DevicePath, opts.MountPath, mountErr, strings.TrimSpace(string(mountOut)))
	}

	if !opts.ReadOnly {
		if !formattedFresh && ext4NeedsResize(opts.DevicePath) {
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
				if fields[i+1] == "ext4" {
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
func ext4NeedsResize(devicePath string) bool {
	deviceBytes, err := blockDeviceSizeBytes(devicePath)
	if err != nil || deviceBytes == 0 {
		return true
	}

	fsBytes, blockSize, err := readExt4SuperblockSizeBytes(devicePath)
	if err != nil || fsBytes == 0 {
		return true
	}

	return deviceExceedsFilesystem(deviceBytes, fsBytes, blockSize)
}

func readExt4SuperblockSizeBytes(devicePath string) (uint64, uint64, error) {
	f, err := os.Open(devicePath)
	if err != nil {
		return 0, 0, fmt.Errorf("open ext4 superblock %s: %w", devicePath, err)
	}

	defer func() { _ = f.Close() }()

	sb := make([]byte, ext4SuperblockSize)

	_, err = f.ReadAt(sb, ext4SuperblockOffset)
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, 0, fmt.Errorf("read ext4 superblock %s: %w", devicePath, err)
	}

	return parseExt4SuperblockSizeBytes(sb)
}

func parseExt4SuperblockSizeBytes(sb []byte) (uint64, uint64, error) {
	if len(sb) < 0x154 {
		return 0, 0, errors.New("ext4 superblock too short")
	}

	if magic := binary.LittleEndian.Uint16(sb[0x38:0x3A]); magic != ext4SuperblockMagic {
		return 0, 0, fmt.Errorf("unexpected ext4 superblock magic 0x%x", magic)
	}

	logBlockSize := binary.LittleEndian.Uint32(sb[0x18:0x1C])
	if logBlockSize > ext4MaxLogBlockSize {
		return 0, 0, fmt.Errorf("unexpected ext4 s_log_block_size %d", logBlockSize)
	}

	blockSize := uint64(1024) << logBlockSize
	blocksLo := uint64(binary.LittleEndian.Uint32(sb[0x04:0x08]))
	totalBlocks := blocksLo

	incompat := binary.LittleEndian.Uint32(sb[0x60:0x64])
	if incompat&ext4FeatureIncompat64Bit != 0 {
		blocksHi := uint64(binary.LittleEndian.Uint32(sb[0x150:0x154]))
		totalBlocks |= blocksHi << 32
	}

	if totalBlocks == 0 {
		return 0, 0, errors.New("ext4 superblock reports zero blocks")
	}

	return totalBlocks * blockSize, blockSize, nil
}

func deviceExceedsFilesystem(deviceBytes, fsBytes, blockSize uint64) bool {
	if deviceBytes <= fsBytes {
		return false
	}

	slack := max(blockSize, uint64(ext4ResizeSlackBytes))

	return deviceBytes-fsBytes > slack
}
