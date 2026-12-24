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

// Package blockmount compiles Kubernetes Pod volume wiring for Block-mode PVCs
// (virtio-blk under Kata microVMs) shared across unprivileged containers via a
// Native Sidecar and guest-tmpfs Bidirectional -> HostToContainer mount
// propagation.
package blockmount

import (
	"cmp"
	"fmt"
	"path"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/pkg/k8s/podresize"
)

const (
	rcKubeImageExecutable = podmanifest.RCKubeImageExecutable
	mountBlockSubcommand  = podmanifest.MountBlockSubcommand
	bridgeSizeBytes       = 4 << 20
)

// BlockMount describes one Block-mode PVC mounted into a Linux Pod through a
// privileged `rc-kube mount-block` Native Sidecar and a guest-tmpfs bridge
// EmptyDir. Each distinct Name yields collision-free container, device, bridge
// volume, and ready-marker names so one Pod can attach multiple Block volumes
// (for example "home", "cache", or prefix/data disks).
type BlockMount struct {
	// Name is the logical volume identifier (e.g. "home", "cache").
	Name string
	// PVCVolumeName is the Pod.Spec.Volumes entry backing this Block PVC.
	PVCVolumeName string
	// MountPath is the target filesystem path inside ParentDir (e.g. "/home/agent").
	MountPath string
	// MountParentDir overrides the Bidirectional bridge directory. Defaults to
	// path.Dir(MountPath).
	MountParentDir string
	// RCKubeImage is the container image carrying rc-kube, e2fsprogs, and util-linux.
	RCKubeImage string
	// UID and GID own MountPath when writable (negative skips chown).
	UID int64
	GID int64
	// ReadOnly mounts the block device read-only without formatting or resizing.
	ReadOnly bool
	// Resources overrides the default sidecar resource requirements when
	// non-nil. A non-nil pointer to an empty ResourceRequirements clears
	// container-level CPU and memory (for example under PodLevelResources).
	Resources *corev1.ResourceRequirements
}

// DefaultSidecarResources returns the default container resource requirements
// for a BlockMount sidecar when the Pod configures container-level memory
// limits.
func DefaultSidecarResources() corev1.ResourceRequirements {
	return corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("10m"),
			corev1.ResourceMemory: resource.MustParse("32Mi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse("128Mi"),
		},
	}
}

// SidecarResourcesForPod returns container resources for a BlockMount native
// sidecar that are safe under Kata microVMs and Kubernetes PodLevelResources:
//   - When podLevelResources is true and parentResources specifies CPU or
//     memory, returns empty resources so every container shares
//     pod.Spec.Resources without leaking requests or conflicting limits.
//   - When parentResources has no memory limit, omits Limits.Memory so Kata
//     CLH does not size the entire microVM to 128MiB.
//   - Otherwise returns DefaultSidecarResources().
func SidecarResourcesForPod(parentResources corev1.ResourceRequirements, podLevelResources bool) corev1.ResourceRequirements {
	if podLevelResources {
		podRes := podresize.ResizableOnlyResources(parentResources)
		if len(podRes.Requests) > 0 || len(podRes.Limits) > 0 {
			return corev1.ResourceRequirements{}
		}
	}

	res := DefaultSidecarResources()
	memLimit, ok := parentResources.Limits[corev1.ResourceMemory]
	if !ok || memLimit.IsZero() {
		res.Limits = nil
	}

	return res
}

// ContainerName returns the deterministic Native Sidecar name for this volume.
func (m BlockMount) ContainerName() string {
	return "mount-" + m.Name
}

// DevicePath returns the raw block device path inside the mount sidecar.
func (m BlockMount) DevicePath() string {
	return "/dev/rc-block-" + m.Name
}

// BridgeVolumeName returns the guest-tmpfs EmptyDir name used to propagate the
// ext4 mount from the sidecar into sibling containers.
func (m BlockMount) BridgeVolumeName() string {
	return "rc-mount-" + m.Name
}

// ParentDir returns the directory where the bridge EmptyDir is mounted.
func (m BlockMount) ParentDir() string {
	return cmp.Or(m.MountParentDir, path.Dir(m.MountPath))
}

// ReadyFilePath returns the readiness marker file written inside ParentDir
// once MountPath is mounted.
func (m BlockMount) ReadyFilePath() string {
	return path.Join(m.ParentDir(), fmt.Sprintf(".rc-mount-%s-ready", m.Name))
}

