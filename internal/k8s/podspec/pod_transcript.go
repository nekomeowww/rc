package podspec

import (
	"errors"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	transcriptCommand = "transcript"
)

// TranscriptPodIntent describes a one-shot retained transcript reader.
type TranscriptPodIntent struct {
	Metadata                    metav1.ObjectMeta
	Image, HomeClaim, ProcessID string
}

// TranscriptReaderPod compiles a placement-correct, read-only helper Pod.
func (runtime Runtime) TranscriptReaderPod(intent TranscriptPodIntent) (*corev1.Pod, error) {
	if intent.ProcessID == "" {
		return nil, errors.New("transcript process ID is required")
	}

	automount := false
	container := corev1.Container{
		Name: "reader", Image: intent.Image,
		Command:         []string{runtime.imageExecutable(), transcriptCommand, intent.ProcessID},
		VolumeMounts:    []corev1.VolumeMount{{Name: homeVolumeName, MountPath: runtime.MountPath(runtime.layout.home), ReadOnly: true}},
		SecurityContext: ContainerSecurityContext(runtime.os),
	}
	// NOTICE: Keep PersistentVolumeClaim.ReadOnly false and enforce read-only
	// access on the container VolumeMount instead. Setting ReadOnly on the PVC
	// source mounts the underlying block device's XFS superblock read-only,
	// which can poison a concurrent or fast-wake RW NodePublishVolume on the
	// same node if CSI NodeUnpublishVolume overlaps with it.
	volumes := []corev1.Volume{{Name: homeVolumeName, PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: intent.HomeClaim, ReadOnly: false}}}

	return &corev1.Pod{
		ObjectMeta: *intent.Metadata.DeepCopy(),
		Spec:       runtime.podSpec("", &automount, corev1.RestartPolicyNever, nil, []corev1.Container{container}, volumes),
	}, nil
}
