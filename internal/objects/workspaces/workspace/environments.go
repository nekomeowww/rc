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

package workspace

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"strings"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/internal/models/environmentclaims"
	"github.com/nekomeowww/rc/internal/models/homeclaims"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	// environmentClaimPendingTimeout is how long the volume of a cloned or
	// replayed Prefix environment may stay Pending without a Warning event
	// before the Workspace reports it.
	environmentClaimPendingTimeout = 5 * time.Minute
	missingPrefixClaimFormat       = "Volume %s of WorkspaceEnvironment %s is missing and its source revision PVC is unavailable; restore it or recreate the Workspace"
)

// ResolveEnvironments reads all referenced WorkspaceEnvironments, resolves the
// Home environment (or legacy/blank fallback), and pins every Prefix
// environment along with its materialization mode and clone volumeMode.
// It performs only read queries and in-memory validation (zero writes).
func (ws *Workspace) ResolveEnvironments(ctx context.Context, kube client.Reader) error {
	if !ws.UsesHomePVC() {
		return nil
	}

	raw, resolved := ws.Raw, ws.Plan

	environments := make([]workspacesv1alpha1.WorkspaceEnvironment, 0, len(raw.Spec.Environments))
	for _, entry := range raw.Spec.Environments {
		key := types.NamespacedName{Name: entry.Name, Namespace: raw.Namespace}

		environment, err := requireCached[workspacesv1alpha1.WorkspaceEnvironment](
			ctx, kube, key, workspaceobj.ReasonEnvironmentNotFound, "Referenced WorkspaceEnvironment does not exist",
		)
		if err != nil {
			return err
		}

		environments = append(environments, *environment)
	}

	if reason, message := workspaceobj.ValidateEnvironments(raw, resolved.Runtime.OS(), environments); reason != "" {
		return conditions.Block(reason, message)
	}

	resolved.Environments = environments

	err := ws.resolveHomeOrBlankEnvironment(ctx, kube, environments)
	if err != nil {
		return err
	}
	if resolved.Image == "" {
		return conditions.Block(workspaceobj.ReasonImageRequired, "Workspace runtime image is empty")
	}

	if resolved.SourceClaimName != "" && resolved.SourceEnvironment != nil && !homeclaims.RecoverableFromArchive(raw) {
		sourceClaim, findErr := getCachedClaim(ctx, kube, resolved.SourceEnvironment.Namespace, resolved.SourceClaimName)
		if findErr != nil {
			return fmt.Errorf("get source PVC %s: %w", resolved.SourceClaimName, findErr)
		}

		err = ws.pinCloneSourceNode(ctx, kube, resolved.SourceEnvironment.Name, sourceClaim)
		if err != nil {
			return err
		}
	}

	for index := range environments {
		environment := &environments[index]
		if environment.Spec.Scope != workspacesv1alpha1.EnvironmentScopePrefix {
			continue
		}

		prefix, err := ws.resolvePrefixEnvironment(ctx, kube, environment)
		if err != nil {
			return err
		}

		resolved.Prefixes = append(resolved.Prefixes, *prefix)
	}

	return nil
}

