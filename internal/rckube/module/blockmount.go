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
	"context"
	"fmt"
)

// ProbeBlockMounts names the Probe NewBlockMountProbe returns.
const ProbeBlockMounts ProbeName = "block-mount"

// blockMount is one mountinfo entry the block-mount Probe reads.
type blockMount struct {
	mountPoint string
	fsType     string
	source     string
	major      int
	minor      int
}

// NewBlockMountProbe returns a Probe that confirms Block volume support for
// a container that sees a Block-mode volume only as a mounted filesystem,
// such as the Docker sidecar behind the mount-docker-data sidecar: each path
// is a mount point whose filesystem sits on a real device. It is not in the
// NewProbes catalogue, because only a Module knows which paths to check.
//
// NOTICE: device major 0 is the anonymous block device of filesystems
// without a backing device (tmpfs, overlay, proc), so a mount whose device
// has major 0 is not backed by a block device. The mountinfo "major:minor"
// field is st_dev of the mount's files.
// Source: https://github.com/torvalds/linux/blob/v6.12/fs/super.c
// (get_anon_bdev returns MKDEV(0, dev) for set_anon_super).
// Reference: proc_pid_mountinfo(5)
// (https://man7.org/linux/man-pages/man5/proc_pid_mountinfo.5.html).
func NewBlockMountProbe(paths ...string) Probe {
	return Probe{
		Name:   ProbeBlockMounts,
		Claims: []Claim{ClaimStorageBlockVolume},
		check: func(_ context.Context, host *Host) (Facts, error) {
			var facts Facts

			if len(paths) == 0 {
				return facts, missing("no mount point to check")
			}

			mounts, err := listMounts(host)
			if err != nil {
				return facts, err
			}

			for _, abs := range paths {
				// The last entry for a mount point is the one on top.
				var found *blockMount

				for i := range mounts {
					if mounts[i].mountPoint == abs {
						found = &mounts[i]
					}
				}

				if found == nil {
					return facts, missing("no filesystem is mounted at " + abs)
				}

				device := fmt.Sprintf("%d:%d", found.major, found.minor)
				facts.Instances = append(facts.Instances, map[string]string{
					factPath:   abs,
					factDevice: device,
					"fsType":   found.fsType,
					"source":   found.source,
				})

				if found.major == 0 {
					return facts, missing(abs + " is a " + found.fsType + " mount on anonymous device " + device + ", not on a block device")
				}
			}

			return facts, nil
		},
	}
}
