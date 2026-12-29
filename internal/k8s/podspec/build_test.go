package podspec

import (
	"slices"
	"strings"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	testBuildImage      = "registry.example.com/envs/base:1"
	testEnvToolsImage   = "example/env-tools:1.2.3"
	testBuildSecretID   = "pip-token"
	testBuildPushSecret = "registry-push"
	testPrefixPath      = "/opt/rc/envs/py"
	testLinuxHome       = "/home/agent"
)

func testBuildIntent() BuildPodIntent {
	return BuildPodIntent{
		Metadata:      metav1.ObjectMeta{Name: "py-build", Namespace: "default"},
		Image:         testBuildImage,
		RCKubeImage:   testRCKubeImage,
		EnvToolsImage: testEnvToolsImage,
		VolumeClaim:   "environment-py-build-2",
		ConfigMap:     "py-build",
		Secrets: []BuildSecret{
			{
				ID:         testBuildSecretID,
				SecretName: "pip",
				Key:        "token",
			},
		},
	}
}

func mountPaths(mounts []corev1.VolumeMount) []string {
	return lo.Map(mounts, func(mount corev1.VolumeMount, _ int) string { return mount.MountPath })
}

func TestEnvironmentBuildPodReplaysIntoTheHome(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	pod, err := runtime.EnvironmentBuildPod(testBuildIntent())
	require.NoError(t, err)

	assert.Equal(t, corev1.RestartPolicyNever, pod.Spec.RestartPolicy)
	require.NotNil(t, pod.Spec.AutomountServiceAccountToken)
	assert.False(t, *pod.Spec.AutomountServiceAccountToken, "a build never talks to the API server")
	assert.Empty(t, pod.Spec.InitContainers, "a replay needs no init containers")
	require.Len(t, pod.Spec.Containers, 1)
	apply := pod.Spec.Containers[0]
	assert.Equal(t, BuildApplyContainerName, apply.Name)
	assert.Equal(t, testBuildImage, apply.Image, "steps run in the environment's image")
	assert.Equal(t, RCKubeExecutable+" env apply --config=/run/rc/build/config/apply.json --termination-log=/dev/termination-log", strings.Join(apply.Command, " "))
	assert.Equal(t, []string{
		testLinuxHome,
		"/run/rc/build/config",
		"/run/rc/build/secrets/" + testBuildSecretID,
		RCKubeDirectory,
		EnvToolsDirectory,
	}, mountPaths(apply.VolumeMounts))

	rcKube, found := lo.Find(pod.Spec.Volumes, func(volume corev1.Volume) bool { return volume.Name == rcKubeVolumeName })
	require.True(t, found, "rc-kube comes from an image volume")
	require.NotNil(t, rcKube.Image)
	assert.Equal(t, testRCKubeImage, rcKube.Image.Reference)

	tools, found := lo.Find(pod.Spec.Volumes, func(volume corev1.Volume) bool { return volume.Name == buildToolsVolumeName })
	require.True(t, found, "the tools come from an image volume")
	require.NotNil(t, tools.Image)
	assert.Equal(t, testEnvToolsImage, tools.Image.Reference)
	assert.Equal(t, BuildPaths{
		Home:            testLinuxHome,
		Config:          "/run/rc/build/config",
		Secrets:         "/run/rc/build/secrets",
		Tools:           EnvToolsDirectory,
		Prepared:        "/run/rc/build/prepared",
		Output:          "/run/rc/build/output",
		PushCredentials: "/run/rc/build/docker/config.json",
	}, runtime.BuildPaths())
}

func TestEnvironmentBuildPodMountsAPrefixVolumeOverItsPrefix(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	intent := testBuildIntent()
	intent.MountPath = testPrefixPath

	pod, err := runtime.EnvironmentBuildPod(intent)
	require.NoError(t, err)

	mounts := pod.Spec.Containers[0].VolumeMounts
	assert.Equal(t, homeVolumeName, mounts[0].Name)
	assert.Equal(t, testPrefixPath, mounts[0].MountPath)
	assert.Contains(t, mountPaths(mounts), testLinuxHome, "the home is scratch space")

	apply := pod.Spec.Containers[0]
	assert.Contains(t, apply.Env, corev1.EnvVar{Name: "RC_ENV_PREFIX", Value: testPrefixPath}, "setup steps find the prefix")
	assert.Equal(t, "--prefix="+testPrefixPath, apply.Command[len(apply.Command)-1], "a build that leaves the prefix empty fails")
}

