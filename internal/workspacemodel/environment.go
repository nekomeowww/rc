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

package workspacemodel

import (
	"context"
	"fmt"
	"strconv"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	reasonEnvironmentMountPathConflict = "EnvironmentMountPathConflict"
	reasonEnvironmentRevisionMissing   = "EnvironmentRevisionMissing"
	reasonInvalidEnvironmentSpec       = "InvalidEnvironmentSpec"
	reasonSystemReplayUnavailable      = "SystemReplayUnavailable"
)

// EnvironmentQuery reads source revisions and verifies existing volume pins
// against the API server. It never writes or chooses a controller retry policy.
type EnvironmentQuery struct {
	Reader     client.Reader
	LiveReader client.Reader
}

// ResolveRuntimeInputs returns the platform, image and pinned environment
// inputs for a Workspace. On rejection only ImageDriftCondition is valid.
// Its nil result means no drift has been established yet.
func (q EnvironmentQuery) ResolveRuntimeInputs(ctx context.Context, workspace *workspacesv1alpha1.Workspace, mgrCfg workspaceobj.ReconciledManagerConfig) (*workspaceobj.RuntimePlan, error) {
	resolved, err := workspaceobj.PlanPlatform(workspace, mgrCfg)
	if err != nil {
		return resolved, err
	}

	if resolved.Runtime.OS() == rcplatform.Darwin {
		return resolved, nil
	}

	environments, err := q.fetchEnvironments(ctx, workspace)
	if err != nil {
		if errors.IsNotFound(err) {
			return resolved, workspaceobj.RetryableRejection("EnvironmentNotFound", "Referenced WorkspaceEnvironment does not exist")
		}

		return nil, fmt.Errorf("get WorkspaceEnvironment: %w", err)
	}

	if reason, message := workspaceobj.ValidateEnvironments(workspace, resolved.Runtime.OS(), environments); reason != "" {
		return resolved, workspaceobj.PermanentRejection(reason, message)
	}

	resolved.Environments = environments
	if home, ok := lo.Find(environments, func(environment workspacesv1alpha1.WorkspaceEnvironment) bool {
		return environment.Spec.Scope != workspacesv1alpha1.EnvironmentScopePrefix
	}); ok {
		if reason, message := workspaceobj.ResolveHomeEnvironment(workspace, resolved, &home); reason != "" {
			return resolved, workspaceobj.RetryableRejection(reason, message)
		}

		reason, message, err := q.checkSystemReplay(ctx, workspace, resolved, &home)
		if err != nil {
			return nil, err
		}

		if reason != "" {
			return resolved, workspaceobj.PermanentRejection(reason, message)
		}
	} else {
		err := q.resolveWithoutEnvironment(ctx, workspace, resolved)
		if err != nil {
			return resolved, err
		}
	}

	if resolved.Image == "" {
		return resolved, workspaceobj.PermanentRejection(workspaceobj.ReasonImageRequired, "Workspace runtime image is empty")
	}

	reason, message, err := q.resolvePrefixEnvironments(ctx, workspace, resolved, environments)
	if err != nil {
		return nil, err
	}

	if reason != "" {
		if reason == workspaceobj.ReasonEnvironmentNotReady {
			return resolved, workspaceobj.RetryableRejection(reason, message)
		}

		return resolved, workspaceobj.PermanentRejection(reason, message)
	}

	return resolved, nil
}

// ResolveHomeClaims reads the live Home and, only for a new clone, its source.
// A recorded missing Home must reach lost-volume or archive recovery.
func (q EnvironmentQuery) ResolveHomeClaims(ctx context.Context, ws *workspacesv1alpha1.Workspace, selection *workspaceobj.RuntimePlan) (workspaceobj.HomeClaims, error) {
	var claims workspaceobj.HomeClaims
	if selection.Runtime.OS() == rcplatform.Darwin {
		return claims, nil
	}

	name, home, err := volumeclaim.Resolve(ctx, q.LiveReader, ws, volumeclaim.WorkspaceHome, 0, ws.Status.HomeVolumeClaimName)
	if err != nil {
		if volumeclaim.IsConflict(err) {
			return claims, err
		}

		return claims, fmt.Errorf("get Workspace home PersistentVolumeClaim: %w", err)
	}

	claims.Name, claims.Existing = name, home
	if home == nil && selection.SourceClaimName != "" && workspaceobj.NeedsHomeProvisioning(ws) {
		claims.CloneSource, err = GetCloneSource(ctx, q.LiveReader, selection.SourceEnvironment, selection.SourceClaimName)
		if err != nil {
			return workspaceobj.HomeClaims{}, err
		}
	}

	return claims, nil
}

