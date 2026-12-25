package podspec

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"al.essio.dev/pkg/shellescape"
	"github.com/samber/lo"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/internal/common/lifecycle"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/blockmount"
	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
	"github.com/nekomeowww/rc/pkg/k8s/podresize"
	"github.com/nekomeowww/rc/pkg/k8s/resourceclaim"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/needy"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
)

const (
	// HomeVolumeName is the Pod volume name for a Workspace's Home PVC.
	HomeVolumeName    = "home"
	homeVolumeName    = HomeVolumeName
	runtimeVolumeName = "rc-runtime"
	// editorHomeVolumeName is the scratch home of a Prefix environment's
	// editor Pod.
	editorHomeVolumeName = "scratch-home"
	sudoersContainerName = "configure-sudo"
	sudoersVolumeName    = "sudoers"
	sudoersMountPath     = "/etc/sudoers.d"
	sudoersFilePath      = sudoersMountPath + "/agent"
	sudoersRule          = "agent ALL=(ALL:ALL) NOPASSWD:ALL"
	darwinExecArgvEnv    = "MACOS_VZ_KUBERNETES_EXEC_ARGV"
	unixShellExecutable  = "/bin/sh"
	actionsArgument      = "--actions"
	lifecycleCommand     = "lifecycle"
	servicesArgument     = "--services"
	// rcKubeVolumeName is the ImageVolume that holds the injected rc-kube.
	rcKubeVolumeName = "rc-kube-bin"
	// runtimeVolumeSizeLimit caps the guest-tmpfs emptyDir holding sockets and runtime state.
	runtimeVolumeSizeLimit = "64Mi"
	// rcKubeImageExecutable is rc-kube in the rc-kube image. The image keeps
	// tini and the enva symlink in the same directory.
	rcKubeImageExecutable = podmanifest.RCKubeImageExecutable
	// rcKubeImageBinSubPath is the directory inside the rc-kube image mounted
	// at RCKubeDirectory via Kubernetes ImageVolume (KEP-4639).
	rcKubeImageBinSubPath = "usr/local/bin"
	// envCommand runs the rc-kube env subcommands.
	envCommand        = "env"
	transcriptCommand = "transcript"
	// HealthPort is the TCP port where Linux rc-kube serve exposes /healthz
	// for Kubelet HTTPGet StartupProbe and ReadinessProbe checks.
	HealthPort = int32(18080)
	// HealthPath is the HTTP path served by rc-kube's health listener.
	HealthPath           = "/healthz"
	healthListenArgument = "--health-listen"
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

// rcKubeInjection returns what a Linux Pod needs to run the rc-kube of the
// controller instead of the one in its image: a read-only Kubernetes
// ImageVolume referencing image and the read-only SubPath VolumeMount exposing
// its usr/local/bin directory (rc-kube, tini, and the enva symlink) at
// RCKubeDirectory (supported from Kubernetes 1.33).
func rcKubeInjection(image string) (corev1.Volume, corev1.VolumeMount, error) {
	if image == "" {
		return corev1.Volume{}, corev1.VolumeMount{}, errors.New("linux runtime Pods require an rc-kube image")
	}

	volume := corev1.Volume{
		Name: rcKubeVolumeName,
		Image: &corev1.ImageVolumeSource{
			Reference:  image,
			PullPolicy: corev1.PullIfNotPresent,
		},
	}
	mount := corev1.VolumeMount{
		Name:      rcKubeVolumeName,
		MountPath: RCKubeDirectory,
		SubPath:   rcKubeImageBinSubPath,
		ReadOnly:  true,
	}

	return volume, mount, nil
}

// NeedyInstallContainerName copies needy into NeedyDirectory.
const NeedyInstallContainerName = "needy-install"

// needyInjection copies needy from the needy image into an emptyDir, as
// rcKubeInjection does for rc-kube, so the Workspace image needs no needy of
// its own and runs the version that matches the namespace's daemon.
func needyInjection(image string) (corev1.Container, corev1.Volume, corev1.VolumeMount) {
	install := corev1.Container{
		Name:  NeedyInstallContainerName,
		Image: image,
		Command: []string{
			"cp",
			needy.ImageExecutable,
			NeedyDirectory + "/needy",
		},
		VolumeMounts: []corev1.VolumeMount{
			{
				Name:      needyVolumeName,
				MountPath: NeedyDirectory,
			},
		},
		SecurityContext: ContainerSecurityContext(corev1.Linux),
	}
	volume := corev1.Volume{
		Name:     needyVolumeName,
		EmptyDir: &corev1.EmptyDirVolumeSource{},
	}
	mount := corev1.VolumeMount{
		Name:      needyVolumeName,
		MountPath: NeedyDirectory,
		ReadOnly:  true,
	}

	return install, volume, mount
}

// needyVolumeName is the emptyDir that holds the injected needy.
const needyVolumeName = "needy-bin"

// SeedHomeContainerName copies the home of the runtime image into the home
// volume, which the runtime mounts over it.
const SeedHomeContainerName = "seed-home"

// seedHomeMountPath is where the seed container mounts the home volume, so
// the home of the image stays visible at its own path.
const seedHomeMountPath = "/mnt/rc/seed-home"

// seedHome returns the init container that seeds the home volume from the
// home of image once; rc-kube env seed records that in the volume.
func (runtime Runtime) seedHome(image string, rcKubeMount corev1.VolumeMount, homeBlock *blockmount.BlockMount) corev1.Container {
	targetDir := seedHomeMountPath
	homeMount := corev1.VolumeMount{
		Name:      homeVolumeName,
		MountPath: seedHomeMountPath,
	}

	if homeBlock != nil {
		// Mount the shared Bidirectional parent at seedHomeMountPath so the
		// ext4 filesystem mounted at <parent>/<base> is visible without
		// shadowing the image's /home/agent source directory.
		homeMount = homeBlock.ConsumerMountAt(seedHomeMountPath, false)
		targetDir = path.Join(seedHomeMountPath, path.Base(runtime.layout.home))
	}

	return corev1.Container{
		Name:  SeedHomeContainerName,
		Image: image,
		Command: []string{
			runtime.layout.executable,
			envCommand,
			"seed",
			"--" + processwire.EnvSeedSourceFlag,
			runtime.layout.home,
			"--" + processwire.EnvSeedTargetFlag,
			targetDir,
		},
		VolumeMounts: []corev1.VolumeMount{
			homeMount,
			rcKubeMount,
		},
		SecurityContext: ContainerSecurityContext(runtime.os),
	}
}

// PrepareHomeMountsContainerName creates missing parent directories under the
// Linux home volume as the unprivileged agent user before any container mounts
// nested volumes (such as projected credential SubPath files) into them.
//
// NOTICE: When a container mounts a SubPath file (for example
// /home/agent/.codex/auth.json) onto a brand-new home PVC before its parent
// directory exists, the container runtime creates the parent directory as
// root:root 0755, leaving it unwritable by UID 1000 (agent) even when Pod
// fsGroup=1000 is set.
const PrepareHomeMountsContainerName = "prepare-home-mounts"

// homeMountParentDirs returns the sorted, deduplicated parent directories
// strictly inside homeDir for mounts targeting paths nested under homeDir.
func homeMountParentDirs(homeDir string, mounts []corev1.VolumeMount) []string {
	cleanHome := path.Clean(homeDir)
	homePrefix := cleanHome + "/"

	var dirs []string

	for _, mount := range mounts {
		cleanMount := path.Clean(mount.MountPath)
		if !strings.HasPrefix(cleanMount, homePrefix) {
			continue
		}

		parent := path.Dir(cleanMount)
		if !strings.HasPrefix(parent, homePrefix) {
			continue
		}

		dirs = append(dirs, parent)
	}

	if len(dirs) == 0 {
		return nil
	}

	slices.Sort(dirs)

	return slices.Compact(dirs)
}

func (runtime Runtime) prepareHomeMounts(image string, dirs []string, homeMount corev1.VolumeMount) corev1.Container {
	command := make([]string, 0, len(dirs)+3)
	command = append(command, "mkdir", "-p", "--")
	command = append(command, dirs...)

	return corev1.Container{
		Name:    PrepareHomeMountsContainerName,
		Image:   image,
		Command: command,
		VolumeMounts: []corev1.VolumeMount{
			homeMount,
		},
		SecurityContext: ContainerSecurityContext(runtime.os),
	}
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
	// Services reach rc-kube serve as one argument. ServiceEnvironment holds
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
	// DataPlane, when non-nil, enables the E2B envd-compatible Data Plane
	// listener on the runtime container.
	DataPlane *WorkspaceDataPlanePodConfig
	// Docker, when non-nil, adds a Docker-in-Docker Native Sidecar and exports
	// DOCKER_HOST to the runtime container and lifecycle initializers.
	Docker *WorkspaceDockerPodConfig
	// ActivationFile is the runtime activation file that rc-kube serve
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
}

// WorkspaceDataPlanePodConfig configures the in-Pod mTLS Data Plane listeners
// (OpenSandbox execd on 44772, E2B envd on 49983, and optional SSH on 2222).
type WorkspaceDataPlanePodConfig struct {
	ExecdPort            int32
	Port                 int32
	SSHPort              int32
	DisableExecd         bool
	DisableEnvd          bool
	EnableSSH            bool
	SPIFFESocketDir      string `json:",omitempty"` //nolint:tagliatelle // marshaled in Pod plan fingerprints using Go field names
	SPIFFESocketFile     string `json:",omitempty"` //nolint:tagliatelle // marshaled in Pod plan fingerprints using Go field names
	GatewaySPIFFEID      string `json:",omitempty"` //nolint:tagliatelle // marshaled in Pod plan fingerprints using Go field names
	PodCertificateSigner string `json:",omitempty"` //nolint:tagliatelle // marshaled in Pod plan fingerprints using Go field names
	// SPIFFEMode is the Data Plane Feature mode the resolver decided
	// (status.runtime.features). It selects the SPIFFE CSI volume or the
	// PodCertificate projection on Linux.
	//
	// NOTICE: it is left out of the Workspace Plan fingerprint because the
	// Resolved Runtime fingerprint already covers the decided Features, and
	// adding it would replace every running Data Plane Pod.
	SPIFFEMode runtimedef.SPIFFEMode `json:"-"`
	Insecure   bool
}

// DevicesVolumeName is the Pod volume name for hot-synced attached Device
// manifests and scoped bearer tokens.
const DevicesVolumeName = "rc-devices"

const (
	spiffeVolumeName                   = "spiffe-workload-api"
	podCertificateKeyType              = "ECDSAP256"
	podCertificateMaxExpirationSeconds = int32(86400)
	spiffeTrustDomainLabelKey          = "spiffe.io/trust-domain"
	execdPortName                      = "execd"
	execdPort                          = int32(44772)
	dataPlanePortName                  = "envd"
	dataPlanePort                      = int32(49983)
	sshPortName                        = "ssh"
	sshPort                            = int32(2222)
	devicesSecretMode                  = int32(0o440)
)

// LXCFSVolumePrefix starts the name of every LXCFS volume in a Workspace Pod.
const LXCFSVolumePrefix = "lxcfs-"

// lxcfsFiles are the files LXCFS virtualizes, as container paths. Each one is
// served at the same path under the LXCFS directory on the host.
var lxcfsFiles = []string{
	"/proc/cpuinfo",
	"/proc/meminfo",
	"/proc/stat",
	"/proc/uptime",
	"/proc/loadavg",
	"/proc/diskstats",
	"/proc/swaps",
	"/sys/devices/system/cpu/online",
}

// lxcfsVolumes returns read-only bind mounts of the LXCFS files in dir. The
// hostPath type is File, so a node without LXCFS fails the mount instead of
// mounting an empty path.
func lxcfsVolumes(dir string) ([]corev1.Volume, []corev1.VolumeMount) {
	if dir == "" {
		return nil, nil
	}

	kind := corev1.HostPathFile
	volumes := make([]corev1.Volume, 0, len(lxcfsFiles))

	mounts := make([]corev1.VolumeMount, 0, len(lxcfsFiles))
	for _, file := range lxcfsFiles {
		name := LXCFSVolumePrefix + strings.ReplaceAll(strings.TrimPrefix(file, "/"), "/", "-")
		volumes = append(volumes, corev1.Volume{
			Name: name,
			HostPath: &corev1.HostPathVolumeSource{
				Path: path.Join(dir, file),
				Type: &kind,
			},
		})
		mounts = append(mounts, corev1.VolumeMount{
			Name:      name,
			MountPath: file,
			ReadOnly:  true,
		})
	}

	return volumes, mounts
}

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
	err := validateWorkspacePodIntent(runtime.os, intent)
	if err != nil {
		return nil, err
	}

	if runtime.os == Darwin {
		return runtime.darwinWorkspacePod(intent)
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

	mounts := make([]corev1.VolumeMount, 0, len(intent.AdditionalMounts)+len(additionalBlockMounts)+5)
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
	mounts = append(mounts, lxcfsMounts...)
	if !runtime.IsHyperVVM() {
		mounts = append(mounts, corev1.VolumeMount{Name: runtimeVolumeName, MountPath: runtime.MountPath(runtime.layout.run)})
	}

	mounts = append(mounts, rcKubeMounts...)

	dockerAttachment, err := buildDockerSidecarAttachment(
		runtime.os,
		intent,
		runtime.MountPath(runtime.layout.home),
		dockerSharedMounts,
		rcKubeMounts,
	)
	if err != nil {
		return nil, err
	}

	runtimeResources := dockerAttachment.runtimeResources
	dockerEnv := dockerAttachment.env
	initContainers = append(initContainers, dockerAttachment.initContainers...)
	volumes = append(volumes, dockerAttachment.volumes...)
	mounts = append(mounts, dockerAttachment.mounts...)

	// A Linux runtime without a Service Account token hides the API server
	// variables from every process that rc-kube starts. With a token, the
	// variables stay, so in-cluster clients keep working.
	var runtimeFlags []string
	if runtime.os == corev1.Linux && !intent.AutomountToken {
		runtimeFlags = []string{"--" + processwire.HideKubernetesEnvironmentFlag}
	}

	lifecycleCommandLine := func(encoded string) []string {
		command := []string{runtime.layout.executable, lifecycleCommand}
		command = append(command, runtimeFlags...)

		return append(command, actionsArgument, encoded)
	}

	for _, initializer := range intent.Initializers {
		if initializer.Image == "" {
			return nil, errors.New("workspace initializer " + initializer.Name + " has no runtime image")
		}

		encoded, err := lifecycle.Encode([]lifecycle.Action{initializer.Action})
		if err != nil {
			return nil, fmt.Errorf("encode Workspace initializer %s: %w", initializer.Name, err)
		}

		initContainers = append(initContainers, corev1.Container{
			Name: initializer.Name, Image: initializer.Image,
			Command:      lifecycleCommandLine(encoded),
			Env:          slices.Clone(dockerEnv),
			VolumeMounts: slices.Clone(mounts), SecurityContext: ContainerSecurityContext(runtime.os),
		})
	}

	var containerLifecycle *corev1.Lifecycle

	if len(intent.BeforeStop) > 0 {
		encoded, err := lifecycle.Encode(intent.BeforeStop)
		if err != nil {
			return nil, fmt.Errorf("encode Workspace beforeStop actions: %w", err)
		}

		containerLifecycle = &corev1.Lifecycle{PreStop: &corev1.LifecycleHandler{Exec: &corev1.ExecAction{
			Command: lifecycleCommandLine(encoded),
		}}}
	}

	serveArgs := []string{socketArgument, runtime.layout.endpoint, stateDirectoryArgument, runtime.join(runtime.layout.home, ".rc", "processes")}
	if runtime.os == corev1.Linux {
		serveArgs = append(serveArgs, healthListenArgument, fmt.Sprintf(":%d", HealthPort))
	}

	serveArgs = append(serveArgs, runtimeFlags...)
	if intent.TranscriptScope != "" {
		serveArgs = append(serveArgs, "--transcript-scope", intent.TranscriptScope)
	}

	if intent.ActivationFile != "" {
		serveArgs = append(serveArgs, "--"+processwire.ActivationFileFlag, intent.ActivationFile)
	}

	if len(intent.Services) > 0 {
		encoded, err := processwire.EncodeServices(intent.Services)
		if err != nil {
			return nil, fmt.Errorf("encode Workspace services: %w", err)
		}

		serveArgs = append(serveArgs, servicesArgument, encoded)
	}

	dpPorts, dpArgs, dpVolumes, dpMounts, err := runtime.dataPlanePodWiring(intent.DataPlane)
	if err != nil {
		return nil, err
	}

	serveArgs = append(serveArgs, dpArgs...)
	volumes = append(volumes, dpVolumes...)
	mounts = append(mounts, dpMounts...)

	devVolumes, devMounts := runtime.devicesPodWiring(intent.DevicesSecretName)
	volumes = append(volumes, devVolumes...)
	mounts = append(mounts, devMounts...)

	runtimeEnv := append(slices.Clone(intent.ServiceEnvironment), intent.AdditionalEnv...)
	runtimeEnv = append(runtimeEnv, dockerEnv...)

	container := corev1.Container{
		Name:            runtimeContainerName,
		Image:           intent.Image,
		ImagePullPolicy: intent.ImagePullPolicy,
		Command:         []string{runtime.layout.executable, serveCommand},
		Args:            serveArgs,
		Ports:           dpPorts,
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

			container.Args = append(container.Command, container.Args...)
			container.Args = append(container.Args, "--initialize-actions", encoded)
		} else {
			container.Args = append(container.Command, container.Args...)
		}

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

func (runtime Runtime) linuxBlockMountWiring(
	intent WorkspacePodIntent,
	homeMount corev1.VolumeMount,
	rcKubeMount corev1.VolumeMount,
) (corev1.VolumeMount, []corev1.Container, []corev1.Volume, []corev1.VolumeMount) {
	blockSidecarResources := blockmount.SidecarResourcesForPod(intent.Resources, intent.PodLevelResources)
	podRes := podresize.ResizableOnlyResources(intent.Resources)
	hasPodLevelResources := intent.PodLevelResources && (len(podRes.Requests) > 0 || len(podRes.Limits) > 0)

	var (
		initContainers []corev1.Container
		volumes        []corev1.Volume
		homeBlock      *blockmount.BlockMount
	)

	consumerMounts := make([]corev1.VolumeMount, 0, len(intent.AdditionalBlockMounts))

	if intent.HomeBlockVolume {
		bm := blockmount.BlockMount{
			Name:          homeVolumeName,
			PVCVolumeName: homeVolumeName,
			MountPath:     runtime.MountPath(runtime.layout.home),
			RCKubeImage:   intent.RCKubeImage,
			UID:           AgentUserID,
			GID:           AgentUserID,
			Resources:     ptr.To(blockSidecarResources),
		}
		homeBlock = &bm
		mountHomeSidecar, homeMountVolume := NewMountBlockContainer(bm)
		initContainers = append(initContainers, mountHomeSidecar)
		volumes = append(volumes, homeMountVolume)
		homeMount = bm.ConsumerMount(false)
	}

	if intent.SeedHome {
		initContainers = append(initContainers, runtime.seedHome(intent.Image, rcKubeMount, homeBlock))
	}

	for _, additional := range intent.AdditionalBlockMounts {
		bm := additional
		if bm.RCKubeImage == "" {
			bm.RCKubeImage = intent.RCKubeImage
		}

		if bm.Resources == nil {
			bm.Resources = ptr.To(blockSidecarResources)
		} else if hasPodLevelResources {
			stripped := podresize.NonResizableResources(*bm.Resources)
			bm.Resources = &stripped
		}

		mountSidecar, bridgeVol := NewMountBlockContainer(bm)
		initContainers = append(initContainers, mountSidecar)
		volumes = append(volumes, bridgeVol)
		consumerMounts = append(consumerMounts, bm.ConsumerMount(bm.ReadOnly))
	}

	return homeMount, initContainers, volumes, consumerMounts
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

func (runtime Runtime) dataPlanePodWiring(cfg *WorkspaceDataPlanePodConfig) (
	[]corev1.ContainerPort, []string, []corev1.Volume, []corev1.VolumeMount, error,
) {
	if cfg == nil {
		return nil, nil, nil, nil, nil
	}

	var (
		ports   []corev1.ContainerPort
		args    []string
		volumes []corev1.Volume
		mounts  []corev1.VolumeMount
	)

	if !cfg.DisableExecd {
		ep := cfg.ExecdPort
		if ep == 0 {
			ep = execdPort
		}

		ports = append(ports, corev1.ContainerPort{
			Name:          execdPortName,
			ContainerPort: ep,
			Protocol:      corev1.ProtocolTCP,
		})
		args = append(args, "--execd-listen", fmt.Sprintf(":%d", ep))
	}

	if !cfg.DisableEnvd {
		port := cfg.Port
		if port == 0 {
			port = dataPlanePort
		}

		ports = append(ports, corev1.ContainerPort{
			Name:          dataPlanePortName,
			ContainerPort: port,
			Protocol:      corev1.ProtocolTCP,
		})
		args = append(args, "--data-plane-listen", fmt.Sprintf(":%d", port))
	}

	if cfg.EnableSSH {
		sp := cfg.SSHPort
		if sp == 0 {
			sp = sshPort
		}

		ports = append(ports, corev1.ContainerPort{
			Name:          sshPortName,
			ContainerPort: sp,
			Protocol:      corev1.ProtocolTCP,
		})
		args = append(args, "--ssh-listen", fmt.Sprintf(":%d", sp))
	}

	if cfg.Insecure {
		args = append(args, "--data-plane-insecure")
	} else if cfg.GatewaySPIFFEID != "" && runtime.os == corev1.Linux {
		vol, mount, spiffeArgs, err := dataPlaneSPIFFEWiring(cfg)
		if err != nil {
			return nil, nil, nil, nil, err
		}

		volumes = append(volumes, vol)
		mounts = append(mounts, mount)
		args = append(args, spiffeArgs...)
	}

	return ports, args, volumes, mounts, nil
}

// dataPlaneSPIFFEWiring renders the Data Plane identity in the mode the
// resolver decided: the SPIFFE CSI Workload API socket, or a PodCertificate
// projection with its trust bundle. Manager configuration supplies only the
// settings of that mode (socket directory, signer name), never the mode.
func dataPlaneSPIFFEWiring(cfg *WorkspaceDataPlanePodConfig) (
	corev1.Volume, corev1.VolumeMount, []string, error,
) {
	socketDir := cfg.SPIFFESocketDir
	if socketDir == "" {
		socketDir = providerspiffe.DefaultSocketDir
	}

	mount := corev1.VolumeMount{
		Name:      spiffeVolumeName,
		MountPath: socketDir,
		ReadOnly:  true,
	}

	switch cfg.SPIFFEMode {
	case runtimedef.SPIFFEModePodCertificate:
		vol, args, err := podCertificateSPIFFEWiring(cfg, socketDir)

		return vol, mount, args, err
	case runtimedef.SPIFFEModeCSI:
		vol, args := csiSPIFFEWiring(cfg, socketDir)

		return vol, mount, args, nil
	default:
		return corev1.Volume{}, corev1.VolumeMount{}, nil, fmt.Errorf("render data plane identity: unsupported SPIFFE mode %q", cfg.SPIFFEMode)
	}
}

func podCertificateSPIFFEWiring(cfg *WorkspaceDataPlanePodConfig, socketDir string) (corev1.Volume, []string, error) {
	signer := strings.TrimSpace(cfg.PodCertificateSigner)
	if signer == "" {
		return corev1.Volume{}, nil, errors.New("render data plane identity: SPIFFE mode PodCertificate needs a PodCertificate signer (set --data-plane-pod-certificate-signer)")
	}

	gwID, err := spiffeid.FromString(strings.TrimSpace(cfg.GatewaySPIFFEID))
	if err != nil {
		return corev1.Volume{}, nil, fmt.Errorf("parse data plane gateway SPIFFE ID: %w", err)
	}

	trustDomain := gwID.TrustDomain().Name()
	vol := corev1.Volume{
		Name: spiffeVolumeName,
		Projected: &corev1.ProjectedVolumeSource{
			Sources: []corev1.VolumeProjection{
				{
					PodCertificate: &corev1.PodCertificateProjection{
						SignerName:           signer,
						KeyType:              podCertificateKeyType,
						CredentialBundlePath: providerspiffe.CredentialBundleFile,
						MaxExpirationSeconds: ptr.To(podCertificateMaxExpirationSeconds),
					},
				},
				{
					ClusterTrustBundle: &corev1.ClusterTrustBundleProjection{
						SignerName: ptr.To(signer),
						LabelSelector: &metav1.LabelSelector{
							MatchLabels: map[string]string{
								spiffeTrustDomainLabelKey: trustDomain,
							},
						},
						Path: trustDomain + providerspiffe.TrustBundleFileSuffix,
					},
				},
			},
		},
	}
	args := []string{
		"--spiffe-credential-dir", socketDir,
		"--gateway-spiffe-id", cfg.GatewaySPIFFEID,
	}

	return vol, args, nil
}

func csiSPIFFEWiring(cfg *WorkspaceDataPlanePodConfig, socketDir string) (corev1.Volume, []string) {
	socketFile := cfg.SPIFFESocketFile
	if socketFile == "" {
		socketFile = providerspiffe.DefaultSocketFile
	}

	vol := corev1.Volume{
		Name: spiffeVolumeName,
		CSI: &corev1.CSIVolumeSource{
			Driver:   providerspiffe.CSIDriverName,
			ReadOnly: ptr.To(true),
		},
	}
	args := []string{
		"--spiffe-socket", providerspiffe.SocketAddr(socketDir, socketFile),
		"--gateway-spiffe-id", cfg.GatewaySPIFFEID,
	}

	return vol, args
}

func (runtime Runtime) devicesPodWiring(secretName string) ([]corev1.Volume, []corev1.VolumeMount) {
	if secretName == "" {
		return nil, nil
	}

	volume := corev1.Volume{
		Name: DevicesVolumeName,
		Projected: &corev1.ProjectedVolumeSource{
			DefaultMode: ptr.To(devicesSecretMode),
			Sources: []corev1.VolumeProjection{
				{
					Secret: &corev1.SecretProjection{
						Name:     secretName,
						Optional: ptr.To(true),
					},
				},
			},
		},
	}
	mount := corev1.VolumeMount{
		Name:      DevicesVolumeName,
		MountPath: runtime.DevicesMountPath(),
		ReadOnly:  true,
	}

	return []corev1.Volume{volume}, []corev1.VolumeMount{mount}
}

func (runtime Runtime) darwinWorkspacePod(intent WorkspacePodIntent) (*corev1.Pod, error) {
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
	quotedExec := shellescape.Quote(runtime.layout.executable)
	quotedEndpoint := shellescape.Quote(runtime.layout.endpoint)
	quotedStateDir := shellescape.Quote(stateDirectory)

	startup := "set -eu\nmkdir -p " + shellescape.Quote(runtime.layout.run) + " " + quotedStateDir + "\n"
	if len(actions) > 0 {
		startup += fmt.Sprintf("%s %s %s %s\n", quotedExec, lifecycleCommand, actionsArgument, shellescape.Quote(encoded))
	}

	startup += fmt.Sprintf(
		"if ! %[1]s health %[2]s %[3]s >/dev/null 2>&1; then\n  nohup %[1]s %[4]s %[2]s %[3]s %[5]s %[6]s >%[7]s 2>&1 </dev/null &\nfi\nattempt=0\nuntil %[1]s health %[2]s %[3]s >/dev/null 2>&1; do\n  attempt=$((attempt + 1))\n  [ \"$attempt\" -lt 8 ] || exit 1\n  sleep 1\ndone\n",
		quotedExec,
		socketArgument,
		quotedEndpoint,
		serveCommand,
		stateDirectoryArgument,
		quotedStateDir,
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
			Command: []string{runtime.layout.executable, lifecycleCommand, actionsArgument, beforeStop},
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

// EditorPodIntent describes the mutable WorkspaceEnvironment editor runtime.
type EditorPodIntent struct {
	TranscriptScope string
	Metadata        metav1.ObjectMeta
	Image           string
	HomeClaim       string
	ServiceAccount  string
	// RCKubeImage has the same role as in WorkspacePodIntent.
	RCKubeImage string
	// PrefixPath, for a Prefix environment, is where HomeClaim is mounted
	// instead of the home, as its build and Workspaces mount it. The home
	// is then scratch space, and processes find the prefix in
	// PrefixVariable.
	PrefixPath string
	// Env holds additional environment variables set on the editor runtime
	// container.
	Env []corev1.EnvVar
	// Resources and ResizePolicy configure compute resources for the editor
	// container.
	Resources    corev1.ResourceRequirements
	ResizePolicy []corev1.ContainerResizePolicy
	// BlockVolume attaches HomeClaim as a raw block device (virtio-blk under
	// Kata) and mounts ext4 inside the Pod via a mount-home Native Sidecar.
	// Linux only.
	BlockVolume bool
}

// EnvironmentEditorPod compiles a final editor Pod for the target OS.
func (runtime Runtime) EnvironmentEditorPod(intent EditorPodIntent) (*corev1.Pod, error) {
	automount := false
	volumes := []corev1.Volume{
		{Name: homeVolumeName, PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: intent.HomeClaim}},
		{Name: runtimeVolumeName, EmptyDir: runtimeEmptyDir(runtime.os)},
	}
	mounts := []corev1.VolumeMount{{Name: homeVolumeName, MountPath: runtime.MountPath(runtime.layout.home)}, {Name: runtimeVolumeName, MountPath: runtime.MountPath(runtime.layout.run)}}

	var env []corev1.EnvVar

	if intent.PrefixPath != "" {
		prefixPath := runtime.MountPath(intent.PrefixPath)

		volumes = append(volumes, corev1.Volume{Name: editorHomeVolumeName, EmptyDir: &corev1.EmptyDirVolumeSource{}})
		mounts = []corev1.VolumeMount{
			{Name: homeVolumeName, MountPath: prefixPath},
			{Name: editorHomeVolumeName, MountPath: runtime.MountPath(runtime.layout.home)},
			{Name: runtimeVolumeName, MountPath: runtime.MountPath(runtime.layout.run)},
		}
		env = append(env, corev1.EnvVar{Name: processwire.PrefixVariable, Value: prefixPath})
	}

	env = append(env, intent.Env...)

	container := corev1.Container{
		Name:            runtimeContainerName,
		Image:           intent.Image,
		Env:             env,
		Resources:       intent.Resources,
		ResizePolicy:    DefaultResizePolicy(intent.ResizePolicy),
		Command:         []string{runtime.layout.executable, serveCommand},
		Args:            []string{socketArgument, runtime.layout.endpoint, stateDirectoryArgument, runtime.join(runtime.layout.home, ".rc", "processes")},
		StartupProbe:    runtime.startupProbe(),
		ReadinessProbe:  runtime.readinessProbe(),
		VolumeMounts:    mounts,
		SecurityContext: ContainerSecurityContext(runtime.os),
	}
	if intent.TranscriptScope != "" {
		container.Args = append(container.Args, "--transcript-scope", intent.TranscriptScope)
	}

	var initContainers []corev1.Container

	if runtime.os == corev1.Windows {
		// TODO: snapshot the files of Windows edit sessions once Windows
		// editors run an injected rc-kube. Until then they run the rc-kube
		// of their image without --edit-session, so an image built before
		// the flag existed still starts.
		container.Args = append(container.Command, container.Args...)
		container.Command = nil
	} else {
		// The injected rc-kube has the flag, so Linux editors always take a
		// baseline of the session and expose the HTTP /healthz probe listener.
		container.Args = append(container.Args, "--"+processwire.EditSessionFlag, healthListenArgument, fmt.Sprintf(":%d", HealthPort))
		runAsRoot, runAsRootGroup := int64(0), int64(0)
		runAsNonRoot, disallowPrivilegeEscalation, allowPrivilegeEscalation := false, false, true
		container.SecurityContext = &corev1.SecurityContext{AllowPrivilegeEscalation: &allowPrivilegeEscalation}

		volume, mount, err := rcKubeInjection(intent.RCKubeImage)
		if err != nil {
			return nil, err
		}

		volumes = append(volumes, volume)
		container.VolumeMounts = append(container.VolumeMounts, mount)

		if intent.BlockVolume && runtime.os == corev1.Linux {
			mountPath := runtime.MountPath(runtime.layout.home)
			if intent.PrefixPath != "" {
				mountPath = runtime.MountPath(intent.PrefixPath)
			}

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
			container.VolumeMounts[0] = bm.ConsumerMount(false)
		}

		initContainers = append(initContainers, corev1.Container{
			Name: sudoersContainerName, Image: intent.Image, Command: []string{"/bin/sh", "-ec"},
			Args: []string{fmt.Sprintf(
				"chgrp 0 %[1]s && chmod 0755 %[1]s && printf '%%s\\n' %[2]s > %[3]s && chgrp 0 %[3]s && chmod 0440 %[3]s",
				shellescape.Quote(sudoersMountPath),
				shellescape.Quote(sudoersRule),
				shellescape.Quote(sudoersFilePath),
			)},
			SecurityContext: &corev1.SecurityContext{
				RunAsNonRoot: &runAsNonRoot, RunAsUser: &runAsRoot, RunAsGroup: &runAsRootGroup,
				AllowPrivilegeEscalation: &disallowPrivilegeEscalation,
				Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{allCapabilities}},
			},
			VolumeMounts: []corev1.VolumeMount{{Name: sudoersVolumeName, MountPath: sudoersMountPath}},
		})
		container.VolumeMounts = append(container.VolumeMounts, corev1.VolumeMount{Name: sudoersVolumeName, MountPath: sudoersMountPath, ReadOnly: true})
		volumes = append(volumes, corev1.Volume{Name: sudoersVolumeName, EmptyDir: &corev1.EmptyDirVolumeSource{}})
	}

	return &corev1.Pod{
		ObjectMeta: *intent.Metadata.DeepCopy(),
		Spec: runtime.podSpec(intent.ServiceAccount, &automount, corev1.RestartPolicyAlways,
			initContainers, []corev1.Container{container}, volumes),
	}, nil
}

// TranscriptPodIntent describes a one-shot retained transcript reader.
type TranscriptPodIntent struct {
	Metadata                    metav1.ObjectMeta
	Image, HomeClaim, ProcessID string
}

// TranscriptReaderPod compiles a placement-correct, read-only helper Pod.
func (runtime Runtime) TranscriptReaderPod(intent TranscriptPodIntent) (*corev1.Pod, error) {
	if intent.ProcessID == "" {
		return nil, errors.New("transcript process ID is required")
	}

	automount := false
	container := corev1.Container{
		Name: "reader", Image: intent.Image,
		Command:         []string{runtime.imageExecutable(), transcriptCommand, intent.ProcessID},
		VolumeMounts:    []corev1.VolumeMount{{Name: homeVolumeName, MountPath: runtime.MountPath(runtime.layout.home), ReadOnly: true}},
		SecurityContext: ContainerSecurityContext(runtime.os),
	}
	// NOTICE: Keep PersistentVolumeClaim.ReadOnly false and enforce read-only
	// access on the container VolumeMount instead. Setting ReadOnly on the PVC
	// source mounts the underlying block device's XFS superblock read-only,
	// which can poison a concurrent or fast-wake RW NodePublishVolume on the
	// same node if CSI NodeUnpublishVolume overlaps with it.
	volumes := []corev1.Volume{{Name: homeVolumeName, PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: intent.HomeClaim, ReadOnly: false}}}

	return &corev1.Pod{
		ObjectMeta: *intent.Metadata.DeepCopy(),
		Spec:       runtime.podSpec("", &automount, corev1.RestartPolicyNever, nil, []corev1.Container{container}, volumes),
	}, nil
}

// imageExecutable is the rc-kube of the Pod image. The transcript reader runs
// it because rcctl, which creates the reader, does not know the rc-kube image
// of the controller.
func (runtime Runtime) imageExecutable() string {
	if runtime.os == corev1.Linux {
		return imageExecutable
	}

	return runtime.layout.executable
}

// runtimeEmptyDir backs rc-runtime with guest tmpfs on Linux so sockets and
// exec probes avoid virtiofs overhead under Kata microVMs.
func runtimeEmptyDir(osName corev1.OSName) *corev1.EmptyDirVolumeSource {
	if osName == corev1.Linux {
		return &corev1.EmptyDirVolumeSource{
			Medium:    corev1.StorageMediumMemory,
			SizeLimit: ptr.To(resource.MustParse(runtimeVolumeSizeLimit)),
		}
	}

	return &corev1.EmptyDirVolumeSource{}
}

// NOTICE: On Linux, StartupProbe and ReadinessProbe use HTTPGet on /healthz
// instead of Exec (`rc-kube health`). Kubelet Exec probes traverse
// CRI -> containerd-shim -> kata-agent and fork/exec the ~30MB Go rc-kube
// binary on every 1s tick inside Kata microVMs, adding CPU jitter and
// multi-hundred-millisecond readiness latency. HTTPGet hits an in-process
// handler with zero process spawning and only returns 200 OK once the Unix
// supervisor socket is bound. Host is left empty so Kubelet dials the Pod IP.
// Non-Linux Pods (Windows) retain Exec probes because they run the image's own
// rc-kube binary rather than the controller-injected binary.
func (runtime Runtime) startupProbe() *corev1.Probe {
	if runtime.os == corev1.Linux {
		return &corev1.Probe{
			HTTPGet: &corev1.HTTPGetAction{
				Path:   HealthPath,
				Port:   intstr.FromInt32(HealthPort),
				Scheme: corev1.URISchemeHTTP,
			},
			PeriodSeconds:    1,
			TimeoutSeconds:   1,
			FailureThreshold: 60,
		}
	}

	return &corev1.Probe{
		Exec: &corev1.ExecAction{
			Command: []string{runtime.layout.executable, "health", socketArgument, runtime.layout.endpoint},
		},
		PeriodSeconds:    1,
		TimeoutSeconds:   2,
		FailureThreshold: 60,
	}
}

func (runtime Runtime) readinessProbe() *corev1.Probe {
	if runtime.os == corev1.Linux {
		return &corev1.Probe{
			HTTPGet: &corev1.HTTPGetAction{
				Path:   HealthPath,
				Port:   intstr.FromInt32(HealthPort),
				Scheme: corev1.URISchemeHTTP,
			},
			PeriodSeconds:  1,
			TimeoutSeconds: 1,
		}
	}

	return &corev1.Probe{
		Exec: &corev1.ExecAction{
			Command: []string{runtime.layout.executable, "health", socketArgument, runtime.layout.endpoint},
		},
		PeriodSeconds:  1,
		TimeoutSeconds: 3,
	}
}

func (runtime Runtime) podSpec(serviceAccount string, automount *bool, restart corev1.RestartPolicy, init []corev1.Container, containers []corev1.Container, volumes []corev1.Volume) corev1.PodSpec {
	spec := corev1.PodSpec{
		ServiceAccountName: serviceAccount, AutomountServiceAccountToken: automount,
		RestartPolicy: restart,
		NodeSelector:  mapsClone(runtime.placement.NodeSelector), Tolerations: slices.Clone(runtime.placement.Tolerations),
		Affinity: affinityClone(runtime.placement.Affinity), RuntimeClassName: cloneStringPointer(runtime.placement.RuntimeClassName),
		SecurityContext: PodSecurityContext(runtime.os), InitContainers: init, Containers: containers, Volumes: volumes,
	}
	if runtime.os != Darwin {
		spec.OS = &corev1.PodOS{Name: runtime.os}
	}

	return spec
}

// DefaultResizePolicy returns a copy of policy, or NotRequired for both cpu
// and memory when policy is empty so in-place vertical scaling does not
// restart the runtime container by default.
func DefaultResizePolicy(policy []corev1.ContainerResizePolicy) []corev1.ContainerResizePolicy {
	if len(policy) == 0 {
		return []corev1.ContainerResizePolicy{
			{
				ResourceName:  corev1.ResourceCPU,
				RestartPolicy: corev1.NotRequired,
			},
			{
				ResourceName:  corev1.ResourceMemory,
				RestartPolicy: corev1.NotRequired,
			},
		}
	}

	return slices.Clone(policy)
}

func mapsClone(input map[string]string) map[string]string {
	output := make(map[string]string, len(input))
	maps.Copy(output, input)

	return output
}

func affinityClone(input *corev1.Affinity) *corev1.Affinity {
	if input == nil {
		return nil
	}

	return input.DeepCopy()
}
