package podspec

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/nekomeowww/rc/internal/common/lifecycle"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	processwire "github.com/nekomeowww/rc/internal/common/process"
)

func testRCKubeIntent() WorkspacePodIntent {
	action := lifecycle.Action{Script: "true"}

	return WorkspacePodIntent{
		Metadata:     metav1.ObjectMeta{Name: testProcessName},
		Image:        testWindowsImage,
		HomeClaim:    testProcessName,
		HomeHostPath: "/var/lib/rc/" + testProcessName,
		Initializers: []Initializer{
			{
				Name:   "prepare",
				Image:  "example/prepare",
				Action: action,
			},
		},
		BeforeStop:  []lifecycle.Action{action},
		RCKubeImage: testRCKubeImage,
	}
}

func findRCKubeMount(container corev1.Container) *corev1.VolumeMount {
	for index := range container.VolumeMounts {
		if container.VolumeMounts[index].Name == rcKubeVolumeName {
			return &container.VolumeMounts[index]
		}
	}

	return nil
}

func findVolume(pod *corev1.Pod, name string) *corev1.Volume {
	for index := range pod.Spec.Volumes {
		if pod.Spec.Volumes[index].Name == name {
			return &pod.Spec.Volumes[index]
		}
	}

	return nil
}

func assertInjectsRCKube(t *testing.T, pod *corev1.Pod) {
	t.Helper()

	volume := findVolume(pod, rcKubeVolumeName)
	require.NotNil(t, volume)
	assert.Nil(t, volume.EmptyDir, "rc-kube-bin uses ImageVolume instead of emptyDir")
	require.NotNil(t, volume.Image, "rc-kube-bin mounts the rc-kube image directly")
	assert.Equal(t, testRCKubeImage, volume.Image.Reference)
	assert.Equal(t, corev1.PullIfNotPresent, volume.Image.PullPolicy)
}

func TestLinuxWorkspacePodRunsInjectedRCKube(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	runtime, err := Resolve(Target{OS: corev1.Linux})
	requirements.NoError(err)

	pod, err := runtime.WorkspacePod(testRCKubeIntent())
	requirements.NoError(err)

	assertInjectsRCKube(t, pod)
	requirements.Len(pod.Spec.InitContainers, 1)
	initializer := pod.Spec.InitContainers[0]
	assertions.Equal("example/prepare", initializer.Image, "an initializer keeps its own image")
	assertions.Equal(RCKubeExecutable, initializer.Command[0], "an initializer runs the injected rc-kube")

	requirements.Len(pod.Spec.Containers, 1)
	container := pod.Spec.Containers[0]
	assertions.Equal(testWindowsImage, container.Image, "the runtime keeps the Workspace image")
	assertions.Equal([]string{"/opt/rc/bin/rc-kube", podmanifest.RunSubcommand}, container.Command)
	assertions.Contains(container.Args, healthListenArgument, "Linux rc-kube enables the HTTP /healthz listener")
	assertions.Contains(container.Args, ":18080")
	requirements.NotNil(container.StartupProbe)
	assertions.Nil(container.StartupProbe.Exec, "Linux StartupProbe must avoid Exec forks inside Kata microVMs")
	requirements.NotNil(container.StartupProbe.HTTPGet)
	assertions.Equal(HealthPath, container.StartupProbe.HTTPGet.Path)
	assertions.Equal(intstr.FromInt32(HealthPort), container.StartupProbe.HTTPGet.Port)
	assertions.Empty(container.StartupProbe.HTTPGet.Host, "Host must be empty so Kubelet dials PodIP")
	assertions.Equal(int32(1), container.StartupProbe.PeriodSeconds)
	assertions.Equal(int32(1), container.StartupProbe.TimeoutSeconds)
	requirements.NotNil(container.ReadinessProbe)
	assertions.Nil(container.ReadinessProbe.Exec, "Linux ReadinessProbe must avoid Exec forks inside Kata microVMs")
	requirements.NotNil(container.ReadinessProbe.HTTPGet)
	assertions.Equal(HealthPath, container.ReadinessProbe.HTTPGet.Path)
	assertions.Equal(intstr.FromInt32(HealthPort), container.ReadinessProbe.HTTPGet.Port)
	assertions.Empty(container.ReadinessProbe.HTTPGet.Host)
	assertions.Equal(int32(1), container.ReadinessProbe.PeriodSeconds)
	assertions.Equal(int32(1), container.ReadinessProbe.TimeoutSeconds)
	assertions.Equal(RCKubeExecutable, container.Lifecycle.PreStop.Exec.Command[0])
	assertions.Contains(container.Args, "/home/agent/.rc/processes", "keep the state directory")

	for _, checked := range []corev1.Container{initializer, container} {
		mount := findRCKubeMount(checked)
		requirements.NotNil(mount, "%s mounts the injected binaries", checked.Name)
		assertions.Equal(RCKubeDirectory, mount.MountPath)
		assertions.Equal(rcKubeImageBinSubPath, mount.SubPath)
		assertions.True(mount.ReadOnly, "%s cannot change the injected binaries", checked.Name)
	}

	target := runtime.ProcessTarget("development", pod.Name, runtimeContainerName)
	assertions.Equal(RCKubeExecutable, target.Executable, "Pod exec runs the injected rc-kube")
	assertions.Equal("/run/rc/rc-kube.sock", target.Endpoint)
}