func (ws *Workspace) resolvePrefixEnvironment(
	ctx context.Context, kube client.Reader,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
) (*workspaceobj.PrefixEnvironment, error) {
	raw, resolved := ws.Raw, ws.Plan
	claimName := volumeclaim.WorkspaceEnvironmentName(raw.Name, environment.Name)

	pinned, isPinned := lo.Find(raw.Status.Environments, func(p workspacesv1alpha1.PinnedEnvironment) bool {
		return p.Name == environment.Name
	})
	if !isPinned {
		pinned = workspacesv1alpha1.PinnedEnvironment{Name: environment.Name, Revision: environment.Status.CurrentRevision}

		// A volume created before the pin was recorded keeps the revision it came from.
		claim, err := getCachedClaim(ctx, kube, raw.Namespace, claimName)
		if err != nil {
			return nil, fmt.Errorf("get Workspace environment PersistentVolumeClaim: %w", err)
		}
		if claim != nil && metav1.IsControlledBy(claim, raw) {
			if revision, ok := environmentclaims.Revision(claim); ok {
				pinned.Revision = revision
			}
		}
		if pinned.Revision == 0 {
			return nil, conditions.Block(workspaceobj.ReasonEnvironmentNotReady, "WorkspaceEnvironment "+environment.Name+" has no revision yet")
		}
	}

	revision, found := workspaceobj.EnvironmentRevision(environment, pinned.Revision)
	if !found {
		return nil, conditions.Block(workspaceobj.ReasonEnvironmentRevisionMissing, fmt.Sprintf("Revision %d of WorkspaceEnvironment %s is not in its status.revisions", pinned.Revision, environment.Name))
	}

	if reason, message := workspaceobj.ResolvePrefixMaterialization(&pinned, revision, resolved.Runtime.OS(), claimName); reason != "" {
		return nil, conditions.Block(reason, message)
	}

	var spec *envspec.EnvSpec
	if revision.EnvSpecRef != nil {
		fetched, err := fetchEnvSpec(ctx, kube, raw.Namespace, environment.Name, revision)
		if err != nil {
			return nil, err
		}

		// The build placed overlays without mountPath in the directory the
		// Workspace mounts, and a replay must place them there too.
		spec, err = workspaceobj.PlacePrefixEnvSpec(environment.Name, fetched)
		if err != nil {
			return nil, conditions.Block(workspaceobj.ReasonEnvironmentMountPathConflict, fmt.Sprintf("WorkspaceEnvironment %s cannot be mounted: %v", environment.Name, err))
		}
	}
	if pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationReplay && spec == nil {
		return nil, conditions.Block(workspaceobj.ReasonEnvironmentRevisionMissing, fmt.Sprintf("Revision %d of WorkspaceEnvironment %s stores no EnvSpec to replay", revision.Revision, environment.Name))
	}

	storage := environment.Spec.Storage

	switch pinned.Materialization {
	case workspacesv1alpha1.EnvironmentMaterializationClone:
		mode, err := ws.resolvePrefixCloneMode(ctx, kube, environment, pinned, revision)
		if err != nil {
			return nil, err
		}

		storage.VolumeMode = &mode
	case workspacesv1alpha1.EnvironmentMaterializationReplay:
		_, existing, err := findPrefixClaim(ctx, kube, raw, environment.Name, pinned.VolumeClaimName)
		if err != nil {
			if volumeclaim.IsConflict(err) {
				return nil, conditions.Block(workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error())
			}

			return nil, err
		}
		if existing != nil {
			mode := environmentclaims.VolumeMode(existing)
			storage.VolumeMode = &mode
		}
	case workspacesv1alpha1.EnvironmentMaterializationImage:
		// Image-backed environments have no PVC to reconcile.
	}

	return &workspaceobj.PrefixEnvironment{
		Pinned:          pinned,
		SourceClaimName: revision.VolumeClaimName,
		Storage:         storage,
		EnvSpec:         spec,
	}, nil
}

