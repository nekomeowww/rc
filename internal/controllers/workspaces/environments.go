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
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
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
	reasonSystemReplayUnavailable    = "SystemReplayUnavailable"
)

// reconcileEnvironmentConfigMap renders the environments ConfigMap (the runtime
// activation and the builder config of every replay) and keeps it converged if
// deleted or drifted while the runtime Pod exists.
func (r *WorkspaceReconciler) reconcileEnvironmentConfigMap(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.RuntimePodInputs) (string, string, error) {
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
func (r *WorkspaceReconciler) createEnvironmentClaims(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.RuntimePodInputs) error {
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
	_, existing, err := volumeclaim.ResolveWorkspaceEnvironment(ctx, r.APIReader, workspace, workspace.Name, prefix.Pinned.Name, prefix.Pinned.VolumeClaimName)
	if err != nil {
		return fmt.Errorf("get Workspace environment PersistentVolumeClaim: %w", err)
	}

	if existing != nil {
		return nil
	}

	volumeMode := prefix.Storage.VolumeModeOrDefault()

	claim := &corev1.PersistentVolumeClaim{
		Name:      prefix.Pinned.VolumeClaimName,
		Namespace: workspace.Namespace,
		Labels:    map[string]string{workspaceobj.WorkspaceManagedByLabel: workspace.Name},
		Annotations: map[string]string{
			workspaceobj.WorkspaceRevisionAnnotation: strconv.FormatInt(prefix.Pinned.Revision, 10),
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      prefix.Storage.AccessModesOrDefault(),
			StorageClassName: workspaceobj.StorageClassNamePointer(prefix.Storage.StorageClassName),
			VolumeMode:       &volumeMode,
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: prefix.Storage.Size},
			},
		},
	}
	if prefix.Pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationClone {
		claim.Spec.AccessModes = []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}
		claim.Spec.DataSource = &corev1.TypedLocalObjectReference{
			Kind: workspaceobj.PersistentVolumeClaimKind,
			Name: prefix.SourceClaimName,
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
func (r *WorkspaceReconciler) checkEnvironmentClaims(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.RuntimePodInputs) (string, string, bool, error) {
	pending := false

	for _, prefix := range resolved.Prefixes {
		if prefix.Pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationImage {
			continue
		}

		claim := new(corev1.PersistentVolumeClaim)

		err := r.APIReader.Get(ctx, types.NamespacedName{Name: prefix.Pinned.VolumeClaimName, Namespace: workspace.Namespace}, claim)
		if err != nil { //nolint:nestif // legacy multi-step branch
			if errors.IsNotFound(err) {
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
			return reason, fmt.Sprintf("Volume %s of WorkspaceEnvironment %s: %s", claim.Name, prefix.Pinned.Name, message), true, nil
		}

		if !claim.CreationTimestamp.IsZero() && time.Since(claim.CreationTimestamp.Time) > environmentClaimPendingTimeout {
			return reasonEnvironmentVolumePending, fmt.Sprintf("Volume %s of WorkspaceEnvironment %s has been Pending for more than %s; check its StorageClass and events", claim.Name, prefix.Pinned.Name, environmentClaimPendingTimeout), true, nil
		}
	}

	return "", "", pending, nil
}