func TestEnvironmentBuildPodIsolatesTheCaptureStages(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	intent := testBuildIntent()
	intent.Capture = &BuildCapture{PushSecret: testBuildPushSecret}

	pod, err := runtime.EnvironmentBuildPod(intent)
	require.NoError(t, err)

	names := lo.Map(pod.Spec.InitContainers, func(container corev1.Container, _ int) string { return container.Name })
	require.Equal(t, []string{buildPrepareContainerName, buildRunContainerName, BuildPublishContainerName}, names)

	prepare, run, publish := pod.Spec.InitContainers[0], pod.Spec.InitContainers[1], pod.Spec.InitContainers[2]

	const (
		pushDirectory = "/run/rc/build/docker"
		secretFile    = "/run/rc/build/secrets/" + testBuildSecretID
	)

	assert.Equal(t, testRCKubeImage, prepare.Image)
	assert.Contains(t, mountPaths(prepare.VolumeMounts), pushDirectory)
	assert.NotContains(t, mountPaths(prepare.VolumeMounts), secretFile)
	assert.True(t, *pod.Spec.SecurityContext.RunAsNonRoot, "stages other than run are not root")
	assert.Nil(t, prepare.SecurityContext.RunAsUser, "prepare runs as the Pod's non-root user")

	assert.Equal(t, testBuildImage, run.Image)
	assert.Equal(t, RCKubeExecutable+" env build run --config=/run/rc/build/config/build.json", strings.Join(run.Command, " "))
	assert.Contains(t, mountPaths(run.VolumeMounts), secretFile)
	assert.NotContains(t, mountPaths(run.VolumeMounts), pushDirectory, "the stage that runs user code never sees the push credentials")
	assert.Zero(t, *run.SecurityContext.RunAsUser, "the steps change the root filesystem")
	assert.False(t, *run.SecurityContext.RunAsNonRoot)

	assert.Equal(t, testRCKubeImage, publish.Image)
	assert.Contains(t, publish.Command, "--termination-log=/dev/termination-log")
	assert.Contains(t, mountPaths(publish.VolumeMounts), pushDirectory)
	assert.NotContains(t, mountPaths(publish.VolumeMounts), secretFile)
	output, found := lo.Find(publish.VolumeMounts, func(mount corev1.VolumeMount) bool { return mount.MountPath == "/run/rc/build/output" })
	require.True(t, found)
	assert.True(t, output.ReadOnly, "publish only reads what the run stage wrote")

	secretVolumes := 0

	for _, volume := range pod.Spec.Volumes {
		if volume.Secret == nil {
			continue
		}

		secretVolumes++

		require.NotNil(t, volume.Secret.DefaultMode, "secret volume %s must restrict file permissions", volume.Name)
		assert.Equal(t, int32(0o440), *volume.Secret.DefaultMode, "secret volume %s must be owner-and-group read-only", volume.Name)
	}

	assert.Equal(t, 2, secretVolumes, "expected both build secret and push secret volumes")
}

func TestEnvironmentBuildPodOnWindows(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Windows})
	require.NoError(t, err)

	pod, err := runtime.EnvironmentBuildPod(testBuildIntent())
	require.NoError(t, err)

	assert.Empty(t, pod.Spec.InitContainers, "Windows images bring their own rc-kube")
	apply := pod.Spec.Containers[0]
	assert.Nil(t, apply.Command)
	assert.Equal(t, windowsExecutable+` env apply --config=C:\run\rc\build\config\apply.json --termination-log=/dev/termination-log`, strings.Join(apply.Args, " "))
	assert.NotContains(t, mountPaths(apply.VolumeMounts), EnvToolsDirectory, "the env-tools image is Linux-only")
	assert.Equal(t, `C:\run\rc\build\secrets\token`, runtime.BuildSecretFile("token"))
	assert.Equal(t, `C:\rel\sub`, runtime.MountPath("rel/sub"), "relative mount paths must anchor to the drive root instead of producing C:rel")
	assert.Equal(t, "/opt/rc/env-tools", EnvToolsDirectory, "env-tools must not collide with /opt/rc/tools used by envcache")

	intent := testBuildIntent()
	intent.Capture = &BuildCapture{}
	_, err = runtime.EnvironmentBuildPod(intent)
	require.ErrorIs(t, err, ErrUnsupportedOS)
}