func (ws *Workspace) resolvePrefixCloneMode(
	ctx context.Context, kube client.Reader,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	pinned workspacesv1alpha1.PinnedEnvironment,
	revision workspacesv1alpha1.EnvironmentRevision,
) (corev1.PersistentVolumeMode, error) {
	_, existing, err := findPrefixClaim(ctx, kube, ws.Raw, environment.Name, pinned.VolumeClaimName)
	if err != nil {
		if volumeclaim.IsConflict(err) {
			return "", conditions.Block(workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error())
		}

		return "", err
	}

	var (
		mode        corev1.PersistentVolumeMode
		sourceClaim *corev1.PersistentVolumeClaim
	)

	switch {
	case existing != nil:
		mode = environmentclaims.VolumeMode(existing)
		if revision.VolumeClaimName != "" {
			sourceClaim, err = getCachedClaim(ctx, kube, environment.Namespace, revision.VolumeClaimName)
			if err != nil {
				return "", fmt.Errorf("get source PVC %s: %w", revision.VolumeClaimName, err)
			}
		}
	case revision.VolumeClaimName == "":
		return "", conditions.Block(workspacesv1alpha1.ReasonVolumeClaimLost, fmt.Sprintf(missingPrefixClaimFormat, pinned.VolumeClaimName, pinned.Name))
	default:
		sourceClaim, err = getCachedClaim(ctx, kube, environment.Namespace, revision.VolumeClaimName)
		if err != nil {
			return "", fmt.Errorf("get source PVC %s: %w", revision.VolumeClaimName, err)
		}

		mode, err = environmentclaims.ValidateCloneSource(environment, revision.VolumeClaimName, sourceClaim)
		if err != nil {
			return "", err
		}
	}

	err = ws.pinCloneSourceNode(ctx, kube, environment.Name, sourceClaim)
	if err != nil {
		return "", err
	}

	return mode, nil
}

// ConfigMapAccess reads and creates the ConfigMaps a Workspace controls, with
// the reads of the controller's own writes. The Workspace controller backs it
// with its reconcilex pass, so a ConfigMap one pass created is read by the
// next pass before the cache shows it.
type ConfigMapAccess interface {
	// GetConfigMap reads key from the cache, including a ConfigMap this
	// controller created and the cache does not show yet. It returns nil when
	// the ConfigMap does not exist.
	GetConfigMap(key client.ObjectKey) (*corev1.ConfigMap, error)
	// Create makes the reconciled Workspace the controller owner of child and
	// creates it.
	Create(child client.Object) error
}

// SyncEnvironmentConfigMap renders the environments ConfigMap (runtime
// activation and replay builder configs) and keeps it converged without
// issuing writes when unchanged. It reads and creates the ConfigMap through
// access and patches a ConfigMap that differs from the plan through kube.
func (ws *Workspace) SyncEnvironmentConfigMap(ctx context.Context, kube client.Client, access ConfigMapAccess) error {
	raw, resolved := ws.Raw, ws.Plan
	if len(raw.Spec.Environments) == 0 {
		return nil
	}

	data := make(map[string]string, len(resolved.Prefixes)+1)
	for _, prefix := range resolved.Prefixes {
		if prefix.Pinned.Materialization != workspacesv1alpha1.EnvironmentMaterializationReplay {
			continue
		}

		config, err := json.Marshal(workspaceobj.NewEnvironmentReplayConfig(prefix, resolved.Runtime))
		if err != nil {
			return fmt.Errorf("encode replay config of WorkspaceEnvironment %s: %w", prefix.Pinned.Name, err)
		}

		data[workspaceobj.EnvironmentReplayConfigKey(prefix.Pinned.Name)] = string(config)
	}

	activation, err := workspaceobj.BuildRuntimeActivation(
		workspaceobj.ActivatedWorkspace(raw, resolved),
		resolved.Environments,
		resolved.Runtime.EnvironmentMountPath,
	)
	if err != nil {
		if stderrors.Is(err, workspaceobj.ErrPinnedRevisionMissing) {
			return conditions.Block(workspaceobj.ReasonEnvironmentRevisionMissing, fmt.Sprintf("Could not render the environment activation: %v", err))
		}

		return conditions.Block(workspaceobj.ReasonInvalidEnvironmentActivation, fmt.Sprintf("Could not render the environment activation: %v", err))
	}

	encoded, err := json.Marshal(activation)
	if err != nil {
		return fmt.Errorf("encode Workspace runtime activation: %w", err)
	}

	data[workspaceobj.EnvironmentActivationKey] = string(encoded)

	key := client.ObjectKey{Namespace: raw.Namespace, Name: workspaceobj.EnvironmentConfigMapName(raw)}
	labels := map[string]string{archiveobj.WorkspaceManagedByLabel: raw.Name}

	current, err := access.GetConfigMap(key)
	if err != nil {
		return fmt.Errorf("get Workspace environments ConfigMap: %w", err)
	}

	if current == nil {
		err = access.Create(&corev1.ConfigMap{
			Name:      key.Name,
			Namespace: key.Namespace,
			Labels:    labels,
			Data:      data,
		})
		if err != nil {
			return fmt.Errorf("create Workspace environments ConfigMap: %w", err)
		}

		return nil
	}

	desired := current.DeepCopy()
	desired.Labels = labels
	desired.Data = data

	err = controllerutil.SetControllerReference(raw, desired, kube.Scheme())
	if err != nil {
		return fmt.Errorf("render Workspace environments ConfigMap: %w", err)
	}

	if equality.Semantic.DeepEqual(current, desired) {
		return nil
	}

	// NOTICE: the data must follow the plan, which Pass.Apply does not sync,
	// so the patch goes through the raw client. It carries no optimistic
	// lock: the Workspace is the only writer of the ConfigMap, and a patch
	// computed from a copy the cache has not refreshed still converges on a
	// later pass.
	err = kube.Patch(ctx, desired, client.MergeFrom(current))
	if err != nil {
		return fmt.Errorf("patch Workspace environments ConfigMap: %w", err)
	}

	return nil
}

