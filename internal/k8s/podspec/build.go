package podspec

import (
	"fmt"
	"path"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/enva/pkg/builder"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/blockmount"
	"github.com/nekomeowww/rc/pkg/cliargs"
	k8spodspec "github.com/nekomeowww/rc/pkg/k8s/podspec"
)

const (
	// BuildApplyContainerName replays the EnvSpec into the build volume
	// claim. It writes the ApplyResult to its termination log.
	BuildApplyContainerName = "apply"
	// BuildPublishContainerName is the last capture stage. It writes the
	// BuildResult to its termination log.
	BuildPublishContainerName = "publish"
	// BuildApplyConfigKey is the key of the config ConfigMap holding the
	// builder config of BuildApplyContainerName.
	BuildApplyConfigKey = "apply.json"
	// BuildCaptureConfigKey is the key of the config ConfigMap holding the
	// builder config of the capture stages.
	BuildCaptureConfigKey = "build.json"
	// EnvToolsDirectory is where the env-tools image keeps pixi, proto, and
	// the CA bundle, and where build Pods mount them.
	EnvToolsDirectory = builder.DefaultToolsDir

	buildPrepareContainerName = "prepare"
	buildRunContainerName     = "run"
	buildConfigVolumeName     = "build-config"
	buildPreparedVolumeName   = "build-prepared"
	buildOutputVolumeName     = "build-output"
	buildPushVolumeName       = "build-push"
	buildToolsVolumeName      = "env-tools"
	buildSecretVolumePrefix   = "build-secret-"
	buildTerminationLog       = corev1.TerminationMessagePathDefault
	// dockerConfigFile is the name the push credentials must have, see
	// newEnvRegistry in internal/cli/rckube.
	dockerConfigFile = "config.json"
)

// BuildPaths are where a build Pod mounts what its builder configs name.
// The capture paths are empty on operating systems without capture.
type BuildPaths struct {
	// Home is the home of the user the apply container runs as.
	Home string
	// Config is the directory holding BuildApplyConfigKey and
	// BuildCaptureConfigKey.
	Config string
	// Secrets holds one file per build secret, named by its ID.
	Secrets string
	// Tools holds the env-tools image on Linux.
	Tools string
	// Prepared and Output are the directories the capture stages share.
	Prepared string
	Output   string
	// PushCredentials is the Docker config.json of the push Secret.
	PushCredentials string
}

// BuildSecretFile returns the rendered path of build secret id inside a build
// Pod of runtime.
func (runtime Runtime) BuildSecretFile(id string) string {
	return runtime.join(runtime.layout.run, "build", "secrets", id)
}

// buildConfigFile returns the rendered path of builder config key inside a
// build Pod of runtime.
func (runtime Runtime) buildConfigFile(key string) string {
	return runtime.join(runtime.layout.run, "build", "config", key)
}

// buildPushCredentialsDir returns the rendered directory holding the Docker
// config.json of the push Secret.
func (runtime Runtime) buildPushCredentialsDir() string {
	return runtime.join(runtime.layout.run, "build", "docker")
}

// BuildPaths returns the paths of the build Pods of the runtime OS.
func (runtime Runtime) BuildPaths() BuildPaths {
	root := path.Join(runtime.layout.run, "build")

	paths := BuildPaths{
		Home:    runtime.MountPath(runtime.layout.home),
		Config:  runtime.join(root, "config"),
		Secrets: runtime.join(root, "secrets"),
	}
	if runtime.os != corev1.Linux {
		return paths
	}

	paths.Tools = EnvToolsDirectory
	paths.Prepared = runtime.join(root, "prepared")
	paths.Output = runtime.join(root, "output")
	paths.PushCredentials = runtime.join(root, "docker", dockerConfigFile)

	return paths
}

// BuildSecret mounts one Secret key as the file named ID in
// BuildPaths.Secrets.
type BuildSecret struct {
	ID         string
	SecretName string
	Key        string
}

