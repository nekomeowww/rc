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

package archive

import (
	"cmp"
	_ "embed"
	"fmt"
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/blockmount"
	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
	k8spodspec "github.com/nekomeowww/rc/pkg/k8s/podspec"
)

const (
	homeBlockParentPath        = "/mnt/rc-home"
	homeBlockMountPath         = "/mnt/rc-home/home"
	homeBlockRestoreMarkerPath = "/mnt/rc-home/home/.rc-archive-restored"

	runtimeBlockHomeParentPath        = "/home"
	runtimeBlockHomeMountPath         = "/home/agent"
	runtimeBlockHomeRestoreMarkerPath = "/home/agent/.rc-archive-restored"

	dropAllCapability corev1.Capability = "ALL"

	// Environment contract shared between Go Pod/Job builders and the embedded
	// shell scripts in scripts/{kopia_connect,kopia_push,kopia_restore,block_push,block_restore}.sh.
	envArchiveBucket        = "ARCHIVE_BUCKET"
	envArchiveRegion        = "ARCHIVE_REGION"
	envArchivePrefix        = "ARCHIVE_PREFIX"
	envArchiveEndpoint      = "ARCHIVE_ENDPOINT"
	envArchiveEndpointURL   = "ARCHIVE_ENDPOINT_URL"
	envArchiveDisableTLS    = "ARCHIVE_DISABLE_TLS"
	envArchiveSnapshotID    = "ARCHIVE_SNAPSHOT_ID"
	envArchiveHomeDir       = "ARCHIVE_HOME_DIR"
	envArchiveRestoreMarker = "ARCHIVE_RESTORE_MARKER"
	envArchiveBlockDevice   = "ARCHIVE_BLOCK_DEVICE"
	envArchiveContentCache  = "ARCHIVE_KOPIA_CONTENT_CACHE_MB"
	envArchiveMetadataCache = "ARCHIVE_KOPIA_METADATA_CACHE_MB"
	envArchiveRestorePar    = "ARCHIVE_RESTORE_PARALLEL"

	// Upstream Kopia CLI configuration environment variables.
	// Source: https://github.com/kopia/kopia/blob/v0.22.3/cli/app.go#L274
	envKopiaConfigPath      = "KOPIA_CONFIG_PATH"
	envKopiaCacheDirectory  = "KOPIA_CACHE_DIRECTORY"
	envKopiaLogDir          = "KOPIA_LOG_DIR"
	envKopiaCheckForUpdates = "KOPIA_CHECK_FOR_UPDATES"
)

var homeBlockDevicePath = blockmount.BlockMount{
	Name:          HomeVolumeName,
	PVCVolumeName: HomeVolumeName,
}.DevicePath()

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

func shellScript(parts ...string) string {
	return "set -eu\n" + strings.Join(parts, "")
}

func pushCommand() string {
	return shellScript(kopiaConnectScript, kopiaPushScript)
}

func restoreCommand() string {
	return shellScript(kopiaConnectScript, kopiaRestoreScript)
}

func kopiaCommandAndArgs(script string, extraArgs []string) ([]string, []string) {
	if len(extraArgs) == 0 {
		return []string{
			archiveShell,
			"-c",
			script,
		}, nil
	}

	return []string{
		archiveShell,
		"-c",
		script,
		"--",
	}, slices.Clone(extraArgs)
}

// baseArchiveEnv renders the shared ARCHIVE_* environment variables consumed
// by both Kopia and ext4-block scripts.
func (t Target) baseArchiveEnv(prefix string, includeSnapshotID bool) []corev1.EnvVar {
	env := []corev1.EnvVar{
		{
			Name:  envArchiveBucket,
			Value: t.Bucket,
		},
		{
			Name:  envArchiveRegion,
			Value: t.Region,
		},
		{
			Name:  envArchivePrefix,
			Value: prefix,
		},
	}

	_, tlsDisabled := t.NormalizedEndpoint()
	if tlsDisabled {
		env = append(env, corev1.EnvVar{
			Name:  envArchiveDisableTLS,
			Value: archiveTrueString,
		})
	}

	if includeSnapshotID && t.SnapshotID != "" {
		env = append(env, corev1.EnvVar{
			Name:  envArchiveSnapshotID,
			Value: t.SnapshotID,
		})
	}

	return env
}

