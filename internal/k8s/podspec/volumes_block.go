package podspec

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/internal/k8s/podspec/features/blockmount"
	"github.com/nekomeowww/rc/pkg/k8s/podresize"
)

func (runtime Runtime) linuxBlockMountWiring(
	intent WorkspacePodIntent,
	homeMount corev1.VolumeMount,
	rcKubeMount corev1.VolumeMount,
) (corev1.VolumeMount, []corev1.Container, []corev1.Volume, []corev1.VolumeMount) {
	blockSidecarResources := blockmount.SidecarResourcesForPod(intent.Resources, intent.PodLevelResources)
	podRes := podresize.ResizableOnlyResources(intent.Resources)
	hasPodLevelResources := intent.PodLevelResources && (len(podRes.Requests) > 0 || len(podRes.Limits) > 0)

	var (
		initContainers []corev1.Container
		volumes        []corev1.Volume
		homeBlock      *blockmount.BlockMount
	)

	consumerMounts := make([]corev1.VolumeMount, 0, len(intent.AdditionalBlockMounts))

	if intent.HomeBlockVolume {
		bm := blockmount.BlockMount{
			Name:          homeVolumeName,
			PVCVolumeName: homeVolumeName,
			MountPath:     runtime.MountPath(runtime.layout.home),
			RCKubeImage:   intent.RCKubeImage,
			UID:           AgentUserID,
			GID:           AgentUserID,
			Resources:     ptr.To(blockSidecarResources),
		}
		homeBlock = &bm
		mountHomeSidecar, homeMountVolume := NewMountBlockContainer(bm)
		initContainers = append(initContainers, mountHomeSidecar)
		volumes = append(volumes, homeMountVolume)
		homeMount = bm.ConsumerMount(false)
	}

	if intent.SeedHome {
		initContainers = append(initContainers, runtime.seedHome(intent.Image, rcKubeMount, homeBlock))
	}

	for _, additional := range intent.AdditionalBlockMounts {
		bm := additional
		if bm.RCKubeImage == "" {
			bm.RCKubeImage = intent.RCKubeImage
		}

		if bm.Resources == nil {
			bm.Resources = ptr.To(blockSidecarResources)
		} else if hasPodLevelResources {
			stripped := podresize.NonResizableResources(*bm.Resources)
			bm.Resources = &stripped
		}

		mountSidecar, bridgeVol := NewMountBlockContainer(bm)
		initContainers = append(initContainers, mountSidecar)
		volumes = append(volumes, bridgeVol)
		consumerMounts = append(consumerMounts, bm.ConsumerMount(bm.ReadOnly))
	}

	return homeMount, initContainers, volumes, consumerMounts
}
