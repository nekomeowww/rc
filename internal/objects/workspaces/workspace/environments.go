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
	"encoding/json"
	stderrors "errors"
	"fmt"
	"iter"
	"path"
	"strings"
	"time"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/internal/models/environmentclaims"
	"github.com/nekomeowww/rc/internal/models/homeclaims"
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
	// selectedNodeAnnotation is the standard Kubernetes PVC annotation written
	// by kube-scheduler when binding a WaitForFirstConsumer volume to a node.
	selectedNodeAnnotation = "volume.kubernetes.io/selected-node"
)

// VolumeBackedPrefixes yields every PrefixEnvironment in resolved whose
// materialization requires a PersistentVolumeClaim (Clone or Replay).
func VolumeBackedPrefixes(resolved *workspaceobj.ResolvedWorkspace) iter.Seq[workspaceobj.PrefixEnvironment] {
	return func(yield func(workspaceobj.PrefixEnvironment) bool) {
		if resolved == nil {
			return
		}

		for _, prefix := range resolved.Prefixes {
			if prefix.Pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationImage {
				continue
			}
			if !yield(prefix) {
				return
			}
		}
	}
}

// ResolveEnvironments reads all referenced WorkspaceEnvironments, resolves the
// Home environment (or legacy/blank fallback), and pins every Prefix
// environment along with its materialization mode and clone volumeMode.
// It performs only read queries and in-memory validation (zero writes).
func (ws *Workspace) ResolveEnvironments(session reconcilex.Session) error {
	if ws.IsDarwin() {
		return nil
	}

	raw, resolved := ws.Raw, ws.Plan

	environments := make([]workspacesv1alpha1.WorkspaceEnvironment, 0, len(raw.Spec.Environments))
	for _, entry := range raw.Spec.Environments {
		key := types.NamespacedName{Name: entry.Name, Namespace: raw.Namespace}

		environment, err := session.Kube().RequireCached[*workspacesv1alpha1.WorkspaceEnvironment](
			session, key, workspaceobj.ReasonEnvironmentNotFound, "Referenced WorkspaceEnvironment does not exist", workspaceobj.DefaultDependencyRequeue,
		)
		if err != nil {
			return err
		}

		environments = append(environments, *environment)
	}

	if reason, message := workspaceobj.ValidateEnvironments(raw, resolved.Runtime.OS(), environments); reason != "" {
		return reconcilex.PermanentRejection(reason, message)
	}

	resolved.Environments = environments

	err := ws.resolveHomeOrBlankEnvironment(session, environments)
	if err != nil {
		return err
	}
	if resolved.Image == "" {
		return reconcilex.PermanentRejection(workspaceobj.ReasonImageRequired, "Workspace runtime image is empty")
	}

	var pinnedNodeEnv string
	if resolved.SourceClaimName != "" && resolved.SourceEnvironment != nil {
		sourceClaim, findErr := environmentclaims.FindOneLive(session, resolved.SourceEnvironment.Namespace, resolved.SourceClaimName)
		if findErr != nil {
			return fmt.Errorf("get source PVC %s: %w", resolved.SourceClaimName, findErr)
		}

		err = ws.pinCloneSourceNode(session, resolved.SourceEnvironment.Name, sourceClaim, &pinnedNodeEnv)
		if err != nil {
			return err
		}
	}

	for index := range environments {
		environment := &environments[index]
		if environment.Spec.Scope != workspacesv1alpha1.EnvironmentScopePrefix {
			continue
		}

		prefix, err := ws.resolvePrefixEnvironment(session, environment, &pinnedNodeEnv)
		if err != nil {
			return err
		}

		resolved.Prefixes = append(resolved.Prefixes, prefix)
	}

	return nil
}

