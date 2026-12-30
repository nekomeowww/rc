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

package workspaces

import (
	"errors"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/pkg/k8s/podresize"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/utils/digest"
)

const (
	WarmPoolNameLabel              = metadata.LabelWarmPool
	WarmPoolStateLabel             = metadata.LabelWarmPoolState
	WarmPoolStateAvailable         = "available"
	WarmPoolTemplateHashAnnotation = metadata.AnnotationWarmPoolTemplateHash
	WarmTemplateDigestLength       = 16
)

func BuildWarmHomePVC(
	pool *workspacesv1alpha1.WorkspaceWarmPool,
	homeClaimName string,
	storageClassName *string,
	volumeMode corev1.PersistentVolumeMode,
) *corev1.PersistentVolumeClaim {
	return &corev1.PersistentVolumeClaim{
		Name:      homeClaimName,
		Namespace: pool.Namespace,
		Labels: map[string]string{
			WarmPoolNameLabel:  pool.Name,
			WarmPoolStateLabel: WarmPoolStateAvailable,
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      pool.Spec.Storage.AccessModesOrDefault(),
			StorageClassName: storageClassName,
			VolumeMode:       &volumeMode,
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: pool.Spec.Storage.Size,
				},
			},
		},
	}
}

func BuildWarmPoolDockerResources(
	pool *workspacesv1alpha1.WorkspaceWarmPool,
	podName string,
	dockerCfg DockerConfig,
	dockerEnabled bool,
	rtPlan *PlannedRuntimeDefinition,
) (*podspec.WorkspaceDockerPodConfig, *corev1.PersistentVolumeClaim) {
	if !dockerEnabled {
		return nil, nil
	}

	dockerPodCfg := NewDockerPodConfig(dockerCfg)

	var dockerPVC *corev1.PersistentVolumeClaim

	if dockerCfg.StorageClass != "" {
		dockerClaimName := WorkspaceDockerClaimName(podName)
		dockerSC := dockerCfg.StorageClass

		var volumeMode *corev1.PersistentVolumeMode

		if rtPlan.UseBlockDocker {
			mode := corev1.PersistentVolumeBlock
			volumeMode = &mode
		}

		dockerPVC = &corev1.PersistentVolumeClaim{
			Name:      dockerClaimName,
			Namespace: pool.Namespace,
			Labels: map[string]string{
				WarmPoolNameLabel:        pool.Name,
				WarmPoolStateLabel:       WarmPoolStateAvailable,
				WorkspaceVolumeRoleLabel: WorkspaceVolumeRoleEphemeralDocker,
			},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				StorageClassName: &dockerSC,
				VolumeMode:       volumeMode,
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceStorage: dockerCfg.DefaultStorage.DeepCopy(),
					},
				},
			},
		}
		dockerPodCfg.DataClaimName = dockerClaimName
		dockerPodCfg.BlockVolume = rtPlan.UseBlockDocker
	}

	return dockerPodCfg, dockerPVC
}

func WarmPoolTemplateHash(
	pool *workspacesv1alpha1.WorkspaceWarmPool,
	cfg ReconciledManagerConfig,
	rtPlan *PlannedRuntimeDefinition,
) (string, error) {
	runtimeHash, err := cfg.WarmRuntimeHash(rtPlan)
	if err != nil {
		return "", err
	}

	// Resource requests can be resized and PVC compatibility is checked
	// against the live claim. Only the pool needs to recycle for these edits.
	storage := pool.Spec.Storage
	storage.VolumeMode = nil
	storage.StorageClassName = ""

	template, err := digest.SHA256JSONHexPrefix(struct {
		Image            string
		Storage          workspacesv1alpha1.PersistentStorageSpec
		HomeStorageClass string
		Resources        corev1.ResourceRequirements
	}{
		Image:            cfg.RunnerImage().ToValue(),
		Storage:          storage,
		HomeStorageClass: cfg.HomeStorageClass().ToValue(),
		Resources:        pool.Spec.Resources,
	}, WarmTemplateDigestLength)
	if err != nil {
		return "", fmt.Errorf("hash warm pool template: %w", err)
	}

	return runtimeHash + ":" + template, nil
}

