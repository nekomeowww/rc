package podspec

import (
	"errors"
	"fmt"
	"path"
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	credwire "github.com/nekomeowww/rc/internal/common/credentials"
	"github.com/nekomeowww/rc/internal/common/lifecycle"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/blockmount"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/dataplane"
	"github.com/nekomeowww/rc/pkg/cliargs"
	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
	"github.com/nekomeowww/rc/pkg/k8s/podresize"
	"github.com/nekomeowww/rc/pkg/k8s/resourceclaim"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	// HomeVolumeName is the Pod volume name for a Workspace's Home PVC.
	HomeVolumeName    = "home"
	homeVolumeName    = HomeVolumeName
	runtimeVolumeName = "rc-runtime"
	lifecycleCommand  = podmanifest.LifecycleSubcommand
	// envCommand runs the rc-kube env subcommands.
	envCommand = podmanifest.EnvSubcommand
	// actionsFlag names the encoded actions of rc-kube lifecycle.
	actionsFlag = podmanifest.ActionsFlag
	// servicesFlag, transcriptScopeFlag, and initializeActionsFlag name
	// runtime container flags of rc-kube run.
	servicesFlag          = podmanifest.ServicesFlag
	transcriptScopeFlag   = podmanifest.TranscriptScopeFlag
	initializeActionsFlag = podmanifest.InitializeActionsFlag
)

// PodUsesBlockHomeVolume reports whether pod mounts its Home PVC as a raw block
// volume via the mount-home init sidecar.
func PodUsesBlockHomeVolume(pod *corev1.Pod) bool {
	if pod == nil {
		return false
	}

	mountHomeName := blockmount.BlockMount{Name: HomeVolumeName}.ContainerName()

	return slices.ContainsFunc(pod.Spec.InitContainers, func(c corev1.Container) bool {
		return c.Name == mountHomeName
	})
}

// Initializer runs one lifecycle action before the runtime becomes ready.
type Initializer struct {
	Name, Image string
	Action      lifecycle.Action
}

