package podspec

import (
	"errors"
	"fmt"
	"slices"

	"al.essio.dev/pkg/shellescape"
	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/internal/common/lifecycle"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/pkg/cliargs"
)

const (
	darwinExecArgvEnv   = "MACOS_VZ_KUBERNETES_EXEC_ARGV"
	unixShellExecutable = "/bin/sh"
)

func (runtime Runtime) darwinWorkspacePod(intent WorkspacePodIntent, rendered renderedFeatures) (*corev1.Pod, error) {
	if len(intent.Services) > 0 {
		return nil, errors.New("darwin Workspace runtimes do not support services")
	}

	if intent.DevicesSecretName != "" {
		return nil, errors.New("darwin Workspace runtimes do not support device attachments")
	}
	// TODO: a Darwin runtime mounts no ConfigMap to read an activation file
	// from. Pass the activation another way once Darwin Workspaces support
	// environments.
	if intent.ActivationFile != "" {
		return nil, errors.New("darwin Workspace runtimes do not support activation files")
	}

	if intent.HomeHostPath == "" {
		return nil, errors.New("darwin Workspace home host path is required")
	}

	hostPathType := corev1.HostPathDirectoryOrCreate
	volumes := []corev1.Volume{{Name: homeVolumeName, HostPath: &corev1.HostPathVolumeSource{
		Path: intent.HomeHostPath, Type: &hostPathType,
	}}}
	mounts := []corev1.VolumeMount{{Name: homeVolumeName, MountPath: runtime.MountPath(runtime.layout.home)}}

	actions := lo.Map(intent.Initializers, func(initializer Initializer, _ int) lifecycle.Action { return initializer.Action })

	encoded, err := lifecycle.Encode(actions)
	if err != nil {
		return nil, fmt.Errorf("encode Darwin Workspace initializers: %w", err)
	}

	stateDirectory := runtime.join(runtime.layout.home, ".rc", "processes")
	logPath := runtime.join(runtime.layout.home, ".rc", "rc-kube.log")
	healthCommandLine := shellescape.QuoteCommand(runtime.healthCommand())
	runCommandLine := shellescape.QuoteCommand(cliargs.New(runtime.layout.executable, podmanifest.RunSubcommand).
		Append(rendered.manifestArgs(runtimeContainerName).Strings()...).
		String(socketFlag, runtime.layout.endpoint).
		String(stateDirectoryFlag, stateDirectory).
		Strings())

	startup := "set -eu\nmkdir -p -m 0700 " + shellescape.Quote(runtime.layout.run) + " " + shellescape.Quote(stateDirectory) + "\nchmod 0700 " + shellescape.Quote(runtime.layout.run) + " " + shellescape.Quote(stateDirectory) + "\n"
	if len(actions) > 0 {
		startup += shellescape.QuoteCommand(runtime.lifecycleCommandLine(encoded, false)) + "\n"
	}

	startup += fmt.Sprintf(
		"if ! %[1]s >/dev/null 2>&1; then\n  nohup %[2]s >%[3]s 2>&1 </dev/null &\nfi\nattempt=0\nuntil %[1]s >/dev/null 2>&1; do\n  attempt=$((attempt + 1))\n  [ \"$attempt\" -lt 8 ] || exit 1\n  sleep 1\ndone\n",
		healthCommandLine,
		runCommandLine,
		shellescape.Quote(logPath),
	)

	containerLifecycle := &corev1.Lifecycle{PostStart: &corev1.LifecycleHandler{Exec: &corev1.ExecAction{
		Command: []string{unixShellExecutable, "-c", startup},
	}}}

	if len(intent.BeforeStop) > 0 {
		beforeStop, encodeErr := lifecycle.Encode(intent.BeforeStop)
		if encodeErr != nil {
			return nil, fmt.Errorf("encode Darwin Workspace beforeStop actions: %w", encodeErr)
		}

		containerLifecycle.PreStop = &corev1.LifecycleHandler{Exec: &corev1.ExecAction{
			Command: runtime.lifecycleCommandLine(beforeStop, false),
		}}
	}

	container := corev1.Container{
		Name:            runtimeContainerName,
		Image:           intent.Image,
		ImagePullPolicy: intent.ImagePullPolicy,
		Resources:       intent.Resources,
		Env:             []corev1.EnvVar{{Name: darwinExecArgvEnv, Value: "1"}},
		VolumeMounts:    mounts,
		Lifecycle:       containerLifecycle,
	}
	pod := &corev1.Pod{ObjectMeta: *intent.Metadata.DeepCopy(), Spec: runtime.podSpec(
		intent.ServiceAccount, &intent.AutomountToken, corev1.RestartPolicyAlways, nil,
		[]corev1.Container{container}, volumes,
	)}
	pod.Spec.PriorityClassName = intent.PriorityClassName
	pod.Spec.ImagePullSecrets = slices.Clone(intent.ImagePullSecrets)

	return pod, nil
}