// WarmRuntimeHash fingerprints adoption-sensitive runtime settings shared by
// the pool and Workspace. Compare the planned placement before scheduling
// adds node-specific fields to a live Pod.
//
// It keys on the Workspace Plan fingerprint of the resolver (ADR 0016), so a
// pool and a Workspace that resolve the same runtime share one key, and a
// warm Pod whose plan no longer matches the pool's is recycled. rtPlan must
// be resolved.
func (cfg ReconciledManagerConfig) WarmRuntimeHash(rtPlan *PlannedRuntimeDefinition) (string, error) {
	if rtPlan == nil || rtPlan.Resolution.Plan == nil {
		return "", errors.New("hash warm runtime: the runtime is not resolved")
	}

	dockerEnabled := cfg.DockerEnabled().ToValue()

	lxcfsDir := cfg.Effective.Runtime.LXCFSDir
	if !rtPlan.UseLXCFS {
		lxcfsDir = ""
	}

	payload := struct {
		RCKubeImage       string
		Placement         podspec.Placement
		HomeVolumeMode    corev1.PersistentVolumeMode
		PodLevelResources bool
		LXCFSDir          string
		Fingerprint       string
		DockerEnabled     bool
		DockerImage       string
		DockerRC          string
		DockerSC          string
		DockerStorage     string
		DockerBlock       bool
		DockerLazy        bool
		DockerMirror      string
		// HotMountsOff says the runtime supports hot mounts but the manager
		// config switch runtime.hotMounts is off. A warm Pod keeps the bus it was created with, so a
		// flip recycles idle warm Pods instead of handing a Workspace a Pod
		// whose bus disagrees with its plan. It is omitted when the switch
		// is on, so turning it on keeps the key of existing warm Pods.
		HotMountsOff bool `json:"hotMountsOff,omitempty"`
	}{
		RCKubeImage:       cfg.RCKubeImage().ToValue(),
		Placement:         rtPlan.Placement,
		HomeVolumeMode:    rtPlan.HomeVolume.Effective,
		PodLevelResources: cfg.PodLevelResources(),
		LXCFSDir:          lxcfsDir,
		Fingerprint:       rtPlan.Resolution.Plan.Fingerprint,
		DockerEnabled:     dockerEnabled,
		HotMountsOff:      rtPlan.Definition.HotMountSupported() && !rtPlan.UseHotMounts,
	}

	if dockerEnabled {
		payload.DockerImage = cfg.Docker.DinDImage
		payload.DockerRC = cfg.Docker.RuntimeClass
		payload.DockerSC = cfg.Docker.StorageClass
		payload.DockerStorage = cfg.Docker.DefaultStorage.String()
		payload.DockerBlock = rtPlan.UseBlockDocker
		payload.DockerLazy = cfg.Docker.Lazy
		payload.DockerMirror = cfg.Docker.RegistryMirror
	}

	hash, err := digest.SHA256JSONHexPrefix(payload, 32)
	if err != nil {
		return "", fmt.Errorf("hash warm runtime: %w", err)
	}

	// NOTICE: the version prefix changes with the payload shape, so a
	// Workspace never matches a warm Pod keyed by an older payload.
	return "v2:" + hash, nil
}

func podVolumeClaimName(pod *corev1.Pod, volumeName string) string {
	for _, volume := range pod.Spec.Volumes {
		if volume.Name == volumeName && volume.PersistentVolumeClaim != nil {
			return volume.PersistentVolumeClaim.ClaimName
		}
	}

	return ""
}

func PodHomeClaimName(pod *corev1.Pod) string {
	return podVolumeClaimName(pod, podspec.HomeVolumeName)
}

func PodDockerClaimName(pod *corev1.Pod) string {
	return podVolumeClaimName(pod, podspec.DockerDataVolumeName)
}

func WorkspaceWarmPoolName(workspace *workspacesv1alpha1.Workspace, defaultWarmPool string) string {
	if workspace.Spec.WarmPoolRef != nil && workspace.Spec.WarmPoolRef.Name != "" {
		return workspace.Spec.WarmPoolRef.Name
	}

	return defaultWarmPool
}