// WorkspacePodIntent describes a complete long-lived Workspace runtime.
type WorkspacePodIntent struct {
	Metadata                metav1.ObjectMeta
	Image, HomeClaim        string
	ImagePullPolicy         corev1.PullPolicy
	ImagePullSecrets        []corev1.LocalObjectReference
	HomeHostPath            string
	TranscriptScope         string
	HotMountRoot            string
	ServiceAccount          string
	AutomountToken          bool
	Resources               corev1.ResourceRequirements
	PodLevelResources       bool
	HostUsers               *bool
	PodResourceClaims       []corev1.PodResourceClaim
	ContainerResourceClaims []corev1.ResourceClaim
	ResizePolicy            []corev1.ContainerResizePolicy
	AdditionalVolumes       []corev1.Volume
	AdditionalMounts        []corev1.VolumeMount
	AdditionalEnv           []corev1.EnvVar
	Initializers            []Initializer
	BeforeStop              []lifecycle.Action
	// PriorityClassName is set only on the long-lived Workspace runtime Pod.
	PriorityClassName string
	// Services reach rc-kube run as one argument. ServiceEnvironment holds
	// the runtime container variables their Secret and ConfigMap values come
	// from; both are part of the Pod, so a change takes a new runtime.
	Services           []processwire.Service
	ServiceEnvironment []corev1.EnvVar
	// LXCFSDir is the host directory where LXCFS serves its files. When set,
	// a Linux runtime bind-mounts the LXCFS views over the matching /proc and
	// /sys files. Empty adds nothing.
	LXCFSDir string
	// RCKubeImage provides the rc-kube and tini that a Linux runtime runs.
	// It is required on Linux and not used on other operating systems.
	RCKubeImage string
	// NeedyImage, when set, installs needy into the runtime for a needy
	// executor service.
	NeedyImage string
	// Features are the Features the resolver enabled
	// (status.runtime.features). The renderer of each one under features/
	// writes its Pod changes and its Pod Manifest entry in the Feature's
	// mode. An enabled Feature needs its config below, and a config needs
	// its enabled Feature.
	Features []runtimedef.EnabledFeature
	// RuntimeFingerprint is the Resolved Runtime fingerprint
	// (status.runtime.fingerprint) the Pod Manifest records. It is empty
	// without a Resolved Runtime.
	RuntimeFingerprint string
	// DataPlane configures the in-Pod Data Plane listeners of the dataPlane
	// Feature on the runtime container.
	DataPlane *dataplane.Intent
	// Docker configures the Docker-in-Docker Native Sidecar of the docker
	// Feature, which exports DOCKER_HOST to the runtime container and
	// lifecycle initializers.
	Docker *WorkspaceDockerPodConfig
	// GPUClaim says the GPU of the gpu Feature reaches the Pod as a DRA
	// claim in ContainerResourceClaims, not as extended resources.
	GPUClaim bool
	// ActivationFile is the runtime activation file that rc-kube run
	// reads, mounted through AdditionalVolumes. Empty activates nothing.
	ActivationFile string
	// SeedHome copies the home of Image into the home volume before the
	// first start of a Linux runtime, for a home that does not come from a
	// cloned volume.
	SeedHome bool
	// HomeBlockVolume attaches the home PVC as a raw block device (virtio-blk
	// under Kata) and mounts ext4 inside the Pod via a mount-home Native
	// Sidecar, avoiding virtiofs small-file overhead. Linux only.
	HomeBlockVolume bool
	// AdditionalBlockMounts attaches additional Block-mode PVCs (for example
	// read-only Prefix environment disks) via per-volume mount-* Native
	// Sidecars and guest-tmpfs bridge EmptyDirs. Each entry's PVCVolumeName
	// must refer to a volume in AdditionalVolumes. Linux only.
	AdditionalBlockMounts []blockmount.BlockMount
	// DevicesSecretName requires SupportsDevicesMount. It mounts the named
	// same-namespace Secret as an optional read-only Projected volume at
	// DevicesMountPath() so kubelet hot-syncs attached Device manifests and
	// scoped tokens without restarting the Workspace Pod.
	DevicesSecretName string
	// CredentialsSourcesVolume holds the consolidated read-only Projected
	// Secret volume for Linux Workspace-level credential staging.
	CredentialsSourcesVolume *corev1.Volume
	// CredentialsConfigMapName names the ConfigMap containing the non-secret
	// StagingManifest (file targets & SSHPrivateKey.Config fragments).
	CredentialsConfigMapName string
}

const (
	// StageCredentialsContainerName materializes staged Workspace credentials
	// into memory-backed tmpfs with UID-1000 0600 permissions before lifecycle
	// Initializers run.
	StageCredentialsContainerName = "stage-credentials"

	credentialsConfigVolumeName = "workspace-credentials-config"
	credentialsStagedVolumeName = "rc-credentials"
)

func (runtime Runtime) workspaceBaseVolumes(intent WorkspacePodIntent) ([]corev1.Volume, []corev1.VolumeMount, bool, error) {
	volumes := make([]corev1.Volume, 0, len(intent.AdditionalVolumes)+4)

	usesHomeVolume := !runtime.IsHyperVVM() || intent.HomeClaim != ""
	if usesHomeVolume {
		volumes = append(volumes, corev1.Volume{
			Name:                  homeVolumeName,
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: intent.HomeClaim},
		})
	}

	if intent.HotMountRoot != "" {
		if runtime.os != corev1.Linux {
			return nil, nil, false, errors.New("hot Worktree mounts require a Linux runtime")
		}

		kind := corev1.HostPathDirectoryOrCreate
		volumes = append(volumes,
			corev1.Volume{Name: "hot-worktrees", HostPath: &corev1.HostPathVolumeSource{Path: intent.HotMountRoot + "/visible", Type: &kind}},
			corev1.Volume{Name: "hot-worktree-roots", HostPath: &corev1.HostPathVolumeSource{Path: intent.HotMountRoot + "/roots", Type: &kind}},
		)
	}

	lxcfsVolumeList, lxcfsMounts := lxcfsVolumes(intent.LXCFSDir)
	volumes = append(volumes, slices.Clone(intent.AdditionalVolumes)...)
	volumes = append(volumes, lxcfsVolumeList...)

	if !runtime.IsHyperVVM() {
		volumes = append(volumes, corev1.Volume{
			Name:     runtimeVolumeName,
			EmptyDir: runtimeEmptyDir(runtime.os),
		})
	}

	return volumes, lxcfsMounts, usesHomeVolume, nil
}

