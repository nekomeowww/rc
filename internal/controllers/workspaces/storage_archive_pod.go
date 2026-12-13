package workspaces

import (
	_ "embed"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

const (
	archiveJobActiveDeadlineSeconds        = int64(1800)
	archiveRestoreJobActiveDeadlineSeconds = int64(3600)

	archiveHomeBlockParentPath        = "/mnt/rc-home"
	archiveHomeBlockMountPath         = "/mnt/rc-home/home"
	archiveHomeBlockRestoreMarkerPath = "/mnt/rc-home/home/.rc-archive-restored"
)

//go:embed scripts/kopia_connect.sh
var kopiaConnectScript string

//go:embed scripts/kopia_push.sh
var kopiaPushScript string

//go:embed scripts/kopia_restore.sh
var kopiaRestoreScript string

func archivePushCommand() string {
	return "set -eu\n" + kopiaConnectScript + kopiaPushScript
}

func archiveRestoreCommand() string {
	return "set -eu\nif [ -f \"$ARCHIVE_RESTORE_MARKER\" ]; then\n  exit 0\nfi\n" + kopiaConnectScript + kopiaRestoreScript
}

func (t archiveTarget) kopiaEnv() []corev1.EnvVar {
	return t.kopiaEnvForPaths(archiveHomeMountPath, archiveRestoreMarkerPath)
}

func (t archiveTarget) kopiaEnvForPaths(homeDir, markerPath string) []corev1.EnvVar {
	host, tlsDisabled := t.normalizedEndpoint()

	env := []corev1.EnvVar{
		{
			Name:  "KOPIA_CONFIG_PATH",
			Value: "/tmp/kopia/repository.config",
		},
		{
			Name:  "KOPIA_CACHE_DIRECTORY",
			Value: "/tmp/kopia/cache",
		},
		{
			Name:  "KOPIA_LOG_DIR",
			Value: "/tmp/kopia/logs",
		},
		{
			Name:  "KOPIA_CHECK_FOR_UPDATES",
			Value: "false",
		},
		{
			Name:  "ARCHIVE_BUCKET",
			Value: t.bucket,
		},
		{
			Name:  "ARCHIVE_REGION",
			Value: t.region,
		},
		{
			Name:  "ARCHIVE_PREFIX",
			Value: t.prefix + "/",
		},
		{
			Name:  "ARCHIVE_HOME_DIR",
			Value: homeDir,
		},
		{
			Name:  "ARCHIVE_RESTORE_MARKER",
			Value: markerPath,
		},
	}
	if host != "" {
		env = append(env, corev1.EnvVar{
			Name:  "ARCHIVE_ENDPOINT",
			Value: host,
		})
	}

	if tlsDisabled {
		env = append(env, corev1.EnvVar{
			Name:  "ARCHIVE_DISABLE_TLS",
			Value: hotMountLabelValue,
		})
	}

	if t.snapshotID != "" {
		env = append(env, corev1.EnvVar{
			Name:  "ARCHIVE_SNAPSHOT_ID",
			Value: t.snapshotID,
		})
	}

	return env
}

func kopiaContainerResources() corev1.ResourceRequirements {
	return corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("100m"),
			corev1.ResourceMemory: resource.MustParse("256Mi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("2"),
			corev1.ResourceMemory: resource.MustParse("1Gi"),
		},
	}
}

func archivePodMeta(workspace *workspacesv1alpha1.Workspace, name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Name:      name,
		Namespace: workspace.Namespace,
		Labels: map[string]string{
			workspaceManagedByLabel: workspace.Name,
		},
		Annotations: map[string]string{
			karpenterDoNotDisruptKey: hotMountLabelValue,
		},
	}
}

// NOTICE: Keep PersistentVolumeClaim.ReadOnly false and enforce read-only
// access on the container VolumeMount instead. Setting ReadOnly on the PVC
// source mounts the underlying block device's XFS superblock read-only; on a
// fast wake, CSI NodePublishVolume(RW) for the runtime Pod can overlap with
// NodeUnpublishVolume(RO) for the terminating helper Pod, causing the kernel
// to reuse the RO superblock and leave the runtime Pod's home mount EROFS.
func archiveHomeVolume(homeClaimName string) corev1.Volume {
	return corev1.Volume{
		Name: archiveHomeVolumeName,
		PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
			ClaimName: homeClaimName,
			ReadOnly:  false,
		},
	}
}

func archiveHomeMount(readOnly bool) corev1.VolumeMount {
	return corev1.VolumeMount{
		Name:      archiveHomeVolumeName,
		MountPath: archiveHomeMountPath,
		ReadOnly:  readOnly,
	}
}