// fetchEnvironments returns the WorkspaceEnvironment of every entry of
// spec.environments, in order.
func (q EnvironmentQuery) fetchEnvironments(ctx context.Context, workspace *workspacesv1alpha1.Workspace) ([]workspacesv1alpha1.WorkspaceEnvironment, error) {
	environments := make([]workspacesv1alpha1.WorkspaceEnvironment, 0, len(workspace.Spec.Environments))
	for _, entry := range workspace.Spec.Environments {
		environment := new(workspacesv1alpha1.WorkspaceEnvironment)

		err := q.Reader.Get(ctx, types.NamespacedName{Name: entry.Name, Namespace: workspace.Namespace}, environment)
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
func (q EnvironmentQuery) checkSystemReplay(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.RuntimePlan, environment *workspacesv1alpha1.WorkspaceEnvironment) (string, string, error) {
	revision, found := workspaceobj.EnvironmentRevision(environment, resolved.Revision)
	if !found || resolved.Runtime.OS() != corev1.Linux || revision.Image != "" {
		return "", "", nil
	}

	changesSystem := false

	switch {
	case revision.EnvSpecRef != nil:
		spec, reason, message, err := q.fetchEnvSpec(ctx, workspace.Namespace, environment.Name, revision)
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
// clone of its volume mounted read-only, its captured image as an image volume on
// Linux, or a replay of its EnvSpec into a volume of the Workspace.
func (q EnvironmentQuery) resolvePrefixEnvironments(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.RuntimePlan, environments []workspacesv1alpha1.WorkspaceEnvironment) (string, string, error) {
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

			err := q.LiveReader.Get(ctx, types.NamespacedName{Name: claimName, Namespace: workspace.Namespace}, claim)
			if err != nil && !errors.IsNotFound(err) {
				return "", "", fmt.Errorf("get Workspace environment PersistentVolumeClaim: %w", err)
			}

			if err == nil && metav1.IsControlledBy(claim, workspace) {
				revision, parseErr := strconv.ParseInt(claim.Annotations[workspaceobj.WorkspaceRevisionAnnotation], 10, 64)
				if parseErr == nil {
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
			pinned.Materialization = workspaceobj.SelectPrefixMaterialization(revision, resolved.Runtime.OS())
			if pinned.Materialization == "" {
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

			spec, reason, message, err = q.fetchEnvSpec(ctx, workspace.Namespace, environment.Name, revision)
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

		storage := environment.Spec.Storage
		switch pinned.Materialization {
		case workspacesv1alpha1.EnvironmentMaterializationImage:
			// The image is mounted directly, without a PVC.
		case workspacesv1alpha1.EnvironmentMaterializationReplay:
			if spec == nil {
				return reasonEnvironmentRevisionMissing, fmt.Sprintf("Revision %d of WorkspaceEnvironment %s stores no EnvSpec to replay", revision.Revision, environment.Name), nil
			}
		case workspacesv1alpha1.EnvironmentMaterializationClone:
			// An existing clone keeps its own mode even when the source
			// revision has disappeared or the Environment defaults changed.
			_, claim, err := volumeclaim.ResolveWorkspaceEnvironment(ctx, q.LiveReader, workspace, workspace.Name, environment.Name, pinned.VolumeClaimName)
			if volumeclaim.IsConflict(err) {
				return workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error(), nil
			}
			if err != nil {
				return "", "", err
			}
			if claim == nil {
				if revision.VolumeClaimName == "" {
					return workspacesv1alpha1.ReasonVolumeClaimLost, fmt.Sprintf("Volume %s of WorkspaceEnvironment %s is missing and its source revision PVC is unavailable; restore it or recreate the Workspace", pinned.VolumeClaimName, pinned.Name), nil
				}

				claim, err = GetCloneSource(ctx, q.LiveReader, environment, revision.VolumeClaimName)
				if rej, ok := workspaceobj.AsPlanRejection(err); ok {
					return rej.Reason, rej.Message, nil
				}
				if err != nil {
					return "", "", err
				}
			}

			storage.VolumeMode = new(ptr.Deref(claim.Spec.VolumeMode, corev1.PersistentVolumeFilesystem))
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
func (q EnvironmentQuery) fetchEnvSpec(ctx context.Context, namespace, environment string, revision workspacesv1alpha1.EnvironmentRevision) (*envspec.EnvSpec, string, string, error) {
	configMap := new(corev1.ConfigMap)

	err := q.Reader.Get(ctx, types.NamespacedName{Name: revision.EnvSpecRef.Name, Namespace: namespace}, configMap)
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

// resolveWithoutEnvironment resolves a Workspace without a Home environment:
// a blank Workspace, or one cloned through the removed spec.environmentRef.
func (q EnvironmentQuery) resolveWithoutEnvironment(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.RuntimePlan) error {
	home, revision, err := q.fetchLegacyClonedHome(ctx, workspace)
	if err != nil {
		return err
	}

	if home != nil {
		// NOTICE: a Workspace cloned through the removed spec.environmentRef
		// keeps its home and the image captured at creation. The home does
		// not record the Environment's name, so the clone stays unpinned.
		// Remove this path once no Workspace created before
		// spec.environments, whose home lacks workspaceEnvironmentAnnotation,
		// remains.
		resolved.Revision = revision
		if resolved.Image == "" {
			resolved.Image = home.Annotations[workspaceobj.WorkspaceImageAnnotation]
		}

		return nil
	}

	return workspaceobj.PlanBlankWorkspace(workspace, resolved)
}

// fetchLegacyClonedHome returns the Workspace's recorded home and the
// Environment revision it was cloned from, or nil when the Workspace has no
// recorded home or the home did not come from an Environment.
func (q EnvironmentQuery) fetchLegacyClonedHome(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (*corev1.PersistentVolumeClaim, int64, error) {
	if workspace.Status.HomeVolumeClaimName == "" {
		return nil, 0, nil
	}

	home := new(corev1.PersistentVolumeClaim)

	key := types.NamespacedName{Name: workspace.Status.HomeVolumeClaimName, Namespace: workspace.Namespace}

	err := q.LiveReader.Get(ctx, key, home)
	if err != nil {
		if errors.IsNotFound(err) {
			return nil, 0, nil
		}

		return nil, 0, fmt.Errorf("get Workspace home PersistentVolumeClaim: %w", err)
	}

	revision, err := strconv.ParseInt(home.Annotations[workspaceobj.WorkspaceRevisionAnnotation], 10, 64)
	if err != nil || revision == 0 || !metav1.IsControlledBy(home, workspace) {
		return nil, 0, nil //nolint:nilerr // unowned or unannotated home PVC is treated as absent
	}

	return home, revision, nil
}
