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
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/nekomeowww/rc/pkg/k8s/conditions"

	"github.com/samber/lo"
	"golang.org/x/exp/collection/set"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/internal/common/lifecycle"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/blockmount"
	"github.com/nekomeowww/rc/pkg/cliargs"
)

const (
	// EnvironmentActivationKey is the runtime activation file in the
	// environments ConfigMap of a Workspace.
	EnvironmentActivationKey = "activation.json"
	// EnvironmentConfigVolumeName mounts the environments ConfigMap.
	EnvironmentConfigVolumeName = "rc-environments"
	// EnvironmentToolsVolumeName mounts the env-tools image for replays.
	EnvironmentToolsVolumeName = "rc-env-tools"
	// environmentReplayMarker and environmentReplayResult are written under
	// the mount path of a replayed environment: the marker once its replay
	// succeeded, and the result of the latest replay.
	environmentReplayMarker = ".rc/applied"
	environmentReplayResult = ".rc/apply-result.json"

	ReasonEnvironmentNotReady      = "EnvironmentNotReady"
	ReasonEnvironmentOSMismatch    = "EnvironmentOSMismatch"
	ReasonMultipleHomeEnvironments = "MultipleHomeEnvironments"
	ReasonDefaultHomeEnvironment   = "DefaultHomeEnvironment"
	ReasonEnvironmentNodeConflict  = "EnvironmentNodeConflict"
)

// PrefixEnvironment is a Prefix environment that a Workspace mounts.
type PrefixEnvironment struct {
	Pinned workspacesv1alpha1.PinnedEnvironment
	// SourceClaimName is the revision's PVC, which a Clone copies.
	SourceClaimName string
	Storage         workspacesv1alpha1.PersistentStorageSpec
	// EnvSpec is the revision's EnvSpec, which a Replay applies. It is nil
	// when the revision stores none.
	EnvSpec *envspec.EnvSpec
}

// VolumeBackedPrefixes returns every PrefixEnvironment in resolved whose
// materialization requires a PersistentVolumeClaim (Clone or Replay).
func (resolved *ResolvedWorkspace) VolumeBackedPrefixes() []PrefixEnvironment {
	if resolved == nil {
		return nil
	}

	return lo.Filter(resolved.Prefixes, func(prefix PrefixEnvironment, _ int) bool {
		return prefix.Pinned.Materialization != workspacesv1alpha1.EnvironmentMaterializationImage
	})
}

// ValidateEnvironments reports why the environments of a Workspace cannot
// run together: an environment for another OS, more than one Home
// environment, or a default that names the Home environment, which is
// always active.
func ValidateEnvironments(workspace *workspacesv1alpha1.Workspace, os corev1.OSName, environments []workspacesv1alpha1.WorkspaceEnvironment) (string, string) {
	var homes []string

	for index, environment := range environments {
		platform, err := podspec.Resolve(podspec.Target{OS: environment.Spec.OS})
		if err != nil {
			return "UnsupportedOS", err.Error()
		}

		if platform.OS() != os {
			return ReasonEnvironmentOSMismatch, fmt.Sprintf("WorkspaceEnvironment %s is for %s, but the Workspace runs %s", environment.Name, platform.OS(), os)
		}

		if environment.Spec.Scope == workspacesv1alpha1.EnvironmentScopePrefix {
			continue
		}

		homes = append(homes, environment.Name)
		if workspace.Spec.Environments[index].Default {
			return ReasonDefaultHomeEnvironment, "WorkspaceEnvironment " + environment.Name + " is a Home environment, which is always active; only a Prefix environment can be the default"
		}
	}

	if len(homes) > 1 {
		return ReasonMultipleHomeEnvironments, "A Workspace has at most one Home environment, but lists " + strings.Join(homes, ", ")
	}

	return "", ""
}

// EnvironmentRevision returns the status.revisions entry of revision. An
// Environment that lists no revisions predates them; its current revision
// is described by the current fields of its status.
func EnvironmentRevision(environment *workspacesv1alpha1.WorkspaceEnvironment, revision int64) (workspacesv1alpha1.EnvironmentRevision, bool) {
	if len(environment.Status.Revisions) == 0 {
		return workspacesv1alpha1.EnvironmentRevision{
			Revision:        environment.Status.CurrentRevision,
			VolumeClaimName: environment.Status.CurrentVolumeClaimName,
		}, revision != 0 && revision == environment.Status.CurrentRevision
	}

	return lo.Find(environment.Status.Revisions, func(entry workspacesv1alpha1.EnvironmentRevision) bool {
		return entry.Revision == revision
	})
}