func effectiveArchivePlacement(workspace *workspacesv1alpha1.Workspace, dockerCfg DockerConfig) rcplatform.Placement {
	if workspaceDockerEnabled(workspace) {
		return mergeDockerPlacement(workspace, dockerCfg)
	}

	return rcplatform.Placement{
		NodeSelector: workspace.Spec.NodeSelector,
		Tolerations:  workspace.Spec.Tolerations,
		Affinity:     workspace.Spec.Affinity,
	}
}

func archiveTolerations(base []corev1.Toleration) []corev1.Toleration {
	unschedulable := corev1.Toleration{
		Key:      corev1.TaintNodeUnschedulable,
		Operator: corev1.TolerationOpExists,
		Effect:   corev1.TaintEffectNoSchedule,
	}

	out := make([]corev1.Toleration, 0, len(base)+1)
	hasUnschedulable := false

	for _, tol := range base {
		out = append(out, tol)
		if tol.Key == unschedulable.Key && (tol.Effect == "" || tol.Effect == unschedulable.Effect) {
			hasUnschedulable = true
		}
	}

	if !hasUnschedulable {
		out = append(out, unschedulable)
	}

	return out
}

func buildArchiveHoldPod(
	workspace *workspacesv1alpha1.Workspace,
	homeClaimName string,
	homeBlockVolume bool,
	cfg StorageArchiveConfig,
	placement rcplatform.Placement,
) *corev1.Pod {
	gracePeriod := int64(0)

	holdContainer := corev1.Container{
		Name:  "hold",
		Image: cfg.holdImage(),
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("1m"),
				corev1.ResourceMemory: resource.MustParse("4Mi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("10m"),
				corev1.ResourceMemory: resource.MustParse("16Mi"),
			},
		},
	}
	if homeBlockVolume {
		holdContainer.VolumeDevices = []corev1.VolumeDevice{
			{
				Name:       archiveHomeVolumeName,
				DevicePath: rcplatform.HomeBlockDevicePath,
			},
		}
	} else {
		holdContainer.VolumeMounts = []corev1.VolumeMount{archiveHomeMount(true)}
	}

	return &corev1.Pod{
		ObjectMeta: archivePodMeta(workspace, archiveHoldPodName(workspace)),
		Spec: corev1.PodSpec{
			RestartPolicy:                 corev1.RestartPolicyAlways,
			TerminationGracePeriodSeconds: &gracePeriod,
			AutomountServiceAccountToken:  boolPointer(false),
			NodeSelector:                  placement.NodeSelector,
			Tolerations:                   archiveTolerations(placement.Tolerations),
			Affinity:                      placement.Affinity,
			Containers:                    []corev1.Container{holdContainer},
			Volumes:                       []corev1.Volume{archiveHomeVolume(homeClaimName)},
		},
	}
}

func buildArchivePushJob(
	workspace *workspacesv1alpha1.Workspace,
	homeClaimName string,
	homeBlockVolume bool,
	rcKubeImage string,
	cfg StorageArchiveConfig,
	target archiveTarget,
	placement rcplatform.Placement,
) *batchv1.Job {
	backoffLimit := int32(2)
	activeDeadline := archiveJobActiveDeadlineSeconds
	pushTarget := target
	pushTarget.snapshotID = ""

	volumes := []corev1.Volume{archiveHomeVolume(homeClaimName)}

	var initContainers []corev1.Container

	homeMount := archiveHomeMount(true)
	env := pushTarget.kopiaEnv()

	if homeBlockVolume {
		mountSidecar, mountVol := rcplatform.BuildMountHomeSidecar(
			rcKubeImage,
			archiveHomeVolumeName,
			archiveHomeBlockParentPath,
			archiveHomeBlockMountPath,
			rcplatform.AgentUserID,
			rcplatform.AgentUserID,
			true,
		)
		initContainers = append(initContainers, mountSidecar)
		volumes = append(volumes, mountVol)
		homeMount = rcplatform.HomeBlockVolumeMount(archiveHomeBlockParentPath, true)
		env = pushTarget.kopiaEnvForPaths(archiveHomeBlockMountPath, archiveHomeBlockRestoreMarkerPath)
	}

	return &batchv1.Job{
		Name:      archiveJobName(workspace),
		Namespace: workspace.Namespace,
		Labels: map[string]string{
			workspaceManagedByLabel: workspace.Name,
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:          &backoffLimit,
			ActiveDeadlineSeconds: &activeDeadline,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: archivePodMeta(workspace, ""),
				Spec: corev1.PodSpec{
					RestartPolicy:                corev1.RestartPolicyOnFailure,
					AutomountServiceAccountToken: boolPointer(false),
					NodeSelector:                 placement.NodeSelector,
					Tolerations:                  archiveTolerations(placement.Tolerations),
					Affinity:                     placement.Affinity,
					InitContainers:               initContainers,
					Containers: []corev1.Container{
						{
							Name:      "kopia-archive",
							Image:     cfg.kopiaImage(),
							Command:   []string{"/bin/sh", "-c", archivePushCommand()},
							Env:       env,
							Resources: kopiaContainerResources(),
							EnvFrom: []corev1.EnvFromSource{
								{
									SecretRef: &corev1.SecretEnvSource{
										Name: archiveCredsSecretName(workspace),
									},
								},
							},
							VolumeMounts: []corev1.VolumeMount{homeMount},
						},
					},
					Volumes: volumes,
				},
			},
		},
	}
}