func (ws *Workspace) resolvePrefixEnvironment(
	session reconcilex.Session,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	pinnedNodeEnv *string,
) (workspaceobj.PrefixEnvironment, error) {
	raw, resolved := ws.Raw, ws.Plan
	claimName := volumeclaim.WorkspaceEnvironmentName(raw.Name, environment.Name)

	pinned, isPinned := lo.Find(raw.Status.Environments, func(p workspacesv1alpha1.PinnedEnvironment) bool {
		return p.Name == environment.Name
	})
	if !isPinned {
		pinned = workspacesv1alpha1.PinnedEnvironment{Name: environment.Name, Revision: environment.Status.CurrentRevision}

		// A volume created before the pin was recorded keeps the revision it came from.
		claim, err := environmentclaims.FindOneLive(session, raw.Namespace, claimName)
		if err != nil {
			return workspaceobj.PrefixEnvironment{}, fmt.Errorf("get Workspace environment PersistentVolumeClaim: %w", err)
		}
		if claim != nil && metav1.IsControlledBy(claim, raw) {
			if revision, ok := environmentclaims.Revision(claim); ok {
				pinned.Revision = revision
			}
		}
		if pinned.Revision == 0 {
			return workspaceobj.PrefixEnvironment{}, reconcilex.RetryableRejection(workspaceobj.ReasonEnvironmentNotReady, fmt.Sprintf("WorkspaceEnvironment %s has no revision yet", environment.Name), workspaceobj.DefaultDependencyRequeue)
		}
	}

	revision, found := workspaceobj.EnvironmentRevision(environment, pinned.Revision)
	if !found {
		return workspaceobj.PrefixEnvironment{}, reconcilex.PermanentRejection(workspaceobj.ReasonEnvironmentRevisionMissing, fmt.Sprintf("Revision %d of WorkspaceEnvironment %s is not in its status.revisions", pinned.Revision, environment.Name))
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
			return workspaceobj.PrefixEnvironment{}, reconcilex.RetryableRejection(workspaceobj.ReasonEnvironmentNotReady, fmt.Sprintf("Revision %d of WorkspaceEnvironment %s has no volume, image, or EnvSpec this Workspace can use", revision.Revision, environment.Name), workspaceobj.DefaultDependencyRequeue)
		}

		if pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationImage {
			pinned.Image = revision.Image
		} else {
			pinned.VolumeClaimName = claimName
		}
	}

	var spec *envspec.EnvSpec
	if revision.EnvSpecRef != nil {
		fetched, err := fetchEnvSpec(session, raw.Namespace, environment.Name, revision)
		if err != nil {
			return workspaceobj.PrefixEnvironment{}, err
		}

		// The build placed overlays without mountPath in the directory the
		// Workspace mounts, and a replay must place them there too.
		spec, err = workspaceobj.PlacePrefixEnvSpec(environment.Name, fetched)
		if err != nil {
			return workspaceobj.PrefixEnvironment{}, reconcilex.PermanentRejection(workspaceobj.ReasonEnvironmentMountPathConflict, fmt.Sprintf("WorkspaceEnvironment %s cannot be mounted: %v", environment.Name, err))
		}
	}
	if pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationReplay && spec == nil {
		return workspaceobj.PrefixEnvironment{}, reconcilex.PermanentRejection(workspaceobj.ReasonEnvironmentRevisionMissing, fmt.Sprintf("Revision %d of WorkspaceEnvironment %s stores no EnvSpec to replay", revision.Revision, environment.Name))
	}

	storage := environment.Spec.Storage
	if pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationClone {
		mode, err := ws.resolvePrefixCloneMode(session, environment, pinned, revision, pinnedNodeEnv)
		if err != nil {
			return workspaceobj.PrefixEnvironment{}, err
		}

		storage.VolumeMode = &mode
	}

	return workspaceobj.PrefixEnvironment{
		Pinned:          pinned,
		SourceClaimName: revision.VolumeClaimName,
		Storage:         storage,
		EnvSpec:         spec,
	}, nil
}

