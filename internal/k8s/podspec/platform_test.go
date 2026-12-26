package podspec

import (
	"slices"
	"strings"
	"testing"

	"al.essio.dev/pkg/shellescape"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/internal/common/lifecycle"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/pkg/cliargs"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	testWindowsImage        = "example/windows"
	testDarwinImage         = "example/macos:26.3"
	testNamespace           = "development"
	testProcessName         = "electron"
	testRCKubeImage         = "example/rc-kube:1.2.3"
	testAgentCredVolumeName = "agent-cred-0"
	testCodexAuthSubPath    = "auth.json"
)

func TestResolveOwnsOSPlacement(t *testing.T) {
	t.Parallel()

	selector := map[string]string{"pool": "desktop"}
	runtime, err := Resolve(Target{OS: corev1.Windows, Placement: Placement{NodeSelector: selector}})
	require.NoError(t, err)

	selector["pool"] = "changed"

	pod, err := runtime.TranscriptReaderPod(TranscriptPodIntent{
		Metadata: metav1.ObjectMeta{Name: "logs", Namespace: "development"},
		Image:    testWindowsImage, HomeClaim: "home", ProcessID: "codex-01",
	})
	require.NoError(t, err)
	assert.Equal(t, corev1.Windows, pod.Spec.OS.Name)
	assert.Equal(t, "windows", pod.Spec.NodeSelector[corev1.LabelOSStable])
	assert.Equal(t, "desktop", pod.Spec.NodeSelector["pool"])
	assert.False(t, *pod.Spec.AutomountServiceAccountToken)
	require.Len(t, pod.Spec.Volumes, 1)
	require.NotNil(t, pod.Spec.Volumes[0].PersistentVolumeClaim)
	assert.False(t, pod.Spec.Volumes[0].PersistentVolumeClaim.ReadOnly)
	assert.True(t, pod.Spec.Containers[0].VolumeMounts[0].ReadOnly)
	assert.Equal(t, []string{windowsExecutable, "transcript", "codex-01"}, pod.Spec.Containers[0].Command)
}

func TestResolveRejectsPlacementConflict(t *testing.T) {
	t.Parallel()

	_, err := Resolve(Target{OS: corev1.Windows, Placement: Placement{NodeSelector: map[string]string{corev1.LabelOSStable: "linux"}}})
	require.ErrorIs(t, err, ErrPlacementConflict)
}

func TestWindowsWorkspacePodIsRenderedOnce(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Windows})
	require.NoError(t, err)

	action := lifecycle.Action{Script: `New-Item -ItemType Directory C:\workspace\app`}
	pod, err := runtime.WorkspacePod(WorkspacePodIntent{
		Metadata: metav1.ObjectMeta{Name: testProcessName}, Image: testWindowsImage, HomeClaim: testProcessName,
		Initializers: []Initializer{{Name: "checkout", Image: testWindowsImage, Action: action}},
	})
	require.NoError(t, err)
	require.Len(t, pod.Spec.Containers, 1)
	container := pod.Spec.Containers[0]
	assert.Empty(t, pod.Spec.InitContainers)
	assert.Empty(t, container.Command)
	require.Len(t, container.Args, 7)
	assert.Equal(t, slices.Concat([]string{windowsExecutable, podmanifest.RunSubcommand}, runtimeManifestArgs(t), []string{`--socket=\\.\pipe\rc-kube`, `--state-dir=C:\home\agent\.rc\processes`}), container.Args[:6])
	encoded, ok := strings.CutPrefix(container.Args[6], "--initialize-actions=")
	require.True(t, ok)

	actions, err := lifecycle.Decode(encoded)
	require.NoError(t, err)
	assert.Equal(t, []lifecycle.Action{action}, actions)
	assert.Empty(t, container.Env, "process environment does not enter the supervisor")
}

