//go:build !linux

package fslayer

import (
	"errors"
	"runtime"
)

// MountPoints is only implemented on Linux, where build Pods run.
//
// NOTICE: mountinfo.GetMounts also works on darwin and the BSDs, but there
// it lists the host's mounts, which are not the build container's. Remove
// when: envbuild stops building for other platforms.
func MountPoints() ([]string, error) {
	return nil, errors.New("listing mount points is not supported on " + runtime.GOOS)
}
