/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/enva/pkg/fspath"
	"github.com/nekomeowww/rc/internal/common/lifecycle"
	"github.com/nekomeowww/rc/internal/common/podlayout"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/k8s/podexec"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/blockmount"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/docker"
	"github.com/nekomeowww/rc/pkg/cliargs"
	"github.com/nekomeowww/rc/pkg/filecopy"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	testActionsFlag = "--actions"
	goosWindows     = "windows"
)

func TestLifecycleCommandRunsEncodedActions(t *testing.T) {
	t.Parallel()

	argv := []string{"printf", "initialized"}
	if runtime.GOOS == goosWindows {
		argv = []string{"powershell.exe", "-NoProfile", "-Command", "[Console]::Write('initialized')"}
	}

	encoded, err := lifecycle.Encode([]lifecycle.Action{{
		Command: argv, WorkingDirectory: t.TempDir(),
	}})
	require.NoError(t, err)

	output := new(bytes.Buffer)
	command := NewCommand()
	command.SetArgs([]string{podmanifest.LifecycleSubcommand, testActionsFlag, encoded})
	command.SetOut(output)
	command.SetErr(output)

	require.NoError(t, command.ExecuteContext(context.Background()))
	assert.Equal(t, "initialized", output.String())
}

func TestLifecycleCommandHidesKubernetesEnvironment(t *testing.T) {
	if runtime.GOOS == goosWindows {
		t.Skip("the flag is set only on Linux runtime Pods")
	}

	t.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
	t.Setenv("RC_TEST_ORDINARY", "kept")
	encoded, err := lifecycle.Encode([]lifecycle.Action{{
		Command:          []string{"env"},
		WorkingDirectory: t.TempDir(),
	}})
	require.NoError(t, err)

	output := new(bytes.Buffer)
	command := NewCommand()
	command.SetArgs([]string{podmanifest.LifecycleSubcommand, "--" + processwire.HideKubernetesEnvironmentFlag, testActionsFlag, encoded})
	command.SetOut(output)
	command.SetErr(output)

	require.NoError(t, command.ExecuteContext(context.Background()))
	assert.NotContains(t, output.String(), "KUBERNETES_", "a lifecycle action does not inherit Kubernetes variables")
	assert.Contains(t, output.String(), "RC_TEST_ORDINARY=kept", "a lifecycle action inherits other variables")
}

func TestLifecycleCommandPutsItsDirectoryOnPath(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux runtime Pods run an injected rc-kube")
	}

	executable, err := os.Executable()
	require.NoError(t, err)
	t.Setenv("PATH", "/usr/bin:/bin")
	encoded, err := lifecycle.Encode([]lifecycle.Action{{
		Command:          []string{"/bin/sh", "-c", `printf '%s' "$PATH"`},
		WorkingDirectory: t.TempDir(),
	}})
	require.NoError(t, err)

	output := new(bytes.Buffer)
	command := NewCommand()
	command.SetArgs([]string{podmanifest.LifecycleSubcommand, testActionsFlag, encoded})
	command.SetOut(output)
	command.SetErr(output)

	require.NoError(t, command.ExecuteContext(context.Background()))
	assert.Equal(t, filepath.Dir(executable)+":/usr/bin:/bin", output.String(), "a started process finds this rc-kube first")
}

type countingReader struct {
	reader io.Reader
	read   int
}

func (counting *countingReader) Read(data []byte) (int, error) {
	count, err := counting.reader.Read(data)
	counting.read += count

	return count, err
}