func TestDarwinWorkspacePodUsesVMProviderContract(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: Darwin, Placement: Placement{Tolerations: []corev1.Toleration{{Key: "virtual-kubelet.io/provider", Value: "macos-vz", Operator: corev1.TolerationOpEqual, Effect: corev1.TaintEffectNoSchedule}}}})
	require.NoError(t, err)

	action := lifecycle.Action{Command: []string{"xcodebuild", "-version"}}
	pod, err := runtime.WorkspacePod(WorkspacePodIntent{
		Metadata: metav1.ObjectMeta{Name: "xcode", Namespace: "development"}, Image: "example/macos:26.3",
		HomeHostPath: "/Users/user/.local/share/rc/development/xcode",
		Initializers: []Initializer{{Name: "initialize", Image: "example/macos:26.3", Action: action}},
	})
	require.NoError(t, err)
	assert.Nil(t, pod.Spec.OS, "the Kubernetes PodOS schema does not admit darwin")
	assert.Equal(t, "darwin", pod.Spec.NodeSelector[corev1.LabelOSStable])
	assert.Nil(t, pod.Spec.SecurityContext)
	assert.Empty(t, pod.Spec.InitContainers, "macOS-vz represents the first container as a VM")
	require.Len(t, pod.Spec.Volumes, 1)
	require.NotNil(t, pod.Spec.Volumes[0].HostPath)
	assert.Equal(t, "/Users/user/.local/share/rc/development/xcode", pod.Spec.Volumes[0].HostPath.Path)
	require.Len(t, pod.Spec.Containers, 1)
	container := pod.Spec.Containers[0]
	assert.Empty(t, container.Command, "macOS-vz does not execute the container command")
	assert.Nil(t, container.ReadinessProbe, "macOS-vz gates readiness on its postStart hook")
	assert.Nil(t, container.SecurityContext)
	assert.Equal(t, darwinHome, container.VolumeMounts[0].MountPath)
	assert.Equal(t, []corev1.EnvVar{{Name: darwinExecArgvEnv, Value: "1"}}, container.Env)
	require.NotNil(t, container.Lifecycle)
	require.NotNil(t, container.Lifecycle.PostStart)
	startup := container.Lifecycle.PostStart.Exec.Command
	require.Len(t, startup, 3)
	assert.Equal(t, []string{unixShellExecutable, "-c"}, startup[:2])
	assert.Contains(t, startup[2], "nohup "+shellescape.Quote(darwinExecutable)+" run --container=rc-kube --manifest=")
	assert.Contains(t, startup[2], darwinHome+"/.rc/run/rc-kube.sock")

	target := runtime.ProcessTarget("development", "xcode", runtimeContainerName)
	assert.Equal(t, darwinExecutable, target.Executable)
	assert.Equal(t, darwinHome+"/.rc/run/rc-kube.sock", target.Endpoint)
}

func TestIsHyperVVMPlacement(t *testing.T) {
	t.Parallel()

	hypervToleration := corev1.Toleration{
		Key:      VirtualKubeletProviderKey,
		Value:    HyperVVirtualKubeletProvider,
		Operator: corev1.TolerationOpEqual,
		Effect:   corev1.TaintEffectNoSchedule,
	}

	assert.True(t, IsHyperVVMPlacement(corev1.Windows, map[string]string{VirtualKubeletProviderKey: HyperVVirtualKubeletProvider}, nil))
	assert.True(t, IsHyperVVMPlacement(corev1.Windows, map[string]string{corev1.LabelHostname: "win-vm-node"}, []corev1.Toleration{hypervToleration}))
	assert.False(t, IsHyperVVMPlacement(corev1.Windows, nil, nil))
	assert.False(t, IsHyperVVMPlacement(corev1.Linux, map[string]string{VirtualKubeletProviderKey: HyperVVirtualKubeletProvider}, []corev1.Toleration{hypervToleration}))
	assert.False(t, IsHyperVVMPlacement(Darwin, map[string]string{VirtualKubeletProviderKey: HyperVVirtualKubeletProvider}, []corev1.Toleration{hypervToleration}))
}

