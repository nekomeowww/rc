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
	"time"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/internal/models/environmentclaims"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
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
	// reasonInvalidEnvironmentActivation reports pinned activations that do
	// not render, such as two Home environments or an invalid variable.
	reasonInvalidEnvironmentActivation = "InvalidEnvironmentActivation"
	reasonEnvironmentMountPathConflict = "EnvironmentMountPathConflict"
	// reasonEnvironmentVolumePending reports the volume of a cloned or
	// replayed Prefix environment that has not bound in
	// environmentClaimPendingTimeout.
	reasonEnvironmentVolumePending   = "EnvironmentVolumePending"
	reasonEnvironmentRevisionMissing = "EnvironmentRevisionMissing"
	reasonInvalidEnvironmentSpec     = "InvalidEnvironmentSpec"
	reasonSystemReplayUnavailable    = "SystemReplayUnavailable"
)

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
func (r *WorkspaceReconciler) checkSystemReplay(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace, environment *workspacesv1alpha1.WorkspaceEnvironment) (string, string, error) {
	revision, found := workspaceobj.EnvironmentRevision(environment, resolved.Revision)
	if !found || resolved.Runtime.OS() != corev1.Linux || revision.Image != "" {
		return "", "", nil
	}

	changesSystem := false

	switch {
	case revision.EnvSpecRef != nil:
		spec, reason, message, err := r.fetchEnvSpec(ctx, workspace.Namespace, environment.Name, revision)
		if err != nil || reason != "" {
			return reason, message, err
		}

		changesSystem = workspaceobj.NeedsCapturedSystemImage(environment, &revision, spec)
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
func (r *WorkspaceReconciler) resolvePrefixEnvironments(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace, environments []workspacesv1alpha1.WorkspaceEnvironment) (string, string, error) {
	session := reconcilex.NewSession(ctx, r.kube())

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
			claim, err := environmentclaims.FindOneLive(session, workspace.Namespace, claimName)
			if err != nil {
				return "", "", fmt.Errorf("get Workspace environment PersistentVolumeClaim: %w", err)
			}

			if claim != nil && metav1.IsControlledBy(claim, workspace) {
				if revision, ok := environmentclaims.Revision(claim); ok {
					pinned.Revision = revision
				}
			}

			if pinned.Revision == 0 {
				return workspaceobj.ReasonEnvironmentNotReady, fmt.Sprintf("WorkspaceEnvironment %s has no revision yet", environment.Name), nil
			}
		}

		revision, found := workspaceobj.EnvironmentRevision(environment, pinned.Revision)
		if !found {
			return reasonEnvironmentRevisionMissing, fmt.Sprintf("Revision %d of WorkspaceEnvironment %s is not in its status.revisions", pinned.Revision, environment.Name), nil
		}

		if pinned.Materialization == "" {
			switch {
			case revision.VolumeClaimName != "":
				pinned.Materialization = workspacesv1alpha1.EnvironmentMaterializationClone
			case resolved.Runtime.OS() == corev1.Linux && revision.Image != "":
				pinned.Materialization = workspacesv1alpha1.EnvironmentMaterializationImage
			case revision.EnvSpecRef != nil:
				pinned.Materialization = workspacesv1alpha1.EnvironmentMaterializationReplay
			default:
				return workspaceobj.ReasonEnvironmentNotReady, fmt.Sprintf("Revision %d of WorkspaceEnvironment %s has no volume, image, or EnvSpec this Workspace can use", revision.Revision, environment.Name), nil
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
			placed, err := workspaceobj.PlacePrefixEnvSpec(environment.Name, spec)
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
			_, existing, err := environmentclaims.FindOnePrefixLiveOf(session, workspace, environment.Name, pinned.VolumeClaimName)
			if volumeclaim.IsConflict(err) {
				return workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error(), nil
			}
			if err != nil {
				return "", "", err
			}

			var mode corev1.PersistentVolumeMode

			switch {
			case existing != nil:
				mode = environmentclaims.VolumeMode(existing)
			case revision.VolumeClaimName == "":
				return workspacesv1alpha1.ReasonVolumeClaimLost, fmt.Sprintf("Volume %s of WorkspaceEnvironment %s is missing and its source revision PVC is unavailable; restore it or recreate the Workspace", pinned.VolumeClaimName, pinned.Name), nil
			default:
				sourceClaim, err := environmentclaims.FindOneLive(session, environment.Namespace, revision.VolumeClaimName)
				if err != nil {
					return "", "", fmt.Errorf("get source PVC %s: %w", revision.VolumeClaimName, err)
				}

				mode, err = environmentclaims.ValidateCloneSource(environment, revision.VolumeClaimName, sourceClaim, workspaceDependencyRequeue)
				if condErr, ok := stderrors.AsType[*reconcilex.ConditionError](err); ok {
					return condErr.Reason, condErr.Message, nil
				}
				if err != nil {
					return "", "", err
				}
			}

			storage.VolumeMode = &mode
		}

		resolved.Prefixes = append(resolved.Prefixes, workspaceobj.PrefixEnvironment{
			Pinned:          pinned,
			SourceClaimName: revision.VolumeClaimName,
			Storage:         storage,
			EnvSpec:         spec,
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

// materializeEnvironments creates the volumes of the cloned and replayed
// Prefix environments and renders the environments ConfigMap: the runtime
// activation and the builder config of every replay. It runs before a
// runtime Pod is created, so the Pod's activation matches its mounts.
func (r *WorkspaceReconciler) materializeEnvironments(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace) (string, string, error) {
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
func (r *WorkspaceReconciler) reconcileEnvironmentConfigMap(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace) (string, string, error) {
	if len(workspace.Spec.Environments) == 0 {
		return "", "", nil
	}

	data := make(map[string]string, len(resolved.Prefixes)+1)
	for _, prefix := range resolved.Prefixes {
		if prefix.Pinned.Materialization != workspacesv1alpha1.EnvironmentMaterializationReplay {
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
			EnvSpec: prefix.EnvSpec,
			Platform: envspec.PlatformSpec{
				OS:   envspec.OS(resolved.Runtime.OS()),
				Arch: prefix.EnvSpec.Platform.Arch,
			},
			Only:        builder.ApplyPartUser,
			HomeDir:     resolved.Runtime.MountPath(path.Join(environmentReplayHome, prefix.Pinned.Name)),
			ToolDataDir: resolved.Runtime.MountPath(path.Join(rcplatform.EnvironmentRoot, prefix.Pinned.Name, builder.ToolDataDirName)),
		})
		if err != nil {
			return "", "", fmt.Errorf("encode replay config of WorkspaceEnvironment %s: %w", prefix.Pinned.Name, err)
		}

		data[workspaceobj.EnvironmentReplayConfigKey(prefix.Pinned.Name)] = string(config)
	}

	activation, err := workspaceobj.BuildRuntimeActivation(workspaceobj.ActivatedWorkspace(workspace, resolved), resolved.Environments, resolved.Runtime.EnvironmentMountPath)
	switch {
	case stderrors.Is(err, workspaceobj.ErrPinnedRevisionMissing):
		return reasonEnvironmentRevisionMissing, fmt.Sprintf("Could not render the environment activation: %v", err), nil
	case err != nil:
		return reasonInvalidEnvironmentActivation, fmt.Sprintf("Could not render the environment activation: %v", err), nil
	}

	encoded, err := json.Marshal(activation)
	if err != nil {
		return "", "", fmt.Errorf("encode Workspace runtime activation: %w", err)
	}

	data[workspaceobj.EnvironmentActivationKey] = string(encoded)

	configMap := &corev1.ConfigMap{Name: workspaceobj.EnvironmentConfigMapName(workspace), Namespace: workspace.Namespace}

	_, err = controllerutil.CreateOrUpdate(ctx, r.Client, configMap, func() error {
		configMap.Labels = map[string]string{workspaceobj.WorkspaceManagedByLabel: workspace.Name}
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
func (r *WorkspaceReconciler) createEnvironmentClaims(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace) error {
	for _, prefix := range resolved.Prefixes {
		switch prefix.Pinned.Materialization {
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
func (r *WorkspaceReconciler) createEnvironmentClaim(ctx context.Context, workspace *workspacesv1alpha1.Workspace, prefix workspaceobj.PrefixEnvironment) error {
	session := reconcilex.NewSession(ctx, r.kube())

	_, existing, err := environmentclaims.FindOnePrefixLiveOf(session, workspace, prefix.Pinned.Name, prefix.Pinned.VolumeClaimName)
	if err != nil {
		return fmt.Errorf("get Workspace environment PersistentVolumeClaim: %w", err)
	}

	if existing != nil {
		return nil
	}

	claim := environmentclaims.NewPrefix(workspace, environmentclaims.PrefixInputs{
		Name:            prefix.Pinned.VolumeClaimName,
		Revision:        prefix.Pinned.Revision,
		Materialization: prefix.Pinned.Materialization,
		SourceClaimName: prefix.SourceClaimName,
		Storage:         prefix.Storage,
	})

	err = environmentclaims.Create(session, workspace, claim)
	if err != nil && !errors.IsAlreadyExists(err) {
		return err
	}

	return nil
}

// checkEnvironmentClaims reports a volume of a cloned or replayed Prefix
// environment that is not bound and will not bind on its own: one with a
// Warning event, such as ProvisioningFailed, or one Pending for longer than
// environmentClaimPendingTimeout. pending reports whether any volume is not
// bound yet, so the caller polls for its events.
func (r *WorkspaceReconciler) checkEnvironmentClaims(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace) (string, string, bool, error) {
	session := reconcilex.NewSession(ctx, r.kube())
	pending := false

	for _, prefix := range resolved.Prefixes {
		if prefix.Pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationImage {
			continue
		}

		claim, err := environmentclaims.FindOneLive(session, workspace.Namespace, prefix.Pinned.VolumeClaimName)
		if err != nil {
			return "", "", false, fmt.Errorf("get Workspace environment PersistentVolumeClaim: %w", err)
		}

		if claim == nil {
			if prefix.Pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationClone && prefix.SourceClaimName == "" {
				return workspacesv1alpha1.ReasonVolumeClaimLost, fmt.Sprintf("Volume %s of WorkspaceEnvironment %s is missing and its source revision PVC is unavailable; restore it or recreate the Workspace", prefix.Pinned.VolumeClaimName, prefix.Pinned.Name), false, nil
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

		if environmentclaims.IsBound(claim) {
			continue
		}

		pending = true

		reason, message, err := volumeclaim.FailureReason(ctx, r.Client, claim)
		if err != nil {
			return "", "", false, err
		}

		if reason != "" {
			return reason, fmt.Sprintf("Volume %s of WorkspaceEnvironment %s: %s", claim.Name, prefix.Pinned.Name, message), true, nil
		}

		if !claim.CreationTimestamp.IsZero() && time.Since(claim.CreationTimestamp.Time) > environmentClaimPendingTimeout {
			return reasonEnvironmentVolumePending, fmt.Sprintf("Volume %s of WorkspaceEnvironment %s has been Pending for more than %s; check its StorageClass and events", claim.Name, prefix.Pinned.Name, environmentClaimPendingTimeout), true, nil
		}
	}

	return "", "", pending, nil
}