func TestCopyToDrainsInputWhenUnpackFails(t *testing.T) {
	t.Parallel()
	source := filepath.Join(t.TempDir(), "payload")
	require.NoError(t, os.WriteFile(source, bytes.Repeat([]byte("x"), 1<<20), 0o644))

	stream := new(bytes.Buffer)
	require.NoError(t, filecopy.Pack(stream, source))
	total := stream.Len()
	input := &countingReader{reader: stream}

	command := newCopyToCommand()
	command.SetIn(input)
	command.SetArgs([]string{filepath.Join(t.TempDir(), "missing-parent", "payload")})
	command.SilenceUsage, command.SilenceErrors = true, true
	require.Error(t, command.Execute(), "report the destination error")
	require.Equal(t, total, input.read, "consume the whole stream so the sender can finish")
}

func TestResolveCopyPath(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	native := podlayout.Runtime{
		Home:      filepath.Join(root, "home", "agent"),
		Workspace: filepath.Join(root, "workspace"),
	}

	t.Run("resolves relative paths under the workspace directory", func(t *testing.T) {
		t.Parallel()

		got, err := resolveCopyPath(native, "artifacts/out.txt")
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(native.Workspace, "artifacts", "out.txt"), got)
	})

	t.Run("keeps OS absolute paths unchanged", func(t *testing.T) {
		t.Parallel()

		want := filepath.Join(root, "other", "file.txt")
		got, err := resolveCopyPath(native, want)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	})

	t.Run("localizes container slash paths without duplicating workspace", func(t *testing.T) {
		t.Parallel()

		volRoot := filepath.VolumeName(native.Workspace) + string(filepath.Separator)

		cases := []struct {
			input string
			want  string
		}{
			{
				input: "/workspace",
				want:  native.Workspace,
			},
			{
				input: "/workspace/x",
				want:  filepath.Join(native.Workspace, "x"),
			},
			{
				input: "/home/agent/out",
				want:  filepath.Join(native.Home, "out"),
			},
			{
				input: "/workspace2/x",
				want:  filepath.Join(volRoot, "workspace2", "x"),
			},
		}
		for _, tc := range cases {
			got, err := localizeContainerPath(native, fspath.MustNewAbs(tc.input))
			require.NoError(t, err, "input %q", tc.input)
			assert.Equal(t, tc.want, got, "input %q", tc.input)
		}
	})

	t.Run("resolves /workspace/x against an injected runtime without duplicating workspace", func(t *testing.T) {
		t.Parallel()

		got, err := resolveCopyPath(native, "/workspace/x")
		require.NoError(t, err)

		if filepath.IsAbs("/workspace/x") {
			assert.Equal(t, "/workspace/x", got)
		} else {
			assert.Equal(t, filepath.Join(native.Workspace, "x"), got)
		}

		assert.NotEqual(t, filepath.Join(native.Workspace, "workspace", "x"), got)
	})
}

const (
	testArgsImage       = "registry.example.com/rc/runner:args"
	testArgsRCKubeImage = "registry.example.com/rc/rc-kube:args"
	testArgsNamespace   = "team-a"
)

