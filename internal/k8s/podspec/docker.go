package podspec

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/blockmount"
	"github.com/nekomeowww/rc/pkg/k8s/podresize"
	"github.com/nekomeowww/rc/pkg/k8s/resourceclaim"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	// DockerContainerName is the Kubernetes Native Sidecar running dockerd
	// inside a Linux Workspace Pod when spec.docker.enabled is true.
	DockerContainerName = podmanifest.DockerContainerName
	// DockerMountContainerName is the Kubernetes Native Sidecar that formats
	// (if blank), resizes, mounts, and holds a Block-mode Docker storage PVC
	// via guest-tmpfs mount propagation before the DinD sidecar starts.
	DockerMountContainerName = "mount-docker-data"
	// DockerSocketDir is the guest tmpfs directory shared between dockerd and
	// the Workspace runtime container.
	DockerSocketDir = "/run/rc/docker"
	// DockerSocketPath is the Unix domain socket dockerd listens on.
	DockerSocketPath = DockerSocketDir + "/docker.sock"
	// DockerUpstreamSocketPath is the internal Unix domain socket dockerd
	// listens on when lazy socket activation is enabled.
	DockerUpstreamSocketPath = DockerSocketDir + "/dockerd.sock"
	// DockerHostEnvValue is exported as DOCKER_HOST inside the Workspace.
	DockerHostEnvValue = "unix://" + DockerSocketPath

	// DockerDataVolumeName is the Pod volume name for /var/lib/docker storage.
	DockerDataVolumeName = "rc-docker-data"

	dockerSocketVolumeName = "rc-docker-sock"
	dockerDataVolumeName   = DockerDataVolumeName
	dockerDataMountPath    = "/var/lib/docker"
	dockerBlockMountName   = "docker-data"
	dockerBlockParentDir   = "/run/rc/docker-storage"
	dockerBlockDataRoot    = dockerBlockParentDir + "/data"
	dockerSocketSizeBytes  = 64 << 20
)

var (
	dockerMinCPU    = resource.MustParse("100m")
	dockerMaxCPU    = resource.MustParse("2")
	dockerMinMemory = resource.MustParse("256Mi")
	dockerMaxMemory = resource.MustParse("4Gi")
)

// WorkspaceDockerPodConfig configures the per-Workspace DinD Native Sidecar.
//
//nolint:tagliatelle // marshaled in Pod plan fingerprints using Go field names
type WorkspaceDockerPodConfig struct {
	Image            string
	RegistryMirror   string             `json:",omitempty"`
	DataClaimName    string             `json:",omitempty"`
	StorageClassName string             `json:",omitempty"`
	EphemeralStorage *resource.Quantity `json:",omitempty"`
	BlockVolume      bool               `json:",omitempty"`
	Lazy             bool               `json:",omitempty"`
	// Mode is the decided Docker Feature mode. Unprivileged leaves the
	// sidecar unprivileged; the other modes run it privileged.
	Mode runtimedef.DockerMode `json:",omitempty"`
	// GPU is the decided GPU mode of the devices the sidecar receives, or
	// GPUModeUnset when it receives none. It turns the gpu-cdi Module on.
	GPU runtimedef.GPUMode `json:",omitempty"`
}

