package podspec

import (
	"strconv"

	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/internal/common/hotmount"
)

// hotMountBusVolumes returns the two inline CSI volumes of the rc node plugin
// that receive Worktree hot mounts (ADR 0018). The bus root is owned by the
// runtime container user, so the Workspace user can write directly below
// /workspace.
func hotMountBusVolumes() []corev1.Volume {
	return []corev1.Volume{
		hotMountBusVolume(hotmount.WorkspaceVolume, hotmount.RoleWorkspace),
		hotMountBusVolume(hotmount.RootsVolume, hotmount.RoleRoots),
	}
}

func hotMountBusVolume(name, role string) corev1.Volume {
	owner := strconv.FormatInt(AgentUserID, 10)

	return corev1.Volume{
		Name: name,
		CSI: &corev1.CSIVolumeSource{
			Driver: hotmount.DriverName,
			VolumeAttributes: map[string]string{
				hotmount.AttributeRole: role,
				hotmount.AttributeUID:  owner,
				hotmount.AttributeGID:  owner,
			},
		},
	}
}

// hotMountBusMounts mounts the bus volumes with HostToContainer propagation,
// so the mounts rc-node attaches on the host appear in the running
// container.
func (runtime Runtime) hotMountBusMounts() []corev1.VolumeMount {
	propagation := corev1.MountPropagationHostToContainer

	return []corev1.VolumeMount{
		{
			Name:             hotmount.WorkspaceVolume,
			MountPath:        runtime.MountPath(hotmount.WorkspaceMountPath),
			MountPropagation: &propagation,
		},
		{
			Name:             hotmount.RootsVolume,
			MountPath:        runtime.MountPath(hotmount.RootsMountPath),
			MountPropagation: &propagation,
		},
	}
}