// kopiaEnvForPaths builds the environment for Kopia archive containers.
func (t Target) kopiaEnvForPaths(homeDir, markerPath string) []corev1.EnvVar {
	host, _ := t.NormalizedEndpoint()

	env := []corev1.EnvVar{
		{
			Name:  envKopiaConfigPath,
			Value: KopiaTmpMountPath + "/repository.config",
		},
		{
			Name:  envKopiaCacheDirectory,
			Value: KopiaTmpMountPath + "/cache",
		},
		{
			Name:  envKopiaLogDir,
			Value: KopiaTmpMountPath + "/logs",
		},
		{
			Name:  envKopiaCheckForUpdates,
			Value: "false",
		},
	}
	env = append(env, t.baseArchiveEnv(t.Prefix+"/", true)...)
	env = append(env,
		corev1.EnvVar{
			Name:  envArchiveHomeDir,
			Value: homeDir,
		},
		corev1.EnvVar{
			Name:  envArchiveRestoreMarker,
			Value: markerPath,
		},
	)

	if host != "" {
		env = append(env, corev1.EnvVar{
			Name:  envArchiveEndpoint,
			Value: host,
		})
	}

	return env
}

func (t Target) blockEnv(devicePath string, includeSnapshotID bool) []corev1.EnvVar {
	env := t.baseArchiveEnv(t.Prefix, includeSnapshotID)
	env = append(env, corev1.EnvVar{
		Name:  envArchiveBlockDevice,
		Value: devicePath,
	})

	if endpointURL := t.EndpointURL(); endpointURL != "" {
		env = append(env, corev1.EnvVar{
			Name:  envArchiveEndpointURL,
			Value: endpointURL,
		})
	}

	return env
}

// homeVolumeLayout describes how an archive container accesses the Workspace's
// home volume, unifying Filesystem PVC and Block-mode mount-sidecar wiring
// across push Jobs, restore Jobs, and runtime Pod restore injection.
type homeVolumeLayout struct {
	mount          corev1.VolumeMount
	volumes        []k8spodspec.VolumeDecl
	initContainers []k8spodspec.ContainerSpec
	homeDir        string
	markerPath     string
	mountInitName  string
}

func homeLayoutForJob(homeClaimName string, homeBlockVolume bool, rcKubeImage string, readOnly bool) homeVolumeLayout {
	homeVol := k8spodspec.PVC(HomeVolumeName, homeClaimName)
	if !homeBlockVolume {
		return homeVolumeLayout{
			mount: corev1.VolumeMount{
				Name:      HomeVolumeName,
				MountPath: HomeMountPath,
				ReadOnly:  readOnly,
			},
			volumes: []k8spodspec.VolumeDecl{
				homeVol,
			},
			homeDir:    HomeMountPath,
			markerPath: RestoreMarkerPath,
		}
	}

	blockMount := blockmount.BlockMount{
		Name:           HomeVolumeName,
		PVCVolumeName:  HomeVolumeName,
		MountPath:      homeBlockMountPath,
		MountParentDir: homeBlockParentPath,
		RCKubeImage:    rcKubeImage,
		UID:            podspec.AgentUserID,
		GID:            podspec.AgentUserID,
		ReadOnly:       readOnly,
	}
	mountSidecar, mountVol := podspec.NewMountBlockContainer(blockMount)
	bridgeVol := k8spodspec.FromVolume(mountVol)

	return homeVolumeLayout{
		mount: blockMount.ConsumerMount(readOnly),
		volumes: []k8spodspec.VolumeDecl{
			bridgeVol,
		},
		initContainers: []k8spodspec.ContainerSpec{
			k8spodspec.FromContainer(mountSidecar, homeVol, bridgeVol),
		},
		homeDir:    homeBlockMountPath,
		markerPath: homeBlockRestoreMarkerPath,
	}
}

func homeLayoutForRuntimePod(homeBlockVolume bool) homeVolumeLayout {
	if !homeBlockVolume {
		return homeVolumeLayout{
			mount: corev1.VolumeMount{
				Name:      HomeVolumeName,
				MountPath: HomeMountPath,
			},
			homeDir:    HomeMountPath,
			markerPath: RestoreMarkerPath,
		}
	}

	homeBlock := blockmount.BlockMount{
		Name:           HomeVolumeName,
		PVCVolumeName:  HomeVolumeName,
		MountPath:      runtimeBlockHomeMountPath,
		MountParentDir: runtimeBlockHomeParentPath,
	}

	return homeVolumeLayout{
		mount:         homeBlock.ConsumerMount(false),
		homeDir:       runtimeBlockHomeMountPath,
		markerPath:    runtimeBlockHomeRestoreMarkerPath,
		mountInitName: homeBlock.ContainerName(),
	}
}

