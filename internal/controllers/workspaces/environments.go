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
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/lifecycle"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/configvalue"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	// environmentActivationKey is the runtime activation file in the
	// environments ConfigMap of a Workspace.
	environmentActivationKey = "activation.json"
	// environmentConfigVolumeName mounts the environments ConfigMap.
	environmentConfigVolumeName = "rc-environments"
	// environmentToolsVolumeName mounts the env-tools image for replays.
	environmentToolsVolumeName = "rc-env-tools"
	// environmentReplayMarker and environmentReplayResult are written under
	// the mount path of a replayed environment: the marker once its replay
	// succeeded, and the result of the latest replay.
	environmentReplayMarker = ".rc/applied"
	environmentReplayResult = ".rc/apply-result.json"
	// environmentReplayHome is the scratch home of a replay, so steps that
	// write outside the prefix write nothing that the Workspace keeps.
	//
	// NOTICE: it is under /tmp because the runtime container's /tmp is its
	// own and is not a volume, so what a replay leaves there is gone with the
	// container; one directory per environment below it keeps replays apart.
	environmentReplayHome = "/tmp/rc-env"
	// environmentClaimPendingTimeout is how long the volume of a cloned or
	// replayed Prefix environment may stay Pending without a Warning event
	// before the Workspace reports it.
	environmentClaimPendingTimeout = 5 * time.Minute

	reasonEnvironmentNotReady = "EnvironmentNotReady"
	// reasonInvalidEnvironmentActivation reports pinned activations that do
	// not render, such as two Home environments or an invalid variable.
	reasonInvalidEnvironmentActivation = "InvalidEnvironmentActivation"
	reasonEnvironmentOSMismatch        = "EnvironmentOSMismatch"
	reasonMultipleHomeEnvironments     = "MultipleHomeEnvironments"
	reasonDefaultHomeEnvironment       = "DefaultHomeEnvironment"
	reasonEnvironmentMountPathConflict = "EnvironmentMountPathConflict"
	// reasonEnvironmentVolumePending reports the volume of a cloned or
	// replayed Prefix environment that has not bound in
	// environmentClaimPendingTimeout.
	reasonEnvironmentVolumePending   = "EnvironmentVolumePending"
	reasonEnvironmentRevisionMissing = "EnvironmentRevisionMissing"
	reasonInvalidEnvironmentSpec     = "InvalidEnvironmentSpec"
	reasonSystemReplayUnavailable    = "SystemReplayUnavailable"
)

// prefixEnvironment is a Prefix environment that a Workspace mounts.
type prefixEnvironment struct {
	pinned workspacesv1alpha1.PinnedEnvironment
	// sourceClaimName is the revision's PVC, which a Clone copies.
	sourceClaimName string
	storage         workspacesv1alpha1.PersistentStorageSpec
	// envSpec is the revision's EnvSpec, which a Replay applies. It is nil
	// when the revision stores none.
	envSpec *envspec.EnvSpec
}

// fetchEnvironments returns the WorkspaceEnvironment of every entry of
// spec.environments, in order.
func (r *WorkspaceReconciler) fetchEnvironments(ctx context.Context, workspace *workspacesv1alpha1.Workspace) ([]workspacesv1alpha1.WorkspaceEnvironment, error) {
	environments := make([]workspacesv1alpha1.WorkspaceEnvironment, 0, len(workspace.Spec.Environments))
	for _, entry := range workspace.Spec.Environments {
		environment := new(workspacesv1alpha1.WorkspaceEnvironment)

		err := r.Get(ctx, types.NamespacedName{Name: entry.Name, Namespace: workspace.Namespace}, environment)
		if err != nil {
			return nil, fmt.Errorf("get: %w", err)
		}

		environments = append(environments, *environment)
	}

	return environments, nil
}