// WorkspacePod compiles a final Pod without post-construction platform rewrites.
func (runtime Runtime) WorkspacePod(intent WorkspacePodIntent) (*corev1.Pod, error) {
	err := runtime.prepareWorkspacePodIntent(&intent)
	if err != nil {
		return nil, err
	}

	rendered, err := runtime.renderFeatures(intent)
	if err != nil {
		return nil, err
	}

	if runtime.os == Darwin {
		return runtime.darwinWorkspacePod(intent, rendered)
	}

	volumes, lxcfsMounts, usesHomeVolume, err := runtime.workspaceBaseVolumes(intent)
	if err != nil {
		return nil, err
	}

	var (
		initContainers        []corev1.Container
		rcKubeMounts          []corev1.VolumeMount
		additionalBlockMounts []corev1.VolumeMount
	)

	homeMount := corev1.VolumeMount{Name: homeVolumeName, MountPath: runtime.MountPath(runtime.layout.home)}

	if runtime.os == corev1.Linux {
		rcKubeVolume, rcKubeMount, err := rcKubeInjection(intent.RCKubeImage)
		if err != nil {
			return nil, err
		}

		volumes = append(volumes, rcKubeVolume)
		rcKubeMounts = append(rcKubeMounts, rcKubeMount)

		var (
			blockInits   []corev1.Container
			blockVolumes []corev1.Volume
		)

		homeMount, blockInits, blockVolumes, additionalBlockMounts = runtime.linuxBlockMountWiring(intent, homeMount, rcKubeMount)
		initContainers = append(initContainers, blockInits...)
		volumes = append(volumes, blockVolumes...)

		if intent.NeedyImage != "" {
			install, volume, mount := needyInjection(intent.NeedyImage)
			initContainers = append(initContainers, install)
			volumes = append(volumes, volume)
			rcKubeMounts = append(rcKubeMounts, mount)
		}

		dirs := homeMountParentDirs(runtime.layout.home, intent.AdditionalMounts)
		if len(dirs) > 0 {
			initContainers = append(initContainers, runtime.prepareHomeMounts(intent.Image, dirs, homeMount))
		}
	}

	var (
		hasStagedCredentials bool
		credRuntimeMounts    []corev1.VolumeMount
		credSharedMount      corev1.VolumeMount
		credManifestPath     string
	)

	if runtime.os == corev1.Linux && intent.CredentialsConfigMapName != "" {
		hasStagedCredentials = true
		credManifestPath = path.Join(credwire.ConfigMountPath, credwire.ManifestFileName)

		stagedSize := resource.MustParse("4Mi")
		volumes = append(volumes,
			corev1.Volume{
				Name: credentialsConfigVolumeName,
				ConfigMap: &corev1.ConfigMapVolumeSource{
					Name: intent.CredentialsConfigMapName,
				},
			},
			corev1.Volume{
				Name: credentialsStagedVolumeName,
				EmptyDir: &corev1.EmptyDirVolumeSource{
					Medium:    corev1.StorageMediumMemory,
					SizeLimit: &stagedSize,
				},
			},
		)

		stageMounts := []corev1.VolumeMount{
			homeMount,
			{Name: credentialsConfigVolumeName, MountPath: credwire.ConfigMountPath, ReadOnly: true},
			{Name: credentialsStagedVolumeName, MountPath: credwire.StagedMountPath},
		}
		stageMounts = append(stageMounts, rcKubeMounts...)

		credRuntimeMounts = append(credRuntimeMounts,
			corev1.VolumeMount{Name: credentialsConfigVolumeName, MountPath: credwire.ConfigMountPath, ReadOnly: true},
			corev1.VolumeMount{Name: credentialsStagedVolumeName, MountPath: credwire.StagedMountPath},
		)

		if intent.CredentialsSourcesVolume != nil {
			volumes = append(volumes, *intent.CredentialsSourcesVolume.DeepCopy())
			srcMount := corev1.VolumeMount{
				Name:      intent.CredentialsSourcesVolume.Name,
				MountPath: credwire.SourcesMountPath,
				ReadOnly:  true,
			}
			stageMounts = append(stageMounts, srcMount)
			credRuntimeMounts = append(credRuntimeMounts, srcMount)
		}

		// Dedicated read-only mount for Initializers and the docker sidecar so
		// credential symlinks resolve without exposing /run/rc/rc-kube.sock or
		// raw Secret source directories.
		credSharedMount = corev1.VolumeMount{
			Name:      credentialsStagedVolumeName,
			MountPath: credwire.StagedMountPath,
			ReadOnly:  true,
		}

		initContainers = append(initContainers, corev1.Container{
			Name:  StageCredentialsContainerName,
			Image: intent.Image,
			Command: cliargs.New(runtime.layout.executable, credwire.StageSubcommand).
				String(credwire.ManifestFlag, credManifestPath).
				String(credwire.StagedDirFlag, credwire.StagedMountPath).
				String(credwire.HomeFlag, runtime.layout.home).
				Strings(),
			VolumeMounts:    stageMounts,
			SecurityContext: ContainerSecurityContext(runtime.os),
		})
	}

	mounts := make([]corev1.VolumeMount, 0, len(intent.AdditionalMounts)+len(additionalBlockMounts)+8)
	if usesHomeVolume {
		mounts = append(mounts, homeMount)
	}

	if intent.HotMountRoot != "" {
		propagation := corev1.MountPropagationHostToContainer
		mounts = append(mounts,
			corev1.VolumeMount{Name: "hot-worktrees", MountPath: runtime.MountPath("/workspace"), MountPropagation: &propagation},
			corev1.VolumeMount{Name: "hot-worktree-roots", MountPath: runtime.MountPath("/mnt/rc/worktrees"), MountPropagation: &propagation},
		)
	}

	mounts = append(mounts, slices.Clone(intent.AdditionalMounts)...)
	mounts = append(mounts, additionalBlockMounts...)
	dockerSharedMounts := slices.Clone(mounts)
	if hasStagedCredentials {
		dockerSharedMounts = append(dockerSharedMounts, credSharedMount)
	}

	mounts = append(mounts, lxcfsMounts...)
	if !runtime.IsHyperVVM() {
		mounts = append(mounts, corev1.VolumeMount{Name: runtimeVolumeName, MountPath: runtime.MountPath(runtime.layout.run)})
	}

	mounts = append(mounts, rcKubeMounts...)

	dockerAttachment := buildDockerSidecarAttachment(
		runtime.os,
		intent,
		rendered,
		runtime.MountPath(runtime.layout.home),
		dockerSharedMounts,
		rcKubeMounts,
	)

	runtimeResources := dockerAttachment.runtimeResources
	dockerEnv := dockerAttachment.env
	initContainers = append(initContainers, dockerAttachment.initContainers...)
	volumes = append(volumes, dockerAttachment.volumes...)
	mounts = append(mounts, dockerAttachment.mounts...)

	// A Linux runtime without a Service Account token hides the API server
	// variables from every process that rc-kube starts. With a token, the
	// variables stay, so in-cluster clients keep working.
	hideKubernetesEnvironment := runtime.os == corev1.Linux && !intent.AutomountToken

	for _, initializer := range intent.Initializers {
		if initializer.Image == "" {
			return nil, errors.New("workspace initializer " + initializer.Name + " has no runtime image")
		}

		encoded, err := lifecycle.Encode([]lifecycle.Action{initializer.Action})
		if err != nil {
			return nil, fmt.Errorf("encode Workspace initializer %s: %w", initializer.Name, err)
		}

		initMounts := slices.Clone(mounts)
		if hasStagedCredentials {
			initMounts = append(initMounts, credSharedMount)
		}

		initContainers = append(initContainers, corev1.Container{
			Name: initializer.Name, Image: initializer.Image,
			Command:      runtime.lifecycleCommandLine(encoded, hideKubernetesEnvironment),
			Env:          slices.Clone(dockerEnv),
			VolumeMounts: initMounts, SecurityContext: ContainerSecurityContext(runtime.os),
		})
	}

	var containerLifecycle *corev1.Lifecycle

	// TODO: the beforeStop preStop hook has no time bound and spends the
	// same grace period (podmanifest.TerminationGracePeriod) as the stop
	// budgets of the containers, so a slow hook leaves them less. Deferred
	// until beforeStop actions have a timeout design.
	if len(intent.BeforeStop) > 0 {
		encoded, err := lifecycle.Encode(intent.BeforeStop)
		if err != nil {
			return nil, fmt.Errorf("encode Workspace beforeStop actions: %w", err)
		}

		containerLifecycle = &corev1.Lifecycle{PreStop: &corev1.LifecycleHandler{Exec: &corev1.ExecAction{
			Command: runtime.lifecycleCommandLine(encoded, hideKubernetesEnvironment),
		}}}
	}

	runArgs := rendered.manifestArgs(runtimeContainerName).
		String(socketFlag, runtime.layout.endpoint).
		String(stateDirectoryFlag, runtime.join(runtime.layout.home, ".rc", "processes")).
		StringIf(runtime.os == corev1.Linux, healthListenFlag, fmt.Sprintf(":%d", HealthPort)).
		BoolIf(hideKubernetesEnvironment, processwire.HideKubernetesEnvironmentFlag).
		StringIf(intent.TranscriptScope != "", transcriptScopeFlag, intent.TranscriptScope).
		StringIf(intent.ActivationFile != "", processwire.ActivationFileFlag, intent.ActivationFile).
		StringIf(hasStagedCredentials, credwire.ManifestFlag, credManifestPath).
		StringIf(hasStagedCredentials, credwire.StagedDirFlag, credwire.StagedMountPath)

	if len(intent.Services) > 0 {
		encoded, err := processwire.EncodeServices(intent.Services)
		if err != nil {
			return nil, fmt.Errorf("encode Workspace services: %w", err)
		}

		runArgs.String(servicesFlag, encoded)
	}

	volumes = append(volumes, rendered.dataPlane.Volumes...)
	mounts = append(mounts, rendered.dataPlane.Mounts...)

	devVolumes, devMounts := runtime.devicesPodWiring(intent.DevicesSecretName)
	volumes = append(volumes, devVolumes...)
	mounts = append(mounts, devMounts...)
	mounts = append(mounts, credRuntimeMounts...)

	runtimeEnv := append(slices.Clone(intent.ServiceEnvironment), intent.AdditionalEnv...)
	runtimeEnv = append(runtimeEnv, dockerEnv...)

	container := corev1.Container{
		Name:            runtimeContainerName,
		Image:           intent.Image,
		ImagePullPolicy: intent.ImagePullPolicy,
		Command:         []string{runtime.layout.executable, podmanifest.RunSubcommand},
		Args:            runArgs.Strings(),
		Ports:           rendered.dataPlane.Ports,
		Env:             runtimeEnv,
		Resources:       runtimeResources,
		ResizePolicy:    DefaultResizePolicy(intent.ResizePolicy),
		VolumeMounts:    mounts,
		Lifecycle:       containerLifecycle,
		StartupProbe:    runtime.startupProbe(),
		ReadinessProbe:  runtime.readinessProbe(),
		SecurityContext: ContainerSecurityContext(runtime.os),
	}

	if runtime.os == corev1.Windows {
		actions := make([]lifecycle.Action, 0, len(intent.Initializers))
		for _, initializer := range intent.Initializers {
			actions = append(actions, initializer.Action)
		}

		if len(actions) > 0 {
			encoded, err := lifecycle.Encode(actions)
			if err != nil {
				return nil, fmt.Errorf("encode Windows Workspace initializers: %w", err)
			}

			runArgs.String(initializeActionsFlag, encoded)
		}

		container.Args = slices.Concat(container.Command, runArgs.Strings())
		container.Command = nil
		initContainers = nil
	}

	pod := &corev1.Pod{
		ObjectMeta: *intent.Metadata.DeepCopy(),
		Spec: runtime.podSpec(intent.ServiceAccount, &intent.AutomountToken, corev1.RestartPolicyAlways,
			initContainers, []corev1.Container{container}, volumes),
	}
	pod.Spec.PriorityClassName = intent.PriorityClassName
	pod.Spec.ImagePullSecrets = slices.Clone(intent.ImagePullSecrets)

	if runtime.os == corev1.Linux {
		applyLinuxPodSettings(pod, intent)
	}

	return pod, nil
}