// SplitDockerResources partitions a Workspace's total CPU and memory budget
// between the runtime container and the Docker sidecar so that their sum
// equals total exactly and QoS class (Guaranteed, Burstable, BestEffort) is
// preserved. Non-CPU/memory resources (such as GPUs) stay on the runtime
// container.
func SplitDockerResources(total corev1.ResourceRequirements) (corev1.ResourceRequirements, corev1.ResourceRequirements) {
	runtimeRes := corev1.ResourceRequirements{
		Requests: cloneResourceList(total.Requests),
		Limits:   cloneResourceList(total.Limits),
		Claims:   slices.Clone(total.Claims),
	}

	var dockerRes corev1.ResourceRequirements

	splitList := func(src corev1.ResourceList) (corev1.ResourceList, corev1.ResourceList) {
		if len(src) == 0 {
			return nil, nil
		}

		rt := cloneResourceList(src)
		dk := corev1.ResourceList{}

		if cpu, ok := src[corev1.ResourceCPU]; ok && !cpu.IsZero() {
			share := dockerResourceShare(cpu.MilliValue(), dockerMinCPU.MilliValue(), dockerMaxCPU.MilliValue())
			dk[corev1.ResourceCPU] = *resource.NewMilliQuantity(share, resource.DecimalSI)
			rt[corev1.ResourceCPU] = *resource.NewMilliQuantity(cpu.MilliValue()-share, resource.DecimalSI)
		}

		if mem, ok := src[corev1.ResourceMemory]; ok && !mem.IsZero() {
			share := dockerResourceShare(mem.Value(), dockerMinMemory.Value(), dockerMaxMemory.Value())
			dk[corev1.ResourceMemory] = *resource.NewQuantity(share, resource.BinarySI)
			rt[corev1.ResourceMemory] = *resource.NewQuantity(mem.Value()-share, resource.BinarySI)
		}

		if len(dk) == 0 {
			return rt, nil
		}

		return rt, dk
	}

	runtimeRes.Requests, dockerRes.Requests = splitList(total.Requests)
	runtimeRes.Limits, dockerRes.Limits = splitList(total.Limits)

	return runtimeRes, dockerRes
}

// dockerResourceShare returns a monotonically non-decreasing share in [0, total/2]
// with Lipschitz constant <= 1, guaranteeing that for any req <= lim:
//   - share(req) <= share(lim)
//   - (req - share(req)) <= (lim - share(lim))
//   - share(x) + (x - share(x)) == x
func dockerResourceShare(total, minShare, maxShare int64) int64 {
	if total <= 1 {
		return 0
	}

	half := total / 2
	share := max(total/4, minShare)
	share = min(share, maxShare, half)

	return share
}

func cloneResourceList(in corev1.ResourceList) corev1.ResourceList {
	if len(in) == 0 {
		return nil
	}

	out := make(corev1.ResourceList, len(in))
	for k, v := range in {
		out[k] = v.DeepCopy()
	}

	return out
}