// TestEnvironmentBuildPodReportsTheEndOfALogWithoutATerminationLog keeps the
// error of a stage that failed before it wrote its termination log, such as
// rc-kube's own error line, in the container's termination message.
func TestEnvironmentBuildPodReportsTheEndOfALogWithoutATerminationLog(t *testing.T) {
	t.Parallel()

	for _, os := range []corev1.OSName{corev1.Linux, corev1.Windows} {
		runtime, err := Resolve(Target{OS: os})
		require.NoError(t, err)

		intent := testBuildIntent()
		if os == corev1.Linux {
			intent.Capture = &BuildCapture{PushSecret: testBuildPushSecret}
		}

		pod, err := runtime.EnvironmentBuildPod(intent)
		require.NoError(t, err)

		checked := 0

		for _, container := range append(slices.Clone(pod.Spec.InitContainers), pod.Spec.Containers...) {
			checked++

			assert.Equal(t, corev1.TerminationMessageFallbackToLogsOnError, container.TerminationMessagePolicy, "%s container %s", os, container.Name)
		}

		assert.Positive(t, checked, "%s build Pod must have at least one checked build container", os)
	}
}

func TestEnvironmentBuildPodBlockVolume(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	t.Run("prepends mount-home sidecar and uses bridge mount for home replay without memory limit", func(t *testing.T) {
		t.Parallel()

		intent := testBuildIntent()
		intent.BlockVolume = true

		pod, err := runtime.EnvironmentBuildPod(intent)
		require.NoError(t, err)

		require.Len(t, pod.Spec.InitContainers, 1)
		mountHome := pod.Spec.InitContainers[0]
		assert.Equal(t, "mount-home", mountHome.Name)
		require.NotNil(t, mountHome.RestartPolicy)
		assert.Equal(t, corev1.ContainerRestartPolicyAlways, *mountHome.RestartPolicy)
		assert.Contains(t, mountHome.Args, "--mount-path="+testLinuxHome)
		assert.Empty(t, mountHome.Resources.Limits, "mount-home must omit memory limit when build Pod has no memory limit")
		require.Len(t, mountHome.VolumeDevices, 1)
		assert.Equal(t, homeVolumeName, mountHome.VolumeDevices[0].Name)

		apply := pod.Spec.Containers[0]
		assert.Equal(t, "rc-mount-home", apply.VolumeMounts[0].Name)
		assert.Equal(t, "/home", apply.VolumeMounts[0].MountPath)
		require.NotNil(t, apply.VolumeMounts[0].MountPropagation)
		assert.Equal(t, corev1.MountPropagationHostToContainer, *apply.VolumeMounts[0].MountPropagation)
		assert.Empty(t, apply.VolumeDevices)

		bridge, found := lo.Find(pod.Spec.Volumes, func(v corev1.Volume) bool {
			return v.Name == "rc-mount-home"
		})
		require.True(t, found)
		require.NotNil(t, bridge.EmptyDir)
		assert.Equal(t, corev1.StorageMediumMemory, bridge.EmptyDir.Medium)
	})

	t.Run("prepends mount-home before capture stages for prefix build with memory limit", func(t *testing.T) {
		t.Parallel()

		intent := testBuildIntent()
		intent.MountPath = testPrefixPath
		intent.BlockVolume = true
		intent.Capture = &BuildCapture{PushSecret: testBuildPushSecret}
		intent.Resources = corev1.ResourceRequirements{
			Limits: corev1.ResourceList{
				corev1.ResourceMemory: resource.MustParse("4Gi"),
			},
		}

		pod, err := runtime.EnvironmentBuildPod(intent)
		require.NoError(t, err)

		names := lo.Map(pod.Spec.InitContainers, func(c corev1.Container, _ int) string { return c.Name })
		require.Equal(t, []string{
			"mount-home",
			buildPrepareContainerName,
			buildRunContainerName,
			BuildPublishContainerName,
		}, names)

		mountHome := pod.Spec.InitContainers[0]
		assert.Contains(t, mountHome.Args, "--mount-path="+testPrefixPath)
		assert.Equal(t, resource.MustParse("128Mi"), mountHome.Resources.Limits[corev1.ResourceMemory])

		apply := pod.Spec.Containers[0]
		assert.Equal(t, "rc-mount-home", apply.VolumeMounts[0].Name)
		assert.Equal(t, "/opt/rc/envs", apply.VolumeMounts[0].MountPath)
		assert.Contains(t, mountPaths(apply.VolumeMounts), testLinuxHome, "scratch home emptyDir remains mounted")
	})
}