func (ws *Workspace) resolvePrefixCloneMode(
	session reconcilex.Session,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	pinned workspacesv1alpha1.PinnedEnvironment,
	revision workspacesv1alpha1.EnvironmentRevision,
	pinnedNodeEnv *string,
) (corev1.PersistentVolumeMode, error) {
	_, existing, err := environmentclaims.FindOnePrefixLiveOf(session, ws.Raw, environment.Name, pinned.VolumeClaimName)
	if volumeclaim.IsConflict(err) {
		return "", reconcilex.PermanentRejection(workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error())
	}
	if err != nil {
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
			sourceClaim, err = environmentclaims.FindOneLive(session, environment.Namespace, revision.VolumeClaimName)
			if err != nil {
				return "", fmt.Errorf("get source PVC %s: %w", revision.VolumeClaimName, err)
			}
		}
	case revision.VolumeClaimName == "":
		return "", reconcilex.PermanentRejection(workspacesv1alpha1.ReasonVolumeClaimLost, missingPrefixClaimMsg(pinned))
	default:
		sourceClaim, err = environmentclaims.FindOneLive(session, environment.Namespace, revision.VolumeClaimName)
		if err != nil {
			return "", fmt.Errorf("get source PVC %s: %w", revision.VolumeClaimName, err)
		}

		mode, err = environmentclaims.ValidateCloneSource(environment, revision.VolumeClaimName, sourceClaim, workspaceobj.DefaultDependencyRequeue)
		if err != nil {
			return "", err
		}
	}

	err = ws.pinCloneSourceNode(session, environment.Name, sourceClaim, pinnedNodeEnv)
	if err != nil {
		return "", err
	}

	return mode, nil
}

// SyncEnvironmentConfigMap renders the environments ConfigMap (runtime
// activation and replay builder configs) and keeps it converged without
// issuing writes when unchanged.
func (ws *Workspace) SyncEnvironmentConfigMap(session reconcilex.Session) error {
	raw, resolved := ws.Raw, ws.Plan
	if len(raw.Spec.Environments) == 0 {
		return nil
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
			return fmt.Errorf("encode replay config of WorkspaceEnvironment %s: %w", prefix.Pinned.Name, err)
		}

		data[workspaceobj.EnvironmentReplayConfigKey(prefix.Pinned.Name)] = string(config)
	}

	activation, err := workspaceobj.BuildRuntimeActivation(
		workspaceobj.ActivatedWorkspace(raw, resolved),
		resolved.Environments,
		resolved.Runtime.EnvironmentMountPath,
	)
	switch {
	case stderrors.Is(err, workspaceobj.ErrPinnedRevisionMissing):
		return reconcilex.RetryableRejection(workspaceobj.ReasonEnvironmentRevisionMissing, fmt.Sprintf("Could not render the environment activation: %v", err), workspaceobj.DefaultDependencyRequeue)
	case err != nil:
		return reconcilex.RetryableRejection(workspaceobj.ReasonInvalidEnvironmentActivation, fmt.Sprintf("Could not render the environment activation: %v", err), workspaceobj.DefaultDependencyRequeue)
	}

	encoded, err := json.Marshal(activation)
	if err != nil {
		return fmt.Errorf("encode Workspace runtime activation: %w", err)
	}

	data[workspaceobj.EnvironmentActivationKey] = string(encoded)

	configMap := &corev1.ConfigMap{
		Name:      workspaceobj.EnvironmentConfigMapName(raw),
		Namespace: raw.Namespace,
	}

	_, err = session.Kube().EnsureOwned(session, raw, configMap, func() error {
		configMap.Labels = map[string]string{workspaceobj.WorkspaceManagedByLabel: raw.Name}
		configMap.Data = data

		return nil
	})
	if err != nil {
		return fmt.Errorf("render Workspace environments ConfigMap: %w", err)
	}

	return nil
}

// CreateEnvironmentClaims creates the volumes of every cloned or replayed
// Prefix environment unless they already exist, so they provision in parallel
// with the home volume once pins are recorded.
func (ws *Workspace) CreateEnvironmentClaims(session reconcilex.Session) error {
	for prefix := range VolumeBackedPrefixes(ws.Plan) {
		_, existing, err := environmentclaims.FindOnePrefixLiveOf(session, ws.Raw, prefix.Pinned.Name, prefix.Pinned.VolumeClaimName)
		if err != nil {
			return fmt.Errorf("get Workspace environment PersistentVolumeClaim: %w", err)
		}
		if existing != nil {
			continue
		}

		err = createPrefixClaim(session, ws.Raw, prefix)
		if err != nil {
			return err
		}
	}

	return nil
}