func TestLinuxRuntimePodsRequireRCKubeImage(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	intent := testRCKubeIntent()
	intent.RCKubeImage = ""

	_, err = runtime.WorkspacePod(intent)
	require.ErrorContains(t, err, "rc-kube image")
	_, err = runtime.EnvironmentEditorPod(EditorPodIntent{
		Metadata:  metav1.ObjectMeta{Name: testProcessName},
		Image:     testWindowsImage,
		HomeClaim: testProcessName,
	})
	require.ErrorContains(t, err, "rc-kube image")
}

func TestNonLinuxWorkspacePodsKeepImageRCKube(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		os         corev1.OSName
		executable string
	}{
		{
			os:         corev1.Windows,
			executable: windowsExecutable,
		},
		{
			os:         Darwin,
			executable: darwinExecutable,
		},
	} {
		t.Run(string(test.os), func(t *testing.T) {
			t.Parallel()

			runtime, err := Resolve(Target{OS: test.os})
			require.NoError(t, err)

			intent := testRCKubeIntent()
			intent.RCKubeImage = ""

			pod, err := runtime.WorkspacePod(intent)
			require.NoError(t, err, "only Linux needs the rc-kube image")
			assert.Nil(t, findVolume(pod, rcKubeVolumeName))

			for _, container := range append(pod.Spec.InitContainers, pod.Spec.Containers...) {
				assert.Nil(t, findRCKubeMount(container))
			}

			assert.Equal(t, test.executable, runtime.ProcessTarget("development", pod.Name, runtimeContainerName).Executable)
		})
	}
}

func TestLinuxEditorPodRunsInjectedRCKube(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	runtime, err := Resolve(Target{OS: corev1.Linux})
	requirements.NoError(err)

	pod, err := runtime.EnvironmentEditorPod(EditorPodIntent{
		Metadata:    metav1.ObjectMeta{Name: testProcessName},
		Image:       testWindowsImage,
		HomeClaim:   testProcessName,
		RCKubeImage: testRCKubeImage,
	})
	requirements.NoError(err)

	assertInjectsRCKube(t, pod)
	requirements.Len(pod.Spec.InitContainers, 1)
	assertions.Equal(sudoersContainerName, pod.Spec.InitContainers[0].Name, "the sudoers step still uses the image shell")
	container := pod.Spec.Containers[0]
	assertions.Equal(RCKubeExecutable, container.Command[0])
	assertions.Contains(container.Args, "--"+processwire.EditSessionFlag, "the editor snapshots the files of its session")
	assertions.Contains(container.Args, healthListenArgument)
	requirements.NotNil(container.ReadinessProbe)
	assertions.Nil(container.ReadinessProbe.Exec)
	requirements.NotNil(container.ReadinessProbe.HTTPGet)
	assertions.Equal(HealthPath, container.ReadinessProbe.HTTPGet.Path)
	assertions.Equal(intstr.FromInt32(HealthPort), container.ReadinessProbe.HTTPGet.Port)
	mount := findRCKubeMount(container)
	requirements.NotNil(mount)
	assertions.Equal(rcKubeImageBinSubPath, mount.SubPath)
	assertions.True(mount.ReadOnly)
}