// BuildCapture makes a build Pod capture the EnvSpec into an image before
// it replays the rest into the volume claim.
type BuildCapture struct {
	// PushSecret is a kubernetes.io/dockerconfigjson Secret with push
	// access, or empty for the default keychain.
	PushSecret string
}

// BuildPodIntent describes the Pod that builds one WorkspaceEnvironment
// revision from an EnvSpec.
type BuildPodIntent struct {
	Metadata       metav1.ObjectMeta
	Image          string
	ServiceAccount string
	// RCKubeImage has the same role as in WorkspacePodIntent, and runs the
	// capture stages that hold the push credentials.
	RCKubeImage string
	// EnvToolsImage, when set, is mounted at EnvToolsDirectory on Linux.
	EnvToolsImage string
	// VolumeClaim receives what the apply container writes. It is mounted
	// at MountPath, or at the home when MountPath is empty; a home that is
	// not the volume claim is an emptyDir.
	VolumeClaim string
	MountPath   string
	// ConfigMap holds the builder configs, mounted at BuildPaths.Config.
	ConfigMap string
	Secrets   []BuildSecret
	Resources corev1.ResourceRequirements
	// RuntimeClassName optionally isolates the build Pod under a sandboxing
	// runtime (for example kata-runtime or gvisor).
	RuntimeClassName string
	// Capture, when non-nil, adds the prepare, run, and publish stages.
	// They run only on Linux.
	Capture *BuildCapture
	// BlockVolume attaches VolumeClaim as a raw block device (virtio-blk under
	// Kata) and mounts ext4 inside the Pod via a mount-home Native Sidecar.
	// Linux only.
	BlockVolume bool
}

