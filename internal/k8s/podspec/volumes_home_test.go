package podspec

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

func TestLinuxWorkspacePodSeedsHomeFromItsImage(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	intent := testRCKubeIntent()
	intent.SeedHome = true

	pod, err := runtime.WorkspacePod(intent)
	require.NoError(t, err)

	assertInjectsRCKube(t, pod)
	require.Len(t, pod.Spec.InitContainers, 2)
	seed := pod.Spec.InitContainers[0]
	assert.Equal(t, SeedHomeContainerName, seed.Name, "seed the home before any initializer uses it")
	assert.Equal(t, intent.Image, seed.Image, "copy the home of the runtime image")
	assert.Equal(t, []string{
		RCKubeExecutable,
		"env",
		"seed",
		"--from",
		runtime.layout.home,
		"--to",
		seedHomeMountPath,
	}, seed.Command)
	assert.Contains(t, seed.VolumeMounts, corev1.VolumeMount{
		Name:      homeVolumeName,
		MountPath: seedHomeMountPath,
	}, "mount the home volume beside the image's home, not over it")
	assert.NotNil(t, findRCKubeMount(seed))
	assert.Equal(t, "prepare", pod.Spec.InitContainers[1].Name)
}

func TestWorkspacePodWithoutHomeSeedSeedsNothing(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	pod, err := runtime.WorkspacePod(testRCKubeIntent())
	require.NoError(t, err)

	require.NotEmpty(t, pod.Spec.InitContainers, "Linux Workspace Pods still run the rc-kube install init container")

	for _, container := range pod.Spec.InitContainers {
		assert.NotEqual(t, SeedHomeContainerName, container.Name)
	}
}

func TestNonLinuxWorkspacePodRejectsHomeSeed(t *testing.T) {
	t.Parallel()

	for _, os := range []corev1.OSName{corev1.Windows, Darwin} {
		runtime, err := Resolve(Target{OS: os})
		require.NoError(t, err)

		intent := testRCKubeIntent()
		intent.SeedHome = true

		_, err = runtime.WorkspacePod(intent)
		assert.Error(t, err, os)
	}
}
