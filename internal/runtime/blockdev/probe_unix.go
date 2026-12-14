//go:build unix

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

	"github.com/siderolabs/go-blockdevice/v2/blkid"
)

func probeBlockDevice(devicePath string) (*blkid.Info, error) {
	info, err := blkid.ProbePath(devicePath, blkid.WithSkipLocking(true))
	if err != nil {
		return nil, fmt.Errorf("probe block device %s: %w", devicePath, err)
	}

	return info, nil
}
