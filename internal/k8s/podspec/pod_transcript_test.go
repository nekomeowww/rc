package podspec

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestLinuxTranscriptReaderUsesImageRCKube(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	pod, err := runtime.TranscriptReaderPod(TranscriptPodIntent{
		Metadata:  metav1.ObjectMeta{Name: "logs"},
		Image:     testWindowsImage,
		HomeClaim: "home",
		ProcessID: testProcessName,
	})
	require.NoError(t, err)
	assert.Empty(t, pod.Spec.InitContainers)
	require.Len(t, pod.Spec.Volumes, 1)
	require.NotNil(t, pod.Spec.Volumes[0].PersistentVolumeClaim)
	assert.False(t, pod.Spec.Volumes[0].PersistentVolumeClaim.ReadOnly)
	require.Len(t, pod.Spec.Containers, 1)
	require.Len(t, pod.Spec.Containers[0].VolumeMounts, 1)
	assert.True(t, pod.Spec.Containers[0].VolumeMounts[0].ReadOnly)
	assert.Equal(t, []string{"rc-kube", transcriptCommand, testProcessName}, pod.Spec.Containers[0].Command)
}