// validateEnvironments reports why the environments of a Workspace cannot
// run together: an environment for another OS, more than one Home
// environment, or a default that names the Home environment, which is
// always active.
func validateEnvironments(workspace *workspacesv1alpha1.Workspace, os corev1.OSName, environments []workspacesv1alpha1.WorkspaceEnvironment) (string, string) {
	var homes []string

	for index, environment := range environments {
		platform, err := rcplatform.Resolve(rcplatform.Target{OS: environment.Spec.OS})
		if err != nil {
			return "UnsupportedOS", err.Error()
		}

		if platform.OS() != os {
			return reasonEnvironmentOSMismatch, fmt.Sprintf("WorkspaceEnvironment %s is for %s, but the Workspace runs %s", environment.Name, platform.OS(), os)
		}

		if environment.Spec.Scope == workspacesv1alpha1.EnvironmentScopePrefix {
			continue
		}

		homes = append(homes, environment.Name)
		if workspace.Spec.Environments[index].Default {
			return reasonDefaultHomeEnvironment, fmt.Sprintf("WorkspaceEnvironment %s is a Home environment, which is always active; only a Prefix environment can be the default", environment.Name)
		}
	}

	if len(homes) > 1 {
		return reasonMultipleHomeEnvironments, "A Workspace has at most one Home environment, but lists " + strings.Join(homes, ", ")
	}

	return "", ""
}