func homeAttachmentForHoldPod(homeClaimName string, homeBlockVolume bool) k8spodspec.Attachment {
	homeVol := k8spodspec.PVC(HomeVolumeName, homeClaimName)
	if homeBlockVolume {
		return homeVol.Device(homeBlockDevicePath)
	}

	return homeVol.Mount(HomeMountPath, k8spodspec.ReadOnly())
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
		corev1.ResourceCPU:    quantityOrDefault(cfg.KopiaCPURequest, defaultKopiaCPURequestQty),
		corev1.ResourceMemory: quantityOrDefault(cfg.KopiaMemoryRequest, defaultKopiaMemoryRequestQty),
	}

	limits := corev1.ResourceList{
		corev1.ResourceCPU:    quantityOrDefault(cfg.KopiaCPULimit, defaultKopiaCPULimitQty),
		corev1.ResourceMemory: quantityOrDefault(cfg.KopiaMemoryLimit, defaultKopiaMemoryLimitQty),
	}

	applyResourceOverrides(requests, limits, cfg.KopiaResources)
	applyResourceOverrides(requests, limits, override.Resources)

	secrets := mergeArchivePullSecrets(basePullSecrets, override)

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

func quantityOrDefault(q *resource.Quantity, fallback resource.Quantity) resource.Quantity {
	if q != nil {
		return q.DeepCopy()
	}

	return fallback.DeepCopy()
}

func applyResourceOverrides(requests, limits corev1.ResourceList, res *corev1.ResourceRequirements) {
	if res == nil {
		return
	}

	for key, value := range res.Requests {
		requests[key] = value.DeepCopy()
	}

	for key, value := range res.Limits {
		limits[key] = value.DeepCopy()
	}
}

func mergeArchivePullSecrets(
	basePullSecrets []corev1.LocalObjectReference,
	override *workspacesv1alpha1.StorageArchiveSpec,
) []corev1.LocalObjectReference {
	var overrideSecrets []corev1.LocalObjectReference
	if override != nil {
		overrideSecrets = override.ImagePullSecrets
	}

	secrets := k8sutils.MergeImagePullSecrets(basePullSecrets, overrideSecrets)
	if len(secrets) == 0 {
		return nil
	}

	return secrets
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
			Name:  envArchiveContentCache,
			Value: strconv.Itoa(c.kopiaContentCacheMB),
		},
		corev1.EnvVar{
			Name:  envArchiveMetadataCache,
			Value: strconv.Itoa(c.kopiaMetadataCacheMB),
		},
	)

	if includeRestoreParallel {
		env = append(env, corev1.EnvVar{
			Name:  envArchiveRestorePar,
			Value: strconv.Itoa(c.restoreParallel),
		})
	}

	env = mergeEnvVars(env, c.kopiaExtraEnvs)

	return mergeEnvVars(env, c.envOverrides)
}

func (c resolvedContainer) blockEnvFor(target Target, devicePath string, includeSnapshotID bool) []corev1.EnvVar {
	return mergeEnvVars(target.blockEnv(devicePath, includeSnapshotID), c.envOverrides)
}

func nonRootRestrictedSecurityContext() *corev1.SecurityContext {
	return &corev1.SecurityContext{
		AllowPrivilegeEscalation: new(false),
		Capabilities: &corev1.Capabilities{
			Drop: []corev1.Capability{
				dropAllCapability,
			},
		},
	}
}

func rootBlockDeviceSecurityContext() *corev1.SecurityContext {
	return &corev1.SecurityContext{
		RunAsNonRoot:             new(false),
		RunAsUser:                new(int64(0)),
		RunAsGroup:               new(int64(0)),
		AllowPrivilegeEscalation: new(false),
		Capabilities: &corev1.Capabilities{
			Drop: []corev1.Capability{
				dropAllCapability,
			},
		},
	}
}

// archiveTolerations adds unschedulable and Karpenter-disrupted tolerations
// for Pods that must schedule onto the Home PVC's existing node even while
// that node is cordoned or marked for disruption (warm-suspend hold Pods and
// archive push Jobs). Restore Jobs intentionally use placement.Tolerations
// alone so new restores land on healthy nodes.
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