// CreateEnvironmentClaims creates the volumes of every cloned or replayed
// Prefix environment unless they already exist, so they provision in parallel
// with the home volume once pins are recorded.
func (ws *Workspace) CreateEnvironmentClaims(ctx context.Context, kube client.Client) error {
	for _, prefix := range ws.Plan.VolumeBackedPrefixes() {
		_, existing, err := findPrefixClaim(ctx, kube, ws.Raw, prefix.Pinned.Name, prefix.Pinned.VolumeClaimName)
		if err != nil {
			return fmt.Errorf("get Workspace environment PersistentVolumeClaim: %w", err)
		}
		if existing != nil {
			continue
		}

		err = createPrefixClaim(ctx, kube, ws.Raw, prefix)
		if err != nil {
			return err
		}
	}

	return nil
}

// CheckEnvironmentClaims ensures every cloned or replayed Prefix environment
// volume exists, recreating a missing volume when its source is still
// available, and checks its binding while the Workspace Pod starts. It returns
// a BlockedError for a lost, conflicting, or failing volume. recheckAt is when a
// volume that is still Pending must be reported as stuck; the PVC watch
// reports every other change.
func (ws *Workspace) CheckEnvironmentClaims(ctx context.Context, kube client.Client, now time.Time) (time.Time, error) {
	raw := ws.Raw

	var recheckAt time.Time

	for _, prefix := range ws.Plan.VolumeBackedPrefixes() {
		claim, err := getCachedClaim(ctx, kube, raw.Namespace, prefix.Pinned.VolumeClaimName)
		if err != nil {
			return time.Time{}, fmt.Errorf("get Workspace environment PersistentVolumeClaim: %w", err)
		}

		if claim == nil {
			if prefix.Pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationClone && prefix.SourceClaimName == "" {
				return time.Time{}, conditions.Block(
					workspacesv1alpha1.ReasonVolumeClaimLost,
					fmt.Sprintf(missingPrefixClaimFormat, prefix.Pinned.VolumeClaimName, prefix.Pinned.Name),
				)
			}

			_, existing, err := findPrefixClaim(ctx, kube, raw, prefix.Pinned.Name, prefix.Pinned.VolumeClaimName)
			if err != nil {
				if volumeclaim.IsConflict(err) {
					return time.Time{}, conditions.Block(workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error())
				}

				return time.Time{}, fmt.Errorf("get Workspace environment PersistentVolumeClaim: %w", err)
			}

			if existing == nil {
				err = createPrefixClaim(ctx, kube, raw, prefix)
				if err != nil {
					return time.Time{}, err
				}
			}

			continue
		}

		if environmentclaims.IsBound(claim) {
			continue
		}

		reason, message, err := volumeclaim.FailureReason(ctx, kube, claim)
		if err != nil {
			return time.Time{}, err
		}
		if reason != "" {
			return time.Time{}, conditions.Block(reason, fmt.Sprintf("Volume %s of WorkspaceEnvironment %s: %s", claim.Name, prefix.Pinned.Name, message))
		}

		if claim.CreationTimestamp.IsZero() {
			continue
		}

		stuckAt := claim.CreationTimestamp.Add(environmentClaimPendingTimeout)
		if !now.Before(stuckAt) {
			return time.Time{}, conditions.Block(
				workspaceobj.ReasonEnvironmentVolumePending,
				fmt.Sprintf("Volume %s of WorkspaceEnvironment %s has been Pending for more than %s; check its StorageClass and events", claim.Name, prefix.Pinned.Name, environmentClaimPendingTimeout),
			)
		}

		if recheckAt.IsZero() || stuckAt.Before(recheckAt) {
			recheckAt = stuckAt
		}
	}

	return recheckAt, nil
}