// buildArchiveRestoreJob builds a standalone non-Kata (runc) Job that restores
// the Workspace's S3 kopia snapshot into the home PVC before the runtime Pod
// starts. Running restore outside the Kata microVM avoids virtiofs small-file
// overhead for Filesystem PVCs and keeps STS archive credentials completely
// isolated from the Workspace runtime Pod.
func buildArchiveRestoreJob(
	workspace *workspacesv1alpha1.Workspace,
	homeClaimName string,
	homeBlockVolume bool,
	rcKubeImage string,
	cfg StorageArchiveConfig,
	target archiveTarget,
	placement rcplatform.Placement,
) *batchv1.Job {
	backoffLimit := int32(2)
	activeDeadline := archiveRestoreJobActiveDeadlineSeconds

	volumes := []corev1.Volume{archiveHomeVolume(homeClaimName)}

	var initContainers []corev1.Container

	homeMount := archiveHomeMount(false)
	env := target.kopiaEnv()

	var podSecurityContext *corev1.PodSecurityContext

	if homeBlockVolume {
		mountSidecar, mountVol := rcplatform.BuildMountHomeSidecar(
			rcKubeImage,
			archiveHomeVolumeName,
			archiveHomeBlockParentPath,
			archiveHomeBlockMountPath,
			rcplatform.AgentUserID,
			rcplatform.AgentUserID,
			false,
		)
		initContainers = append(initContainers, mountSidecar)
		volumes = append(volumes, mountVol)
		homeMount = rcplatform.HomeBlockVolumeMount(archiveHomeBlockParentPath, false)
		env = target.kopiaEnvForPaths(archiveHomeBlockMountPath, archiveHomeBlockRestoreMarkerPath)
	} else {
		fsGroup := rcplatform.AgentUserID
		podSecurityContext = &corev1.PodSecurityContext{
			FSGroup: &fsGroup,
		}
	}

	return &batchv1.Job{
		Name:      archiveRestoreJobName(workspace),
		Namespace: workspace.Namespace,
		Labels: map[string]string{
			workspaceManagedByLabel: workspace.Name,
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:          &backoffLimit,
			ActiveDeadlineSeconds: &activeDeadline,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: archivePodMeta(workspace, ""),
				Spec: corev1.PodSpec{
					RestartPolicy:                corev1.RestartPolicyOnFailure,
					AutomountServiceAccountToken: boolPointer(false),
					SecurityContext:              podSecurityContext,
					NodeSelector:                 placement.NodeSelector,
					Tolerations:                  placement.Tolerations,
					Affinity:                     placement.Affinity,
					InitContainers:               initContainers,
					Containers: []corev1.Container{
						{
							Name:      archiveRestoreInitName,
							Image:     cfg.kopiaImage(),
							Command:   []string{"/bin/sh", "-c", archiveRestoreCommand()},
							Env:       env,
							Resources: kopiaContainerResources(),
							SecurityContext: &corev1.SecurityContext{
								RunAsNonRoot:             ptr.To(true),
								RunAsUser:                ptr.To(rcplatform.AgentUserID),
								RunAsGroup:               ptr.To(rcplatform.AgentUserID),
								AllowPrivilegeEscalation: boolPointer(false),
								Capabilities: &corev1.Capabilities{
									Drop: []corev1.Capability{"ALL"},
								},
							},
							EnvFrom: []corev1.EnvFromSource{
								{
									SecretRef: &corev1.SecretEnvSource{
										Name: archiveCredsSecretName(workspace),
									},
								},
							},
							VolumeMounts: []corev1.VolumeMount{homeMount},
						},
					},
					Volumes: volumes,
				},
			},
		},
	}
}
