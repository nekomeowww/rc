package podspec

import (
	"path"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"

	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/blockmount"
	"github.com/nekomeowww/rc/pkg/cliargs"
)

// SeedHomeContainerName copies the home of the runtime image into the home
// volume, which the runtime mounts over it.
const SeedHomeContainerName = "seed-home"

// seedHomeMountPath is where the seed container mounts the home volume, so
// the home of the image stays visible at its own path.
const seedHomeMountPath = "/mnt/rc/seed-home"

// seedHome returns the init container that seeds the home volume from the
// home of image once; rc-kube env seed records that in the volume.
func (runtime Runtime) seedHome(image string, rcKubeMount corev1.VolumeMount, homeBlock *blockmount.BlockMount) corev1.Container {
	targetDir := seedHomeMountPath
	homeMount := corev1.VolumeMount{
		Name:      homeVolumeName,
		MountPath: seedHomeMountPath,
	}

	if homeBlock != nil {
		// Mount the shared Bidirectional parent at seedHomeMountPath so the
		// ext4 filesystem mounted at <parent>/<base> is visible without
		// shadowing the image's /home/agent source directory.
		homeMount = homeBlock.ConsumerMountAt(seedHomeMountPath, false)
		targetDir = path.Join(seedHomeMountPath, path.Base(runtime.layout.home))
	}

	return corev1.Container{
		Name:  SeedHomeContainerName,
		Image: image,
		Command: cliargs.New(runtime.layout.executable, envCommand, "seed").
			String(processwire.EnvSeedSourceFlag, runtime.layout.home).
			String(processwire.EnvSeedTargetFlag, targetDir).
			Strings(),
		VolumeMounts: []corev1.VolumeMount{
			homeMount,
			rcKubeMount,
		},
		SecurityContext: ContainerSecurityContext(runtime.os),
	}
}

// PrepareHomeMountsContainerName creates missing parent directories under the
// Linux home volume as the unprivileged agent user before any container mounts
// nested volumes (such as projected credential SubPath files) into them.
//
// NOTICE: When a container mounts a SubPath file (for example
// /home/agent/.codex/auth.json) onto a brand-new home PVC before its parent
// directory exists, the container runtime creates the parent directory as
// root:root 0755, leaving it unwritable by UID 1000 (agent) even when Pod
// fsGroup=1000 is set.
const PrepareHomeMountsContainerName = "prepare-home-mounts"

// homeMountParentDirs returns the sorted, deduplicated parent directories
// strictly inside homeDir for mounts targeting paths nested under homeDir.
func homeMountParentDirs(homeDir string, mounts []corev1.VolumeMount) []string {
	cleanHome := path.Clean(homeDir)
	homePrefix := cleanHome + "/"

	var dirs []string

	for _, mount := range mounts {
		cleanMount := path.Clean(mount.MountPath)
		if !strings.HasPrefix(cleanMount, homePrefix) {
			continue
		}

		parent := path.Dir(cleanMount)
		if !strings.HasPrefix(parent, homePrefix) {
			continue
		}

		dirs = append(dirs, parent)
	}

	if len(dirs) == 0 {
		return nil
	}

	slices.Sort(dirs)

	return slices.Compact(dirs)
}

func (runtime Runtime) prepareHomeMounts(image string, dirs []string, homeMount corev1.VolumeMount) corev1.Container {
	cleanHome := path.Clean(runtime.layout.home)
	sensitive := make([]string, 0, len(dirs))

	for _, dir := range dirs {
		if isSensitiveHomeDir(cleanHome, dir) {
			sensitive = append(sensitive, dir)
		}
	}

	var command []string
	if len(sensitive) == 0 {
		command = make([]string, 0, len(dirs)+3)
		command = append(command, "mkdir", "-p", "--")
		command = append(command, dirs...)
	} else {
		script := `mkdir -p -- "$@"; for d in "$@"; do case "$d" in ` + cleanHome + `/.ssh|` + cleanHome + `/.ssh/*|` + cleanHome + `/.gnupg|` + cleanHome + `/.gnupg/*) chmod 0700 -- "$d" ;; esac; done`
		command = make([]string, 0, len(dirs)+4)
		command = append(command, "sh", "-ceu", script, "prepare-home-mounts")
		command = append(command, dirs...)
	}

	return corev1.Container{
		Name:    PrepareHomeMountsContainerName,
		Image:   image,
		Command: command,
		VolumeMounts: []corev1.VolumeMount{
			homeMount,
		},
		SecurityContext: ContainerSecurityContext(runtime.os),
	}
}

func isSensitiveHomeDir(cleanHome, dir string) bool {
	for _, base := range []string{
		path.Join(cleanHome, ".ssh"),
		path.Join(cleanHome, ".gnupg"),
	} {
		if dir == base || strings.HasPrefix(dir, base+"/") {
			return true
		}
	}

	return false
}
