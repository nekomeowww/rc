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
	"slices"
)

const (
	procSelfMountInfo = "/proc/self/mountinfo"
	lxcfsFSType       = "fuse.lxcfs"
	// lxcfsRequiredView is the view a Pod needs for container-aware memory
	// numbers; the other lxcfs views are recorded as facts.
	lxcfsRequiredView = "/proc/meminfo"
)

// checkLXCFS confirms LXCFS support: /proc/meminfo is a fuse.lxcfs mount. It
// lists every lxcfs view mounted in the Pod. A bind mount of an LXCFS file
// keeps the fuse.lxcfs filesystem type in mountinfo.
//
// Source: https://github.com/lxc/lxcfs/blob/v7.0.0/README.md#L12-L22
// Reference: proc_pid_mountinfo(5)
// (https://man7.org/linux/man-pages/man5/proc_pid_mountinfo.5.html).
func checkLXCFS(_ context.Context, host *Host) (Facts, error) {
	var facts Facts

	views, err := listLXCFSMounts(host)
	if err != nil {
		return facts, err
	}

	slices.Sort(views)
	facts.Instances = make([]map[string]string, 0, len(views))

	for _, view := range views {
		facts.Instances = append(facts.Instances, map[string]string{"mountPoint": view})
	}

	if !slices.Contains(views, lxcfsRequiredView) {
		return facts, missing(lxcfsRequiredView + " is not a " + lxcfsFSType + " mount")
	}

	return facts, nil
}
