package workspaces

import (
	_ "embed"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"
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

	archiveKopiaTmpVolumeName = "kopia-tmp"
	archiveKopiaTmpMountPath  = "/tmp/kopia"
	archiveKopiaTmpSizeLimit  = defaultArchiveKopiaTmpfsSize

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

//go:embed scripts/block_push.sh
var blockPushScript string

//go:embed scripts/block_restore.sh
var blockRestoreScript string

func archivePushCommand() string {
	return "set -eu\n" + kopiaConnectScript + kopiaPushScript
}

func archiveRestoreCommand() string {
	return "set -eu\nif [ -f \"$ARCHIVE_RESTORE_MARKER\" ]; then\n  exit 0\nfi\n" + kopiaConnectScript + kopiaRestoreScript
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

func (t archiveTarget) blockEnv(devicePath string, includeSnapshotID bool) []corev1.EnvVar {
	env := []corev1.EnvVar{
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
			Value: t.prefix,
		},
		{
			Name:  "ARCHIVE_BLOCK_DEVICE",
			Value: devicePath,
		},
	}

	if endpointURL := t.endpointURL(); endpointURL != "" {
		env = append(env, corev1.EnvVar{
			Name:  "ARCHIVE_ENDPOINT_URL",
			Value: endpointURL,
		})
	}

	_, tlsDisabled := t.normalizedEndpoint()
	if tlsDisabled {
		env = append(env, corev1.EnvVar{
			Name:  "ARCHIVE_DISABLE_TLS",
			Value: hotMountLabelValue,
		})
	}

	if includeSnapshotID && t.snapshotID != "" {
		env = append(env, corev1.EnvVar{
			Name:  "ARCHIVE_SNAPSHOT_ID",
			Value: t.snapshotID,
		})
	}

	return env
}

// resolvedArchiveContainer holds the effective kopia container settings after
// merging controller defaults with per-Workspace StorageArchiveSpec overrides.
type resolvedArchiveContainer struct {
	image                string
	imagePullPolicy      corev1.PullPolicy
	imagePullSecrets     []corev1.LocalObjectReference
	resources            corev1.ResourceRequirements
	restoreParallel      int
	kopiaContentCacheMB  int
	kopiaMetadataCacheMB int
	kopiaExtraArgs       []string
	kopiaExtraEnvs       []corev1.EnvVar
	envOverrides         []corev1.EnvVar
}

func resolveArchiveContainer(
	cfg StorageArchiveConfig,
	fallbackImage string,
	basePullSecrets []corev1.LocalObjectReference,
	override *workspacesv1alpha1.StorageArchiveSpec,
) resolvedArchiveContainer {
	image := fallbackImage
	if image == "" {
		image = cfg.kopiaImage()
	}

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

	if cfg.KopiaResources != nil {
		for k, v := range cfg.KopiaResources.Requests {
			requests[k] = v.DeepCopy()
		}

		for k, v := range cfg.KopiaResources.Limits {
			limits[k] = v.DeepCopy()
		}
	}

	resolved := resolvedArchiveContainer{
		image:            image,
		imagePullSecrets: mergeImagePullSecrets(basePullSecrets),
		resources: corev1.ResourceRequirements{
			Requests: requests,
			Limits:   limits,
		},
		restoreParallel:      cfg.restoreParallel(),
		kopiaContentCacheMB:  cfg.kopiaContentCacheMB(),
		kopiaMetadataCacheMB: cfg.kopiaMetadataCacheMB(),
		kopiaExtraArgs:       slices.Clone(cfg.KopiaExtraArgs),
		kopiaExtraEnvs:       cfg.KopiaExtraEnvs,
	}
	if override == nil {
		return resolved
	}

	if img := strings.TrimSpace(override.Image); img != "" {
		resolved.image = img
	}

	resolved.imagePullPolicy = override.ImagePullPolicy
	resolved.imagePullSecrets = mergeImagePullSecrets(basePullSecrets, override.ImagePullSecrets)
	resolved.envOverrides = override.Env

	if override.RestoreParallel != nil && *override.RestoreParallel > 0 {
		resolved.restoreParallel = int(*override.RestoreParallel)
	}

	if override.Resources != nil {
		for k, v := range override.Resources.Requests {
			resolved.resources.Requests[k] = v.DeepCopy()
		}

		for k, v := range override.Resources.Limits {
			resolved.resources.Limits[k] = v.DeepCopy()
		}
	}

	return resolved
}

func (c resolvedArchiveContainer) envFor(target archiveTarget, homeDir, markerPath string, includeRestoreParallel bool) []corev1.EnvVar {
	env := target.kopiaEnvForPaths(homeDir, markerPath)

	if memLim, ok := c.resources.Limits[corev1.ResourceMemory]; ok {
		softLimitBytes := memLim.Value() * 4 / 5
		if softLimitMiB := softLimitBytes / (1024 * 1024); softLimitMiB > 0 {
			env = append(env, corev1.EnvVar{
				Name:  "GOMEMLIMIT",
				Value: fmt.Sprintf("%dMiB", softLimitMiB),
			})
		}
	}

	env = append(env,
		corev1.EnvVar{
			Name:  "ARCHIVE_KOPIA_CONTENT_CACHE_MB",
			Value: strconv.Itoa(c.kopiaContentCacheMB),
		},
		corev1.EnvVar{
			Name:  "ARCHIVE_KOPIA_METADATA_CACHE_MB",
			Value: strconv.Itoa(c.kopiaMetadataCacheMB),
		},
	)

	if includeRestoreParallel {
		env = append(env, corev1.EnvVar{
			Name:  "ARCHIVE_RESTORE_PARALLEL",
			Value: strconv.Itoa(c.restoreParallel),
		})
	}

	env = mergeEnvVars(env, c.kopiaExtraEnvs)

	return mergeEnvVars(env, c.envOverrides)
}

func kopiaCommandAndArgs(script string, extraArgs []string) ([]string, []string) {
	if len(extraArgs) == 0 {
		return []string{hotMountShell, "-c", script}, nil
	}

	return []string{hotMountShell, "-c", script, "--"}, slices.Clone(extraArgs)
}

func (c resolvedArchiveContainer) blockEnvFor(target archiveTarget, devicePath string, includeSnapshotID bool) []corev1.EnvVar {
	return mergeEnvVars(target.blockEnv(devicePath, includeSnapshotID), c.envOverrides)
}

func blockArchiveSecurityContext() *corev1.SecurityContext {
	rootID := int64(0)

	return &corev1.SecurityContext{
		RunAsNonRoot:             boolPointer(false),
		RunAsUser:                &rootID,
		RunAsGroup:               &rootID,
		AllowPrivilegeEscalation: boolPointer(false),
		Capabilities: &corev1.Capabilities{
			Drop: []corev1.Capability{"ALL"},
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

func archiveKopiaTmpVolume(cfg StorageArchiveConfig) corev1.Volume {
	sizeLimit := cfg.kopiaTmpfsSize()

	return corev1.Volume{
		Name: archiveKopiaTmpVolumeName,
		EmptyDir: &corev1.EmptyDirVolumeSource{
			Medium:    corev1.StorageMediumMemory,
			SizeLimit: &sizeLimit,
		},
	}
}

func archiveKopiaTmpMount() corev1.VolumeMount {
	return corev1.VolumeMount{
		Name:      archiveKopiaTmpVolumeName,
		MountPath: archiveKopiaTmpMountPath,
	}
}

func resolvedArchivePlacement(workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace, dockerCfg DockerConfig) rcplatform.Placement {
	if resolved != nil && resolved.runtimeDefPlanned {
		placement := resolved.runtimeDef.Placement
		// Archive hold Pods and push/restore Jobs always run on native runc.
		placement.RuntimeClassName = nil

		return placement
	}

	return effectiveArchivePlacement(workspace, dockerCfg)
}

func effectiveArchivePlacement(workspace *workspacesv1alpha1.Workspace, dockerCfg DockerConfig) rcplatform.Placement {
	if workspaceDockerEnabled(workspace, dockerCfg) {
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

func archiveOverrideSpec(workspace *workspacesv1alpha1.Workspace) *workspacesv1alpha1.StorageArchiveSpec {
	if workspace != nil && workspace.Spec.Storage != nil {
		return workspace.Spec.Storage.Archive
	}

	return nil
}

func mergeImagePullSecrets(lists ...[]corev1.LocalObjectReference) []corev1.LocalObjectReference {
	combined := slices.Concat(lists...)
	nonEmpty := lo.Filter(combined, func(ref corev1.LocalObjectReference, _ int) bool {
		return ref.Name != ""
	})

	merged := lo.UniqBy(nonEmpty, func(ref corev1.LocalObjectReference) string {
		return ref.Name
	})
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
	resolved := resolveArchiveContainer(cfg, "", workspace.Spec.ImagePullSecrets, archiveOverrideSpec(workspace))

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
			EnableServiceLinks:            boolPointer(false),
			ImagePullSecrets:              resolved.imagePullSecrets,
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
	if cfg.useExt4BlockPush(homeBlockVolume) {
		return buildBlockArchivePushJob(workspace, homeClaimName, cfg, target, placement)
	}

	backoffLimit := int32(2)
	activeDeadline := archiveJobActiveDeadlineSeconds
	pushTarget := target
	pushTarget.snapshotID = ""

	volumes := []corev1.Volume{
		archiveHomeVolume(homeClaimName),
		archiveKopiaTmpVolume(cfg),
	}

	var initContainers []corev1.Container

	homeMount := archiveHomeMount(true)
	homeDir := archiveHomeMountPath
	markerPath := archiveRestoreMarkerPath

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
		homeDir = archiveHomeBlockMountPath
		markerPath = archiveHomeBlockRestoreMarkerPath
	}

	resolved := resolveArchiveContainer(cfg, "", workspace.Spec.ImagePullSecrets, archiveOverrideSpec(workspace))
	pushCmd, pushArgs := kopiaCommandAndArgs(archivePushCommand(), resolved.kopiaExtraArgs)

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
					EnableServiceLinks:           boolPointer(false),
					ImagePullSecrets:             resolved.imagePullSecrets,
					NodeSelector:                 placement.NodeSelector,
					Tolerations:                  archiveTolerations(placement.Tolerations),
					Affinity:                     placement.Affinity,
					InitContainers:               initContainers,
					Containers: []corev1.Container{
						{
							Name:            "kopia-archive",
							Image:           resolved.image,
							ImagePullPolicy: resolved.imagePullPolicy,
							Command:         pushCmd,
							Args:            pushArgs,
							Env:             resolved.envFor(pushTarget, homeDir, markerPath, false),
							Resources:       resolved.resources,
							EnvFrom: []corev1.EnvFromSource{
								{
									SecretRef: &corev1.SecretEnvSource{
										Name: archiveCredsSecretName(workspace),
									},
								},
							},
							VolumeMounts: []corev1.VolumeMount{
								homeMount,
								archiveKopiaTmpMount(),
							},
						},
					},
					Volumes: volumes,
				},
			},
		},
	}
}

func buildBlockArchivePushJob(
	workspace *workspacesv1alpha1.Workspace,
	homeClaimName string,
	cfg StorageArchiveConfig,
	target archiveTarget,
	placement rcplatform.Placement,
) *batchv1.Job {
	backoffLimit := int32(2)
	activeDeadline := archiveJobActiveDeadlineSeconds
	pushTarget := target
	pushTarget.snapshotID = ""

	blockMount := podvolume.BlockMount{
		Name:          archiveHomeVolumeName,
		PVCVolumeName: archiveHomeVolumeName,
	}
	resolved := resolveArchiveContainer(cfg, cfg.blockArchiveImage(), workspace.Spec.ImagePullSecrets, archiveOverrideSpec(workspace))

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
					EnableServiceLinks:           boolPointer(false),
					ImagePullSecrets:             resolved.imagePullSecrets,
					NodeSelector:                 placement.NodeSelector,
					Tolerations:                  archiveTolerations(placement.Tolerations),
					Affinity:                     placement.Affinity,
					Containers: []corev1.Container{
						{
							Name:            archiveBlockPushContainerName,
							Image:           resolved.image,
							ImagePullPolicy: resolved.imagePullPolicy,
							Command:         []string{hotMountShell, "-c", blockPushScript},
							Env:             resolved.blockEnvFor(pushTarget, blockMount.DevicePath(), false),
							Resources:       resolved.resources,
							SecurityContext: blockArchiveSecurityContext(),
							EnvFrom: []corev1.EnvFromSource{
								{
									SecretRef: &corev1.SecretEnvSource{
										Name: archiveCredsSecretName(workspace),
									},
								},
							},
							VolumeDevices: []corev1.VolumeDevice{blockMount.RawDevice()},
						},
					},
					Volumes: []corev1.Volume{archiveHomeVolume(homeClaimName)},
				},
			},
		},
	}
}