// TestManagerRenderedArgs feeds the rc-kube command lines that the manager
// and rcctl render into the real rc-kube command tree, and checks that every
// flag parses to the value the builder meant. The commands are parsed, not
// run.
//
// NOTICE: this test calls the manager-side builders of internal/k8s on
// purpose. The import boundaries of test/arch constrain only the non-test
// dependencies of cmd/rc-kube. Builders that live in domain or rcctl packages
// (the environment replay initializer, the Device container, and env
// propose) are covered by the same cliargs calls with the same flag names.
func TestManagerRenderedArgs(t *testing.T) {
	t.Parallel()

	linux := resolveRuntime(t, corev1.Linux)
	windows := resolveRuntime(t, corev1.Windows)
	lifecycleAction := lifecycle.Action{Command: []string{"printf", "--not-a-flag=1"}}

	t.Run("parses the runtime container run flags", func(t *testing.T) {
		t.Parallel()

		services := []processwire.Service{
			{
				Name:    "web",
				Command: []string{"web-server", "--port=8080"},
			},
		}
		intent := workspaceIntent()
		intent.Services = services
		intent.TranscriptScope = "workspace/00000000-0000-0000-0000-000000000001"
		intent.ActivationFile = "/run/rc/environments/activation.json"

		pod, err := linux.WorkspacePod(intent)
		require.NoError(t, err)

		container := findContainer(t, pod.Spec.Containers, podmanifest.RuntimeContainerName)
		command := parseRCKubeArgs(t, slices.Concat(container.Command, container.Args))

		assert.Equal(t, podmanifest.RunSubcommand, command.Name())
		assert.Equal(t, podmanifest.RuntimeContainerName, flagValue(t, command, podmanifest.ContainerFlag))
		manifest, err := podmanifest.Decode(flagValue(t, command, podmanifest.ManifestFlag))
		require.NoError(t, err)
		assert.Equal(t, podmanifest.APIVersion, manifest.APIVersion)
		assert.Equal(t, "/run/rc/rc-kube.sock", flagValue(t, command, podmanifest.SocketFlag))
		assert.Equal(t, "/home/agent/.rc/processes", flagValue(t, command, "state-dir"))
		assert.Equal(t, ":18080", flagValue(t, command, "health-listen"))
		assert.Equal(t, "true", flagValue(t, command, processwire.HideKubernetesEnvironmentFlag))
		assert.Equal(t, intent.TranscriptScope, flagValue(t, command, "transcript-scope"))
		assert.Equal(t, intent.ActivationFile, flagValue(t, command, processwire.ActivationFileFlag))
		decoded, err := processwire.DecodeServices(flagValue(t, command, "services"))
		require.NoError(t, err)
		assert.Equal(t, services, decoded)
		assert.Empty(t, command.Flags().Args())
	})

	t.Run("parses the lifecycle flags of initializers and preStop hooks", func(t *testing.T) {
		t.Parallel()

		intent := workspaceIntent()
		intent.Initializers = []podspec.Initializer{
			{
				Name:   "prepare",
				Image:  testArgsImage,
				Action: lifecycleAction,
			},
		}
		intent.BeforeStop = []lifecycle.Action{lifecycleAction}

		pod, err := linux.WorkspacePod(intent)
		require.NoError(t, err)

		initializer := findContainer(t, pod.Spec.InitContainers, "prepare")
		runtimeContainer := findContainer(t, pod.Spec.Containers, podmanifest.RuntimeContainerName)
		require.NotNil(t, runtimeContainer.Lifecycle)
		require.NotNil(t, runtimeContainer.Lifecycle.PreStop)

		for _, argv := range [][]string{initializer.Command, runtimeContainer.Lifecycle.PreStop.Exec.Command} {
			command := parseRCKubeArgs(t, argv)

			assert.Equal(t, podmanifest.LifecycleSubcommand, command.Name())
			assert.Equal(t, "true", flagValue(t, command, processwire.HideKubernetesEnvironmentFlag))
			actions, err := lifecycle.Decode(flagValue(t, command, "actions"))
			require.NoError(t, err)
			assert.Equal(t, []lifecycle.Action{lifecycleAction}, actions)
		}
	})

	t.Run("parses the env seed flags", func(t *testing.T) {
		t.Parallel()

		intent := workspaceIntent()
		intent.SeedHome = true

		pod, err := linux.WorkspacePod(intent)
		require.NoError(t, err)

		seed := findContainer(t, pod.Spec.InitContainers, podspec.SeedHomeContainerName)
		command := parseRCKubeArgs(t, seed.Command)

		assert.Equal(t, "seed", command.Name())
		assert.Equal(t, "/home/agent", flagValue(t, command, processwire.EnvSeedSourceFlag))
		assert.Equal(t, "/mnt/rc/seed-home", flagValue(t, command, processwire.EnvSeedTargetFlag))
	})

	t.Run("parses the Docker sidecar run flags and the dockerd command line", func(t *testing.T) {
		t.Parallel()

		intent := workspaceIntent()
		intent.Features = []runtimedef.EnabledFeature{
			{
				Name: runtimedef.FeatureDocker,
				Mode: string(runtimedef.DockerModePrivileged),
			},
		}
		intent.Docker = &podspec.WorkspaceDockerPodConfig{
			Image:          "registry.example.com/library/docker:dind",
			RegistryMirror: "https://mirror.example.com",
		}

		pod, err := linux.WorkspacePod(intent)
		require.NoError(t, err)

		sidecar := findContainer(t, pod.Spec.InitContainers, podspec.DockerContainerName)
		command := parseRCKubeArgs(t, slices.Concat(sidecar.Command, sidecar.Args))

		assert.Equal(t, podmanifest.RunSubcommand, command.Name())
		assert.Equal(t, podmanifest.DockerContainerName, flagValue(t, command, podmanifest.ContainerFlag))
		manifest, err := podmanifest.Decode(flagValue(t, command, podmanifest.ManifestFlag))
		require.NoError(t, err)
		require.NotNil(t, manifest.Docker)
		assert.Equal(t, []string{
			"docker-init",
			"--",
			"dockerd",
			"--shutdown-timeout=" + strconv.Itoa(int(podmanifest.DockerShutdownTimeout.Seconds())),
			"--host=" + docker.HostEnvValue,
			"--group=" + strconv.FormatInt(podspec.AgentUserID, 10),
			"--registry-mirror=https://mirror.example.com",
		}, command.Flags().Args(), "everything after -- is the dockerd command line")
	})

	t.Run("parses the Windows runtime container flags", func(t *testing.T) {
		t.Parallel()

		intent := workspaceIntent()
		intent.Initializers = []podspec.Initializer{
			{
				Name:   "prepare",
				Image:  testArgsImage,
				Action: lifecycleAction,
			},
		}

		pod, err := windows.WorkspacePod(intent)
		require.NoError(t, err)

		container := findContainer(t, pod.Spec.Containers, podmanifest.RuntimeContainerName)
		require.Empty(t, container.Command)
		command := parseRCKubeArgs(t, container.Args)

		assert.Equal(t, podmanifest.RunSubcommand, command.Name())
		assert.Equal(t, `\\.\pipe\rc-kube`, flagValue(t, command, podmanifest.SocketFlag))
		assert.Equal(t, `C:\home\agent\.rc\processes`, flagValue(t, command, "state-dir"))
		actions, err := lifecycle.Decode(flagValue(t, command, "initialize-actions"))
		require.NoError(t, err)
		assert.Equal(t, []lifecycle.Action{lifecycleAction}, actions)

		require.NotNil(t, container.ReadinessProbe)
		require.NotNil(t, container.ReadinessProbe.Exec)
		health := parseRCKubeArgs(t, container.ReadinessProbe.Exec.Command)
		assert.Equal(t, "health", health.Name())
		assert.Equal(t, `\\.\pipe\rc-kube`, flagValue(t, health, podmanifest.SocketFlag))
	})

	t.Run("parses the editor run flags", func(t *testing.T) {
		t.Parallel()

		pod, err := linux.EnvironmentEditorPod(podspec.EditorPodIntent{
			Metadata:        metav1.ObjectMeta{Name: "editor", Namespace: testArgsNamespace},
			Image:           testArgsImage,
			HomeClaim:       "editor-home",
			RCKubeImage:     testArgsRCKubeImage,
			TranscriptScope: "environment/editor",
		})
		require.NoError(t, err)

		container := findContainer(t, pod.Spec.Containers, podmanifest.RuntimeContainerName)
		command := parseRCKubeArgs(t, slices.Concat(container.Command, container.Args))

		assert.Equal(t, podmanifest.RunSubcommand, command.Name())
		assert.Equal(t, podmanifest.RuntimeContainerName, flagValue(t, command, podmanifest.ContainerFlag))
		assert.Equal(t, "/run/rc/rc-kube.sock", flagValue(t, command, podmanifest.SocketFlag))
		assert.Equal(t, "/home/agent/.rc/processes", flagValue(t, command, "state-dir"))
		assert.Equal(t, "environment/editor", flagValue(t, command, "transcript-scope"))
		assert.Equal(t, "true", flagValue(t, command, processwire.EditSessionFlag))
		assert.Equal(t, ":18080", flagValue(t, command, "health-listen"))
	})

	t.Run("parses the env apply and build stage flags", func(t *testing.T) {
		t.Parallel()

		pod, err := linux.EnvironmentBuildPod(podspec.BuildPodIntent{
			Metadata:    metav1.ObjectMeta{Name: "build", Namespace: testArgsNamespace},
			Image:       testArgsImage,
			RCKubeImage: testArgsRCKubeImage,
			VolumeClaim: "environment-build",
			MountPath:   "/opt/rc/envs/py",
			ConfigMap:   "build",
			Capture:     &podspec.BuildCapture{},
		})
		require.NoError(t, err)

		apply := parseRCKubeArgs(t, findContainer(t, pod.Spec.Containers, podspec.BuildApplyContainerName).Command)
		assert.Equal(t, "apply", apply.Name())
		assert.Equal(t, "/run/rc/build/config/apply.json", flagValue(t, apply, processwire.EnvConfigFlag))
		assert.Equal(t, "/dev/termination-log", flagValue(t, apply, processwire.EnvTerminationLogFlag))
		assert.Equal(t, "/opt/rc/envs/py", flagValue(t, apply, processwire.EnvPrefixFlag))

		stages := pod.Spec.InitContainers
		require.Len(t, stages, 3)

		for _, stage := range stages {
			command := parseRCKubeArgs(t, stage.Command)

			assert.Equal(t, "build", command.Parent().Name(), stage.Name)
			assert.Equal(t, "/run/rc/build/config/build.json", flagValue(t, command, processwire.EnvConfigFlag), stage.Name)
		}

		publish := parseRCKubeArgs(t, findContainer(t, pod.Spec.InitContainers, podspec.BuildPublishContainerName).Command)
		assert.Equal(t, "publish", publish.Name())
		assert.Equal(t, "/dev/termination-log", flagValue(t, publish, processwire.EnvTerminationLogFlag))
	})

	t.Run("parses the mount-block flags", func(t *testing.T) {
		t.Parallel()

		writable, _ := podspec.NewMountBlockContainer(blockmount.BlockMount{
			Name:        "home",
			MountPath:   "/home/agent",
			RCKubeImage: testArgsRCKubeImage,
			UID:         1000,
			GID:         -1,
		})
		command := parseRCKubeArgs(t, slices.Concat(writable.Command, writable.Args))

		assert.Equal(t, podmanifest.MountBlockSubcommand, command.Name())
		assert.Equal(t, "/dev/rc-block-home", flagValue(t, command, "block-device"))
		assert.Equal(t, "/home/agent", flagValue(t, command, "mount-path"))
		assert.NotEmpty(t, flagValue(t, command, "ready-file"))
		assert.Equal(t, "1000", flagValue(t, command, "uid"))
		assert.Equal(t, "-1", flagValue(t, command, "gid"), "a negative GID is a value, not a flag")
		assert.Equal(t, "false", flagValue(t, command, "read-only"))

		readOnly, _ := podspec.NewMountBlockContainer(blockmount.BlockMount{
			Name:        "cache",
			MountPath:   "/mnt/cache",
			RCKubeImage: testArgsRCKubeImage,
			ReadOnly:    true,
		})
		command = parseRCKubeArgs(t, slices.Concat(readOnly.Command, readOnly.Args))

		assert.Equal(t, "true", flagValue(t, command, "read-only"))
		assert.False(t, command.Flags().Changed("uid"))
	})

	t.Run("parses the process bridge flags", func(t *testing.T) {
		t.Parallel()

		executor := &argvRecorder{}
		kubeRuntime := podexec.NewKubeRuntime(executor)
		target := linux.ProcessTarget(testArgsNamespace, "workspace", podmanifest.RuntimeContainerName)

		err := kubeRuntime.Attach(t.Context(), target, "process-01", "terminal-01", nil, io.Discard, io.Discard, processwire.AttachOptions{
			Rows:            24,
			Columns:         80,
			Lossless:        true,
			CloseInputOnEOF: true,
		})
		require.NoError(t, err)

		attach := parseRCKubeArgs(t, executor.argv)
		assert.Equal(t, "attach", attach.Name())
		assert.Equal(t, []string{"process-01"}, attach.Flags().Args())
		assert.Equal(t, target.Endpoint, flagValue(t, attach, podmanifest.SocketFlag))
		assert.Equal(t, "terminal-01", flagValue(t, attach, podmanifest.ClientIDFlag))
		assert.Equal(t, "24", flagValue(t, attach, "rows"))
		assert.Equal(t, "80", flagValue(t, attach, "columns"))
		assert.Equal(t, "true", flagValue(t, attach, "lossless"))
		assert.Equal(t, "true", flagValue(t, attach, "close-input-on-eof"))

		require.NoError(t, kubeRuntime.Resize(t.Context(), target, "process-01", "terminal-01", 40, 120))

		resize := parseRCKubeArgs(t, executor.argv)
		assert.Equal(t, "resize", resize.Name())
		assert.Equal(t, []string{"process-01"}, resize.Flags().Args())
		assert.Equal(t, "terminal-01", flagValue(t, resize, podmanifest.ClientIDFlag))
		assert.Equal(t, "40", flagValue(t, resize, "rows"))
		assert.Equal(t, "120", flagValue(t, resize, "columns"))

		policy := processwire.HistoryPolicy{
			TTLAfterFinished: 90 * 24 * time.Hour,
			MaxEntries:       15000,
			TranscriptTTL:    14 * 24 * time.Hour,
		}
		require.NoError(t, kubeRuntime.PruneHistory(t.Context(), target, policy))

		prune := parseRCKubeArgs(t, executor.argv)
		assert.Equal(t, "prune-history", prune.Name())
		assert.Equal(t, target.Endpoint, flagValue(t, prune, podmanifest.SocketFlag))
		assert.Equal(t, policy.TTLAfterFinished.String(), flagValue(t, prune, "ttl-after-finished"))
		assert.Equal(t, "15000", flagValue(t, prune, "max-entries"))
		assert.Equal(t, policy.TranscriptTTL.String(), flagValue(t, prune, "transcript-ttl"))
	})

	t.Run("parses the env apply replay flags", func(t *testing.T) {
		t.Parallel()

		// The same calls as the replay initializer of
		// internal/objects/workspaces/environments.go.
		argv := cliargs.New("rc-kube", "env", "apply").
			String(processwire.EnvConfigFlag, "/run/rc/environments/replay-tools.json").
			String(processwire.EnvResultFlag, "/opt/rc/envs/tools/.rc/apply-result.json").
			String(processwire.EnvMarkerFlag, "/opt/rc/envs/tools/.rc/applied").
			String(processwire.EnvPrefixFlag, "/opt/rc/envs/tools").
			Strings()
		command := parseRCKubeArgs(t, argv)

		assert.Equal(t, "apply", command.Name())
		assert.Equal(t, "/run/rc/environments/replay-tools.json", flagValue(t, command, processwire.EnvConfigFlag))
		assert.Equal(t, "/opt/rc/envs/tools/.rc/apply-result.json", flagValue(t, command, processwire.EnvResultFlag))
		assert.Equal(t, "/opt/rc/envs/tools/.rc/applied", flagValue(t, command, processwire.EnvMarkerFlag))
		assert.Equal(t, "/opt/rc/envs/tools", flagValue(t, command, processwire.EnvPrefixFlag))
	})

	t.Run("parses the Device container run flags", func(t *testing.T) {
		t.Parallel()

		encoded, err := podmanifest.Encode(&podmanifest.Manifest{APIVersion: podmanifest.APIVersion})
		require.NoError(t, err)

		// The same calls as the Device container of
		// internal/objects/devices/podspec.go.
		argv := cliargs.New("rc-kube", podmanifest.RunSubcommand).
			String(podmanifest.ContainerFlag, podmanifest.DeviceContainerName).
			String(podmanifest.ManifestFlag, encoded).
			Strings()
		command := parseRCKubeArgs(t, argv)

		assert.Equal(t, podmanifest.DeviceContainerName, flagValue(t, command, podmanifest.ContainerFlag))
		assert.Equal(t, encoded, flagValue(t, command, podmanifest.ManifestFlag))
	})

	t.Run("parses the env propose flags", func(t *testing.T) {
		t.Parallel()

		// The same calls as podDraftProposer of
		// internal/rcctl/commands/environments/commit.go.
		withCurrent := parseRCKubeArgs(t, cliargs.New("rc-kube", "env", "propose").
			String("output", "json").
			String("current", "-").
			Strings())
		assert.Equal(t, "propose", withCurrent.Name())
		assert.Equal(t, "json", flagValue(t, withCurrent, "output"))
		assert.Equal(t, "-", flagValue(t, withCurrent, "current"))

		withBaseImage := parseRCKubeArgs(t, cliargs.New("rc-kube", "env", "propose").
			String("output", "json").
			String("base-image", testArgsImage).
			Strings())
		assert.Equal(t, testArgsImage, flagValue(t, withBaseImage, "base-image"))
	})
}

