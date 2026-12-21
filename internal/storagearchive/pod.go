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
	"cmp"
	_ "embed"
	"fmt"
	"slices"
	"strconv"
	"strings"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/podvolume"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
	"github.com/nekomeowww/rc/pkg/k8s/podspec"
)

const (
	homeBlockParentPath        = "/mnt/rc-home"
	homeBlockMountPath         = "/mnt/rc-home/home"
	homeBlockRestoreMarkerPath = "/mnt/rc-home/home/.rc-archive-restored"

	runtimeBlockHomeParentPath        = "/home"
	runtimeBlockHomeMountPath         = "/home/agent"
	runtimeBlockHomeRestoreMarkerPath = "/home/agent/.rc-archive-restored"

	dropAllCapability corev1.Capability = "ALL"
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
	if override == nil {
		override = new(workspacesv1alpha1.StorageArchiveSpec)
	}

	// Each resource falls back independently through Workspace, manager, legacy quantities and built-ins.
	requests := corev1.ResourceList{
		corev1.ResourceCPU:    ptr.Deref(cfg.KopiaCPURequest, resource.MustParse(defaultKopiaCPURequest)),
		corev1.ResourceMemory: ptr.Deref(cfg.KopiaMemoryRequest, resource.MustParse(defaultKopiaMemoryRequest)),
	}

	limits := corev1.ResourceList{
		corev1.ResourceCPU:    ptr.Deref(cfg.KopiaCPULimit, resource.MustParse(defaultKopiaCPULimit)),
		corev1.ResourceMemory: ptr.Deref(cfg.KopiaMemoryLimit, resource.MustParse(defaultKopiaMemoryLimit)),
	}
	for _, resources := range []*corev1.ResourceRequirements{cfg.KopiaResources, override.Resources} {
		if resources == nil {
			continue
		}

		for key, value := range resources.Requests {
			requests[key] = value.DeepCopy()
		}

		for key, value := range resources.Limits {
			limits[key] = value.DeepCopy()
		}
	}

	secrets := k8sutils.MergeImagePullSecrets(basePullSecrets, override.ImagePullSecrets)
	if len(secrets) == 0 {
		secrets = nil
	}

	parallel := cfg.restoreParallel()
	if override.RestoreParallel != nil && *override.RestoreParallel > 0 {
		parallel = int(*override.RestoreParallel)
	}

	return resolvedContainer{
		image:            cmp.Or(strings.TrimSpace(override.Image), fallbackImage, cfg.KopiaImageOrDefault()),
		imagePullPolicy:  override.ImagePullPolicy,
		imagePullSecrets: secrets,
		resources: corev1.ResourceRequirements{
			Requests: requests,
			Limits:   limits,
		},
		restoreParallel:      parallel,
		kopiaContentCacheMB:  cfg.kopiaContentCacheMB(),
		kopiaMetadataCacheMB: cfg.kopiaMetadataCacheMB(),
		kopiaExtraArgs:       slices.Clone(cfg.KopiaExtraArgs),
		kopiaExtraEnvs:       cfg.KopiaExtraEnvs,
		envOverrides:         override.Env,
	}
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

func (c resolvedContainer) blockEnvFor(target Target, devicePath string, includeSnapshotID bool) []corev1.EnvVar {
	return mergeEnvVars(target.blockEnv(devicePath, includeSnapshotID), c.envOverrides)
}

func archiveTolerations(base []corev1.Toleration) []corev1.Toleration {
	required := []corev1.Toleration{
		{
			Key:      corev1.TaintNodeUnschedulable,
			Operator: corev1.TolerationOpExists,
			Effect:   corev1.TaintEffectNoSchedule,
		},
		{
			Key:      KarpenterDisruptedKey,
			Operator: corev1.TolerationOpExists,
			Effect:   corev1.TaintEffectNoSchedule,
		},
	}

	out := make([]corev1.Toleration, 0, len(base)+len(required))
	out = append(out, base...)

	for _, req := range required {
		has := slices.ContainsFunc(base, func(tol corev1.Toleration) bool {
			return tol.Key == req.Key && (tol.Effect == "" || tol.Effect == req.Effect)
		})
		if !has {
			out = append(out, req)
		}
	}

	return out
}

// HoldPodOption configures optional behavior of BuildHoldPod.
type HoldPodOption func(*holdPodOptions)

type holdPodOptions struct {
	nodeName string
}

// WithHoldNodeName pins the warm-suspend hold Pod to nodeName via required
// hostname NodeAffinity instead of mounting the home PVC. A node-pinned hold
// Pod protects the node from Karpenter disruption without holding RWO/RWOP
// volume locks, allowing zero-gap overlap with runtime Pods and archive Jobs.
func WithHoldNodeName(nodeName string) HoldPodOption {
	return func(opts *holdPodOptions) {
		opts.nodeName = strings.TrimSpace(nodeName)
	}
}

func pinAffinityToNode(affinity *corev1.Affinity, nodeName string) *corev1.Affinity {
	var out *corev1.Affinity
	if affinity != nil {
		out = affinity.DeepCopy()
	} else {
		out = new(corev1.Affinity)
	}

	if out.NodeAffinity == nil {
		out.NodeAffinity = new(corev1.NodeAffinity)
	}

	req := corev1.NodeSelectorRequirement{
		Key:      corev1.LabelHostname,
		Operator: corev1.NodeSelectorOpIn,
		Values: []string{
			nodeName,
		},
	}

	selector := out.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution
	if selector == nil || len(selector.NodeSelectorTerms) == 0 {
		out.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution = &corev1.NodeSelector{
			NodeSelectorTerms: []corev1.NodeSelectorTerm{
				{
					MatchExpressions: []corev1.NodeSelectorRequirement{
						req,
					},
				},
			},
		}

		return out
	}

	for i := range selector.NodeSelectorTerms {
		selector.NodeSelectorTerms[i].MatchExpressions = append(selector.NodeSelectorTerms[i].MatchExpressions, req)
	}

	return out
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

func baseArchivePod(resolved resolvedContainer, placement rcplatform.Placement) *podspec.Pod {
	return podspec.NewPod(func(p *podspec.Pod) {
		p.RestartPolicy(corev1.RestartPolicyOnFailure)
		p.DisableServiceAccountToken()
		p.DisableServiceLinks()
		p.ImagePullSecrets(resolved.imagePullSecrets...)
		p.Scheduling(func(s *podspec.Scheduling) {
			s.NodeSelector(placement.NodeSelector)
			s.Tolerations(archiveTolerations(placement.Tolerations)...)
			s.Affinity(placement.Affinity)
		})
	})
}

func kopiaArchiveJob(
	workspace *workspacesv1alpha1.Workspace,
	name string,
	homeAttach podspec.Attachment,
	cfg Config,
	resolved resolvedContainer,
	placement rcplatform.Placement,
) *podspec.Job {
	kopiaTmpVol := podspec.Tmpfs(KopiaTmpVolumeName, cfg.kopiaTmpfsSize())

	return podspec.NewJob(
		metav1.ObjectMeta{
			Name:      name,
			Namespace: workspace.Namespace,
			Labels: map[string]string{
				WorkspaceManagedByLabel: workspace.Name,
			},
		},
		func(j *podspec.Job) {
			j.BackoffLimit(2)
			j.ActiveDeadlineSeconds(JobActiveDeadlineSeconds)
			j.PodFrom(
				baseArchivePod(resolved, placement),
				metav1.ObjectMeta{
					Namespace: workspace.Namespace,
					Labels: map[string]string{
						WorkspaceManagedByLabel: workspace.Name,
					},
					Annotations: map[string]string{
						KarpenterDoNotDisruptKey: archiveTrueString,
					},
				},
				func(p *podspec.Pod) {
					p.Container("kopia-archive", resolved.image, func(c *podspec.Container) {
						c.ImagePullPolicy(resolved.imagePullPolicy)
						c.Resources(resolved.resources)
						c.EnvFromSecret(CredsSecretName(workspace))
						c.Attach(
							homeAttach,
							kopiaTmpVol.Mount(KopiaTmpMountPath),
						)
					})
				},
			)
		},
	)
}

func blockArchiveJob(
	workspace *workspacesv1alpha1.Workspace,
	name string,
	homeClaimName string,
	resolved resolvedContainer,
	placement rcplatform.Placement,
	blockMount podvolume.BlockMount,
) *podspec.Job {
	homeVol := podspec.PVC(HomeVolumeName, homeClaimName)
	rootID := int64(0)

	return podspec.NewJob(
		metav1.ObjectMeta{
			Name:      name,
			Namespace: workspace.Namespace,
			Labels: map[string]string{
				WorkspaceManagedByLabel: workspace.Name,
			},
		},
		func(j *podspec.Job) {
			j.BackoffLimit(2)
			j.ActiveDeadlineSeconds(JobActiveDeadlineSeconds)
			j.PodFrom(
				baseArchivePod(resolved, placement),
				metav1.ObjectMeta{
					Namespace: workspace.Namespace,
					Labels: map[string]string{
						WorkspaceManagedByLabel: workspace.Name,
					},
					Annotations: map[string]string{
						KarpenterDoNotDisruptKey: archiveTrueString,
					},
				},
				func(p *podspec.Pod) {
					p.Container(BlockPushContainerName, resolved.image, func(c *podspec.Container) {
						c.ImagePullPolicy(resolved.imagePullPolicy)
						c.Resources(resolved.resources)
						c.SecurityContext(&corev1.SecurityContext{
							RunAsNonRoot:             new(false),
							RunAsUser:                &rootID,
							RunAsGroup:               &rootID,
							AllowPrivilegeEscalation: new(false),
							Capabilities: &corev1.Capabilities{
								Drop: []corev1.Capability{dropAllCapability},
							},
						})
						c.EnvFromSecret(CredsSecretName(workspace))
						c.Attach(homeVol.Device(blockMount.DevicePath()))
					})
				},
			)
		},
	)
}

// BuildHoldPod constructs the warm-suspend pause Pod that pins workspace's home
// PVC on its current node while waiting for the delayed archive push.
// When WithHoldNodeName provides a known node, the Pod pins that node via
// hostname NodeAffinity without mounting the home PVC so it can safely overlap
// with runtime Pods and archive push Jobs with zero disruption-protection gap.
func BuildHoldPod(
	workspace *workspacesv1alpha1.Workspace,
	homeClaimName string,
	homeBlockVolume bool,
	cfg Config,
	placement rcplatform.Placement,
	opts ...HoldPodOption,
) *corev1.Pod {
	var options holdPodOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&options)
		}
	}

	var archiveOverride *workspacesv1alpha1.StorageArchiveSpec
	if workspace != nil && workspace.Spec.Storage != nil {
		archiveOverride = workspace.Spec.Storage.Archive
	}

	resolved := resolveContainer(cfg, "", workspace.Spec.ImagePullSecrets, archiveOverride)

	effectivePlacement := placement

	var (
		homeAttach    podspec.Attachment
		hasHomeAttach bool
	)
	if options.nodeName != "" {
		effectivePlacement.Affinity = pinAffinityToNode(placement.Affinity, options.nodeName)
	} else {
		hasHomeAttach = true
		homeVol := podspec.PVC(HomeVolumeName, homeClaimName)
		if homeBlockVolume {
			blockMount := podvolume.BlockMount{
				Name:          HomeVolumeName,
				PVCVolumeName: HomeVolumeName,
			}
			homeAttach = homeVol.Device(blockMount.DevicePath())
		} else {
			homeAttach = homeVol.Mount(HomeMountPath, podspec.ReadOnly())
		}
	}

	annotations := map[string]string{
		KarpenterDoNotDisruptKey: archiveTrueString,
	}
	if options.nodeName != "" {
		annotations[HoldNodeAnnotation] = options.nodeName
	}

	return baseArchivePod(resolved, effectivePlacement).Extend(func(p *podspec.Pod) {
		p.RestartPolicy(corev1.RestartPolicyAlways)
		p.TerminationGracePeriodSeconds(0)
		p.Container("hold", cfg.HoldImageOrDefault(), func(c *podspec.Container) {
			c.Resources(corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("1m"),
					corev1.ResourceMemory: resource.MustParse("4Mi"),
				},
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("10m"),
					corev1.ResourceMemory: resource.MustParse("16Mi"),
				},
			})
			if hasHomeAttach {
				c.Attach(homeAttach)
			}
		})
	}).MustBuildPod(metav1.ObjectMeta{
		Name:      HoldPodName(workspace),
		Namespace: workspace.Namespace,
		Labels: map[string]string{
			WorkspaceManagedByLabel: workspace.Name,
		},
		Annotations: annotations,
	})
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

	var archiveOverride *workspacesv1alpha1.StorageArchiveSpec
	if workspace != nil && workspace.Spec.Storage != nil {
		archiveOverride = workspace.Spec.Storage.Archive
	}

	pushTarget := target
	pushTarget.SnapshotID = ""
	resolved := resolveContainer(cfg, "", workspace.Spec.ImagePullSecrets, archiveOverride)

	homeVol := podspec.PVC(HomeVolumeName, homeClaimName)
	homeAttach := homeVol.Mount(HomeMountPath, podspec.ReadOnly())
	homeDir := HomeMountPath
	markerPath := RestoreMarkerPath

	var initContainers []podspec.ContainerSpec

	if homeBlockVolume {
		blockMount := podvolume.BlockMount{
			Name:           HomeVolumeName,
			PVCVolumeName:  HomeVolumeName,
			MountPath:      homeBlockMountPath,
			MountParentDir: homeBlockParentPath,
			RCKubeImage:    rcKubeImage,
			UID:            rcplatform.AgentUserID,
			GID:            rcplatform.AgentUserID,
			ReadOnly:       true,
		}
		mountSidecar, mountVol := blockMount.Sidecar()
		bridgeVol := podspec.FromVolume(mountVol)
		initContainers = append(initContainers, podspec.FromContainer(mountSidecar, homeVol, bridgeVol))
		homeAttach = bridgeVol.Mount(
			blockMount.ParentDir(),
			podspec.ReadOnly(),
			podspec.Propagation(corev1.MountPropagationHostToContainer),
		)
		homeDir = homeBlockMountPath
		markerPath = homeBlockRestoreMarkerPath
	}

	return kopiaArchiveJob(workspace, PushJobName(workspace), homeAttach, cfg, resolved, placement).Extend(func(j *podspec.Job) {
		j.ExtendPod(func(p *podspec.Pod) {
			p.InitContainers(initContainers...)
			p.OverrideContainer("kopia-archive", func(c *podspec.Container) {
				if len(resolved.kopiaExtraArgs) > 0 {
					c.Command(archiveShell, "-c", pushCommand(), "--")
					c.Args(resolved.kopiaExtraArgs...)
				} else {
					c.Command(archiveShell, "-c", pushCommand())
				}

				c.Env(resolved.envFor(pushTarget, homeDir, markerPath, false)...)
			})
		})
	}).MustBuild()
}