func buildArchiveRestoreContainer(
	resolved resolvedArchiveContainer,
	target archiveTarget,
	secretName string,
	homeMount corev1.VolumeMount,
	homeDir string,
	markerPath string,
) corev1.Container {
	restoreCmd, restoreArgs := kopiaCommandAndArgs(archiveRestoreCommand(), resolved.kopiaExtraArgs)

	return corev1.Container{
		Name:            archiveRestoreInitName,
		Image:           resolved.image,
		ImagePullPolicy: resolved.imagePullPolicy,
		Command:         restoreCmd,
		Args:            restoreArgs,
		Env:             resolved.envFor(target, homeDir, markerPath, true),
		Resources:       resolved.resources,
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: boolPointer(false),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
			},
		},
		EnvFrom: []corev1.EnvFromSource{
			{
				SecretRef: &corev1.SecretEnvSource{
					Name: secretName,
				},
			},
		},
		VolumeMounts: []corev1.VolumeMount{
			homeMount,
			archiveKopiaTmpMount(),
		},
	}
}

func buildArchiveRestoreJob(
	workspace *workspacesv1alpha1.Workspace,
	homeClaimName string,
	homeBlockVolume bool,
	rcKubeImage string,
	cfg StorageArchiveConfig,
	target archiveTarget,
	placement rcplatform.Placement,
) *batchv1.Job {
	if useExt4BlockRestore(target.snapshotID, homeBlockVolume) {
		return buildBlockArchiveRestoreJob(workspace, homeClaimName, cfg, target, placement)
	}

	backoffLimit := int32(2)
	activeDeadline := archiveJobActiveDeadlineSeconds

	volumes := []corev1.Volume{
		archiveHomeVolume(homeClaimName),
		archiveKopiaTmpVolume(cfg),
	}

	var initContainers []corev1.Container

	homeMount := archiveHomeMount(false)
	homeDir := archiveHomeMountPath
	markerPath := archiveRestoreMarkerPath

	if homeBlockVolume {
		bm := podvolume.BlockMount{
			Name:           archiveHomeVolumeName,
			PVCVolumeName:  archiveHomeVolumeName,
			MountPath:      archiveHomeBlockMountPath,
			MountParentDir: archiveHomeBlockParentPath,
			RCKubeImage:    rcKubeImage,
			UID:            rcplatform.AgentUserID,
			GID:            rcplatform.AgentUserID,
			ReadOnly:       false,
		}
		mountSidecar, mountVol := bm.Sidecar()
		initContainers = append(initContainers, mountSidecar)
		volumes = append(volumes, mountVol)
		homeMount = bm.ConsumerMount(false)
		homeDir = archiveHomeBlockMountPath
		markerPath = archiveHomeBlockRestoreMarkerPath
	}

	resolved := resolveArchiveContainer(cfg, "", workspace.Spec.ImagePullSecrets, archiveOverrideSpec(workspace))
	restoreContainer := buildArchiveRestoreContainer(resolved, target, archiveCredsSecretName(workspace), homeMount, homeDir, markerPath)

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
					EnableServiceLinks:           boolPointer(false),
					SecurityContext:              rcplatform.AgentPodSecurityContext(),
					ImagePullSecrets:             resolved.imagePullSecrets,
					NodeSelector:                 placement.NodeSelector,
					Tolerations:                  slices.Clone(placement.Tolerations),
					Affinity:                     placement.Affinity,
					InitContainers:               initContainers,
					Containers:                   []corev1.Container{restoreContainer},
					Volumes:                      volumes,
				},
			},
		},
	}
}

