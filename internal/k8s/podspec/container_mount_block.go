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

package podspec

// One-shot and mount-holding containers that run an rc-kube subcommand
// outside rc-kube run (decision R5 of the Pod Modules design): each is built
// in a container_*.go file, so a reader finds every such container and its
// arguments in one place.
//
// NOTICE: there is no NewFormatBlockContainer. Nothing renders the
// rc-kube format-block subcommand any more: mount-block formats a blank
// volume itself, and mount-docker-data replaced the format-block init
// container of Block-mode Docker storage. Add the constructor with the first
// Pod that runs format-block.

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/blockmount"
	"github.com/nekomeowww/rc/pkg/cliargs"
)

// blockBridgeSizeBytes sizes the guest-tmpfs bridge of a mount-block
// sidecar, which holds only mount points and a ready marker.
const blockBridgeSizeBytes = 4 << 20

// The flags of rc-kube mount-block.
const (
	blockDeviceFlag = "block-device"
	mountPathFlag   = "mount-path"
	readyFileFlag   = "ready-file"
	readOnlyFlag    = "read-only"
	uidFlag         = "uid"
	gidFlag         = "gid"
)

// NewMountBlockContainer returns the mount-block Native Sidecar of mount and the
// guest-tmpfs bridge EmptyDir it mounts into: the sidecar formats (if
// needed), mounts, resizes, and holds the Block PVC until Pod termination.
//
// Why a guest-tmpfs parent directory is used:
//   - Linux mount propagation propagates mounts made *inside* a shared mount
//     point (e.g. mounting ext4 at /home/agent inside /home).
//   - Under Kata microVMs, standard emptyDir is backed by virtiofs, whereas
//     StorageMediumMemory uses guest tmpfs where mount propagation works
//     natively inside the guest kernel.
func NewMountBlockContainer(mount blockmount.BlockMount) (corev1.Container, corev1.Volume) {
	parentDir := mount.ParentDir()
	readyFile := mount.ReadyFilePath()
	bridgeSize := resource.NewQuantity(blockBridgeSizeBytes, resource.BinarySI)

	bridgeVolume := corev1.Volume{
		Name: mount.BridgeVolumeName(),
		EmptyDir: &corev1.EmptyDirVolumeSource{
			Medium:    corev1.StorageMediumMemory,
			SizeLimit: bridgeSize,
		},
	}

	args := cliargs.New(podmanifest.MountBlockSubcommand).
		String(blockDeviceFlag, mount.DevicePath()).
		String(mountPathFlag, mount.MountPath).
		String(readyFileFlag, readyFile)
	if mount.ReadOnly {
		args.Bool(readOnlyFlag)
	} else {
		args.Int(uidFlag, mount.UID).Int(gidFlag, mount.GID)
	}

	bidirectional := corev1.MountPropagationBidirectional
	restartAlways := corev1.ContainerRestartPolicyAlways

	volumeMounts := []corev1.VolumeMount{
		{
			Name:             mount.BridgeVolumeName(),
			MountPath:        parentDir,
			MountPropagation: &bidirectional,
		},
	}

	sidecarResources := blockmount.DefaultSidecarResources()
	if mount.Resources != nil {
		sidecarResources = *mount.Resources.DeepCopy()
	}

	sidecar := corev1.Container{
		Name:          mount.ContainerName(),
		Image:         mount.RCKubeImage,
		RestartPolicy: &restartAlways,
		Command:       []string{rcKubeImageExecutable},
		Args:          args.Strings(),
		Resources:     sidecarResources,
		VolumeDevices: []corev1.VolumeDevice{mount.RawDevice()},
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
