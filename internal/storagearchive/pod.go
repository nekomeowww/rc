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

package storagearchive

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
	homeBlockParentPath        = "/mnt/rc-home"
	homeBlockMountPath         = "/mnt/rc-home/home"
	homeBlockRestoreMarkerPath = "/mnt/rc-home/home/.rc-archive-restored"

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

func pushCommand() string {
	return "set -eu\n" + kopiaConnectScript + kopiaPushScript
}

func restoreCommand() string {
	return "set -eu\nif [ -f \"$ARCHIVE_RESTORE_MARKER\" ]; then\n  exit 0\nfi\n" + kopiaConnectScript + kopiaRestoreScript
}

func (t Target) kopiaEnvForPaths(homeDir, markerPath string) []corev1.EnvVar {
	host, tlsDisabled := t.NormalizedEndpoint()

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
			Value: t.Bucket,
		},
		{
			Name:  "ARCHIVE_REGION",
			Value: t.Region,
		},
		{
			Name:  "ARCHIVE_PREFIX",
			Value: t.Prefix + "/",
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
			Value: archiveTrueString,
		})
	}

	if t.SnapshotID != "" {
		env = append(env, corev1.EnvVar{
			Name:  "ARCHIVE_SNAPSHOT_ID",
			Value: t.SnapshotID,
		})
	}

	return env
}

func (t Target) blockEnv(devicePath string, includeSnapshotID bool) []corev1.EnvVar {
	env := []corev1.EnvVar{
		{
			Name:  "ARCHIVE_BUCKET",
			Value: t.Bucket,
		},
		{
			Name:  "ARCHIVE_REGION",
			Value: t.Region,
		},
		{
			Name:  "ARCHIVE_PREFIX",
			Value: t.Prefix,
		},
		{
			Name:  "ARCHIVE_BLOCK_DEVICE",
			Value: devicePath,
		},
	}

	if endpointURL := t.EndpointURL(); endpointURL != "" {
		env = append(env, corev1.EnvVar{
			Name:  "ARCHIVE_ENDPOINT_URL",
			Value: endpointURL,
		})
	}

	_, tlsDisabled := t.NormalizedEndpoint()
	if tlsDisabled {
		env = append(env, corev1.EnvVar{
			Name:  "ARCHIVE_DISABLE_TLS",
			Value: archiveTrueString,
		})
	}

	if includeSnapshotID && t.SnapshotID != "" {
		env = append(env, corev1.EnvVar{
			Name:  "ARCHIVE_SNAPSHOT_ID",
			Value: t.SnapshotID,
		})
	}

	return env
}