func buildBlockArchiveRestoreJob(
	workspace *workspacesv1alpha1.Workspace,
	homeClaimName string,
	cfg StorageArchiveConfig,
	target archiveTarget,
	placement rcplatform.Placement,
) *batchv1.Job {
	backoffLimit := int32(2)
	activeDeadline := archiveJobActiveDeadlineSeconds

	blockMount := podvolume.BlockMount{
		Name:          archiveHomeVolumeName,
		PVCVolumeName: archiveHomeVolumeName,
	}
	resolved := resolveArchiveContainer(cfg, cfg.blockArchiveImage(), workspace.Spec.ImagePullSecrets, archiveOverrideSpec(workspace))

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
					EnableServiceLinks:           boolPointer(false),
					ImagePullSecrets:             resolved.imagePullSecrets,
					NodeSelector:                 placement.NodeSelector,
					Tolerations:                  slices.Clone(placement.Tolerations),
					Affinity:                     placement.Affinity,
					Containers: []corev1.Container{
						{
							Name:            archiveBlockRestoreContainerName,
							Image:           resolved.image,
							ImagePullPolicy: resolved.imagePullPolicy,
							Command:         []string{hotMountShell, "-c", blockRestoreScript},
							Env:             resolved.blockEnvFor(target, blockMount.DevicePath(), true),
							Resources:       resolved.resources,
							SecurityContext: blockArchiveSecurityContext(),
							EnvFrom: []corev1.EnvFromSource{
								{
									SecretRef: &corev1.SecretEnvSource{
										Name: archiveCredsSecretName(workspace),
									},
								},
							},
							VolumeDevices: []corev1.VolumeDevice{blockMount.RawDevice()},
						},
					},
					Volumes: []corev1.Volume{archiveHomeVolume(homeClaimName)},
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
	homeDir := archiveHomeMountPath
	markerPath := archiveRestoreMarkerPath

	homeBlock := podvolume.BlockMount{
		Name:           archiveHomeVolumeName,
		PVCVolumeName:  archiveHomeVolumeName,
		MountPath:      runtimeBlockHomeMountPath,
		MountParentDir: runtimeBlockHomeParentPath,
	}

	if plan.homeBlockVolume {
		homeMount = homeBlock.ConsumerMount(false)
		homeDir = runtimeBlockHomeMountPath
		markerPath = runtimeBlockHomeRestoreMarkerPath
	}

	resolved := resolveArchiveContainer(plan.config, plan.kopiaImage, pod.Spec.ImagePullSecrets, plan.override)
	initContainer := buildArchiveRestoreContainer(resolved, plan.target, plan.secretName, homeMount, homeDir, markerPath)

	if !slices.ContainsFunc(pod.Spec.Volumes, func(v corev1.Volume) bool {
		return v.Name == archiveKopiaTmpVolumeName
	}) {
		pod.Spec.Volumes = append(pod.Spec.Volumes, archiveKopiaTmpVolume(plan.config))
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

	pod.Spec.InitContainers = slices.Insert(pod.Spec.InitContainers, insertAt, initContainer)
	pod.Spec.ImagePullSecrets = resolved.imagePullSecrets
}