// environmentRevision returns the status.revisions entry of revision. An
// Environment that lists no revisions predates them; its current revision
// is described by the current fields of its status.
func environmentRevision(environment *workspacesv1alpha1.WorkspaceEnvironment, revision int64) (workspacesv1alpha1.EnvironmentRevision, bool) {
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

// resolveHomeEnvironment resolves the image, revision, and materialization
// of the Home environment. A Workspace whose runtime image is recorded keeps
// its pin; a new one takes the current revision: a Clone of its volume, or
// on Linux its captured image with the image's home as the seed.
func resolveHomeEnvironment(workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace, environment *workspacesv1alpha1.WorkspaceEnvironment) (string, string) {
	resolved.environment = environment.Name
	ready := meta.FindStatusCondition(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady)

	current, found := environmentRevision(environment, environment.Status.CurrentRevision)
	if ready == nil || ready.Status != metav1.ConditionTrue || !found {
		return reasonEnvironmentNotReady, "Referenced WorkspaceEnvironment is not ready"
	}

	os := resolved.runtime.OS()
	materialization := workspacesv1alpha1.EnvironmentMaterializationClone

	switch {
	case current.VolumeClaimName != "":
		resolved.sourceClaimName = current.VolumeClaimName
		resolved.sourceEnvironment = environment
	case os == corev1.Linux && current.Image != "":
		materialization = workspacesv1alpha1.EnvironmentMaterializationImage
	default:
		return reasonEnvironmentNotReady, fmt.Sprintf("WorkspaceEnvironment %s revision %d has no volume or image this Workspace can use", environment.Name, current.Revision)
	}

	resolved.storage = environment.Spec.Storage
	if workspace.Spec.Storage != nil && workspace.Spec.Storage.Size.Cmp(environment.Spec.Storage.Size) > 0 {
		resolved.storage.Size = workspace.Spec.Storage.Size.DeepCopy()
	}

	resolved.materialization = materialization
	if resolved.image == "" {
		resolved.image = homeImage(environment, current, os)
		resolved.revision = current.Revision

		return "", ""
	}

	if pinned, ok := lo.Find(workspace.Status.Environments, func(pinned workspacesv1alpha1.PinnedEnvironment) bool {
		return pinned.Name == environment.Name
	}); ok {
		resolved.revision = pinned.Revision
		resolved.materialization = lo.CoalesceOrEmpty(pinned.Materialization, workspacesv1alpha1.EnvironmentMaterializationClone)
	}

	resolved.outdated = resolved.revision != current.Revision || resolved.image != homeImage(environment, current, os)

	return "", ""
}

// checkSystemReplay reports SystemReplayUnavailable when the Home
// environment's revision changes the system but has no captured image that
// carries those changes. The system part of an EnvSpec comes from the
// revision's EnvSpec, or, for a revision without one, from the
// Environment's SystemChangesNeedImage condition while the revision is current.
//
// REVIEW: the environments design replays system on every start instead.
// An init container cannot do it, because its root filesystem is not the
// runtime container's. The runtime container could, before rc-kube serves,
// but it runs as the non-root Workspace user without privilege escalation
// or capabilities (runtimepolicy.ContainerSecurityContext), and rc-kube
// never starts as root. Replaying would mean starting the runtime as root
// and dropping to the Workspace user, which every process of the Workspace
// would then run under, so it is not granted here. Until an owner accepts
// that trade-off, such an Environment needs distribution.image.
func (r *WorkspaceReconciler) checkSystemReplay(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace, environment *workspacesv1alpha1.WorkspaceEnvironment) (string, string, error) {
	revision, found := environmentRevision(environment, resolved.revision)
	if !found || resolved.runtime.OS() != corev1.Linux || revision.Image != "" {
		return "", "", nil
	}

	changesSystem := false

	switch {
	case revision.EnvSpecRef != nil:
		spec, reason, message, err := r.fetchEnvSpec(ctx, workspace.Namespace, environment.Name, revision)
		if err != nil || reason != "" {
			return reason, message, err
		}

		changesSystem = spec.System != nil &&
			(len(spec.System.Packages) > 0 || len(spec.System.Layers) > 0) &&
			spec.System.PackageManager.OS() == envspec.OSLinux
	case revision.Revision == environment.Status.CurrentRevision:
		changesSystem = meta.IsStatusConditionTrue(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionSystemChangesNeedImage)
	}

	if !changesSystem {
		return "", "", nil
	}

	return reasonSystemReplayUnavailable, fmt.Sprintf("Revision %d of WorkspaceEnvironment %s changes the system, but has no captured image, and the Workspace runtime cannot replay system changes as a non-root user; set spec.distribution.image on the Environment so a captured image carries them", revision.Revision, environment.Name), nil
}

// resolvePrefixEnvironments pins every Prefix environment and chooses how
// the Workspace receives it, the first that the pinned revision offers: a
// ReadOnlyMany clone of its volume, its captured image as an image volume on
// Linux, or a replay of its EnvSpec into a volume of the Workspace.
func (r *WorkspaceReconciler) resolvePrefixEnvironments(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace, environments []workspacesv1alpha1.WorkspaceEnvironment) (string, string, error) {
	for index := range environments {
		environment := &environments[index]
		if environment.Spec.Scope != workspacesv1alpha1.EnvironmentScopePrefix {
			continue
		}

		claimName := volumeclaim.WorkspaceEnvironmentName(workspace.Name, environment.Name)

		pinned, isPinned := lo.Find(workspace.Status.Environments, func(pinned workspacesv1alpha1.PinnedEnvironment) bool {
			return pinned.Name == environment.Name
		})
		if !isPinned {
			pinned = workspacesv1alpha1.PinnedEnvironment{
				Name:     environment.Name,
				Revision: environment.Status.CurrentRevision,
			}
			// A volume created before the pin was recorded keeps the revision
			// it came from.
			claim := new(corev1.PersistentVolumeClaim)

			err := r.APIReader.Get(ctx, types.NamespacedName{Name: claimName, Namespace: workspace.Namespace}, claim)
			if err != nil && !errors.IsNotFound(err) {
				return "", "", fmt.Errorf("get Workspace environment PersistentVolumeClaim: %w", err)
			}

			if err == nil && metav1.IsControlledBy(claim, workspace) {
				revision, parseErr := strconv.ParseInt(claim.Annotations[workspaceRevisionAnnotation], 10, 64)
				if parseErr == nil {
					pinned.Revision = revision
				}
			}

			if pinned.Revision == 0 {
				return reasonEnvironmentNotReady, fmt.Sprintf("WorkspaceEnvironment %s has no revision yet", environment.Name), nil
			}
		}

		revision, found := environmentRevision(environment, pinned.Revision)
		if !found {
			return reasonEnvironmentRevisionMissing, fmt.Sprintf("Revision %d of WorkspaceEnvironment %s is not in its status.revisions", pinned.Revision, environment.Name), nil
		}

		if pinned.Materialization == "" {
			switch {
			case revision.VolumeClaimName != "":
				pinned.Materialization = workspacesv1alpha1.EnvironmentMaterializationClone
			case resolved.runtime.OS() == corev1.Linux && revision.Image != "":
				pinned.Materialization = workspacesv1alpha1.EnvironmentMaterializationImage
			case revision.EnvSpecRef != nil:
				pinned.Materialization = workspacesv1alpha1.EnvironmentMaterializationReplay
			default:
				return reasonEnvironmentNotReady, fmt.Sprintf("Revision %d of WorkspaceEnvironment %s has no volume, image, or EnvSpec this Workspace can use", revision.Revision, environment.Name), nil
			}

			if pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationImage {
				pinned.Image = revision.Image
			} else {
				pinned.VolumeClaimName = claimName
			}
		}

		var spec *envspec.EnvSpec

		if revision.EnvSpecRef != nil {
			var (
				reason, message string
				err             error
			)

			spec, reason, message, err = r.fetchEnvSpec(ctx, workspace.Namespace, environment.Name, revision)
			if err != nil || reason != "" {
				return reason, message, err
			}
			// The build placed overlays without mountPath in the directory
			// the Workspace mounts, and a replay must place them there too.
			placed, err := placePrefixEnvSpec(environment.Name, spec)
			if err != nil {
				return reasonEnvironmentMountPathConflict, fmt.Sprintf("WorkspaceEnvironment %s cannot be mounted: %v", environment.Name, err), nil
			}

			spec = placed
		}

		if pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationReplay && spec == nil {
			return reasonEnvironmentRevisionMissing, fmt.Sprintf("Revision %d of WorkspaceEnvironment %s stores no EnvSpec to replay", revision.Revision, environment.Name), nil
		}

		storage := environment.Spec.Storage
		if pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationClone {
			mode, err := r.prefixCloneMode(ctx, workspace, environment, pinned, revision.VolumeClaimName)
			if rej, ok := asPlanRejection(err); ok {
				return rej.Reason, rej.Message, nil
			}
			if err != nil {
				return "", "", err
			}

			storage.VolumeMode = &mode
		}

		resolved.prefixes = append(resolved.prefixes, prefixEnvironment{
			pinned:          pinned,
			sourceClaimName: revision.VolumeClaimName,
			storage:         storage,
			envSpec:         spec,
		})
	}

	return "", "", nil
}

// fetchEnvSpec reads the EnvSpec that a revision of environment stores.
func (r *WorkspaceReconciler) fetchEnvSpec(ctx context.Context, namespace, environment string, revision workspacesv1alpha1.EnvironmentRevision) (*envspec.EnvSpec, string, string, error) {
	configMap := new(corev1.ConfigMap)

	err := r.Get(ctx, types.NamespacedName{Name: revision.EnvSpecRef.Name, Namespace: namespace}, configMap)
	if err != nil {
		if errors.IsNotFound(err) {
			return nil, reasonEnvironmentRevisionMissing, fmt.Sprintf("The EnvSpec of revision %d of WorkspaceEnvironment %s is missing", revision.Revision, environment), nil
		}

		return nil, "", "", fmt.Errorf("get WorkspaceEnvironment EnvSpec ConfigMap: %w", err)
	}

	spec, err := envspec.ParseYAML([]byte(configMap.Data[workspacesv1alpha1.EnvironmentEnvSpecKey]))
	if err != nil {
		return nil, reasonInvalidEnvironmentSpec, fmt.Sprintf("The EnvSpec of revision %d of WorkspaceEnvironment %s is invalid: %v", revision.Revision, environment, err), nil
	}

	return spec, "", "", nil
}

// mountEnvironments adds the volumes, mounts, and replay initializers of
// the Prefix environments, and the environments ConfigMap with the
// activation file, to the runtime of a Workspace that lists environments.
func (resolved *resolvedWorkspace) mountEnvironments(workspace *workspacesv1alpha1.Workspace) error {
	if len(workspace.Spec.Environments) == 0 {
		return nil
	}

	runtime := resolved.runtime
	for index, prefix := range resolved.prefixes {
		name := prefix.pinned.Name
		volume := corev1.Volume{Name: fmt.Sprintf("rc-env-%d", index)}
		mount := corev1.VolumeMount{
			Name:      volume.Name,
			MountPath: runtime.EnvironmentMountPath(name),
			ReadOnly:  true,
		}

		switch prefix.pinned.Materialization {
		case workspacesv1alpha1.EnvironmentMaterializationClone:
			volume.PersistentVolumeClaim = &corev1.PersistentVolumeClaimVolumeSource{
				ClaimName: prefix.pinned.VolumeClaimName,
				ReadOnly:  true,
			}
		case workspacesv1alpha1.EnvironmentMaterializationImage:
			volume.Image = &corev1.ImageVolumeSource{
				Reference:  prefix.pinned.Image,
				PullPolicy: corev1.PullIfNotPresent,
			}
			// The captured image holds the environment at its own path.
			mount.SubPath = strings.TrimPrefix(path.Join(rcplatform.EnvironmentRoot, name), "/")
		case workspacesv1alpha1.EnvironmentMaterializationReplay:
			// The replay initializer shares the runtime's mounts and writes
			// the volume.
			volume.PersistentVolumeClaim = &corev1.PersistentVolumeClaimVolumeSource{ClaimName: prefix.pinned.VolumeClaimName}
			mount.ReadOnly = false

			resolved.initializers = append(resolved.initializers, workspaceInitializer{
				name:  fmt.Sprintf("rc-env-replay-%d", index),
				image: resolved.image,
				action: lifecycle.Action{Command: []string{
					runtime.Executable(),
					"env",
					"apply",
					"--" + processruntime.EnvConfigFlag,
					runtime.EnvironmentConfigFile(environmentReplayConfigKey(name)),
					"--" + processruntime.EnvResultFlag,
					runtime.MountPath(path.Join(rcplatform.EnvironmentRoot, name, environmentReplayResult)),
					"--" + processruntime.EnvMarkerFlag,
					runtime.MountPath(path.Join(rcplatform.EnvironmentRoot, name, environmentReplayMarker)),
					"--" + processruntime.EnvPrefixFlag,
					runtime.EnvironmentMountPath(name),
				}},
			})
		default:
			return fmt.Errorf("WorkspaceEnvironment %s has unknown materialization %q", name, prefix.pinned.Materialization)
		}

		resolved.volumes = append(resolved.volumes, volume)
		resolved.volumeMounts = append(resolved.volumeMounts, mount)
	}

	replays := lo.ContainsBy(resolved.prefixes, func(prefix prefixEnvironment) bool {
		return prefix.pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationReplay
	})
	if replays && resolved.envToolsImage != "" {
		resolved.volumes = append(resolved.volumes, corev1.Volume{
			Name: environmentToolsVolumeName,
			Image: &corev1.ImageVolumeSource{
				Reference:  resolved.envToolsImage,
				PullPolicy: corev1.PullIfNotPresent,
			},
		})
		// NOTICE: the env-tools image keeps its files under
		// EnvToolsDirectory, and an image volume mounts the image's root.
		resolved.volumeMounts = append(resolved.volumeMounts, corev1.VolumeMount{
			Name:      environmentToolsVolumeName,
			MountPath: rcplatform.EnvToolsDirectory,
			SubPath:   strings.TrimPrefix(rcplatform.EnvToolsDirectory, "/"),
			ReadOnly:  true,
		})
	}

	resolved.volumes = append(resolved.volumes, corev1.Volume{
		Name: environmentConfigVolumeName,
		ConfigMap: &corev1.ConfigMapVolumeSource{
			Name: environmentConfigMapName(workspace),
		},
	})
	resolved.volumeMounts = append(resolved.volumeMounts, corev1.VolumeMount{
		Name:      environmentConfigVolumeName,
		MountPath: runtime.EnvironmentConfigPath(),
		ReadOnly:  true,
	})
	resolved.activationFile = runtime.EnvironmentConfigFile(environmentActivationKey)

	return nil
}

// materializeEnvironments creates the volumes of the cloned and replayed
// Prefix environments and renders the environments ConfigMap: the runtime
// activation and the builder config of every replay. It runs before a
// runtime Pod is created, so the Pod's activation matches its mounts.
func (r *WorkspaceReconciler) materializeEnvironments(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace) (string, string, error) {
	if len(workspace.Spec.Environments) == 0 {
		return "", "", nil
	}

	err := r.createEnvironmentClaims(ctx, workspace, resolved)
	if err != nil {
		return "", "", err
	}

	return r.reconcileEnvironmentConfigMap(ctx, workspace, resolved)
}

// reconcileEnvironmentConfigMap renders the environments ConfigMap (the runtime
// activation and the builder config of every replay) and keeps it converged if
// deleted or drifted while the runtime Pod exists.
func (r *WorkspaceReconciler) reconcileEnvironmentConfigMap(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace) (string, string, error) {
	if len(workspace.Spec.Environments) == 0 {
		return "", "", nil
	}

	data := make(map[string]string, len(resolved.prefixes)+1)
	for _, prefix := range resolved.prefixes {
		if prefix.pinned.Materialization != workspacesv1alpha1.EnvironmentMaterializationReplay {
			continue
		}
		// TODO: replayed steps cannot read spec.buildSecretRefs, which would
		// have to be mounted into the replay initializer only, not into the
		// runtime it shares mounts with. Mount them once an initializer
		// can have mounts of its own.
		// On Linux the overlay tools come from the env-tools image at
		// builder.DefaultToolsDir.
		// TODO: Windows replay takes the overlay tools from PATH until a
		// Windows tools bundle exists (environments design, section 3).
		config, err := json.Marshal(builder.Config{
			EnvSpec: prefix.envSpec,
			Platform: envspec.PlatformSpec{
				OS:   envspec.OS(resolved.runtime.OS()),
				Arch: prefix.envSpec.Platform.Arch,
			},
			Only:        builder.ApplyPartUser,
			HomeDir:     resolved.runtime.MountPath(path.Join(environmentReplayHome, prefix.pinned.Name)),
			ToolDataDir: resolved.runtime.MountPath(path.Join(rcplatform.EnvironmentRoot, prefix.pinned.Name, builder.ToolDataDirName)),
		})
		if err != nil {
			return "", "", fmt.Errorf("encode replay config of WorkspaceEnvironment %s: %w", prefix.pinned.Name, err)
		}

		data[environmentReplayConfigKey(prefix.pinned.Name)] = string(config)
	}

	activation, err := buildRuntimeActivation(activatedWorkspace(workspace, resolved), resolved.environments, resolved.runtime.EnvironmentMountPath)
	switch {
	case stderrors.Is(err, errPinnedRevisionMissing):
		return reasonEnvironmentRevisionMissing, fmt.Sprintf("Could not render the environment activation: %v", err), nil
	case err != nil:
		return reasonInvalidEnvironmentActivation, fmt.Sprintf("Could not render the environment activation: %v", err), nil
	}

	encoded, err := json.Marshal(activation)
	if err != nil {
		return "", "", fmt.Errorf("encode Workspace runtime activation: %w", err)
	}

	data[environmentActivationKey] = string(encoded)

	configMap := &corev1.ConfigMap{Name: environmentConfigMapName(workspace), Namespace: workspace.Namespace}

	_, err = controllerutil.CreateOrUpdate(ctx, r.Client, configMap, func() error {
		configMap.Labels = map[string]string{workspaceManagedByLabel: workspace.Name}
		configMap.Data = data

		return controllerutil.SetControllerReference(workspace, configMap, r.Scheme)
	})
	if err != nil {
		return "", "", fmt.Errorf("render Workspace environments ConfigMap: %w", err)
	}

	return "", "", nil
}

// createEnvironmentClaims creates the volumes of the cloned and replayed
// Prefix environments of resolved unless they exist. The Workspace controller
// creates them with the home volume, once the pins they follow are recorded,
// so the volumes provision in parallel.
func (r *WorkspaceReconciler) createEnvironmentClaims(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace) error {
	for _, prefix := range resolved.prefixes {
		switch prefix.pinned.Materialization {
		case workspacesv1alpha1.EnvironmentMaterializationClone, workspacesv1alpha1.EnvironmentMaterializationReplay:
			err := r.createEnvironmentClaim(ctx, workspace, prefix)
			if err != nil {
				return err
			}
		case workspacesv1alpha1.EnvironmentMaterializationImage:
		}
	}

	return nil
}

// createEnvironmentClaim creates the volume of a cloned or replayed Prefix
// environment unless it exists. A clone is ReadWriteOnce: it belongs to one
// Workspace, whose runtime mounts it read-only, and block CSI drivers cannot
// provision a ReadOnlyMany file system. A replay starts empty and is filled
// by its initializer.
func (r *WorkspaceReconciler) createEnvironmentClaim(ctx context.Context, workspace *workspacesv1alpha1.Workspace, prefix prefixEnvironment) error {
	_, existing, err := volumeclaim.ResolveWorkspaceEnvironment(ctx, r.APIReader, workspace, workspace.Name, prefix.pinned.Name, prefix.pinned.VolumeClaimName)
	if err != nil {
		return fmt.Errorf("get Workspace environment PersistentVolumeClaim: %w", err)
	}

	if existing != nil {
		return nil
	}

	volumeMode := prefix.storage.VolumeModeOrDefault()

	claim := &corev1.PersistentVolumeClaim{
		Name:      prefix.pinned.VolumeClaimName,
		Namespace: workspace.Namespace,
		Labels:    map[string]string{workspaceManagedByLabel: workspace.Name},
		Annotations: map[string]string{
			workspaceRevisionAnnotation: strconv.FormatInt(prefix.pinned.Revision, 10),
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      prefix.storage.AccessModesOrDefault(),
			StorageClassName: storageClassNamePointer(prefix.storage.StorageClassName),
			VolumeMode:       &volumeMode,
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: prefix.storage.Size},
			},
		},
	}
	if prefix.pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationClone {
		claim.Spec.AccessModes = []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}
		claim.Spec.DataSource = &corev1.TypedLocalObjectReference{
			Kind: persistentVolumeClaimKind,
			Name: prefix.sourceClaimName,
		}
	}

	err = controllerutil.SetControllerReference(workspace, claim, r.Scheme)
	if err != nil {
		return fmt.Errorf("set Workspace owner on environment PersistentVolumeClaim: %w", err)
	}

	err = r.Create(ctx, claim)
	if err != nil && !errors.IsAlreadyExists(err) {
		return fmt.Errorf("create Workspace environment PersistentVolumeClaim: %w", err)
	}

	return nil
}