// resolvedContainer holds the effective kopia or block container settings after
// merging cluster defaults with per-Workspace StorageArchiveSpec overrides.
type resolvedContainer struct {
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

func resolveContainer(
	cfg Config,
	fallbackImage string,
	basePullSecrets []corev1.LocalObjectReference,
	override *workspacesv1alpha1.StorageArchiveSpec,
) resolvedContainer {
	image := fallbackImage
	if image == "" {
		image = cfg.KopiaImageOrDefault()
	}

	cpuReq := resource.MustParse(defaultKopiaCPURequest)
	if cfg.KopiaCPURequest != nil {
		cpuReq = *cfg.KopiaCPURequest
	}

	memReq := resource.MustParse(defaultKopiaMemoryRequest)
	if cfg.KopiaMemoryRequest != nil {
		memReq = *cfg.KopiaMemoryRequest
	}

	cpuLim := resource.MustParse(defaultKopiaCPULimit)
	if cfg.KopiaCPULimit != nil {
		cpuLim = *cfg.KopiaCPULimit
	}

	memLim := resource.MustParse(defaultKopiaMemoryLimit)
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

	resolved := resolvedContainer{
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

func (c resolvedContainer) envFor(target Target, homeDir, markerPath string, includeRestoreParallel bool) []corev1.EnvVar {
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
		return []string{archiveShell, "-c", script}, nil
	}

	return []string{archiveShell, "-c", script, "--"}, slices.Clone(extraArgs)
}

func (c resolvedContainer) blockEnvFor(target Target, devicePath string, includeSnapshotID bool) []corev1.EnvVar {
	return mergeEnvVars(target.blockEnv(devicePath, includeSnapshotID), c.envOverrides)
}

func blockSecurityContext() *corev1.SecurityContext {
	rootID := int64(0)

	return &corev1.SecurityContext{
		RunAsNonRoot:             new(false),
		RunAsUser:                &rootID,
		RunAsGroup:               &rootID,
		AllowPrivilegeEscalation: new(false),
		Capabilities: &corev1.Capabilities{
			Drop: []corev1.Capability{"ALL"},
		},
	}
}

func podMeta(workspace *workspacesv1alpha1.Workspace, name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Name:      name,
		Namespace: workspace.Namespace,
		Labels: map[string]string{
			WorkspaceManagedByLabel: workspace.Name,
		},
		Annotations: map[string]string{
			KarpenterDoNotDisruptKey: archiveTrueString,
		},
	}
}

// NOTICE: Keep PersistentVolumeClaim.ReadOnly false and enforce read-only
// access on the container VolumeMount instead. Setting ReadOnly on the PVC
// source mounts the underlying block device's XFS superblock read-only; on a
// fast wake, CSI NodePublishVolume(RW) for the runtime Pod can overlap with
// NodeUnpublishVolume(RO) for the terminating helper Pod, causing the kernel
// to reuse the RO superblock and leave the runtime Pod's home mount EROFS.
func homeVolume(homeClaimName string) corev1.Volume {
	return corev1.Volume{
		Name: HomeVolumeName,
		PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
			ClaimName: homeClaimName,
			ReadOnly:  false,
		},
	}
}

func homeMount(readOnly bool) corev1.VolumeMount {
	return corev1.VolumeMount{
		Name:      HomeVolumeName,
		MountPath: HomeMountPath,
		ReadOnly:  readOnly,
	}
}

func kopiaTmpVolume(cfg Config) corev1.Volume {
	sizeLimit := cfg.kopiaTmpfsSize()

	return corev1.Volume{
		Name: KopiaTmpVolumeName,
		EmptyDir: &corev1.EmptyDirVolumeSource{
			Medium:    corev1.StorageMediumMemory,
			SizeLimit: &sizeLimit,
		},
	}
}