func applyLinuxPodSettings(pod *corev1.Pod, intent WorkspacePodIntent) {
	// Do not add the other Services of the namespace to the environment
	// of Workspace processes.
	pod.Spec.EnableServiceLinks = new(false)

	if intent.HostUsers != nil {
		pod.Spec.HostUsers = new(*intent.HostUsers)
	}

	pod.Spec.ResourceClaims = k8sutils.DeepCopySlice(intent.PodResourceClaims)
	if len(pod.Spec.Containers) > 0 {
		resourceclaim.AttachToContainer(&pod.Spec.Containers[0], intent.ContainerResourceClaims)
	}

	applyPodLevelResources(pod, intent)
}

func applyPodLevelResources(pod *corev1.Pod, intent WorkspacePodIntent) {
	if !intent.PodLevelResources {
		return
	}

	podRes := podresize.ResizableOnlyResources(intent.Resources)
	if len(podRes.Requests) > 0 || len(podRes.Limits) > 0 {
		pod.Spec.Resources = &podRes
	}
}

func (runtime Runtime) prepareWorkspacePodIntent(intent *WorkspacePodIntent) error {
	if intent.DevicesSecretName != "" && !runtime.SupportsDevicesMount() {
		if runtime.os == Darwin {
			return errors.New("darwin Workspace runtimes do not support device attachments")
		}

		return errors.New("device attachments require a runtime that supports device mounts")
	}

	if runtime.IsHyperVVM() {
		intent.AdditionalVolumes = nil
		intent.AdditionalMounts = nil
	}

	return validateWorkspacePodIntent(runtime.os, *intent)
}

