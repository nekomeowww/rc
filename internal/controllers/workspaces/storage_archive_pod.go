package workspaces

import (
	_ "embed"
	"fmt"
	"slices"
	"strconv"
	"strings"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/podvolume"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

const (
	archiveJobActiveDeadlineSeconds = int64(1800)

	archiveHomeBlockParentPath        = "/mnt/rc-home"
	archiveHomeBlockMountPath         = "/mnt/rc-home/home"
	archiveHomeBlockRestoreMarkerPath = "/mnt/rc-home/home/.rc-archive-restored"

	runtimeBlockHomeParentPath        = "/home"
	runtimeBlockHomeMountPath         = "/home/agent"
	runtimeBlockHomeRestoreMarkerPath = "/home/agent/.rc-archive-restored"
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

func kopiaContainerResources(cfg StorageArchiveConfig, override *workspacesv1alpha1.StorageArchiveSpec) corev1.ResourceRequirements {
	cpuReq := resource.MustParse(defaultArchiveKopiaCPURequest)
	if cfg.KopiaCPURequest != nil {
		cpuReq = *cfg.KopiaCPURequest
	}

	memReq := resource.MustParse(defaultArchiveKopiaMemoryRequest)
	if cfg.KopiaMemoryRequest != nil {
		memReq = *cfg.KopiaMemoryRequest
	}

	cpuLim := resource.MustParse(defaultArchiveKopiaCPULimit)
	if cfg.KopiaCPULimit != nil {
		cpuLim = *cfg.KopiaCPULimit
	}

	memLim := resource.MustParse(defaultArchiveKopiaMemoryLimit)
	if cfg.KopiaMemoryLimit != nil {
		memLim = *cfg.KopiaMemoryLimit
	}

	requests := corev1.ResourceList{
		corev1.ResourceCPU:    cpuReq,
		corev1.ResourceMemory: memReq,
	}
	limits := corev1.ResourceList{
		corev1.ResourceCPU:    cpuLim,
		corev1.ResourceMemory: memLim,
	}

	if override != nil && override.Resources != nil {
		for k, v := range override.Resources.Requests {
			requests[k] = v.DeepCopy()
		}

		for k, v := range override.Resources.Limits {
			limits[k] = v.DeepCopy()
		}
	}

	return corev1.ResourceRequirements{
		Requests: requests,
		Limits:   limits,
	}
}

func kopiaRuntimeEnv(cfg StorageArchiveConfig, override *workspacesv1alpha1.StorageArchiveSpec, resources corev1.ResourceRequirements, includeRestoreParallel bool) []corev1.EnvVar {
	var env []corev1.EnvVar

	if memLim, ok := resources.Limits[corev1.ResourceMemory]; ok {
		softLimitBytes := memLim.Value() * 4 / 5
		if softLimitMiB := softLimitBytes / (1024 * 1024); softLimitMiB > 0 {
			env = append(env, corev1.EnvVar{
				Name:  "GOMEMLIMIT",
				Value: fmt.Sprintf("%dMiB", softLimitMiB),
			})
		}
	}

	if includeRestoreParallel {
		parallel := cfg.restoreParallel()
		if override != nil && override.RestoreParallel != nil && *override.RestoreParallel > 0 {
			parallel = int(*override.RestoreParallel)
		}

		env = append(env, corev1.EnvVar{
			Name:  "ARCHIVE_RESTORE_PARALLEL",
			Value: strconv.Itoa(parallel),
		})
	}

	return env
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

func kopiaContainerImage(cfg StorageArchiveConfig, fallback string, override *workspacesv1alpha1.StorageArchiveSpec) string {
	if override != nil {
		if img := strings.TrimSpace(override.Image); img != "" {
			return img
		}
	}

	if fallback != "" {
		return fallback
	}

	return cfg.kopiaImage()
}

func kopiaImagePullPolicy(override *workspacesv1alpha1.StorageArchiveSpec) corev1.PullPolicy {
	if override != nil {
		return override.ImagePullPolicy
	}

	return ""
}

func archiveOverrideSpec(workspace *workspacesv1alpha1.Workspace) *workspacesv1alpha1.StorageArchiveSpec {
	if workspace != nil && workspace.Spec.Storage != nil {
		return workspace.Spec.Storage.Archive
	}

	return nil
}

func archiveImagePullSecrets(override *workspacesv1alpha1.StorageArchiveSpec) []corev1.LocalObjectReference {
	if override != nil {
		return override.ImagePullSecrets
	}

	return nil
}

func archiveEnvOverrides(override *workspacesv1alpha1.StorageArchiveSpec) []corev1.EnvVar {
	if override != nil {
		return override.Env
	}

	return nil
}

func mergeImagePullSecrets(base, extra []corev1.LocalObjectReference) []corev1.LocalObjectReference {
	if len(base) == 0 && len(extra) == 0 {
		return nil
	}

	seen := make(map[string]struct{}, len(base)+len(extra))
	merged := make([]corev1.LocalObjectReference, 0, len(base)+len(extra))

	for _, ref := range base {
		if ref.Name == "" {
			continue
		}

		if _, exists := seen[ref.Name]; exists {
			continue
		}

		seen[ref.Name] = struct{}{}
		merged = append(merged, ref)
	}

	for _, ref := range extra {
		if ref.Name == "" {
			continue
		}

		if _, exists := seen[ref.Name]; exists {
			continue
		}

		seen[ref.Name] = struct{}{}
		merged = append(merged, ref)
	}

	if len(merged) == 0 {
		return nil
	}

	return merged
}

func mergeEnvVars(base, overrides []corev1.EnvVar) []corev1.EnvVar {
	if len(overrides) == 0 {
		return base
	}

	out := slices.Clone(base)
	indexByName := make(map[string]int, len(out))

	for i, entry := range out {
		indexByName[entry.Name] = i
	}

	for _, entry := range overrides {
		if idx, exists := indexByName[entry.Name]; exists {
			out[idx] = *entry.DeepCopy()

			continue
		}

		indexByName[entry.Name] = len(out)
		out = append(out, *entry.DeepCopy())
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
	archiveOverride := archiveOverrideSpec(workspace)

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
		bm := podvolume.BlockMount{
			Name:          archiveHomeVolumeName,
			PVCVolumeName: archiveHomeVolumeName,
		}
		holdContainer.VolumeDevices = []corev1.VolumeDevice{bm.RawDevice()}
	} else {
		holdContainer.VolumeMounts = []corev1.VolumeMount{archiveHomeMount(true)}
	}

	return &corev1.Pod{
		ObjectMeta: archivePodMeta(workspace, archiveHoldPodName(workspace)),
		Spec: corev1.PodSpec{
			RestartPolicy:                 corev1.RestartPolicyAlways,
			TerminationGracePeriodSeconds: &gracePeriod,
			AutomountServiceAccountToken:  boolPointer(false),
			ImagePullSecrets:              mergeImagePullSecrets(workspace.Spec.ImagePullSecrets, archiveImagePullSecrets(archiveOverride)),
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
		bm := podvolume.BlockMount{
			Name:           archiveHomeVolumeName,
			PVCVolumeName:  archiveHomeVolumeName,
			MountPath:      archiveHomeBlockMountPath,
			MountParentDir: archiveHomeBlockParentPath,
			RCKubeImage:    rcKubeImage,
			UID:            rcplatform.AgentUserID,
			GID:            rcplatform.AgentUserID,
			ReadOnly:       true,
		}
		mountSidecar, mountVol := bm.Sidecar()
		initContainers = append(initContainers, mountSidecar)
		volumes = append(volumes, mountVol)
		homeMount = bm.ConsumerMount(true)
		env = pushTarget.kopiaEnvForPaths(archiveHomeBlockMountPath, archiveHomeBlockRestoreMarkerPath)
	}

	archiveOverride := archiveOverrideSpec(workspace)
	kopiaResources := kopiaContainerResources(cfg, archiveOverride)
	env = append(env, kopiaRuntimeEnv(cfg, archiveOverride, kopiaResources, false)...)
	pushEnv := mergeEnvVars(env, archiveEnvOverrides(archiveOverride))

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
					ImagePullSecrets:             mergeImagePullSecrets(workspace.Spec.ImagePullSecrets, archiveImagePullSecrets(archiveOverride)),
					NodeSelector:                 placement.NodeSelector,
					Tolerations:                  archiveTolerations(placement.Tolerations),
					Affinity:                     placement.Affinity,
					InitContainers:               initContainers,
					Containers: []corev1.Container{
						{
							Name:            "kopia-archive",
							Image:           kopiaContainerImage(cfg, "", archiveOverride),
							ImagePullPolicy: kopiaImagePullPolicy(archiveOverride),
							Command:         []string{"/bin/sh", "-c", archivePushCommand()},
							Env:             pushEnv,
							Resources:       kopiaResources,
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

func injectArchiveRestoreInitContainer(pod *corev1.Pod, plan *archiveRestorePlan) {
	if plan == nil {
		return
	}

	homeMount := archiveHomeMount(false)
	env := plan.target.kopiaEnv()

	homeBlock := podvolume.BlockMount{
		Name:           archiveHomeVolumeName,
		PVCVolumeName:  archiveHomeVolumeName,
		MountPath:      runtimeBlockHomeMountPath,
		MountParentDir: runtimeBlockHomeParentPath,
	}

	if plan.homeBlockVolume {
		homeMount = homeBlock.ConsumerMount(false)
		env = plan.target.kopiaEnvForPaths(runtimeBlockHomeMountPath, runtimeBlockHomeRestoreMarkerPath)
	}

	kopiaResources := kopiaContainerResources(plan.config, plan.override)
	env = append(env, kopiaRuntimeEnv(plan.config, plan.override, kopiaResources, true)...)
	restoreEnv := mergeEnvVars(env, archiveEnvOverrides(plan.override))

	initContainer := corev1.Container{
		Name:            archiveRestoreInitName,
		Image:           kopiaContainerImage(plan.config, plan.kopiaImage, plan.override),
		ImagePullPolicy: kopiaImagePullPolicy(plan.override),
		Command:         []string{"/bin/sh", "-c", archiveRestoreCommand()},
		Env:             restoreEnv,
		Resources:       kopiaResources,
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: boolPointer(false),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
			},
		},
		EnvFrom: []corev1.EnvFromSource{
			{
				SecretRef: &corev1.SecretEnvSource{
					Name: plan.secretName,
				},
			},
		},
		VolumeMounts: []corev1.VolumeMount{homeMount},
	}

	// For Block-mode home volumes, insert restore-home right after mount-home
	// so the virtio-blk ext4 filesystem is mounted before kopia restores into it.
	// For Filesystem volumes, prepend before all other initContainers.
	// Note: archive credentials are only referenced via EnvFrom on this
	// initContainer and are never exposed to the main Workspace container.
	insertAt := 0

	if plan.homeBlockVolume {
		for i, c := range pod.Spec.InitContainers {
			if c.Name == homeBlock.ContainerName() {
				insertAt = i + 1
				break
			}
		}
	}

	updated := make([]corev1.Container, 0, len(pod.Spec.InitContainers)+1)
	updated = append(updated, pod.Spec.InitContainers[:insertAt]...)
	updated = append(updated, initContainer)
	updated = append(updated, pod.Spec.InitContainers[insertAt:]...)
	pod.Spec.InitContainers = updated
	pod.Spec.ImagePullSecrets = mergeImagePullSecrets(pod.Spec.ImagePullSecrets, archiveImagePullSecrets(plan.override))
}
