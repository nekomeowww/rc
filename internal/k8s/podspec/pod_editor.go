package podspec

import (
	"fmt"
	"slices"

	"al.essio.dev/pkg/shellescape"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/blockmount"
)

const (
	// editorHomeVolumeName is the scratch home of a Prefix environment's
	// editor Pod.
	editorHomeVolumeName = "scratch-home"
	sudoersContainerName = "configure-sudo"
	sudoersVolumeName    = "sudoers"
	sudoersMountPath     = "/etc/sudoers.d"
	sudoersFilePath      = sudoersMountPath + "/agent"
	sudoersRule          = "agent ALL=(ALL:ALL) NOPASSWD:ALL"
)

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
	manifestArgs, err := emptyManifestArgs()
	if err != nil {
		return nil, err
	}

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
		Command:         []string{runtime.layout.executable, podmanifest.RunSubcommand},
		Args:            slices.Concat(manifestArgs, []string{socketArgument, runtime.layout.endpoint, stateDirectoryArgument, runtime.join(runtime.layout.home, ".rc", "processes")}),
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
