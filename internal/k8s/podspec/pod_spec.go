package podspec

import (
	"maps"
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
)

const (
	// runtimeVolumeSizeLimit caps the guest-tmpfs emptyDir holding sockets and runtime state.
	runtimeVolumeSizeLimit = "64Mi"
)

// imageExecutable is the rc-kube of the Pod image. The transcript reader runs
// it because rcctl, which creates the reader, does not know the rc-kube image
// of the controller.
func (runtime Runtime) imageExecutable() string {
	if runtime.os == corev1.Linux {
		return imageExecutable
	}

	return runtime.layout.executable
}

// runtimeEmptyDir backs rc-runtime with guest tmpfs on Linux so sockets and
// exec probes avoid virtiofs overhead under Kata microVMs.
func runtimeEmptyDir(osName corev1.OSName) *corev1.EmptyDirVolumeSource {
	if osName == corev1.Linux {
		return &corev1.EmptyDirVolumeSource{
			Medium:    corev1.StorageMediumMemory,
			SizeLimit: ptr.To(resource.MustParse(runtimeVolumeSizeLimit)),
		}
	}

	return &corev1.EmptyDirVolumeSource{}
}

func (runtime Runtime) podSpec(serviceAccount string, automount *bool, restart corev1.RestartPolicy, init []corev1.Container, containers []corev1.Container, volumes []corev1.Volume) corev1.PodSpec {
	spec := corev1.PodSpec{
		ServiceAccountName: serviceAccount, AutomountServiceAccountToken: automount,
		RestartPolicy: restart,
		NodeSelector:  maps.Clone(runtime.placement.NodeSelector), Tolerations: slices.Clone(runtime.placement.Tolerations),
		Affinity: runtime.placement.Affinity.DeepCopy(), RuntimeClassName: cloneStringPointer(runtime.placement.RuntimeClassName),
		SecurityContext: PodSecurityContext(runtime.os), InitContainers: init, Containers: containers, Volumes: volumes,
		// The containers' stop budgets add up to this period; see
		// podmanifest.TerminationGracePeriod.
		TerminationGracePeriodSeconds: ptr.To(int64(podmanifest.TerminationGracePeriod.Seconds())),
	}
	if runtime.os != Darwin {
		spec.OS = &corev1.PodOS{Name: runtime.os}
	}

	return spec
}

// DefaultResizePolicy returns a copy of policy, or NotRequired for both cpu
// and memory when policy is empty so in-place vertical scaling does not
// restart the runtime container by default.
func DefaultResizePolicy(policy []corev1.ContainerResizePolicy) []corev1.ContainerResizePolicy {
	if len(policy) == 0 {
		return []corev1.ContainerResizePolicy{
			{
				ResourceName:  corev1.ResourceCPU,
				RestartPolicy: corev1.NotRequired,
			},
			{
				ResourceName:  corev1.ResourceMemory,
				RestartPolicy: corev1.NotRequired,
			},
		}
	}

	return slices.Clone(policy)
}