func (ws *Workspace) resolveHomeOrBlankEnvironment(ctx context.Context, kube client.Reader, environments []workspacesv1alpha1.WorkspaceEnvironment) error {
	raw, resolved := ws.Raw, ws.Plan

	homeEnv, ok := lo.Find(environments, func(e workspacesv1alpha1.WorkspaceEnvironment) bool {
		return e.Spec.Scope != workspacesv1alpha1.EnvironmentScopePrefix
	})
	if !ok {
		// Blank Workspace, or a legacy Workspace cloned through the removed
		// spec.environmentRef whose home PVC carries revision/image annotations
		// without WorkspaceEnvironmentAnnotation.
		if raw.Status.HomeVolumeClaimName != "" && ws.Home != nil && ws.Home.Name == raw.Status.HomeVolumeClaimName && metav1.IsControlledBy(ws.Home, raw) {
			if revision, hasRev := homeclaims.Revision(ws.Home); hasRev && revision != 0 {
				resolved.Revision = revision
				if resolved.Image == "" {
					resolved.Image = homeclaims.Image(ws.Home)
				}

				return nil
			}
		}

		return workspaceobj.PlanBlankWorkspace(raw, resolved)
	}

	if reason, message := workspaceobj.ResolveHomeEnvironment(raw, resolved, &homeEnv); reason != "" {
		return conditions.Block(reason, message)
	}

	// REVIEW: the environments design replays system on every start instead.
	// An init container cannot do it, because its root filesystem is not the
	// runtime container's. The runtime container runs as the non-root
	// Workspace user without privilege escalation or capabilities, so a
	// Linux Home revision that changes the system needs a captured image.
	revision, found := workspaceobj.EnvironmentRevision(&homeEnv, resolved.Revision)
	if !found || resolved.Runtime.OS() != corev1.Linux || revision.Image != "" {
		return nil
	}

	changesSystem := false

	switch {
	case revision.EnvSpecRef != nil:
		spec, err := fetchEnvSpec(ctx, kube, raw.Namespace, homeEnv.Name, revision)
		if err != nil {
			return err
		}

		changesSystem = workspaceobj.NeedsCapturedSystemImage(&homeEnv, &revision, spec)
	case revision.Revision == homeEnv.Status.CurrentRevision:
		changesSystem = meta.IsStatusConditionTrue(homeEnv.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionSystemChangesNeedImage)
	}

	if changesSystem {
		return conditions.Block(
			workspaceobj.ReasonSystemReplayUnavailable,
			fmt.Sprintf("Revision %d of WorkspaceEnvironment %s changes the system, but has no captured image, and the Workspace runtime cannot replay system changes as a non-root user; set spec.distribution.image on the Environment so a captured image carries them", revision.Revision, homeEnv.Name),
		)
	}

	return nil
}