// Sidecar builds the Native Sidecar and guest-tmpfs bridge EmptyDir that
// format (if needed), mount, resize, and hold this Block PVC until Pod
// termination.
//
// Why a guest-tmpfs parent directory is used:
//   - Linux mount propagation propagates mounts made *inside* a shared mount
//     point (e.g. mounting ext4 at /home/agent inside /home).
//   - Under Kata microVMs, standard emptyDir is backed by virtiofs, whereas
//     StorageMediumMemory uses guest tmpfs where mount propagation works
//     natively inside the guest kernel.
func (m BlockMount) Sidecar() (corev1.Container, corev1.Volume) {
	parentDir := m.ParentDir()
	readyFile := m.ReadyFilePath()
	bridgeSize := resource.NewQuantity(bridgeSizeBytes, resource.BinarySI)

	bridgeVolume := corev1.Volume{
		Name: m.BridgeVolumeName(),
		EmptyDir: &corev1.EmptyDirVolumeSource{
			Medium:    corev1.StorageMediumMemory,
			SizeLimit: bridgeSize,
		},
	}

	args := []string{
		mountBlockSubcommand,
		"--block-device=" + m.DevicePath(),
		"--mount-path=" + m.MountPath,
		"--ready-file=" + readyFile,
	}
	if m.ReadOnly {
		args = append(args, "--read-only")
	} else {
		args = append(args,
			fmt.Sprintf("--uid=%d", m.UID),
			fmt.Sprintf("--gid=%d", m.GID),
		)
	}

	bidirectional := corev1.MountPropagationBidirectional
	restartAlways := corev1.ContainerRestartPolicyAlways

	volumeMounts := []corev1.VolumeMount{
		{
			Name:             m.BridgeVolumeName(),
			MountPath:        parentDir,
			MountPropagation: &bidirectional,
		},
	}

	sidecarResources := DefaultSidecarResources()
	if m.Resources != nil {
		sidecarResources = *m.Resources.DeepCopy()
	}

	sidecar := corev1.Container{
		Name:          m.ContainerName(),
		Image:         m.RCKubeImage,
		RestartPolicy: &restartAlways,
		Command:       []string{rcKubeImageExecutable},
		Args:          args,
		Resources:     sidecarResources,
		VolumeDevices: []corev1.VolumeDevice{m.RawDevice()},
		VolumeMounts:  volumeMounts,
		StartupProbe: &corev1.Probe{
			Exec: &corev1.ExecAction{
				Command: []string{
					"test",
					"-f",
					readyFile,
				},
			},
			PeriodSeconds:    1,
			TimeoutSeconds:   2,
			FailureThreshold: 60,
		},
		SecurityContext: &corev1.SecurityContext{
			Privileged:   ptr.To(true),
			RunAsNonRoot: ptr.To(false),
			RunAsUser:    ptr.To[int64](0),
			RunAsGroup:   ptr.To[int64](0),
		},
	}

	return sidecar, bridgeVolume
}

// ConsumerMount returns the HostToContainer mount at ParentDir so sibling
// containers see the ext4 filesystem at MountPath.
func (m BlockMount) ConsumerMount(readOnly bool) corev1.VolumeMount {
	return m.ConsumerMountAt(m.ParentDir(), readOnly)
}

// ConsumerMountAt returns a HostToContainer mount of the bridge EmptyDir at a
// custom parent directory (for example seed-home mounting at /mnt/rc/seed-home
// so the image's own /home/agent stays visible).
func (m BlockMount) ConsumerMountAt(parentDir string, readOnly bool) corev1.VolumeMount {
	propagation := corev1.MountPropagationHostToContainer

	return corev1.VolumeMount{
		Name:             m.BridgeVolumeName(),
		MountPath:        parentDir,
		ReadOnly:         readOnly,
		MountPropagation: &propagation,
	}
}

// RawDevice returns the VolumeDevice attaching PVCVolumeName at DevicePath
// (used by mount sidecars and unprivileged warm-suspend hold Pods).
func (m BlockMount) RawDevice() corev1.VolumeDevice {
	return corev1.VolumeDevice{
		Name:       m.PVCVolumeName,
		DevicePath: m.DevicePath(),
	}
}