// WorkspaceEligibleForWarmPool reports whether workspace uses only fields
// compatible with pre-warmed Pods; Workspaces needing custom init, DataPlane,
// Environments, Credentials, Services, persistent Docker volumes, or custom
// scheduling fall back to cold start.
func WorkspaceEligibleForWarmPool(workspace *workspacesv1alpha1.Workspace, resolved *ResolvedWorkspace, poolName string) bool {
	if poolName == "" {
		return false
	}

	if workspace.Status.PodName != "" || workspace.Status.HomeVolumeClaimName != "" {
		return false
	}

	if PlanDesiredState(workspace.Spec) != workspacesv1alpha1.WorkspaceDesiredStateRunning {
		return false
	}

	if resolved.Runtime.OS() != corev1.Linux {
		return false
	}

	if workspace.Spec.DataPlane != nil && workspace.Spec.DataPlane.Enabled {
		return false
	}

	if workspace.Spec.Docker != nil && (workspace.Spec.Docker.Volume != nil || workspace.Spec.Docker.Tmpfs != nil) {
		return false
	}

	if len(workspace.Spec.Environments) > 0 || len(workspace.Spec.Services) > 0 ||
		len(workspace.Spec.ConfigMapRefs) > 0 || len(workspace.Spec.SecretRefs) > 0 ||
		len(workspace.Spec.CredentialRefs) > 0 || len(workspace.Spec.AgentCredentialRefs) > 0 ||
		len(workspace.Spec.Mounts) > 0 || workspace.Spec.Needy != nil {
		return false
	}

	if workspace.Spec.GPU != nil || len(workspace.Spec.ResourceClaims) > 0 ||
		workspace.Spec.ServiceAccountName != "" ||
		workspace.Spec.PriorityClassName != "" || len(workspace.Spec.NodeSelector) > 0 ||
		len(workspace.Spec.Tolerations) > 0 || workspace.Spec.Affinity != nil {
		return false
	}

	return true
}

func WarmPodMatchesWorkspace(
	candidate *corev1.Pod,
	resolved *ResolvedWorkspace,
	desiredResources corev1.ResourceRequirements,
) bool {
	if resolved.RuntimeDef == nil || len(candidate.Spec.Containers) == 0 {
		return false
	}

	if resolved.Image != "" && candidate.Spec.Containers[0].Image != resolved.Image {
		return false
	}

	// The Pod Manifest of a warm Pod records the plan it was rendered from:
	// its fingerprint covers the decided Features, so an equal fingerprint
	// means the warm Pod's Modules run in the Workspace's modes. A warm Pod
	// rendered before the manager rendered a manifest is not claimed.
	manifest, err := podspec.DecodeManifest(candidate, podmanifest.RuntimeContainerName)
	if err != nil || manifest.Fingerprint != resolved.RuntimeDef.RuntimeFingerprint() {
		return false
	}

	wantDocker := resolved.ManagerConfig.DockerEnabled().ToValue()
	dockerIdx := slices.IndexFunc(candidate.Spec.InitContainers, func(c corev1.Container) bool {
		return c.Name == podspec.DockerContainerName
	})
	hasDocker := dockerIdx >= 0

	if wantDocker != hasDocker || wantDocker != (manifest.Docker != nil) {
		return false
	}

	if wantDocker {
		sidecar := candidate.Spec.InitContainers[dockerIdx]
		gotPrivileged := sidecar.SecurityContext != nil && ptr.Deref(sidecar.SecurityContext.Privileged, false)
		wantPrivileged := resolved.RuntimeDef.DockerMode != runtimedef.DockerModeUnprivileged

		if wantPrivileged != gotPrivileged || manifest.Docker.Mode != resolved.RuntimeDef.DockerMode {
			return false
		}
	}

	wantRC := resolved.RuntimeDef.RuntimeClassName
	if wantRC != ptr.Deref(candidate.Spec.RuntimeClassName, "") {
		return false
	}

	if ptr.Deref(resolved.RuntimeDef.HostUsers, true) != ptr.Deref(candidate.Spec.HostUsers, true) {
		return false
	}

	wantVolumeMode := resolved.RuntimeDef.HomeVolume.Effective
	if (wantVolumeMode == corev1.PersistentVolumeBlock) != podspec.PodUsesBlockHomeVolume(candidate) {
		return false
	}

	// QoS class is immutable in Kubernetes; never adopt a Pod whose QoS class
	// would cause in-place pods/resize to fail permanently.
	wantQoS := podresize.ComputeContainerQoS(desiredResources)
	podQoS := candidate.Status.QOSClass

	if podQoS == "" && candidate.Spec.Resources != nil {
		podQoS = podresize.ComputeContainerQoS(*candidate.Spec.Resources)
	}

	if podQoS == "" {
		podQoS = podresize.ComputeContainerQoS(candidate.Spec.Containers[0].Resources)
	}

	if wantQoS != podQoS {
		return false
	}

	// Runtimes whose RuntimeDefinition does not support in-place vCPU/memory
	// resize (such as Kata or Sysbox) would immediately destroy and rebuild a
	// mismatched Pod.
	if !resolved.RuntimeDef.Definition.SupportsInPlaceResize() {
		if plan, ok := PlanPodResourceResize(candidate, desiredResources); ok && plan.NeedsResize {
			return false
		}
	}

	return true
}
