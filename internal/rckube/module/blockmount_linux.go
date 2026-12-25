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

package module

import (
	"fmt"
	"os"

	"github.com/moby/sys/mountinfo"
	"github.com/samber/lo"
)

// listMounts returns every mount of /proc/self/mountinfo under the Host root.
func listMounts(host *Host) ([]blockMount, error) {
	file, err := os.Open(host.path(procSelfMountInfo))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", procSelfMountInfo, err)
	}

	defer func() { _ = file.Close() }()

	mounts, err := mountinfo.GetMountsFromReader(file, nil)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", procSelfMountInfo, err)
	}

	return lo.Map(mounts, func(m *mountinfo.Info, _ int) blockMount {
		return blockMount{mountPoint: m.Mountpoint, fsType: m.FSType, source: m.Source, major: m.Major, minor: m.Minor}
	}), nil
}