func buildBlockPushJob(
	workspace *workspacesv1alpha1.Workspace,
	homeClaimName string,
	cfg Config,
	target Target,
	placement rcplatform.Placement,
) *batchv1.Job {
	var archiveOverride *workspacesv1alpha1.StorageArchiveSpec
	if workspace != nil && workspace.Spec.Storage != nil {
		archiveOverride = workspace.Spec.Storage.Archive
	}

	pushTarget := target
	pushTarget.SnapshotID = ""

	blockMount := podvolume.BlockMount{
		Name:          HomeVolumeName,
		PVCVolumeName: HomeVolumeName,
	}
	resolved := resolveContainer(cfg, cfg.BlockArchiveImageOrDefault(), workspace.Spec.ImagePullSecrets, archiveOverride)

	return blockArchiveJob(workspace, PushJobName(workspace), homeClaimName, resolved, placement, blockMount).Extend(func(j *podspec.Job) {
		j.ExtendPod(func(p *podspec.Pod) {
			p.OverrideContainer(BlockPushContainerName, func(c *podspec.Container) {
				c.Command(archiveShell, "-c", blockPushScript)
				c.Env(resolved.blockEnvFor(pushTarget, blockMount.DevicePath(), false)...)
			})
		})
	}).MustBuild()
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

	var archiveOverride *workspacesv1alpha1.StorageArchiveSpec
	if workspace != nil && workspace.Spec.Storage != nil {
		archiveOverride = workspace.Spec.Storage.Archive
	}

	resolved := resolveContainer(cfg, "", workspace.Spec.ImagePullSecrets, archiveOverride)

	homeVol := podspec.PVC(HomeVolumeName, homeClaimName)
	homeAttach := homeVol.Mount(HomeMountPath)
	homeDir := HomeMountPath
	markerPath := RestoreMarkerPath

	var initContainers []podspec.ContainerSpec

	if homeBlockVolume {
		blockMount := podvolume.BlockMount{
			Name:           HomeVolumeName,
			PVCVolumeName:  HomeVolumeName,
			MountPath:      homeBlockMountPath,
			MountParentDir: homeBlockParentPath,
			RCKubeImage:    rcKubeImage,
			UID:            rcplatform.AgentUserID,
			GID:            rcplatform.AgentUserID,
			ReadOnly:       false,
		}
		mountSidecar, mountVol := blockMount.Sidecar()
		bridgeVol := podspec.FromVolume(mountVol)
		initContainers = append(initContainers, podspec.FromContainer(mountSidecar, homeVol, bridgeVol))
		homeAttach = bridgeVol.Mount(
			blockMount.ParentDir(),
			podspec.Propagation(corev1.MountPropagationHostToContainer),
		)
		homeDir = homeBlockMountPath
		markerPath = homeBlockRestoreMarkerPath
	}

	return kopiaArchiveJob(workspace, RestoreJobName(workspace), homeAttach, cfg, resolved, placement).Extend(func(j *podspec.Job) {
		j.ExtendPod(func(p *podspec.Pod) {
			p.SecurityContext(rcplatform.AgentPodSecurityContext())
			p.Scheduling(func(s *podspec.Scheduling) {
				s.Tolerations(placement.Tolerations...)
			})
			p.InitContainers(initContainers...)
			p.OverrideContainer("kopia-archive", func(c *podspec.Container) {
				c.Name(RestoreInitName)
				if len(resolved.kopiaExtraArgs) > 0 {
					c.Command(archiveShell, "-c", restoreCommand(), "--")
					c.Args(resolved.kopiaExtraArgs...)
				} else {
					c.Command(archiveShell, "-c", restoreCommand())
				}

				c.Env(resolved.envFor(target, homeDir, markerPath, true)...)
				c.SecurityContext(&corev1.SecurityContext{
					AllowPrivilegeEscalation: new(false),
					Capabilities: &corev1.Capabilities{
						Drop: []corev1.Capability{dropAllCapability},
					},
				})
			})
		})
	}).MustBuild()
}