func createPrefixClaim(ctx context.Context, kube client.Client, raw *workspacesv1alpha1.Workspace, prefix workspaceobj.PrefixEnvironment) error {
	claim := environmentclaims.NewPrefix(raw, environmentclaims.PrefixInputs{
		Name:            prefix.Pinned.VolumeClaimName,
		Revision:        prefix.Pinned.Revision,
		Materialization: prefix.Pinned.Materialization,
		SourceClaimName: prefix.SourceClaimName,
		Storage:         prefix.Storage,
	})

	// NOTICE: raw create, with no expectation. The name is deterministic and
	// AlreadyExists counts as success, so a stale cache cannot create it twice.
	// Candidate to move to Pass.Create.
	err := environmentclaims.Create(ctx, kube, raw, claim)
	if err != nil && !apierrors.IsAlreadyExists(err) {
		return err
	}

	return nil
}

func fetchEnvSpec(ctx context.Context, kube client.Reader, namespace, environment string, revision workspacesv1alpha1.EnvironmentRevision) (*envspec.EnvSpec, error) {
	key := types.NamespacedName{Name: revision.EnvSpecRef.Name, Namespace: namespace}

	configMap, err := requireCached[corev1.ConfigMap](
		ctx, kube, key, workspaceobj.ReasonEnvironmentRevisionMissing,
		fmt.Sprintf("The EnvSpec of revision %d of WorkspaceEnvironment %s is missing", revision.Revision, environment),
	)
	if err != nil {
		return nil, err
	}

	spec, err := envspec.ParseYAML([]byte(configMap.Data[workspacesv1alpha1.EnvironmentEnvSpecKey]))
	if err != nil {
		return nil, conditions.Block(
			workspaceobj.ReasonInvalidEnvironmentSpec,
			fmt.Sprintf("The EnvSpec of revision %d of WorkspaceEnvironment %s is invalid: %v", revision.Revision, environment, err),
		)
	}

	return spec, nil
}

func (ws *Workspace) pinCloneSourceNode(
	ctx context.Context, kube client.Reader,
	envName string,
	sourceClaim *corev1.PersistentVolumeClaim,
) error {
	if sourceClaim == nil || !environmentclaims.IsBound(sourceClaim) {
		return nil
	}

	selectedNode := strings.TrimSpace(sourceClaim.Annotations[volumeclaim.SelectedNodeAnnotation])
	if selectedNode == "" {
		return nil
	}

	storageClassName := ptr.Deref(sourceClaim.Spec.StorageClassName, "")
	if storageClassName == "" {
		return nil
	}

	class, err := getCached[storagev1.StorageClass](ctx, kube, types.NamespacedName{Name: storageClassName})
	if err != nil {
		return fmt.Errorf("get StorageClass %s for clone source PVC %s: %w", storageClassName, sourceClaim.Name, err)
	}

	if class == nil || !volumeclaim.IsNodeLocalCloneStorageClass(class) {
		return nil
	}

	if ws.Plan.PinnedCloneNode != "" && ws.Plan.PinnedCloneNode != selectedNode {
		return conditions.Block(
			workspaceobj.ReasonEnvironmentNodeConflict,
			fmt.Sprintf(
				"Cloned WorkspaceEnvironments %s (node %s) and %s (node %s) use node-local storage on different nodes and cannot be scheduled onto the same node",
				ws.Plan.PinnedCloneNodeSource,
				ws.Plan.PinnedCloneNode,
				envName,
				selectedNode,
			),
		)
	}

	if ws.Plan.PinnedCloneNode == "" {
		ws.Plan.PinnedCloneNode = selectedNode
		ws.Plan.PinnedCloneNodeSource = envName
	}

	return nil
}

// findPrefixClaim resolves the volume of a Prefix environment from the
// informer cache. It returns a *volumeclaim.ConflictError when the claim is
// not controlled by the Workspace or is terminating.
func findPrefixClaim(
	ctx context.Context, kube client.Reader,
	raw *workspacesv1alpha1.Workspace,
	envName string,
	recordedName string,
) (string, *corev1.PersistentVolumeClaim, error) {
	return volumeclaim.ResolveWorkspaceEnvironment(ctx, kube, raw, raw.Name, envName, recordedName)
}