func validateWorkspacePodIntent(osName corev1.OSName, intent WorkspacePodIntent) error {
	if osName == corev1.Linux {
		return nil
	}

	if intent.LXCFSDir != "" {
		return errors.New("LXCFS mounts require a Linux runtime")
	}

	if intent.SeedHome {
		return errors.New("seeding a home from the runtime image requires a Linux runtime")
	}

	if intent.Docker != nil {
		return errors.New("docker sidecar requires a Linux runtime")
	}

	if intent.HomeBlockVolume {
		return errors.New("block-mode home volumes require a Linux runtime")
	}

	if len(intent.AdditionalBlockMounts) > 0 {
		return errors.New("additional block mounts require a Linux runtime")
	}

	if intent.HostUsers != nil {
		return errors.New("hostUsers requires a Linux runtime")
	}

	if len(intent.PodResourceClaims) > 0 {
		return errors.New("pod resource claims require a Linux runtime")
	}

	if len(intent.ContainerResourceClaims) > 0 {
		return errors.New("container resource claims require a Linux runtime")
	}

	return nil
}

// lifecycleCommandLine returns the rc-kube lifecycle command line that runs
// the encoded lifecycle actions, hiding the Kubernetes API server variables
// from them when hideKubernetesEnvironment is true.
func (runtime Runtime) lifecycleCommandLine(encoded string, hideKubernetesEnvironment bool) []string {
	return cliargs.New(runtime.layout.executable, lifecycleCommand).
		BoolIf(hideKubernetesEnvironment, processwire.HideKubernetesEnvironmentFlag).
		String(actionsFlag, encoded).
		Strings()
}
