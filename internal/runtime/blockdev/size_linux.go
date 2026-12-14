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
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// blockDeviceSizeBytes returns the raw size in bytes of devicePath via
// BLKGETSIZE64 so PrepareExt4 can skip invoking resize2fs when the ext4
// filesystem already fills the block device.
func blockDeviceSizeBytes(devicePath string) (uint64, error) {
	f, err := os.Open(devicePath)
	if err != nil {
		return 0, fmt.Errorf("open block device %s: %w", devicePath, err)
	}

	defer func() { _ = f.Close() }()

	size, err := unix.IoctlGetUint64(int(f.Fd()), unix.BLKGETSIZE64)
	if err != nil {
		return 0, fmt.Errorf("BLKGETSIZE64 %s: %w", devicePath, err)
	}

	return size, nil
}