// checkEnvironmentClaims reports a volume of a cloned or replayed Prefix
// environment that is not bound and will not bind on its own: one with a
// Warning event, such as ProvisioningFailed, or one Pending for longer than
// environmentClaimPendingTimeout. pending reports whether any volume is not
// bound yet, so the caller polls for its events.
func (r *WorkspaceReconciler) checkEnvironmentClaims(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace) (string, string, bool, error) {
	pending := false

	for _, prefix := range resolved.prefixes {
		if prefix.pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationImage {
			continue
		}

		claim := new(corev1.PersistentVolumeClaim)

		err := r.APIReader.Get(ctx, types.NamespacedName{Name: prefix.pinned.VolumeClaimName, Namespace: workspace.Namespace}, claim)
		if err != nil { //nolint:nestif // legacy multi-step branch
			if errors.IsNotFound(err) {
				if prefix.pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationClone && prefix.sourceClaimName == "" {
					return workspacesv1alpha1.ReasonVolumeClaimLost, fmt.Sprintf("Volume %s of WorkspaceEnvironment %s is missing and its source revision PVC is unavailable; restore it or recreate the Workspace", prefix.pinned.VolumeClaimName, prefix.pinned.Name), false, nil
				}

				createErr := r.createEnvironmentClaim(ctx, workspace, prefix)
				if createErr != nil {
					if volumeclaim.IsConflict(createErr) {
						return workspacesv1alpha1.ReasonVolumeClaimConflict, createErr.Error(), false, nil
					}

					return "", "", false, createErr
				}

				pending = true

				continue
			}

			return "", "", false, fmt.Errorf("get Workspace environment PersistentVolumeClaim: %w", err)
		}

		if claim.Status.Phase == corev1.ClaimBound {
			continue
		}

		pending = true

		reason, message, err := persistentVolumeClaimFailure(ctx, r.Client, claim)
		if err != nil {
			return "", "", false, err
		}

		if reason != "" {
			return reason, fmt.Sprintf("Volume %s of WorkspaceEnvironment %s: %s", claim.Name, prefix.pinned.Name, message), true, nil
		}

		if !claim.CreationTimestamp.IsZero() && time.Since(claim.CreationTimestamp.Time) > environmentClaimPendingTimeout {
			return reasonEnvironmentVolumePending, fmt.Sprintf("Volume %s of WorkspaceEnvironment %s has been Pending for more than %s; check its StorageClass and events", claim.Name, prefix.pinned.Name, environmentClaimPendingTimeout), true, nil
		}
	}

	return "", "", pending, nil
}

