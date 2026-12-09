package rcplatform

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

func TestEnvironmentPaths(t *testing.T) {
	t.Parallel()

	tests := []struct {
		os         corev1.OSName
		mount      string
		config     string
		file       string
		executable string
	}{
		{
			os:         corev1.Linux,
			mount:      testPrefixPath,
			config:     "/run/rc/environments",
			file:       "/run/rc/environments/activation.json",
			executable: RCKubeExecutable,
		},
		{
			os:         corev1.Windows,
			mount:      `C:\opt\rc\envs\py`,
			config:     `C:\run\rc\environments`,
			file:       `C:\run\rc\environments\activation.json`,
			executable: windowsExecutable,
		},
	}
	for _, tt := range tests {
		t.Run(string(tt.os), func(t *testing.T) {
			t.Parallel()

			runtime, err := Resolve(Target{OS: tt.os})
			require.NoError(t, err)

			assert.Equal(t, tt.mount, runtime.EnvironmentMountPath("py"))
			assert.Equal(t, tt.config, runtime.EnvironmentConfigPath())
			assert.Equal(t, tt.file, runtime.EnvironmentConfigFile("activation.json"))
			assert.Equal(t, tt.executable, runtime.Executable())
		})
	}
}

func TestLinuxWorkspacePodSeedsHomeFromItsImage(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	intent := testRCKubeIntent()
	intent.SeedHome = true

	pod, err := runtime.WorkspacePod(intent)
	require.NoError(t, err)

	assertInstallsRCKube(t, pod)
	require.Len(t, pod.Spec.InitContainers, 3)
	seed := pod.Spec.InitContainers[1]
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
	assert.Equal(t, "prepare", pod.Spec.InitContainers[2].Name)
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

func TestWorkspacePodPassesActivationFileToSupervisor(t *testing.T) {
	t.Parallel()

	for _, os := range []corev1.OSName{corev1.Linux, corev1.Windows} {
		runtime, err := Resolve(Target{OS: os})
		require.NoError(t, err)

		intent := testRCKubeIntent()
		intent.ActivationFile = runtime.EnvironmentConfigFile("activation.json")

		pod, err := runtime.WorkspacePod(intent)
		require.NoError(t, err)

		args := pod.Spec.Containers[0].Args
		index := -1

		for i, arg := range args {
			if arg == "--activation-file" {
				index = i
			}
		}

		require.GreaterOrEqual(t, index, 0, os)
		require.Less(t, index+1, len(args))
		assert.Equal(t, intent.ActivationFile, args[index+1], os)

		pod, err = runtime.WorkspacePod(testRCKubeIntent())
		require.NoError(t, err)
		assert.NotContains(t, pod.Spec.Containers[0].Args, "--activation-file", "no activation without environments")
	}
}

func TestDarwinWorkspacePodRejectsActivationFile(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: Darwin})
	require.NoError(t, err)

	intent := testRCKubeIntent()
	intent.ActivationFile = "/run/rc/environments/activation.json"

	_, err = runtime.WorkspacePod(intent)
	assert.Error(t, err)
}
