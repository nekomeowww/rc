//go:build linux

package fslayer

import (
	"fmt"
	"slices"

	"github.com/moby/sys/mountinfo"
	"golang.org/x/exp/collection/set"
)

// MountPoints returns the mount points of this process's mount namespace,
// except the root, sorted. Recording a root filesystem skips them: they hold
// kernel filesystems, Kubernetes-managed files, and volumes, not what a
// setup installed.
//
// mountinfo reads /proc/thread-self/mountinfo and unescapes the octal
// escapes the kernel writes in mount points.
// See https://man7.org/linux/man-pages/man5/proc_pid_mountinfo.5.html
func MountPoints() ([]string, error) {
	infos, err := mountinfo.GetMounts(nil)
	if err != nil {
		return nil, fmt.Errorf("read mountinfo: %w", err)
	}

	return mountPoints(infos), nil
}

// mountPoints returns the mount points of infos, except the root, sorted
// and without duplicates.
func mountPoints(infos []*mountinfo.Info) []string {
	seen := make(set.Set[string], len(infos))

	for _, info := range infos {
		if info.Mountpoint == "/" {
			continue
		}

		seen.Insert(info.Mountpoint)
	}

	return slices.Sorted(seen.All())
}