// parseRCKubeArgs finds the rc-kube subcommand of argv, whose first element
// is the executable, and parses its flags without running it.
func parseRCKubeArgs(t *testing.T, argv []string) *cobra.Command {
	t.Helper()

	require.NotEmpty(t, argv)

	command, rest, err := NewCommand().Find(argv[1:])
	require.NoError(t, err)
	require.NoError(t, command.ParseFlags(rest), "rc-kube %s parses %q", command.Name(), argv)

	return command
}

// flagValue returns the parsed value of the flag name of command, failing
// when command has no such flag.
func flagValue(t *testing.T, command *cobra.Command, name string) string {
	t.Helper()

	flag := command.Flags().Lookup(name)
	require.NotNil(t, flag, "rc-kube %s has no --%s flag", command.Name(), name)

	return flag.Value.String()
}

func resolveRuntime(t *testing.T, osName corev1.OSName) podspec.Runtime {
	t.Helper()

	platform, err := podspec.Resolve(podspec.Target{OS: osName})
	require.NoError(t, err)

	return platform
}

func workspaceIntent() podspec.WorkspacePodIntent {
	return podspec.WorkspacePodIntent{
		Metadata:    metav1.ObjectMeta{Name: "args", Namespace: testArgsNamespace},
		Image:       testArgsImage,
		HomeClaim:   "args-home",
		RCKubeImage: testArgsRCKubeImage,
	}
}

func findContainer(t *testing.T, containers []corev1.Container, name string) corev1.Container {
	t.Helper()

	i := slices.IndexFunc(containers, func(container corev1.Container) bool { return container.Name == name })
	require.GreaterOrEqual(t, i, 0, "no %s container", name)

	return containers[i]
}

// argvRecorder records the command line of the last Pod exec.
type argvRecorder struct {
	argv []string
}

func (recorder *argvRecorder) Exec(_ context.Context, _ processwire.Target, command []string, _ io.Reader, output io.Writer, _ io.Writer, _ bool) error {
	recorder.argv = slices.Clone(command)
	_, err := io.WriteString(output, "{}")

	return err
}
