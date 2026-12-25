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
	"os"
	"path"
	"strings"
)

// Source: https://github.com/torvalds/linux/blob/v6.12/include/uapi/linux/magic.h#L71
// NOTICE: statfs(2) f_type of a cgroup v2 mount. golang.org/x/sys/unix has
// it only on Linux; cgroup_linux_test.go checks that both agree.
const cgroup2SuperMagic = 0x63677270

const (
	cgroupMount    = "/sys/fs/cgroup"
	procSelfCgroup = "/proc/self/cgroup"
	cgroupV2Prefix = "0::"
	cgroupControls = "cgroup.controllers"
	cgroupSubtree  = "cgroup.subtree_control"
)

// checkCgroup confirms what nested container runtimes need from cgroups: the
// unified (v2) hierarchy at /sys/fs/cgroup, controllers available in this
// process's cgroup, and a cgroup.subtree_control that this process may open
// for writing, so it can delegate controllers to child cgroups. Opening the
// file for writing writes nothing.
//
// Reference: https://github.com/torvalds/linux/blob/v6.12/Documentation/admin-guide/cgroup-v2.rst
// ("Mounting", "Organizing Processes and Threads", "Delegation").
func checkCgroup(_ context.Context, host *Host) (Facts, error) {
	facts := Facts{Attributes: make(map[string]string)}

	magic, err := host.Kernel().FilesystemMagic(host.path(cgroupMount))
	if err != nil {
		return facts, err
	}

	facts.Attributes["filesystemMagic"] = fmt.Sprintf("0x%x", magic)
	if magic != cgroup2SuperMagic {
		return facts, missing(fmt.Sprintf("%s is not cgroup v2 (filesystem magic 0x%x)", cgroupMount, magic))
	}

	own, err := ownCgroup(host)
	if err != nil {
		return facts, err
	}

	facts.Attributes["cgroup"] = own

	// Inside a cgroup namespace the own cgroup is "/" and the mount is
	// already rooted at it. Without one, the mount shows the whole
	// hierarchy and the own cgroup is a subdirectory.
	dir := path.Join(cgroupMount, own)
	info, err := os.Stat(host.path(dir))
	if err != nil || !info.IsDir() {
		dir = cgroupMount
	}

	facts.Attributes["directory"] = dir

	controllers, err := host.readFile(path.Join(dir, cgroupControls))
	if err != nil {
		return facts, err
	}

	facts.Attributes["controllers"] = strings.Join(strings.Fields(string(controllers)), " ")

	subtree, err := host.readFile(path.Join(dir, cgroupSubtree))
	if err != nil {
		return facts, err
	}

	facts.Attributes["subtreeControl"] = strings.Join(strings.Fields(string(subtree)), " ")

	if len(strings.Fields(string(controllers))) == 0 {
		return facts, missing("no cgroup controllers are available in " + dir)
	}

	file, err := os.OpenFile(host.path(path.Join(dir, cgroupSubtree)), os.O_WRONLY, 0)
	if err != nil {
		return facts, missing(fmt.Sprintf("cannot delegate controllers: %s is not writable: %v", path.Join(dir, cgroupSubtree), err))
	}

	_ = file.Close()

	facts.Flags = append(facts.Flags, "writable")

	return facts, nil
}

// ownCgroup returns the cgroup v2 path of this process from the "0::<path>"
// line of /proc/self/cgroup.
//
// Reference: cgroups(7), "/proc/[pid]/cgroup"
// (https://man7.org/linux/man-pages/man7/cgroups.7.html).
func ownCgroup(host *Host) (string, error) {
	data, err := host.readFile(procSelfCgroup)
	if err != nil {
		return "", err
	}

	for line := range strings.Lines(string(data)) {
		if own, ok := strings.CutPrefix(strings.TrimSpace(line), cgroupV2Prefix); ok {
			return own, nil
		}
	}

	return "", missing(procSelfCgroup + " has no cgroup v2 entry")
}
