package podspec

import (
	"path"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

// LXCFSVolumePrefix starts the name of every LXCFS volume in a Workspace Pod.
const LXCFSVolumePrefix = "lxcfs-"

// lxcfsFiles are the files LXCFS virtualizes, as container paths. Each one is
// served at the same path under the LXCFS directory on the host.
//
// Source: https://github.com/lxc/lxcfs/blob/v7.0.0/README.md#L8-L23
// Source: https://github.com/lxc/lxcfs/blob/v7.0.0/src/lxcfs.c#L799
// NOTICE: a subset of the README list. /proc/slabinfo and /proc/pressure/*
// are left out. /proc/loadavg is not in the README; LXCFS virtualizes it only
// when it runs with --enable-loadavg (-l).
var lxcfsFiles = []string{
	"/proc/cpuinfo",
	"/proc/meminfo",
	"/proc/stat",
	"/proc/uptime",
	"/proc/loadavg",
	"/proc/diskstats",
	"/proc/swaps",
	"/sys/devices/system/cpu/online",
}

// lxcfsVolumes returns read-only bind mounts of the LXCFS files in dir. The
// hostPath type is File, so a node without LXCFS fails the mount instead of
// mounting an empty path.
func lxcfsVolumes(dir string) ([]corev1.Volume, []corev1.VolumeMount) {
	if dir == "" {
		return nil, nil
	}

	kind := corev1.HostPathFile
	volumes := make([]corev1.Volume, 0, len(lxcfsFiles))

	mounts := make([]corev1.VolumeMount, 0, len(lxcfsFiles))
	for _, file := range lxcfsFiles {
		name := LXCFSVolumePrefix + strings.ReplaceAll(strings.TrimPrefix(file, "/"), "/", "-")
		volumes = append(volumes, corev1.Volume{
			Name: name,
			HostPath: &corev1.HostPathVolumeSource{
				Path: path.Join(dir, file),
				Type: &kind,
			},
		})
		mounts = append(mounts, corev1.VolumeMount{
			Name:      name,
			MountPath: file,
			ReadOnly:  true,
		})
	}

	return volumes, mounts
}