// homeImage is the runner image of a revision of a Home environment: its
// captured image on Linux, which carries the system changes, or else the
// Environment's image.
func homeImage(environment *workspacesv1alpha1.WorkspaceEnvironment, revision workspacesv1alpha1.EnvironmentRevision, os corev1.OSName) string {
	if os == corev1.Linux && revision.Image != "" {
		return revision.Image
	}

	return environment.Status.CurrentImage
}

// ResolveHomeEnvironment resolves the image, revision, and materialization
// of the Home environment. A Workspace whose runtime image is recorded keeps
// its pin; a new one takes the current revision: a Clone of its volume, or
// on Linux its captured image with the image's home as the seed.
func ResolveHomeEnvironment(workspace *workspacesv1alpha1.Workspace, resolved *ResolvedWorkspace, environment *workspacesv1alpha1.WorkspaceEnvironment) (string, string) {
	resolved.Environment = environment.Name
	ready := meta.FindStatusCondition(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady)

	current, found := EnvironmentRevision(environment, environment.Status.CurrentRevision)
	if ready == nil || ready.Status != metav1.ConditionTrue || !found {
		return ReasonEnvironmentNotReady, "Referenced WorkspaceEnvironment is not ready"
	}

	os := resolved.Runtime.OS()
	materialization := workspacesv1alpha1.EnvironmentMaterializationClone

	switch {
	case current.VolumeClaimName != "":
		resolved.SourceClaimName = current.VolumeClaimName
		resolved.SourceEnvironment = environment
	case os == corev1.Linux && current.Image != "":
		materialization = workspacesv1alpha1.EnvironmentMaterializationImage
	default:
		return ReasonEnvironmentNotReady, fmt.Sprintf("WorkspaceEnvironment %s revision %d has no volume or image this Workspace can use", environment.Name, current.Revision)
	}

	resolved.Storage = environment.Spec.Storage
	if workspace.Spec.Storage != nil && workspace.Spec.Storage.Size.Cmp(environment.Spec.Storage.Size) > 0 {
		resolved.Storage.Size = workspace.Spec.Storage.Size.DeepCopy()
	}

	resolved.materialization = materialization
	if resolved.Image == "" {
		resolved.Image = homeImage(environment, current, os)
		resolved.Revision = current.Revision

		return "", ""
	}

	if pinned, ok := lo.Find(workspace.Status.Environments, func(pinned workspacesv1alpha1.PinnedEnvironment) bool {
		return pinned.Name == environment.Name
	}); ok {
		resolved.Revision = pinned.Revision
		resolved.materialization = lo.CoalesceOrEmpty(pinned.Materialization, workspacesv1alpha1.EnvironmentMaterializationClone)
	}

	resolved.Outdated = resolved.Revision != current.Revision || resolved.Image != homeImage(environment, current, os)

	return "", ""
}

// ResolvePrefixMaterialization selects how a Prefix environment revision is
// materialized (Clone, Image, or Replay) and fills its Image or
// VolumeClaimName when pinned has no materialization yet. It returns a
// readiness reason and message when revision offers no usable artifact for os.
func ResolvePrefixMaterialization(
	pinned *workspacesv1alpha1.PinnedEnvironment,
	revision workspacesv1alpha1.EnvironmentRevision,
	os corev1.OSName,
	claimName string,
) (string, string) {
	if pinned.Materialization != "" {
		return "", ""
	}

	switch {
	case revision.VolumeClaimName != "":
		pinned.Materialization = workspacesv1alpha1.EnvironmentMaterializationClone
	case os == corev1.Linux && revision.Image != "":
		pinned.Materialization = workspacesv1alpha1.EnvironmentMaterializationImage
	case revision.EnvSpecRef != nil:
		pinned.Materialization = workspacesv1alpha1.EnvironmentMaterializationReplay
	default:
		return ReasonEnvironmentNotReady, fmt.Sprintf(
			"Revision %d of WorkspaceEnvironment %s has no volume, image, or EnvSpec this Workspace can use",
			revision.Revision,
			pinned.Name,
		)
	}

	if pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationImage {
		pinned.Image = revision.Image
	} else {
		pinned.VolumeClaimName = claimName
	}

	return "", ""
}