func kopiaTmpMount() corev1.VolumeMount {
	return corev1.VolumeMount{
		Name:      KopiaTmpVolumeName,
		MountPath: KopiaTmpMountPath,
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

func overrideSpec(workspace *workspacesv1alpha1.Workspace) *workspacesv1alpha1.StorageArchiveSpec {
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

// BuildHoldPod constructs the warm-suspend pause Pod that pins workspace's home
// PVC on its current node while waiting for the delayed archive push.
func BuildHoldPod(
	workspace *workspacesv1alpha1.Workspace,
	homeClaimName string,
	homeBlockVolume bool,
	cfg Config,
	placement rcplatform.Placement,
) *corev1.Pod {
	gracePeriod := int64(0)
	resolved := resolveContainer(cfg, "", workspace.Spec.ImagePullSecrets, overrideSpec(workspace))

	holdContainer := corev1.Container{
		Name:  "hold",
		Image: cfg.HoldImageOrDefault(),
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
			Name:          HomeVolumeName,
			PVCVolumeName: HomeVolumeName,
		}
		holdContainer.VolumeDevices = []corev1.VolumeDevice{bm.RawDevice()}
	} else {
		holdContainer.VolumeMounts = []corev1.VolumeMount{homeMount(true)}
	}

	return &corev1.Pod{
		ObjectMeta: podMeta(workspace, HoldPodName(workspace)),
		Spec: corev1.PodSpec{
			RestartPolicy:                 corev1.RestartPolicyAlways,
			TerminationGracePeriodSeconds: &gracePeriod,
			AutomountServiceAccountToken:  new(false),
			EnableServiceLinks:            new(false),
			ImagePullSecrets:              resolved.imagePullSecrets,
			NodeSelector:                  placement.NodeSelector,
			Tolerations:                   archiveTolerations(placement.Tolerations),
			Affinity:                      placement.Affinity,
			Containers:                    []corev1.Container{holdContainer},
			Volumes:                       []corev1.Volume{homeVolume(homeClaimName)},
		},
	}
}

// BuildPushJob constructs the Kopia or ext4-block archive push Job for workspace.
func BuildPushJob(
	workspace *workspacesv1alpha1.Workspace,
	homeClaimName string,
	homeBlockVolume bool,
	rcKubeImage string,
	cfg Config,
	target Target,
	placement rcplatform.Placement,
) *batchv1.Job {
	if cfg.UseExt4BlockPush(homeBlockVolume) {
		return buildBlockPushJob(workspace, homeClaimName, cfg, target, placement)
	}

	backoffLimit := int32(2)
	activeDeadline := JobActiveDeadlineSeconds
	pushTarget := target
	pushTarget.SnapshotID = ""

	volumes := []corev1.Volume{
		homeVolume(homeClaimName),
		kopiaTmpVolume(cfg),
	}

	var initContainers []corev1.Container

	volMount := homeMount(true)
	homeDir := HomeMountPath
	markerPath := RestoreMarkerPath

	if homeBlockVolume {
		bm := podvolume.BlockMount{
			Name:           HomeVolumeName,
			PVCVolumeName:  HomeVolumeName,
			MountPath:      homeBlockMountPath,
			MountParentDir: homeBlockParentPath,
			RCKubeImage:    rcKubeImage,
			UID:            rcplatform.AgentUserID,
			GID:            rcplatform.AgentUserID,
			ReadOnly:       true,
		}
		mountSidecar, mountVol := bm.Sidecar()
		initContainers = append(initContainers, mountSidecar)
		volumes = append(volumes, mountVol)
		volMount = bm.ConsumerMount(true)
		homeDir = homeBlockMountPath
		markerPath = homeBlockRestoreMarkerPath
	}

	resolved := resolveContainer(cfg, "", workspace.Spec.ImagePullSecrets, overrideSpec(workspace))
	pushCmd, pushArgs := kopiaCommandAndArgs(pushCommand(), resolved.kopiaExtraArgs)

	return &batchv1.Job{
		Name:      PushJobName(workspace),
		Namespace: workspace.Namespace,
		Labels: map[string]string{
			WorkspaceManagedByLabel: workspace.Name,
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:          &backoffLimit,
			ActiveDeadlineSeconds: &activeDeadline,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: podMeta(workspace, ""),
				Spec: corev1.PodSpec{
					RestartPolicy:                corev1.RestartPolicyOnFailure,
					AutomountServiceAccountToken: new(false),
					EnableServiceLinks:           new(false),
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
										Name: CredsSecretName(workspace),
									},
								},
							},
							VolumeMounts: []corev1.VolumeMount{
								volMount,
								kopiaTmpMount(),
							},
						},
					},
					Volumes: volumes,
				},
			},
		},
	}
}

func buildBlockPushJob(
	workspace *workspacesv1alpha1.Workspace,
	homeClaimName string,
	cfg Config,
	target Target,
	placement rcplatform.Placement,
) *batchv1.Job {
	backoffLimit := int32(2)
	activeDeadline := JobActiveDeadlineSeconds
	pushTarget := target
	pushTarget.SnapshotID = ""

	blockMount := podvolume.BlockMount{
		Name:          HomeVolumeName,
		PVCVolumeName: HomeVolumeName,
	}
	resolved := resolveContainer(cfg, cfg.BlockArchiveImageOrDefault(), workspace.Spec.ImagePullSecrets, overrideSpec(workspace))

	return &batchv1.Job{
		Name:      PushJobName(workspace),
		Namespace: workspace.Namespace,
		Labels: map[string]string{
			WorkspaceManagedByLabel: workspace.Name,
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:          &backoffLimit,
			ActiveDeadlineSeconds: &activeDeadline,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: podMeta(workspace, ""),
				Spec: corev1.PodSpec{
					RestartPolicy:                corev1.RestartPolicyOnFailure,
					AutomountServiceAccountToken: new(false),
					EnableServiceLinks:           new(false),
					ImagePullSecrets:             resolved.imagePullSecrets,
					NodeSelector:                 placement.NodeSelector,
					Tolerations:                  archiveTolerations(placement.Tolerations),
					Affinity:                     placement.Affinity,
					Containers: []corev1.Container{
						{
							Name:            BlockPushContainerName,
							Image:           resolved.image,
							ImagePullPolicy: resolved.imagePullPolicy,
							Command:         []string{archiveShell, "-c", blockPushScript},
							Env:             resolved.blockEnvFor(pushTarget, blockMount.DevicePath(), false),
							Resources:       resolved.resources,
							SecurityContext: blockSecurityContext(),
							EnvFrom: []corev1.EnvFromSource{
								{
									SecretRef: &corev1.SecretEnvSource{
										Name: CredsSecretName(workspace),
									},
								},
							},
							VolumeDevices: []corev1.VolumeDevice{blockMount.RawDevice()},
						},
					},
					Volumes: []corev1.Volume{homeVolume(homeClaimName)},
				},
			},
		},
	}
}