// activatedWorkspace returns workspace with the pins the runtime Pod is
// created with, without the environments that predate status.revisions:
// they record no activation.
func activatedWorkspace(workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace) *workspacesv1alpha1.Workspace {
	byName := lo.SliceToMap(resolved.environments, func(environment workspacesv1alpha1.WorkspaceEnvironment) (string, workspacesv1alpha1.WorkspaceEnvironment) {
		return environment.Name, environment
	})
	activated := workspace.DeepCopy()
	activated.Status.Environments = lo.Filter(resolved.pinEnvironments(workspace), func(pinned workspacesv1alpha1.PinnedEnvironment, _ int) bool {
		return len(byName[pinned.Name].Status.Revisions) > 0
	})

	return activated
}

// pinEnvironments returns the pins of workspace's environments: an existing
// pin is kept, the Home environment is pinned once its home exists, and
// every Prefix environment once it is resolved. Pins of environments no
// longer in spec.environments are dropped.
func (resolved *resolvedWorkspace) pinEnvironments(workspace *workspacesv1alpha1.Workspace) []workspacesv1alpha1.PinnedEnvironment {
	listed := lo.SliceToMap(workspace.Spec.Environments, func(entry workspacesv1alpha1.WorkspaceEnvironmentReference) (string, bool) {
		return entry.Name, true
	})
	pins := lo.Filter(workspace.Status.Environments, func(pinned workspacesv1alpha1.PinnedEnvironment, _ int) bool {
		return listed[pinned.Name]
	})

	pinned := lo.SliceToMap(pins, func(pin workspacesv1alpha1.PinnedEnvironment) (string, bool) { return pin.Name, true })
	if resolved.environment != "" && resolved.homeClaimName != "" && !pinned[resolved.environment] {
		pins = append(pins, workspacesv1alpha1.PinnedEnvironment{
			Name:            resolved.environment,
			Revision:        resolved.revision,
			Image:           resolved.image,
			VolumeClaimName: resolved.homeClaimName,
			Materialization: resolved.materialization,
		})
	}

	for _, prefix := range resolved.prefixes {
		if !pinned[prefix.pinned.Name] {
			pins = append(pins, prefix.pinned)
		}
	}

	return pins
}