// EnvironmentBuildPod compiles the Pod that builds a WorkspaceEnvironment
// revision. Its apply container replays the EnvSpec with `rc-kube env
// apply`. With Capture, the init containers first capture it into an image
// with `rc-kube env build prepare|run|publish`, isolated as the capture
// design requires: prepare and publish run as non-root from the rc-kube
// image and are the only stages with the push credentials; run executes the
// steps as root in the environment's image and is the only capture stage
// with the build secrets.
//
// TODO: run the run stage under a sandboxing RuntimeClass, as the capture
// design asks, once the controller or WorkspaceEnvironment configures one;
// until then it uses the environment's placement.
func (runtime Runtime) EnvironmentBuildPod(intent BuildPodIntent) (*corev1.Pod, error) {
	if intent.Capture != nil && runtime.os != corev1.Linux {
		return nil, fmt.Errorf("%w: capture runs only on Linux, not %s", ErrUnsupportedOS, runtime.os)
	}

	if runtime.os == Darwin {
		return nil, fmt.Errorf("%w: Darwin has no build Pod", ErrUnsupportedOS)
	}

	paths := runtime.BuildPaths()

	mountPath := paths.Home
	if intent.MountPath != "" {
		mountPath = runtime.MountPath(intent.MountPath)
	}

	configMount := corev1.VolumeMount{Name: buildConfigVolumeName, MountPath: paths.Config, ReadOnly: true}
	volumes := []corev1.Volume{
		{Name: homeVolumeName, PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: intent.VolumeClaim}},
		{Name: buildConfigVolumeName, ConfigMap: &corev1.ConfigMapVolumeSource{Name: intent.ConfigMap}},
	}

	applyMounts := []corev1.VolumeMount{{Name: homeVolumeName, MountPath: mountPath}, configMount}

	if mountPath != paths.Home {
		volumes = append(volumes, corev1.Volume{Name: runtimeVolumeName, EmptyDir: &corev1.EmptyDirVolumeSource{}})
		applyMounts = append(applyMounts, corev1.VolumeMount{Name: runtimeVolumeName, MountPath: paths.Home})
	}

	var secretMounts []corev1.VolumeMount

	for index, secret := range intent.Secrets {
		name := fmt.Sprintf("%s%d", buildSecretVolumePrefix, index)
		volumes = append(volumes, corev1.Volume{Name: name, Secret: &corev1.SecretVolumeSource{
			SecretName:  secret.SecretName,
			DefaultMode: ptr.To(k8spodspec.SecretFileMode),
			Items: []corev1.KeyToPath{
				{
					Key:  secret.Key,
					Path: secret.ID,
				},
			},
		}})

		secretMounts = append(secretMounts, corev1.VolumeMount{Name: name, MountPath: runtime.BuildSecretFile(secret.ID), SubPath: secret.ID, ReadOnly: true})
	}

	applyMounts = append(applyMounts, secretMounts...)

	apply := corev1.Container{
		Name:      BuildApplyContainerName,
		Image:     intent.Image,
		Resources: intent.Resources,
		Command: cliargs.New(runtime.layout.executable, envCommand, "apply").
			String(processwire.EnvConfigFlag, runtime.buildConfigFile(BuildApplyConfigKey)).
			String(processwire.EnvTerminationLogFlag, buildTerminationLog).
			StringIf(intent.MountPath != "", processwire.EnvPrefixFlag, mountPath).
			Strings(),
		// A stage that fails before it writes its termination log, such as
		// on an unreadable config, still reports the end of its log, where
		// rc-kube prints its error.
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
		SecurityContext:          ContainerSecurityContext(runtime.os),
	}
	if intent.MountPath != "" {
		apply.Env = append(apply.Env, corev1.EnvVar{Name: processwire.PrefixVariable, Value: mountPath})
	}

	automount := false

	if runtime.os == corev1.Windows {
		apply.Args = apply.Command
		apply.Command = nil
		apply.VolumeMounts = applyMounts

		return &corev1.Pod{
			ObjectMeta: *intent.Metadata.DeepCopy(),
			Spec: runtime.podSpec(intent.ServiceAccount, &automount, corev1.RestartPolicyNever,
				nil, []corev1.Container{apply}, volumes),
		}, nil
	}

	rcKubeVolume, rcKubeMount, err := rcKubeInjection(intent.RCKubeImage)
	if err != nil {
		return nil, err
	}

	volumes = append(volumes, rcKubeVolume)

	var initContainers []corev1.Container

	if intent.BlockVolume && runtime.os == corev1.Linux {
		bm := blockmount.BlockMount{
			Name:          homeVolumeName,
			PVCVolumeName: homeVolumeName,
			MountPath:     mountPath,
			RCKubeImage:   intent.RCKubeImage,
			UID:           AgentUserID,
			GID:           AgentUserID,
			Resources:     ptr.To(blockmount.SidecarResourcesForPod(intent.Resources, false)),
		}
		mountSidecar, bridgeVol := NewMountBlockContainer(bm)
		initContainers = append(initContainers, mountSidecar)
		volumes = append(volumes, bridgeVol)
		applyMounts[0] = bm.ConsumerMount(false)
	}

	applyMounts = append(applyMounts, rcKubeMount)

	var toolsMounts []corev1.VolumeMount

	if intent.EnvToolsImage != "" {
		volumes = append(volumes, corev1.Volume{Name: buildToolsVolumeName, Image: &corev1.ImageVolumeSource{
			Reference:  intent.EnvToolsImage,
			PullPolicy: corev1.PullIfNotPresent,
		}})
		// NOTICE: an image volume mounts the root of the image, and the
		// env-tools image keeps its files under EnvToolsDirectory, so the
		// mount selects that directory with subPath, which image volumes
		// support from Kubernetes 1.33.
		toolsMounts = []corev1.VolumeMount{{Name: buildToolsVolumeName, MountPath: paths.Tools, SubPath: EnvToolsDirectory[1:], ReadOnly: true}}
	}

	applyMounts = append(applyMounts, toolsMounts...)
	apply.VolumeMounts = applyMounts

	if intent.Capture != nil {
		initContainers = append(initContainers, runtime.captureContainers(intent, paths, configMount, rcKubeMount, secretMounts, toolsMounts, &volumes)...)
	}

	pod := &corev1.Pod{
		ObjectMeta: *intent.Metadata.DeepCopy(),
		Spec: runtime.podSpec(intent.ServiceAccount, &automount, corev1.RestartPolicyNever,
			initContainers, []corev1.Container{apply}, volumes),
	}
	if intent.RuntimeClassName != "" {
		pod.Spec.RuntimeClassName = ptr.To(intent.RuntimeClassName)
	}

	return pod, nil
}