func buildRestoreContainer(
	resolved resolvedContainer,
	target Target,
	secretName string,
	volMount corev1.VolumeMount,
	homeDir string,
	markerPath string,
) corev1.Container {
	restoreCmd, restoreArgs := kopiaCommandAndArgs(restoreCommand(), resolved.kopiaExtraArgs)

	return corev1.Container{
		Name:            RestoreInitName,
		Image:           resolved.image,
		ImagePullPolicy: resolved.imagePullPolicy,
		Command:         restoreCmd,
		Args:            restoreArgs,
		Env:             resolved.envFor(target, homeDir, markerPath, true),
		Resources:       resolved.resources,
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: new(false),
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
			volMount,
			kopiaTmpMount(),
		},
	}
}

// BuildRestoreJob constructs the standalone Kopia or ext4-block archive restore
// Job for workspace.
func BuildRestoreJob(
	workspace *workspacesv1alpha1.Workspace,
	homeClaimName string,
	homeBlockVolume bool,
	rcKubeImage string,
	cfg Config,
	target Target,
	placement rcplatform.Placement,
) *batchv1.Job {
	if UseExt4BlockRestore(target.SnapshotID, homeBlockVolume) {
		return buildBlockRestoreJob(workspace, homeClaimName, cfg, target, placement)
	}

	backoffLimit := int32(2)
	activeDeadline := JobActiveDeadlineSeconds

	volumes := []corev1.Volume{
		homeVolume(homeClaimName),
		kopiaTmpVolume(cfg),
	}

	var initContainers []corev1.Container

	volMount := homeMount(false)
	homeDir := HomeMountPath
	markerPath := RestoreMarkerPath

	if homeBlockVolume {
		bm := podvolume.BlockMount{
			Name:           HomeVolumeName,
			PVCVolumeName:  HomeVolumeName,
			MountPath:      homeBlockMountPath,
			MountParentDir: homeBlockParentPath,
			RCKubeImage:    rcKubeImage,
			UID:            rcplatform.AgentUserID,
			GID:            rcplatform.AgentUserID,
			ReadOnly:       false,
		}
		mountSidecar, mountVol := bm.Sidecar()
		initContainers = append(initContainers, mountSidecar)
		volumes = append(volumes, mountVol)
		volMount = bm.ConsumerMount(false)
		homeDir = homeBlockMountPath
		markerPath = homeBlockRestoreMarkerPath
	}

	resolved := resolveContainer(cfg, "", workspace.Spec.ImagePullSecrets, overrideSpec(workspace))
	restoreContainer := buildRestoreContainer(resolved, target, CredsSecretName(workspace), volMount, homeDir, markerPath)

	return &batchv1.Job{
		Name:      RestoreJobName(workspace),
		Namespace: workspace.Namespace,
		Labels: map[string]string{
			WorkspaceManagedByLabel: workspace.Name,
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:          &backoffLimit,
			ActiveDeadlineSeconds: &activeDeadline,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: podMeta(workspace, ""),
				Spec: corev1.PodSpec{
					RestartPolicy:                corev1.RestartPolicyOnFailure,
					AutomountServiceAccountToken: new(false),
					EnableServiceLinks:           new(false),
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

func buildBlockRestoreJob(
	workspace *workspacesv1alpha1.Workspace,
	homeClaimName string,
	cfg Config,
	target Target,
	placement rcplatform.Placement,
) *batchv1.Job {
	backoffLimit := int32(2)
	activeDeadline := JobActiveDeadlineSeconds

	blockMount := podvolume.BlockMount{
		Name:          HomeVolumeName,
		PVCVolumeName: HomeVolumeName,
	}
	resolved := resolveContainer(cfg, cfg.BlockArchiveImageOrDefault(), workspace.Spec.ImagePullSecrets, overrideSpec(workspace))

	return &batchv1.Job{
		Name:      RestoreJobName(workspace),
		Namespace: workspace.Namespace,
		Labels: map[string]string{
			WorkspaceManagedByLabel: workspace.Name,
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:          &backoffLimit,
			ActiveDeadlineSeconds: &activeDeadline,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: podMeta(workspace, ""),
				Spec: corev1.PodSpec{
					RestartPolicy:                corev1.RestartPolicyOnFailure,
					AutomountServiceAccountToken: new(false),
					EnableServiceLinks:           new(false),
					ImagePullSecrets:             resolved.imagePullSecrets,
					NodeSelector:                 placement.NodeSelector,
					Tolerations:                  slices.Clone(placement.Tolerations),
					Affinity:                     placement.Affinity,
					Containers: []corev1.Container{
						{
							Name:            BlockRestoreContainerName,
							Image:           resolved.image,
							ImagePullPolicy: resolved.imagePullPolicy,
							Command:         []string{archiveShell, "-c", blockRestoreScript},
							Env:             resolved.blockEnvFor(target, blockMount.DevicePath(), true),
							Resources:       resolved.resources,
							SecurityContext: blockSecurityContext(),
							EnvFrom: []corev1.EnvFromSource{
								{
									SecretRef: &corev1.SecretEnvSource{
										Name: CredsSecretName(workspace),
									},
								},
							},
							VolumeDevices: []corev1.VolumeDevice{blockMount.RawDevice()},
						},
					},
					Volumes: []corev1.Volume{homeVolume(homeClaimName)},
				},
			},
		},
	}
}

// InjectRestoreInitContainer injects the Kopia restore initContainer and tmpfs
// volume into a Workspace runtime Pod according to plan.
func InjectRestoreInitContainer(pod *corev1.Pod, plan *RestorePlan) {
	if plan == nil {
		return
	}

	volMount := homeMount(false)
	homeDir := HomeMountPath
	markerPath := RestoreMarkerPath

	homeBlock := podvolume.BlockMount{
		Name:           HomeVolumeName,
		PVCVolumeName:  HomeVolumeName,
		MountPath:      runtimeBlockHomeMountPath,
		MountParentDir: runtimeBlockHomeParentPath,
	}

	if plan.HomeBlockVolume {
		volMount = homeBlock.ConsumerMount(false)
		homeDir = runtimeBlockHomeMountPath
		markerPath = runtimeBlockHomeRestoreMarkerPath
	}

	resolved := resolveContainer(plan.Config, plan.KopiaImage, pod.Spec.ImagePullSecrets, plan.Override)
	initContainer := buildRestoreContainer(resolved, plan.Target, plan.SecretName, volMount, homeDir, markerPath)

	if !slices.ContainsFunc(pod.Spec.Volumes, func(v corev1.Volume) bool {
		return v.Name == KopiaTmpVolumeName
	}) {
		pod.Spec.Volumes = append(pod.Spec.Volumes, kopiaTmpVolume(plan.Config))
	}

	// For Block-mode home volumes, insert restore-home right after mount-home
	// so the virtio-blk ext4 filesystem is mounted before kopia restores into it.
	// For Filesystem volumes, prepend before all other initContainers.
	// Note: archive credentials are only referenced via EnvFrom on this
	// initContainer and are never exposed to the main Workspace container.
	insertAt := 0

	if plan.HomeBlockVolume {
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