// environmentConfigMapName names the ConfigMap that holds the activation
// and replay configs of a Workspace's environments.
func environmentConfigMapName(workspace *workspacesv1alpha1.Workspace) string {
	return workspace.Name + "-environments"
}

// environmentReplayConfigKey is the key of the builder config that
// replays a Prefix environment.
func environmentReplayConfigKey(name string) string {
	return "replay-" + name + ".json"
}

// A clone must use the actual mode of its owned source, even if defaults
// changed since the revision was committed. Never provision on a missing read.
func cloneSourceMode(ctx context.Context, reader client.Reader, env *workspacesv1alpha1.WorkspaceEnvironment, name string) (configvalue.Decision[corev1.PersistentVolumeMode], error) {
	var unset configvalue.Decision[corev1.PersistentVolumeMode]
	if name == "" {
		return unset, permanentRejection(workspacesv1alpha1.ReasonVolumeClaimLost, "Environment revision has no source PVC")
	}

	claim := new(corev1.PersistentVolumeClaim)
	err := reader.Get(ctx, client.ObjectKey{Namespace: env.Namespace, Name: name}, claim)
	if errors.IsNotFound(err) {
		return unset, retryableRejection(reasonEnvironmentNotReady, fmt.Sprintf("Waiting for source PVC %s of WorkspaceEnvironment %s", name, env.Name))
	}
	if err != nil {
		return unset, fmt.Errorf("get source PVC %s: %w", name, err)
	}

	err = volumeclaim.CheckOwner(claim, env)
	if err != nil {
		return unset, permanentRejection(workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error())
	}

	if claim.Status.Phase == corev1.ClaimLost || !claim.DeletionTimestamp.IsZero() {
		return unset, permanentRejection(workspacesv1alpha1.ReasonVolumeClaimLost, fmt.Sprintf("Source PVC %s is lost or terminating", name))
	}

	mode := ptr.Deref(claim.Spec.VolumeMode, corev1.PersistentVolumeFilesystem)
	if expected := env.Spec.Storage.VolumeMode; expected != nil && *expected != mode {
		return unset, permanentRejection(workspacesv1alpha1.ReasonVolumeClaimConflict, fmt.Sprintf("Source PVC %s volumeMode=%s conflicts with requested volumeMode=%s", name, mode, *expected))
	}

	return configvalue.Of(mode, configvalue.SourceInherited), nil
}

func (r *WorkspaceReconciler) prefixCloneMode(ctx context.Context, ws *workspacesv1alpha1.Workspace, env *workspacesv1alpha1.WorkspaceEnvironment, pin workspacesv1alpha1.PinnedEnvironment, source string) (corev1.PersistentVolumeMode, error) {
	_, claim, err := volumeclaim.ResolveWorkspaceEnvironment(ctx, r.APIReader, ws, ws.Name, env.Name, pin.VolumeClaimName)
	if volumeclaim.IsConflict(err) {
		return "", permanentRejection(workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error())
	}
	if err != nil {
		return "", err
	}
	if claim != nil {
		return ptr.Deref(claim.Spec.VolumeMode, corev1.PersistentVolumeFilesystem), nil
	}
	if source == "" {
		return "", permanentRejection(workspacesv1alpha1.ReasonVolumeClaimLost, fmt.Sprintf("Volume %s of WorkspaceEnvironment %s is missing and its source revision PVC is unavailable; restore it or recreate the Workspace", pin.VolumeClaimName, pin.Name))
	}

	decision, err := cloneSourceMode(ctx, r.APIReader, env, source)

	return decision.ToValue(), err
}