// captureContainers returns the prepare, run, and publish stages of a Linux
// build Pod, and adds the volumes they share to volumes.
func (runtime Runtime) captureContainers(
	intent BuildPodIntent,
	paths BuildPaths,
	configMount corev1.VolumeMount,
	rcKubeMount corev1.VolumeMount,
	secretMounts []corev1.VolumeMount,
	toolsMounts []corev1.VolumeMount,
	volumes *[]corev1.Volume,
) []corev1.Container {
	*volumes = append(*volumes,
		corev1.Volume{Name: buildPreparedVolumeName, EmptyDir: &corev1.EmptyDirVolumeSource{}},
		corev1.Volume{Name: buildOutputVolumeName, EmptyDir: &corev1.EmptyDirVolumeSource{}},
	)
	pushMounts := make([]corev1.VolumeMount, 0, 1)

	if intent.Capture.PushSecret != "" {
		*volumes = append(*volumes, corev1.Volume{Name: buildPushVolumeName, Secret: &corev1.SecretVolumeSource{
			SecretName:  intent.Capture.PushSecret,
			DefaultMode: ptr.To(k8spodspec.SecretFileMode),
			Items: []corev1.KeyToPath{
				{
					Key:  corev1.DockerConfigJsonKey,
					Path: dockerConfigFile,
				},
			},
		}})

		pushMounts = append(pushMounts, corev1.VolumeMount{Name: buildPushVolumeName, MountPath: runtime.buildPushCredentialsDir(), ReadOnly: true})
	}

	config := runtime.buildConfigFile(BuildCaptureConfigKey)
	stage := func(name, image, executable, command string, arguments ...string) corev1.Container {
		return corev1.Container{
			Name: name, Image: image,
			Command: cliargs.New(executable, envCommand, "build", command).
				String(processwire.EnvConfigFlag, config).
				Append(arguments...).
				Strings(),
			TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
			SecurityContext:          ContainerSecurityContext(corev1.Linux),
		}
	}

	prepare := stage(buildPrepareContainerName, intent.RCKubeImage, rcKubeImageExecutable, "prepare")

	prepare.VolumeMounts = append([]corev1.VolumeMount{
		configMount,
		{Name: buildPreparedVolumeName, MountPath: paths.Prepared},
	}, append(pushMounts, toolsMounts...)...)

	run := stage(buildRunContainerName, intent.Image, RCKubeExecutable, "run")
	run.Resources = intent.Resources
	runAsRoot, runAsNonRoot := int64(0), false
	run.SecurityContext = &corev1.SecurityContext{
		RunAsUser:    &runAsRoot,
		RunAsGroup:   &runAsRoot,
		RunAsNonRoot: &runAsNonRoot,
		Capabilities: &corev1.Capabilities{
			Drop: []corev1.Capability{allCapabilities},
			Add:  []corev1.Capability{"CHOWN", "DAC_OVERRIDE", "FOWNER", "SETUID", "SETGID"},
		},
	}

	run.VolumeMounts = append([]corev1.VolumeMount{
		configMount,
		rcKubeMount,
		{Name: buildPreparedVolumeName, MountPath: paths.Prepared, ReadOnly: true},
		{Name: buildOutputVolumeName, MountPath: paths.Output},
	}, secretMounts...)

	publish := stage(BuildPublishContainerName, intent.RCKubeImage, rcKubeImageExecutable, "publish",
		cliargs.New().String(processwire.EnvTerminationLogFlag, buildTerminationLog).Strings()...)

	publish.VolumeMounts = append([]corev1.VolumeMount{
		configMount,
		{Name: buildPreparedVolumeName, MountPath: paths.Prepared, ReadOnly: true},
		{Name: buildOutputVolumeName, MountPath: paths.Output, ReadOnly: true},
	}, pushMounts...)

	return []corev1.Container{
		prepare,
		run,
		publish,
	}
}