func TestHyperVVMWorkspacePod(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{
		OS: corev1.Windows,
		Placement: Placement{
			NodeSelector: map[string]string{
				VirtualKubeletProviderKey: HyperVVirtualKubeletProvider,
			},
			Tolerations: []corev1.Toleration{
				{
					Key:      VirtualKubeletProviderKey,
					Value:    HyperVVirtualKubeletProvider,
					Operator: corev1.TolerationOpEqual,
					Effect:   corev1.TaintEffectNoSchedule,
				},
			},
		},
	})
	require.NoError(t, err)
	assert.True(t, runtime.IsHyperVVM())

	const (
		hypervImage     = "hyperv/win11:base"
		hypervNamespace = "rc-dev"
	)

	pod, err := runtime.WorkspacePod(WorkspacePodIntent{
		Metadata: metav1.ObjectMeta{
			Name:      "win-desktop",
			Namespace: hypervNamespace,
		},
		Image: hypervImage,
	})
	require.NoError(t, err)
	require.NotNil(t, pod.Spec.OS)
	assert.Equal(t, corev1.Windows, pod.Spec.OS.Name)
	assert.Equal(t, "windows", pod.Spec.NodeSelector[corev1.LabelOSStable])
	assert.Equal(t, HyperVVirtualKubeletProvider, pod.Spec.NodeSelector[VirtualKubeletProviderKey])
	assert.Empty(t, pod.Spec.Volumes, "Hyper-V VM Pods use differencing VHDX storage rather than PVC/emptyDir volumes")
	require.Len(t, pod.Spec.Containers, 1)
	container := pod.Spec.Containers[0]
	assert.Empty(t, container.VolumeMounts)
	assert.Contains(t, container.Args, windowsExecutable)
	assert.Contains(t, container.Args, `--socket=\\.\pipe\rc-kube`)
	require.NotNil(t, container.ReadinessProbe)
	require.NotNil(t, container.ReadinessProbe.Exec)
	assert.Equal(t, []string{windowsExecutable, "health", `--socket=\\.\pipe\rc-kube`}, container.ReadinessProbe.Exec.Command)

	t.Run("omits AdditionalVolumes and AdditionalMounts while keeping literal AdditionalEnv", func(t *testing.T) {
		t.Parallel()

		podWithExtras, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata: metav1.ObjectMeta{
				Name:      "win-desktop-creds",
				Namespace: hypervNamespace,
			},
			Image: hypervImage,
			AdditionalVolumes: []corev1.Volume{
				{
					Name:   testAgentCredVolumeName,
					Secret: &corev1.SecretVolumeSource{SecretName: "codex-auth"},
				},
			},
			AdditionalMounts: []corev1.VolumeMount{
				{
					Name:      testAgentCredVolumeName,
					MountPath: `C:\home\agent\.codex\auth.json`,
					SubPath:   testCodexAuthSubPath,
					ReadOnly:  true,
				},
			},
			AdditionalEnv: []corev1.EnvVar{
				{Name: "TOOL_MODE", Value: "ci"},
			},
		})
		require.NoError(t, err)
		assert.Empty(t, podWithExtras.Spec.Volumes, "Hyper-V VM Pods must omit Kubernetes AdditionalVolumes")
		require.Len(t, podWithExtras.Spec.Containers, 1)
		assert.Empty(t, podWithExtras.Spec.Containers[0].VolumeMounts, "Hyper-V VM Pods must omit Kubernetes AdditionalMounts")
		assert.Equal(t, []corev1.EnvVar{{Name: "TOOL_MODE", Value: "ci"}}, podWithExtras.Spec.Containers[0].Env)
	})

	t.Run("rejects DevicesSecretName on Hyper-V VM", func(t *testing.T) {
		t.Parallel()

		_, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata: metav1.ObjectMeta{
				Name:      "win-desktop-devices",
				Namespace: hypervNamespace,
			},
			Image:             hypervImage,
			DevicesSecretName: "rc-workspace-win-desktop-devices",
		})
		require.Error(t, err)
		assert.ErrorContains(t, err, "device attachments")
	})
}

func TestProcessCompilesLogicalRequest(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Windows})
	require.NoError(t, err)

	request := runtime.Process(ProcessIntent{
		ID: testProcessName, Command: []string{"electron.exe"}, AgentProfile: &AgentProfile{Type: "codex"}, ExposeCredentials: true,
	})
	assert.Empty(t, request.WorkingDirectory)
	assert.Equal(t, processwire.DefaultDirectoryWorkspace, request.DefaultDirectory)
	assert.Equal(t, &processwire.AgentRef{Type: "codex", Credential: "default"}, request.Agent)
	assert.True(t, request.ExposeCredentials)
	assert.NotContains(t, request.Environment, "CODEX_HOME")
	assert.NotContains(t, request.Environment, "RC_CREDENTIALS_DIR")
}