func buildBlockRestoreJob(
	workspace *workspacesv1alpha1.Workspace,
	homeClaimName string,
	cfg Config,
	target Target,
	placement rcplatform.Placement,
) *batchv1.Job {
	var archiveOverride *workspacesv1alpha1.StorageArchiveSpec
	if workspace != nil && workspace.Spec.Storage != nil {
		archiveOverride = workspace.Spec.Storage.Archive
	}

	blockMount := podvolume.BlockMount{
		Name:          HomeVolumeName,
		PVCVolumeName: HomeVolumeName,
	}
	resolved := resolveContainer(cfg, cfg.BlockArchiveImageOrDefault(), workspace.Spec.ImagePullSecrets, archiveOverride)

	return blockArchiveJob(workspace, RestoreJobName(workspace), homeClaimName, resolved, placement, blockMount).Extend(func(j *podspec.Job) {
		j.ExtendPod(func(p *podspec.Pod) {
			p.Scheduling(func(s *podspec.Scheduling) {
				s.Tolerations(placement.Tolerations...)
			})
			p.OverrideContainer(BlockPushContainerName, func(c *podspec.Container) {
				c.Name(BlockRestoreContainerName)
				c.Command(archiveShell, "-c", blockRestoreScript)
				c.Env(resolved.blockEnvFor(target, blockMount.DevicePath(), true)...)
			})
		})
	}).MustBuild()
}