// EnsureEnvironmentClaimsReady ensures every cloned or replayed Prefix
// environment volume exists (recreating a missing volume when its source is
// still available) and checks its binding progress while the runtime Pod is starting.
func (ws *Workspace) EnsureEnvironmentClaimsReady(session reconcilex.Session, requeueAfter time.Duration) (bool, error) {
	raw := ws.Raw
	pending := false

	nextRequeue := requeueAfter
	if nextRequeue == 0 || workspaceobj.DefaultDependencyRequeue < nextRequeue {
		nextRequeue = workspaceobj.DefaultDependencyRequeue
	}

	for prefix := range VolumeBackedPrefixes(ws.Plan) {
		claim, err := environmentclaims.FindOneLive(session, raw.Namespace, prefix.Pinned.VolumeClaimName)
		if err != nil {
			return false, fmt.Errorf("get Workspace environment PersistentVolumeClaim: %w", err)
		}

		if claim == nil {
			if prefix.Pinned.Materialization == workspacesv1alpha1.EnvironmentMaterializationClone && prefix.SourceClaimName == "" {
				return false, conditionRejection(workspacesv1alpha1.ReasonVolumeClaimLost, missingPrefixClaimMsg(prefix.Pinned), requeueAfter)
			}

			_, existing, err := environmentclaims.FindOnePrefixLiveOf(session, raw, prefix.Pinned.Name, prefix.Pinned.VolumeClaimName)
			if volumeclaim.IsConflict(err) {
				return false, conditionRejection(workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error(), requeueAfter)
			}
			if err != nil {
				return false, fmt.Errorf("get Workspace environment PersistentVolumeClaim: %w", err)
			}

			if existing == nil {
				err = createPrefixClaim(session, raw, prefix)
				if err != nil {
					return false, err
				}
			}

			pending = true

			continue
		}

		if environmentclaims.IsBound(claim) {
			continue
		}

		pending = true

		reason, message, err := volumeclaim.FailureReason(session, session.Kube().Client(), claim)
		if err != nil {
			return false, err
		}
		if reason != "" {
			return true, reconcilex.RetryableRejection(reason, fmt.Sprintf("Volume %s of WorkspaceEnvironment %s: %s", claim.Name, prefix.Pinned.Name, message), nextRequeue)
		}

		if !claim.CreationTimestamp.IsZero() && time.Since(claim.CreationTimestamp.Time) > environmentClaimPendingTimeout {
			return true, reconcilex.RetryableRejection(
				workspaceobj.ReasonEnvironmentVolumePending,
				fmt.Sprintf("Volume %s of WorkspaceEnvironment %s has been Pending for more than %s; check its StorageClass and events", claim.Name, prefix.Pinned.Name, environmentClaimPendingTimeout),
				nextRequeue,
			)
		}
	}

	return pending, nil
}

func (ws *Workspace) resolveHomeOrBlankEnvironment(session reconcilex.Session, environments []workspacesv1alpha1.WorkspaceEnvironment) error {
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
		return reconcilex.RetryableRejection(reason, message, workspaceobj.DefaultDependencyRequeue)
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
		spec, err := fetchEnvSpec(session, raw.Namespace, homeEnv.Name, revision)
		if err != nil {
			return err
		}

		changesSystem = workspaceobj.NeedsCapturedSystemImage(&homeEnv, &revision, spec)
	case revision.Revision == homeEnv.Status.CurrentRevision:
		changesSystem = meta.IsStatusConditionTrue(homeEnv.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionSystemChangesNeedImage)
	}

	if changesSystem {
		return reconcilex.PermanentRejection(
			workspaceobj.ReasonSystemReplayUnavailable,
			fmt.Sprintf("Revision %d of WorkspaceEnvironment %s changes the system, but has no captured image, and the Workspace runtime cannot replay system changes as a non-root user; set spec.distribution.image on the Environment so a captured image carries them", revision.Revision, homeEnv.Name),
		)
	}

	return nil
}

func createPrefixClaim(session reconcilex.Session, raw *workspacesv1alpha1.Workspace, prefix workspaceobj.PrefixEnvironment) error {
	claim := environmentclaims.NewPrefix(raw, environmentclaims.PrefixInputs{
		Name:            prefix.Pinned.VolumeClaimName,
		Revision:        prefix.Pinned.Revision,
		Materialization: prefix.Pinned.Materialization,
		SourceClaimName: prefix.SourceClaimName,
		Storage:         prefix.Storage,
	})

	err := environmentclaims.Create(session, raw, claim)
	if err != nil && !apierrors.IsAlreadyExists(err) {
		return err
	}

	return nil
}