func TestWorkspacePodSetsPriorityClassOnlyWhenRequested(t *testing.T) {
	t.Parallel()

	for _, osName := range []corev1.OSName{
		corev1.Linux,
		corev1.Windows,
		Darwin,
	} {
		t.Run(string(osName), func(t *testing.T) {
			t.Parallel()
			assertions := assert.New(t)
			requirements := require.New(t)
			runtime, err := Resolve(Target{OS: osName})
			requirements.NoError(err)

			intent := WorkspacePodIntent{
				Metadata:     metav1.ObjectMeta{Name: testProcessName},
				Image:        testWindowsImage,
				HomeClaim:    testProcessName,
				HomeHostPath: "/var/lib/rc/" + testProcessName,
				RCKubeImage:  testRCKubeImage,
			}

			pod, err := runtime.WorkspacePod(intent)
			requirements.NoError(err)
			assertions.Empty(pod.Spec.PriorityClassName, "omit priority unless requested")

			intent.PriorityClassName = "workspace-high"
			pod, err = runtime.WorkspacePod(intent)
			requirements.NoError(err)
			assertions.Equal("workspace-high", pod.Spec.PriorityClassName, "set the requested PriorityClass on the runtime Pod")
		})
	}
}

func TestWorkspacePodPassesServicesToSupervisor(t *testing.T) {
	t.Parallel()

	services := []processwire.Service{
		{
			Name:            "agent",
			Command:         []string{"device-agent", "serve"},
			Environment:     map[string]string{"GATEWAY": "wss://gateway.example.com"},
			EnvironmentFrom: map[string]string{"TOKEN": processwire.ServiceEnvironmentPrefix + "0"},
		},
	}
	environment := []corev1.EnvVar{
		{
			Name: processwire.ServiceEnvironmentPrefix + "0",
			ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
				Name: "agent-token",
				Key:  "token",
			}},
		},
	}

	for _, testCase := range []struct {
		name string
		os   corev1.OSName
	}{
		{
			name: "Linux",
			os:   corev1.Linux,
		},
		{
			name: "Windows",
			os:   corev1.Windows,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			runtime, err := Resolve(Target{OS: testCase.os})
			require.NoError(t, err)
			pod, err := runtime.WorkspacePod(WorkspacePodIntent{
				Metadata:           metav1.ObjectMeta{Name: testProcessName},
				Image:              testWindowsImage,
				HomeClaim:          testProcessName,
				Services:           services,
				ServiceEnvironment: environment,
				RCKubeImage:        testRCKubeImage,
			})
			require.NoError(t, err)

			container := pod.Spec.Containers[0]

			encoded, ok := cliargs.Lookup(container.Args, servicesFlag)
			require.True(t, ok, "the runtime container receives the services argument")

			decoded, err := processwire.DecodeServices(encoded)
			require.NoError(t, err)
			assert.Equal(t, services, decoded)
			assert.Equal(t, environment, container.Env, "Kubernetes resolves Secret values at container start")
			assert.NotContains(t, encoded, "agent-token", "the argument carries references by variable name only")
		})
	}
}

func TestEditorPodHasNoPriorityClass(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{})
	require.NoError(t, err)

	pod, err := runtime.EnvironmentEditorPod(EditorPodIntent{
		Metadata:    metav1.ObjectMeta{Name: testProcessName},
		Image:       testWindowsImage,
		HomeClaim:   testProcessName,
		RCKubeImage: testRCKubeImage,
	})

	require.NoError(t, err)
	assert.Empty(t, pod.Spec.PriorityClassName, "runtime priority applies only to Workspace runtime Pods")
}

func TestWorkspacePodWithoutServicesIsUnchanged(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)
	pod, err := runtime.WorkspacePod(WorkspacePodIntent{
		Metadata:    metav1.ObjectMeta{Name: testProcessName},
		Image:       testWindowsImage,
		HomeClaim:   testProcessName,
		RCKubeImage: testRCKubeImage,
	})
	require.NoError(t, err)

	container := pod.Spec.Containers[0]
	_, ok := cliargs.Lookup(container.Args, servicesFlag)
	assert.False(t, ok)
	assert.Nil(t, container.Env)
}

func TestDarwinWorkspacePodRejectsServices(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: Darwin})
	require.NoError(t, err)
	_, err = runtime.WorkspacePod(WorkspacePodIntent{
		Metadata:     metav1.ObjectMeta{Name: testProcessName},
		Image:        "example/macos",
		HomeHostPath: "/var/lib/rc/home",
		Services: []processwire.Service{
			{
				Name:    "agent",
				Command: []string{"device-agent"},
			},
		},
	})
	require.ErrorContains(t, err, "do not support services")
}

