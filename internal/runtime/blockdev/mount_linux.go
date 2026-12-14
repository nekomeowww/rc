//go:build linux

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

package blockdev

import (
	"context"
	"fmt"

	"golang.org/x/sys/unix"
)

// mountExt4 mounts an ext4 block device directly via the Linux mount(2)
// syscall.
//
// NOTICE: Calling unix.Mount directly eliminates spawning a /bin/mount
// subprocess on every warm wake inside Kata microVMs (zero-fork I/O path)
// while passing MS_NOATIME to avoid unnecessary inode access-time writes, and
// MS_RDONLY + "noload" when mounting read-only so journal replay is skipped.
// Reference: https://man7.org/linux/man-pages/man2/mount.2.html
func mountExt4(_ context.Context, devicePath, mountPath string, readOnly bool) error {
	flags := uintptr(unix.MS_NOATIME)
	data := ""

	if readOnly {
		flags |= unix.MS_RDONLY
		data = "noload"
	}

	err := unix.Mount(devicePath, mountPath, ext4FSType, flags, data)
	if err != nil {
		return fmt.Errorf("mount %s on %s: %w", devicePath, mountPath, err)
	}

	return nil
}