func missingPrefixClaimMsg(pinned workspacesv1alpha1.PinnedEnvironment) string {
	return fmt.Sprintf("Volume %s of WorkspaceEnvironment %s is missing and its source revision PVC is unavailable; restore it or recreate the Workspace", pinned.VolumeClaimName, pinned.Name)
}

func fetchEnvSpec(session reconcilex.Session, namespace, environment string, revision workspacesv1alpha1.EnvironmentRevision) (*envspec.EnvSpec, error) {
	key := types.NamespacedName{Name: revision.EnvSpecRef.Name, Namespace: namespace}

	configMap, err := session.Kube().RequireCached[*corev1.ConfigMap](
		session, key, workspaceobj.ReasonEnvironmentRevisionMissing,
		fmt.Sprintf("The EnvSpec of revision %d of WorkspaceEnvironment %s is missing", revision.Revision, environment), 0,
	)
	if err != nil {
		return nil, err
	}

	spec, err := envspec.ParseYAML([]byte(configMap.Data[workspacesv1alpha1.EnvironmentEnvSpecKey]))
	if err != nil {
		return nil, reconcilex.PermanentRejection(
			workspaceobj.ReasonInvalidEnvironmentSpec,
			fmt.Sprintf("The EnvSpec of revision %d of WorkspaceEnvironment %s is invalid: %v", revision.Revision, environment, err),
		)
	}

	return spec, nil
}

// isNodeLocalCloneStorageClass reports whether sc uses WaitForFirstConsumer
// binding with a node-local CSI provisioner whose volume clones must be
// provisioned on the same node as the source PVC.
//
// Reference (retrieved 2026-12-21; stable Kubernetes StorageClass.provisioner names):
//   - topolvm.io: https://github.com/topolvm/topolvm
//   - rancher.io/local-path: https://github.com/rancher/local-path-provisioner
//   - local.csi.openebs.io: https://github.com/openebs/lvm-localpv
//   - openebs.io/local: https://github.com/openebs/dynamic-localpv-provisioner
func isNodeLocalCloneStorageClass(sc *storagev1.StorageClass) bool {
	if !volumeclaim.IsWaitForFirstConsumer(sc) {
		return false
	}

	switch sc.Provisioner {
	case "topolvm.io",
		"rancher.io/local-path",
		"local.csi.openebs.io",
		"openebs.io/local":
		return true
	default:
		return false
	}
}

func (ws *Workspace) pinCloneSourceNode(
	session reconcilex.Session,
	envName string,
	sourceClaim *corev1.PersistentVolumeClaim,
	pinnedBy *string,
) error {
	if sourceClaim == nil || !environmentclaims.IsBound(sourceClaim) {
		return nil
	}

	selectedNode := strings.TrimSpace(sourceClaim.Annotations[selectedNodeAnnotation])
	if selectedNode == "" {
		return nil
	}

	storageClassName := ptr.Deref(sourceClaim.Spec.StorageClassName, "")
	if storageClassName == "" {
		return nil
	}

	sc, err := session.Kube().GetCachedOne[*storagev1.StorageClass](session, types.NamespacedName{Name: storageClassName})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}

		return fmt.Errorf("get StorageClass %s for clone source PVC %s: %w", storageClassName, sourceClaim.Name, err)
	}

	if !isNodeLocalCloneStorageClass(sc) {
		return nil
	}

	if ws.Plan.PinnedCloneNode != "" && ws.Plan.PinnedCloneNode != selectedNode {
		return reconcilex.PermanentRejection(
			workspaceobj.ReasonEnvironmentNodeConflict,
			fmt.Sprintf(
				"Cloned WorkspaceEnvironments %s (node %s) and %s (node %s) use node-local storage on different nodes and cannot be scheduled onto the same node",
				*pinnedBy,
				ws.Plan.PinnedCloneNode,
				envName,
				selectedNode,
			),
		)
	}

	if ws.Plan.PinnedCloneNode == "" {
		ws.Plan.PinnedCloneNode = selectedNode
		*pinnedBy = envName
	}

	return nil
}