// ROOT CAUSE:
//
// darwinWorkspacePod and EnvironmentEditorPod interpolated paths and strings
// into /bin/sh scripts using Go %q, which emits double-quoted strings where
// POSIX shells still expand $VAR, $(...), and backticks.
//
// Replacing %q with shellescape.Quote emits single-quoted POSIX shell literals
// that prevent metacharacter expansion.
func TestShellQuotingInPodScripts(t *testing.T) {
	t.Parallel()

	t.Run("quotes Darwin postStart metacharacters for POSIX sh", func(t *testing.T) {
		t.Parallel()

		runtime := Runtime{
			os: Darwin,
			layout: layout{
				home:       "/Volumes/My $HOME `id` 'dir'",
				run:        "/Volumes/My $(uname)/run",
				executable: "/usr/local/bin/rc-kube $(touch /tmp/pwn)",
				endpoint:   "/Volumes/My `whoami`/rc-kube.sock",
			},
		}
		pod, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata: metav1.ObjectMeta{
				Name:      "xcode",
				Namespace: testNamespace,
			},
			Image:        testDarwinImage,
			HomeHostPath: "/Users/user/.local/share/rc/development/xcode",
			Initializers: []Initializer{
				{
					Name:   "initialize",
					Image:  testDarwinImage,
					Action: lifecycle.Action{Command: []string{"echo", "$(id)", "`whoami`"}},
				},
			},
		})
		require.NoError(t, err)
		require.Len(t, pod.Spec.Containers, 1)
		require.NotNil(t, pod.Spec.Containers[0].Lifecycle)
		require.NotNil(t, pod.Spec.Containers[0].Lifecycle.PostStart)
		startup := pod.Spec.Containers[0].Lifecycle.PostStart.Exec.Command
		require.Len(t, startup, 3)

		script := startup[2]
		assert.Contains(t, script, shellescape.Quote(runtime.layout.run))
		assert.Contains(t, script, shellescape.Quote(runtime.layout.executable))
		assert.Contains(t, script, shellescape.Quote("--socket="+runtime.layout.endpoint))
		assert.NotContains(t, script, `"`+runtime.layout.run+`"`)
		assert.NotContains(t, script, `"`+runtime.layout.executable+`"`)
		assert.NotContains(t, script, `"`+runtime.layout.endpoint+`"`)
	})

	t.Run("quotes EnvironmentEditorPod sudoers rule for POSIX sh", func(t *testing.T) {
		t.Parallel()

		runtime, err := Resolve(Target{OS: corev1.Linux})
		require.NoError(t, err)

		pod, err := runtime.EnvironmentEditorPod(EditorPodIntent{
			Metadata:    metav1.ObjectMeta{Name: testProcessName},
			Image:       testWindowsImage,
			HomeClaim:   testProcessName,
			RCKubeImage: testRCKubeImage,
		})
		require.NoError(t, err)

		var sudoers *corev1.Container

		for i := range pod.Spec.InitContainers {
			if pod.Spec.InitContainers[i].Name == sudoersContainerName {
				sudoers = &pod.Spec.InitContainers[i]
				break
			}
		}

		require.NotNil(t, sudoers)
		require.Len(t, sudoers.Args, 1)
		assert.Contains(t, sudoers.Args[0], shellescape.Quote(sudoersRule))
		assert.NotContains(t, sudoers.Args[0], `"`+sudoersRule+`"`)
	})
}

