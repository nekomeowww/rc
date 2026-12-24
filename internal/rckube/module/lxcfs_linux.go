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

// listLXCFSMounts returns the mount points of every fuse.lxcfs mount in
// /proc/self/mountinfo under the Host root.
func listLXCFSMounts(host *Host) ([]string, error) {
	file, err := os.Open(host.path(procSelfMountInfo))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", procSelfMountInfo, err)
	}

	defer func() { _ = file.Close() }()

	mounts, err := mountinfo.GetMountsFromReader(file, mountinfo.FSTypeFilter(lxcfsFSType))
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", procSelfMountInfo, err)
	}

	return lo.Map(mounts, func(m *mountinfo.Info, _ int) string { return m.Mountpoint }), nil
}