func validateWorkspacePodIntent(osName corev1.OSName, intent WorkspacePodIntent) error {
	if osName == corev1.Linux {
		if intent.Docker == nil {
			return nil
		}

		switch intent.Docker.Mode {
		case runtimedef.DockerModeUnprivileged, runtimedef.DockerModePrivileged, runtimedef.DockerModeUnsafePrivileged:
		default:
			return fmt.Errorf("docker sidecar needs a decided Docker mode, got %q", intent.Docker.Mode)
		}

		if intent.Docker.Mode == runtimedef.DockerModeUnprivileged && intent.Docker.BlockVolume {
			return errors.New("unprivileged docker sidecar cannot use block-mode storage volumes")
		}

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

type dockerSidecarAttachment struct {
	runtimeResources corev1.ResourceRequirements
	initContainers   []corev1.Container
	volumes          []corev1.Volume
	mounts           []corev1.VolumeMount
	env              []corev1.EnvVar
}

func buildDockerSidecarAttachment(
	osName corev1.OSName,
	intent WorkspacePodIntent,
	homeDir string,
	sharedMounts []corev1.VolumeMount,
	rcKubeMounts []corev1.VolumeMount,
) (dockerSidecarAttachment, error) {
	usePodLevel := intent.PodLevelResources && osName == corev1.Linux
	if intent.Docker == nil {
		if usePodLevel {
			return dockerSidecarAttachment{
				runtimeResources: podresize.NonResizableResources(intent.Resources),
			}, nil
		}

		return dockerSidecarAttachment{
			runtimeResources: *intent.Resources.DeepCopy(),
		}, nil
	}

	var runtimeResources, dockerResources corev1.ResourceRequirements
	if usePodLevel {
		// Under KEP-2837 PodLevelResources, CPU and memory are enforced at
		// pod.Spec.Resources so rc-kube and dockerd share one elastic cgroup
		// pool; only non-resizable resources (such as GPUs) remain on rc-kube.
		runtimeResources = podresize.NonResizableResources(intent.Resources)
	} else {
		runtimeResources, dockerResources = SplitDockerResources(intent.Resources)
	}

	attachment, err := dockerSidecarWiring(
		intent,
		homeDir,
		dockerResources,
		usePodLevel,
		sharedMounts,
		rcKubeMounts,
	)
	if err != nil {
		return dockerSidecarAttachment{}, err
	}

	attachment.runtimeResources = runtimeResources

	return attachment, nil
}

func dockerSidecarWiring(
	intent WorkspacePodIntent,
	homeDir string,
	dockerResources corev1.ResourceRequirements,
	usePodLevel bool,
	sharedMounts []corev1.VolumeMount,
	rcKubeMounts []corev1.VolumeMount,
) (dockerSidecarAttachment, error) {
	cfg := intent.Docker
	socketSize := resource.NewQuantity(dockerSocketSizeBytes, resource.BinarySI)
	// NOTICE: Kata microVMs back standard emptyDir with virtiofs, which does
	// not pass Unix domain sockets between containers. Guest tmpfs (Memory)
	// makes /run/rc/docker/docker.sock work natively across containers.
	socketVolume := corev1.Volume{
		Name: dockerSocketVolumeName,
		EmptyDir: &corev1.EmptyDirVolumeSource{
			Medium:    corev1.StorageMediumMemory,
			SizeLimit: socketSize,
		},
	}

	var (
		dataVolume   corev1.Volume
		useBlockMode bool
	)

	switch {
	case cfg.DataClaimName != "":
		dataVolume = corev1.Volume{
			Name: dockerDataVolumeName,
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
				ClaimName: cfg.DataClaimName,
			},
		}
		useBlockMode = cfg.BlockVolume
	case cfg.StorageClassName != "" && cfg.EphemeralStorage != nil && !cfg.EphemeralStorage.IsZero():
		sc := cfg.StorageClassName
		pvcSpec := corev1.PersistentVolumeClaimSpec{
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			StorageClassName: &sc,
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: cfg.EphemeralStorage.DeepCopy(),
				},
			},
		}

		if cfg.BlockVolume {
			// NOTICE: Kata passes Filesystem PVCs over virtiofs, where overlay2
			// falls back to vfs. Block mode attaches the volume via virtio-blk
			// so the guest formats and mounts native ext4 for overlay2.
			pvcSpec.VolumeMode = ptr.To(corev1.PersistentVolumeBlock)
			useBlockMode = true
		}

		dataVolume = corev1.Volume{
			Name: dockerDataVolumeName,
			Ephemeral: &corev1.EphemeralVolumeSource{
				VolumeClaimTemplate: &corev1.PersistentVolumeClaimTemplate{
					Spec: pvcSpec,
				},
			},
		}
	default:
		// NOTICE: /var/lib/docker on virtiofs causes overlay2 to fail and fall
		// back to vfs under Kata. Without a block StorageClass, guest tmpfs
		// preserves native overlay2.
		var sizeLimit *resource.Quantity

		if cfg.EphemeralStorage != nil && !cfg.EphemeralStorage.IsZero() {
			q := cfg.EphemeralStorage.DeepCopy()
			sizeLimit = &q
		}

		dataVolume = corev1.Volume{
			Name: dockerDataVolumeName,
			EmptyDir: &corev1.EmptyDirVolumeSource{
				Medium:    corev1.StorageMediumMemory,
				SizeLimit: sizeLimit,
			},
		}
	}

	socketMount := corev1.VolumeMount{
		Name:      dockerSocketVolumeName,
		MountPath: DockerSocketDir,
	}

	sidecarMounts := make([]corev1.VolumeMount, 0, len(sharedMounts)+len(rcKubeMounts)+2)
	sidecarMounts = append(sidecarMounts, socketMount)

	volumes := []corev1.Volume{
		socketVolume,
		dataVolume,
	}
	initContainers := make([]corev1.Container, 0, 2)

	if useBlockMode {
		// NOTICE: Only mount-docker-data attaches the raw Block PVC via
		// VolumeDevices, formatting (if blank), resizing, and mounting ext4 at
		// /run/rc/docker-storage/data over a guest-tmpfs Bidirectional bridge.
		// Keeping the block device exclusively on one Native Sidecar avoids
		// Cloud Hypervisor flock / VirtioBlkPciMatcher races between a one-shot
		// formatter initContainer and the docker sidecar.
		mountSidecar, bridgeVol, dataMount := NewMountDockerDataContainer(intent.RCKubeImage,
			blockmount.SidecarResourcesForPod(intent.Resources, usePodLevel))
		initContainers = append(initContainers, mountSidecar)
		volumes = append(volumes, bridgeVol)
		sidecarMounts = append(sidecarMounts, dataMount)
	} else {
		sidecarMounts = append(sidecarMounts, corev1.VolumeMount{
			Name:      dockerDataVolumeName,
			MountPath: dockerDataMountPath,
		})
	}

	sidecarMounts = append(sidecarMounts, slices.Clone(sharedMounts)...)
	// NOTICE: the sidecar runs the rc-kube of the controller from the same
	// ImageVolume as the runtime container (decision R4: dockerd always runs
	// through rc-kube run, so every mode has a Module host and a report).
	sidecarMounts = append(sidecarMounts, slices.Clone(rcKubeMounts)...)

	entry := &podmanifest.Docker{
		Mode:   cfg.Mode,
		Lazy:   cfg.Lazy,
		Socket: DockerSocketPath,
		GPU:    cfg.GPU,
	}

	var (
		daemon       []string
		startupProbe *corev1.Probe
	)

	if cfg.Lazy {
		entry.DaemonSocket = DockerUpstreamSocketPath
		entry.Group = AgentUserID

		// WORKAROUND: Invoke `docker-init -- dockerd` directly instead of
		// `dockerd-entrypoint.sh`. Inside a Kata microVM, dockerd-entrypoint.sh
		// spends ~16s in shell dind/modprobe/iptables probes and also binds an
		// unauthenticated tcp://0.0.0.0:2375 listener when DOCKER_TLS_CERTDIR is
		// empty. Starting dockerd under docker-init (tini) preserves zombie
		// reaping while cutting first-activation boot from ~18.5s to ~2.1s.
		// Skipping the script also skips the cgroup v2 nesting step of its
		// dind script, so the docker Module of rc-kube runs that step itself
		// before it starts dockerd (see nestCgroup in
		// internal/rckube/dockerd/cgroup.go).
		// Remove when: dockerd-entrypoint.sh no longer adds seconds to the
		// first activation in a Kata guest.
		daemon = []string{
			"docker-init",
			"--",
			"dockerd",
			"--host=unix://" + DockerUpstreamSocketPath,
			fmt.Sprintf("--group=%d", AgentUserID),
		}

		// NOTICE: Intentionally omit StartupProbe in lazy mode. Per Kubernetes
		// KEP-753 (Native Sidecars), Kubelet blocks starting the main rc-kube
		// container until every native sidecar's StartupProbe succeeds. Because
		// the docker Module binds /run/rc/docker/docker.sock in milliseconds and
		// only starts dockerd on the first client connection (and rc-kube never
		// dials DOCKER_HOST at startup), omitting StartupProbe lets Kubelet
		// start rc-kube immediately in parallel without waiting for a 1s
		// Exec probe tick over CRI -> kata-agent.
		// Reference: https://github.com/kubernetes/enhancements/tree/release-1.33/keps/sig-node/753-sidecar-containers#startup
	} else {
		// NOTICE: dockerd-entrypoint.sh is the ENTRYPOINT of the docker:dind
		// images, which the sidecar ran before rc-kube run. Running it keeps
		// the cgroup v2 nesting setup of its dind script in eager mode; the
		// docker Module nests the cgroup before it, so the script then finds
		// nothing left to move or enable.
		// Reference: `docker image inspect docker:28-dind --format
		// '{{json .Config.Entrypoint}}'` prints ["dockerd-entrypoint.sh"]
		// (checked 2026-12-25).
		daemon = []string{
			"dockerd-entrypoint.sh",
			"--host=" + DockerHostEnvValue,
			fmt.Sprintf("--group=%d", AgentUserID),
		}

		startupProbe = &corev1.Probe{
			Exec: &corev1.ExecAction{
				Command: []string{
					"docker",
					"-H",
					DockerHostEnvValue,
					"info",
				},
			},
			PeriodSeconds:    2,
			TimeoutSeconds:   5,
			FailureThreshold: 60,
		}
	}

	if useBlockMode {
		entry.DataRoot = dockerBlockDataRoot
		entry.BlockVolume = true

		daemon = append(daemon, "--data-root="+dockerBlockDataRoot)
	}

	if cfg.RegistryMirror != "" {
		daemon = append(daemon, "--registry-mirror="+cfg.RegistryMirror)
	}

	encoded, err := podmanifest.Encode(&podmanifest.Manifest{
		APIVersion: podmanifest.APIVersion,
		Docker:     entry,
	})
	if err != nil {
		return dockerSidecarAttachment{}, fmt.Errorf("render the Docker sidecar Pod Manifest: %w", err)
	}

	// TODO: the manifest holds only the Docker entry and no fingerprint
	// until slice M5 renders one manifest for every container of the Pod.
	command := []string{RCKubeExecutable, podmanifest.RunSubcommand}
	args := slices.Concat([]string{
		"--" + podmanifest.ContainerFlag + "=" + DockerContainerName,
		"--" + podmanifest.ManifestFlag + "=" + encoded,
		"--",
	}, daemon)

	sidecarSecurityContext := &corev1.SecurityContext{
		RunAsNonRoot: ptr.To(false),
		RunAsUser:    ptr.To[int64](0),
		RunAsGroup:   ptr.To[int64](0),
	}
	if cfg.Mode != runtimedef.DockerModeUnprivileged {
		// NOTICE: VM-isolated runtimes (such as Kata) run dockerd privileged
		// inside the guest kernel; user-namespace runtimes (such as Sysbox)
		// set Unprivileged=true and omit privileged: true.
		sidecarSecurityContext.Privileged = ptr.To(true)
	}

	restartAlways := corev1.ContainerRestartPolicyAlways
	sidecar := corev1.Container{
		Name:          DockerContainerName,
		Image:         cfg.Image,
		RestartPolicy: &restartAlways,
		Command:       command,
		Env: []corev1.EnvVar{
			{
				Name:  "DOCKER_TLS_CERTDIR",
				Value: "",
			},
		},
		Args:            args,
		Resources:       dockerResources,
		ResizePolicy:    DefaultResizePolicy(intent.ResizePolicy),
		VolumeMounts:    sidecarMounts,
		StartupProbe:    startupProbe,
		SecurityContext: sidecarSecurityContext,
	}
	// NOTICE: Attach ContainerResourceClaims to the DinD sidecar as well as the
	// main runtime container so dockerd receives the same DRA-allocated GPU/CDI
	// devices and can expose them to containers launched inside the Workspace.
	resourceclaim.AttachToContainer(&sidecar, intent.ContainerResourceClaims)

	dockerEnv := []corev1.EnvVar{
		{
			Name:  "DOCKER_HOST",
			Value: DockerHostEnvValue,
		},
		{
			Name:  "DOCKER_CONFIG",
			Value: homeDir + "/.docker",
		},
	}

	initContainers = append(initContainers, sidecar)

	return dockerSidecarAttachment{
		initContainers: initContainers,
		volumes:        volumes,
		mounts: []corev1.VolumeMount{
			socketMount,
		},
		env: dockerEnv,
	}, nil
}

// DecodeDockerManifest returns the Docker entry of the Pod Manifest a
// rendered Docker sidecar runs with. It fails for a sidecar rendered without
// rc-kube run.
func DecodeDockerManifest(sidecar corev1.Container) (*podmanifest.Docker, error) {
	prefix := "--" + podmanifest.ManifestFlag + "="

	for _, arg := range sidecar.Args {
		if arg == "--" {
			break
		}

		encoded, ok := strings.CutPrefix(arg, prefix)
		if !ok {
			continue
		}

		manifest, err := podmanifest.Decode(encoded)
		if err != nil {
			return nil, err
		}

		if manifest.Docker == nil {
			return nil, errors.New("the Docker sidecar Pod Manifest has no docker entry")
		}

		return manifest.Docker, nil
	}

	return nil, fmt.Errorf("container %s has no %s argument", sidecar.Name, prefix)
}