// ROOT CAUSE:
//
// When a Linux Workspace Pod projects SubPath credential files (such as
// /home/agent/.codex/auth.json or /home/agent/.ssh/<name>) into a brand-new
// home PVC, the container runtime creates any missing parent directories as
// root:root 0755 while setting up container mounts. Even with Pod fsGroup=1000,
// UID 1000 (agent) cannot write sibling state files inside those directories.
//
// Before the fix, WorkspacePod mounted the home PVC and nested SubPath volumes
// directly on the runtime container (and docker/initializer containers) with no
// prior init container creating those parent directories as UID 1000.
//
// The fix inserts an unprivileged prepare-home-mounts init container that
// mounts only the home PVC and runs mkdir -p for each nested parent directory
// before any container with SubPath mounts starts.
func TestPrepareHomeMounts(t *testing.T) {
	t.Parallel()

	const testRunnerImage = "example/linux-runner:latest"

	t.Run("creates nested home mount parents before docker sidecar and initializers", func(t *testing.T) {
		t.Parallel()

		runtime, err := Resolve(Target{OS: corev1.Linux})
		require.NoError(t, err)

		pod, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata:    metav1.ObjectMeta{Name: "ws-creds", Namespace: testNamespace},
			Image:       testRunnerImage,
			HomeClaim:   "ws-creds-home",
			RCKubeImage: testRCKubeImage,
			AdditionalMounts: []corev1.VolumeMount{
				{
					Name:      "agent-cred-0",
					MountPath: "/home/agent/.codex/auth.json",
					SubPath:   "auth.json",
					ReadOnly:  true,
				},
				{
					Name:      "cred-0-ssh-key",
					MountPath: "/home/agent/.ssh/bot-ssh",
					SubPath:   "id_key",
					ReadOnly:  true,
				},
				{
					Name:      "cred-0-ssh-kh",
					MountPath: "/home/agent/.ssh/bot-ssh.known_hosts",
					SubPath:   "known_hosts",
					ReadOnly:  true,
				},
				{
					Name:      "cred-1-file-0",
					MountPath: "/home/agent/.config/tool/config.toml",
					SubPath:   "data",
					ReadOnly:  true,
				},
				{
					Name:      "direct-home-file",
					MountPath: "/home/agent/.netrc",
					SubPath:   "netrc",
					ReadOnly:  true,
				},
				{
					Name:      "outside-home",
					MountPath: "/run/rc/secrets/api-key",
					SubPath:   "api-key",
					ReadOnly:  true,
				},
			},
			Features: dockerFeatures(runtimedef.DockerModePrivileged),
			Docker: &WorkspaceDockerPodConfig{
				Image: "example.com/docker:dind",
			},
			Initializers: []Initializer{
				{
					Name:   "init-step",
					Image:  testRunnerImage,
					Action: lifecycle.Action{Command: []string{"echo", "ok"}},
				},
			},
		})
		require.NoError(t, err)

		names := make([]string, 0, len(pod.Spec.InitContainers))
		for _, container := range pod.Spec.InitContainers {
			names = append(names, container.Name)
		}

		assert.Equal(t, []string{
			PrepareHomeMountsContainerName,
			DockerContainerName,
			"init-step",
		}, names)

		prepare := pod.Spec.InitContainers[0]
		assert.Equal(t, testRunnerImage, prepare.Image)
		assert.Equal(t, []string{
			"mkdir",
			"-p",
			"--",
			"/home/agent/.codex",
			"/home/agent/.config/tool",
			"/home/agent/.ssh",
		}, prepare.Command)
		assert.Equal(t, []corev1.VolumeMount{
			{
				Name:      homeVolumeName,
				MountPath: "/home/agent",
			},
		}, prepare.VolumeMounts)
		assert.Equal(t, ContainerSecurityContext(corev1.Linux), prepare.SecurityContext)
	})

	t.Run("omits prepare-home-mounts when no nested home mounts exist", func(t *testing.T) {
		t.Parallel()

		runtime, err := Resolve(Target{OS: corev1.Linux})
		require.NoError(t, err)

		pod, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata:    metav1.ObjectMeta{Name: "ws-plain", Namespace: testNamespace},
			Image:       testRunnerImage,
			HomeClaim:   "ws-plain-home",
			RCKubeImage: testRCKubeImage,
			AdditionalMounts: []corev1.VolumeMount{
				{
					Name:      "direct-home-file",
					MountPath: "/home/agent/.netrc",
					SubPath:   "netrc",
					ReadOnly:  true,
				},
				{
					Name:      "outside-home",
					MountPath: "/etc/tool/config.toml",
					SubPath:   "config.toml",
					ReadOnly:  true,
				},
			},
		})
		require.NoError(t, err)

		for _, container := range pod.Spec.InitContainers {
			assert.NotEqual(t, PrepareHomeMountsContainerName, container.Name)
		}
	})
}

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

func TestFromPodFindsTheRCKubeOfThePod(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)
	injected, err := runtime.WorkspacePod(testRCKubeIntent())
	require.NoError(t, err)

	restored, err := FromPod(injected)
	require.NoError(t, err)
	assert.Equal(t, RCKubeExecutable, restored.ProcessTarget("development", injected.Name, runtimeContainerName).Executable)

	// A Pod that an older controller created runs rc-kube from the image PATH.
	legacy := injected.DeepCopy()
	legacy.Spec.InitContainers = legacy.Spec.InitContainers[1:]
	legacy.Spec.Containers[0].Command = []string{"rc-kube", "serve"}
	restored, err = FromPod(legacy)
	require.NoError(t, err)
	assert.Equal(t, "rc-kube", restored.ProcessTarget("development", legacy.Name, runtimeContainerName).Executable, "keep using the rc-kube of a running older Pod")
}