// InjectRestoreInitContainer injects the Kopia restore initContainer and tmpfs
// volume into a Workspace runtime Pod according to plan.
func InjectRestoreInitContainer(pod *corev1.Pod, plan *RestorePlan) {
	if plan == nil {
		return
	}

	volMount := corev1.VolumeMount{
		Name:      HomeVolumeName,
		MountPath: HomeMountPath,
	}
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

	restoreCmd := []string{archiveShell, "-c", restoreCommand()}

	var restoreArgs []string
	if len(resolved.kopiaExtraArgs) > 0 {
		restoreCmd = append(restoreCmd, "--")
		restoreArgs = slices.Clone(resolved.kopiaExtraArgs)
	}

	initContainer := corev1.Container{
		Name:            RestoreInitName,
		Image:           resolved.image,
		ImagePullPolicy: resolved.imagePullPolicy,
		Command:         restoreCmd,
		Args:            restoreArgs,
		Env:             resolved.envFor(plan.Target, homeDir, markerPath, true),
		Resources:       resolved.resources,
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: new(false),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{dropAllCapability},
			},
		},
		EnvFrom: []corev1.EnvFromSource{
			{
				SecretRef: &corev1.SecretEnvSource{
					Name: plan.SecretName,
				},
			},
		},
		VolumeMounts: []corev1.VolumeMount{
			volMount,
			{
				Name:      KopiaTmpVolumeName,
				MountPath: KopiaTmpMountPath,
			},
		},
	}

	if !slices.ContainsFunc(pod.Spec.Volumes, func(v corev1.Volume) bool {
		return v.Name == KopiaTmpVolumeName
	}) {
		pod.Spec.Volumes = append(pod.Spec.Volumes, podspec.Tmpfs(KopiaTmpVolumeName, plan.Config.kopiaTmpfsSize()).Volume())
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