func mergeEnvVars(base, overrides []corev1.EnvVar) []corev1.EnvVar {
	if len(overrides) == 0 {
		return base
	}

	out := slices.Clone(base)

	for _, entry := range overrides {
		if idx := slices.IndexFunc(out, func(existing corev1.EnvVar) bool {
			return existing.Name == entry.Name
		}); idx >= 0 {
			out[idx] = *entry.DeepCopy()

			continue
		}

		out = append(out, *entry.DeepCopy())
	}

	return out
}

func baseArchivePod(
	pullSecrets []corev1.LocalObjectReference,
	restartPolicy corev1.RestartPolicy,
	tolerations []corev1.Toleration,
	placement podspec.Placement,
) *k8spodspec.Pod {
	return k8spodspec.NewPod(func(p *k8spodspec.Pod) {
		p.RestartPolicy(restartPolicy)
		p.DisableServiceAccountToken()
		p.DisableServiceLinks()
		p.ImagePullSecrets(pullSecrets...)
		p.Scheduling(func(s *k8spodspec.Scheduling) {
			s.NodeSelector(placement.NodeSelector)
			s.Tolerations(tolerations...)
			s.Affinity(placement.Affinity)
		})
	})
}

// HoldPodSpec carries the inputs for rendering a warm-suspend hold Pod.
// When NodeName is non-empty, the Pod pins that node via hostname NodeAffinity
// without mounting HomeClaimName so it can safely overlap with runtime Pods
// and archive push Jobs with zero disruption-protection gap.
type HoldPodSpec struct {
	Workspace       *workspacesv1alpha1.Workspace
	HomeClaimName   string
	HomeBlockVolume bool
	Config          Config
	Placement       podspec.Placement
	NodeName        string
}

// BuildHoldPod constructs the warm-suspend pause Pod that pins workspace's home
// PVC on its current node while waiting for the delayed archive push.
func BuildHoldPod(spec HoldPodSpec) *corev1.Pod {
	nodeName := strings.TrimSpace(spec.NodeName)
	pullSecrets := mergeArchivePullSecrets(spec.Workspace.Spec.ImagePullSecrets, workspaceArchiveSpec(spec.Workspace))
	effectivePlacement := spec.Placement

	annotations := map[string]string{
		KarpenterDoNotDisruptKey: archiveTrueString,
	}

	var (
		homeAttach    k8spodspec.Attachment
		hasHomeAttach bool
	)

	if nodeName != "" {
		effectivePlacement.Affinity = k8sutils.PinAffinityToNode(spec.Placement.Affinity, nodeName)
		annotations[HoldNodeAnnotation] = nodeName
	} else {
		hasHomeAttach = true
		homeAttach = homeAttachmentForHoldPod(spec.HomeClaimName, spec.HomeBlockVolume)
	}

	return baseArchivePod(
		pullSecrets,
		corev1.RestartPolicyAlways,
		archiveTolerations(effectivePlacement.Tolerations),
		effectivePlacement,
	).Extend(func(p *k8spodspec.Pod) {
		p.TerminationGracePeriodSeconds(0)
		p.SecurityContext(&corev1.PodSecurityContext{
			RunAsNonRoot: new(true),
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeRuntimeDefault,
			},
		})
		p.Container("hold", spec.Config.HoldImageOrDefault(), func(c *k8spodspec.Container) {
			c.SecurityContext(&corev1.SecurityContext{
				RunAsNonRoot:             new(true),
				AllowPrivilegeEscalation: new(false),
				ReadOnlyRootFilesystem:   new(true),
				Capabilities: &corev1.Capabilities{
					Drop: []corev1.Capability{"ALL"},
				},
			})
			c.Resources(corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    defaultHoldCPURequestQty.DeepCopy(),
					corev1.ResourceMemory: defaultHoldMemoryRequestQty.DeepCopy(),
				},
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    defaultHoldCPULimitQty.DeepCopy(),
					corev1.ResourceMemory: defaultHoldMemoryLimitQty.DeepCopy(),
				},
			})
			if hasHomeAttach {
				c.Attach(homeAttach)
			}
		})
	}).MustBuildPod(metav1.ObjectMeta{
		Name:      HoldPodName(spec.Workspace),
		Namespace: spec.Workspace.Namespace,
		Labels: map[string]string{
			WorkspaceManagedByLabel: spec.Workspace.Name,
		},
		Annotations: annotations,
	})
}