// MountEnvironments adds the volumes, mounts, and replay initializers of
// the Prefix environments, and the environments ConfigMap with the
// activation file, to the runtime of a Workspace that lists environments.
func (resolved *ResolvedWorkspace) MountEnvironments(workspace *workspacesv1alpha1.Workspace) error {
	if len(workspace.Spec.Environments) == 0 {
		return nil
	}

	runtime := resolved.Runtime
	blockParentDirs := make(map[string]string)

	for index, prefix := range resolved.Prefixes {
		name := prefix.Pinned.Name
		volume := corev1.Volume{Name: fmt.Sprintf("rc-env-%d", index)}
		mount := corev1.VolumeMount{
			Name:      volume.Name,
			MountPath: runtime.EnvironmentMountPath(name),
			ReadOnly:  true,
		}
		isBlock := (prefix.Pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationClone ||
			prefix.Pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationReplay) &&
			prefix.Storage.VolumeModeOrDefault() == corev1.PersistentVolumeBlock

		switch prefix.Pinned.Materialization {
		case workspacesv1alpha1.EnvironmentMaterializationClone:
			// NOTICE: keep PVC.ReadOnly=false and enforce read-only on VolumeMount.
			volume.PersistentVolumeClaim = &corev1.PersistentVolumeClaimVolumeSource{
				ClaimName: prefix.Pinned.VolumeClaimName,
				ReadOnly:  false,
			}
		case workspacesv1alpha1.EnvironmentMaterializationImage:
			volume.Image = &corev1.ImageVolumeSource{
				Reference:  prefix.Pinned.Image,
				PullPolicy: corev1.PullIfNotPresent,
			}
			// The captured image holds the environment at its own path.
			mount.SubPath = strings.TrimPrefix(path.Join(podspec.EnvironmentRoot, name), "/")
		case workspacesv1alpha1.EnvironmentMaterializationReplay:
			// The replay initializer shares the runtime's mounts and writes
			// the volume.
			volume.PersistentVolumeClaim = &corev1.PersistentVolumeClaimVolumeSource{ClaimName: prefix.Pinned.VolumeClaimName}
			mount.ReadOnly = false

			resolved.Initializers = append(resolved.Initializers, WorkspaceInitializer{
				Name:  fmt.Sprintf("rc-env-replay-%d", index),
				Image: resolved.Image,
				Action: lifecycle.Action{Command: cliargs.New(runtime.Executable(), "env", "apply").
					String(processwire.EnvConfigFlag, runtime.EnvironmentConfigFile(EnvironmentReplayConfigKey(name))).
					String(processwire.EnvResultFlag, runtime.MountPath(path.Join(podspec.EnvironmentRoot, name, environmentReplayResult))).
					String(processwire.EnvMarkerFlag, runtime.MountPath(path.Join(podspec.EnvironmentRoot, name, environmentReplayMarker))).
					String(processwire.EnvPrefixFlag, runtime.EnvironmentMountPath(name)).
					Strings()},
			})
		default:
			return fmt.Errorf("WorkspaceEnvironment %s has unknown materialization %q", name, prefix.Pinned.Materialization)
		}

		resolved.Volumes = append(resolved.Volumes, volume)

		if isBlock {
			if runtime.OS() != corev1.Linux {
				return conditions.Block(
					ReasonIncompatibleRuntimeCapabilities,
					"WorkspaceEnvironment "+name+" uses Block volumeMode, which requires a Linux runtime",
				)
			}

			blockMount := blockmount.BlockMount{
				Name:          fmt.Sprintf("env-%d", index),
				PVCVolumeName: volume.Name,
				MountPath:     runtime.EnvironmentMountPath(name),
				RCKubeImage:   resolved.RCKubeImage,
				UID:           podspec.AgentUserID,
				GID:           podspec.AgentUserID,
				ReadOnly:      prefix.Pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationClone,
			}

			// TODO: mounting more than one Block-mode Prefix environment under
			// the same parent directory (/opt/rc/envs) emits duplicate
			// container VolumeMounts for that parent bridge. Support multiple
			// Block Prefix environments once mount-* sidecars can share one
			// Bidirectional bridge EmptyDir.
			parentDir := blockMount.ParentDir()
			previous, exists := blockParentDirs[parentDir]
			if exists {
				return conditions.Block(
					ReasonEnvironmentMountPathConflict,
					fmt.Sprintf(
						"WorkspaceEnvironments %s and %s both use Block volumeMode under %s; a Workspace supports at most one Block-mode Prefix environment",
						previous,
						name,
						parentDir,
					),
				)
			}

			blockParentDirs[parentDir] = name

			resolved.BlockMounts = append(resolved.BlockMounts, blockMount)

			continue
		}

		resolved.VolumeMounts = append(resolved.VolumeMounts, mount)
	}

	replays := lo.ContainsBy(resolved.Prefixes, func(prefix PrefixEnvironment) bool {
		return prefix.Pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationReplay
	})
	if replays && resolved.EnvToolsImage != "" {
		resolved.Volumes = append(resolved.Volumes, corev1.Volume{
			Name: EnvironmentToolsVolumeName,
			Image: &corev1.ImageVolumeSource{
				Reference:  resolved.EnvToolsImage,
				PullPolicy: corev1.PullIfNotPresent,
			},
		})
		// NOTICE: the env-tools image keeps its files under
		// EnvToolsDirectory, and an image volume mounts the image's root.
		resolved.VolumeMounts = append(resolved.VolumeMounts, corev1.VolumeMount{
			Name:      EnvironmentToolsVolumeName,
			MountPath: podspec.EnvToolsDirectory,
			SubPath:   strings.TrimPrefix(podspec.EnvToolsDirectory, "/"),
			ReadOnly:  true,
		})
	}

	resolved.Volumes = append(resolved.Volumes, corev1.Volume{
		Name: EnvironmentConfigVolumeName,
		ConfigMap: &corev1.ConfigMapVolumeSource{
			Name: EnvironmentConfigMapName(workspace),
		},
	})
	resolved.VolumeMounts = append(resolved.VolumeMounts, corev1.VolumeMount{
		Name:      EnvironmentConfigVolumeName,
		MountPath: runtime.EnvironmentConfigPath(),
		ReadOnly:  true,
	})
	resolved.activationFile = runtime.EnvironmentConfigFile(EnvironmentActivationKey)

	return nil
}

// ActivatedWorkspace returns workspace with the pins the runtime Pod is
// created with, without the environments that predate status.revisions:
// they record no activation.
func ActivatedWorkspace(workspace *workspacesv1alpha1.Workspace, resolved *ResolvedWorkspace) *workspacesv1alpha1.Workspace {
	byName := lo.SliceToMap(resolved.Environments, func(environment workspacesv1alpha1.WorkspaceEnvironment) (string, workspacesv1alpha1.WorkspaceEnvironment) {
		return environment.Name, environment
	})
	activated := workspace.DeepCopy()
	activated.Status.Environments = lo.Filter(resolved.PinEnvironments(workspace), func(pinned workspacesv1alpha1.PinnedEnvironment, _ int) bool {
		return len(byName[pinned.Name].Status.Revisions) > 0
	})

	return activated
}

// PinEnvironments returns the pins of workspace's environments: an existing
// pin is kept, the Home environment is pinned once its home exists, and
// every Prefix environment once it is resolved. Pins of environments no
// longer in spec.environments are dropped. The Home pin comes first and the
// Prefix pins follow spec.environments, so a pin recorded in a later pass
// does not reorder status.
func (resolved *ResolvedWorkspace) PinEnvironments(workspace *workspacesv1alpha1.Workspace) []workspacesv1alpha1.PinnedEnvironment {
	order := make(map[string]int, len(workspace.Spec.Environments))
	for index, entry := range workspace.Spec.Environments {
		order[entry.Name] = index
	}

	pins := lo.Filter(workspace.Status.Environments, func(pinned workspacesv1alpha1.PinnedEnvironment, _ int) bool {
		_, listed := order[pinned.Name]
		return listed
	})

	pinned := set.Of(lo.Map(pins, func(pin workspacesv1alpha1.PinnedEnvironment, _ int) string { return pin.Name })...)
	if resolved.Environment != "" && resolved.HomeClaimName != "" && !pinned.Contains(resolved.Environment) {
		pins = append(pins, workspacesv1alpha1.PinnedEnvironment{
			Name:            resolved.Environment,
			Revision:        resolved.Revision,
			Image:           resolved.Image,
			VolumeClaimName: resolved.HomeClaimName,
			Materialization: resolved.materialization,
		})
	}

	for _, prefix := range resolved.Prefixes {
		if !pinned.Contains(prefix.Pinned.Name) {
			pins = append(pins, prefix.Pinned)
		}
	}

	rank := func(pin workspacesv1alpha1.PinnedEnvironment) int {
		if pin.Name == resolved.Environment {
			return -1
		}

		return order[pin.Name]
	}
	slices.SortStableFunc(pins, func(left, right workspacesv1alpha1.PinnedEnvironment) int {
		return rank(left) - rank(right)
	})

	return pins
}

// EnvironmentConfigMapName names the ConfigMap that holds the activation
// and replay configs of a Workspace's environments.
func EnvironmentConfigMapName(workspace *workspacesv1alpha1.Workspace) string {
	return workspace.Name + "-environments"
}

// EnvironmentReplayConfigKey is the key of the builder config that
// replays a Prefix environment.
func EnvironmentReplayConfigKey(name string) string {
	return "replay-" + name + ".json"
}
