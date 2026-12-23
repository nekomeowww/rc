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

package environmentctrl

import (
	"cmp"
	"context"
	stderrors "errors"
	"fmt"
	"io"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/ptr"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/environmentclaims"
	"github.com/nekomeowww/rc/internal/models/workspaceaccess"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	// ReferenceIndexField indexes Workspaces by the WorkspaceEnvironments they
	// list in spec.environments or pin in status.environments.
	ReferenceIndexField = "workspaces.rc.ayaka.io/environment-references"

	envSpecSourceIndexField = "workspaces.rc.ayaka.io/envspec-configmap"

	// applyResultLogTailLines is how much of the end of a build Pod's log
	// PodLogReader reads. `rc-kube env apply` prints its result last, so the
	// tail holds it even after the kubelet rotated the log of a long build.
	applyResultLogTailLines = 16
)

// WorkspaceReferenceIndex indexes Workspaces by the WorkspaceEnvironments they
// reference or pin.
var WorkspaceReferenceIndex = reconcilex.FieldIndex[*workspacesv1alpha1.Workspace]{
	Field:   ReferenceIndexField,
	Extract: ExtractWorkspaceReferences,
}

// EnvSpecSourceIndex indexes WorkspaceEnvironments by their EnvSpec ConfigMap.
var EnvSpecSourceIndex = reconcilex.FieldIndex[*workspacesv1alpha1.WorkspaceEnvironment]{
	Field:   envSpecSourceIndexField,
	Extract: extractEnvSpecSources,
}

// ExtractWorkspaceReferences extracts the unique WorkspaceEnvironment names
// listed in spec.environments or pinned in status.environments.
func ExtractWorkspaceReferences(ws *workspacesv1alpha1.Workspace) []string {
	if ws == nil {
		return nil
	}

	names := make([]string, 0, len(ws.Spec.Environments)+len(ws.Status.Environments))
	for _, entry := range ws.Spec.Environments {
		names = append(names, entry.Name)
	}

	for _, pin := range ws.Status.Environments {
		names = append(names, pin.Name)
	}

	return lo.Uniq(names)
}

func extractEnvSpecSources(env *workspacesv1alpha1.WorkspaceEnvironment) []string {
	if env == nil || env.Spec.EnvSpec == nil {
		return nil
	}

	return []string{env.Spec.EnvSpec.ConfigMapRef.Name}
}

// PodLogReader opens the log of one container of a Pod.
type PodLogReader interface {
	OpenContainerLog(ctx context.Context, namespace, pod, container string) (io.ReadCloser, error)
}

// NewPodLogReader reads the tail of container logs through clientset.
func NewPodLogReader(clientset kubernetes.Interface) PodLogReader {
	return clientsetPodLogs{clientset: clientset}
}

type clientsetPodLogs struct {
	clientset kubernetes.Interface
}

func (logs clientsetPodLogs) OpenContainerLog(ctx context.Context, namespace, pod, container string) (io.ReadCloser, error) {
	tail := int64(applyResultLogTailLines)

	stream, err := logs.clientset.CoreV1().Pods(namespace).GetLogs(pod, &corev1.PodLogOptions{Container: container, TailLines: &tail}).Stream(ctx)
	if err != nil {
		return nil, fmt.Errorf("open the log of container %s of Pod %s: %w", container, pod, err)
	}

	return stream, nil
}

func resolveTargetPlatform(env *workspacesv1alpha1.WorkspaceEnvironment) (rcplatform.Runtime, error) {
	return rcplatform.Resolve(rcplatform.Target{
		OS:        env.Spec.OS,
		Placement: rcplatform.Placement{NodeSelector: env.Spec.NodeSelector, Tolerations: env.Spec.Tolerations},
	})
}

func (r *WorkspaceEnvironmentReconciler) stepEditorLifecycle(ctx *environmentContext) error {
	env := ctx.Object()
	if env.Status.EditorPodName == "" {
		return nil
	}

	editor, err := ctx.GetCachedOne[*corev1.Pod](envKey(env.Namespace, env.Status.EditorPodName))
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("get Environment editor Pod: %w", err)
		}

		env.Status.EditorPodName = ""
		env.Status.AllocatedResources = nil
		meta.RemoveStatusCondition(&env.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionResourcesResizing)
		workspaceobj.ApplyEnvironmentDraftCondition(env, "EditorStopped", "Environment draft is retained while the editor is stopped")

		return reconcilex.Stop()
	}

	replaced, err := replaceEditorIfChanged(ctx, env, editor)
	if err != nil {
		return err
	}

	if replaced {
		return reconcilex.Stop()
	}

	allocated, resizeCond, err := workspaceobj.SyncPodResources(ctx, editor, env.Spec.Resources)
	if err != nil {
		return err
	}

	workspaceobj.ApplyEnvironmentResourceResizeStatus(env, allocated, resizeCond)

	if env.Spec.EditorIdleTimeout == nil || env.Spec.EditorIdleTimeout.Duration == 0 {
		return nil
	}

	processes, err := workspaceexecs.FindManyInEnvironment(ctx, env.Namespace, env.Name)
	if err != nil {
		return fmt.Errorf("list Environment editor processes: %w", err)
	}

	lastCompletion, hasActive := lastCompletionTime(env, processes)
	if hasActive || lastCompletion == nil {
		return nil
	}

	deadline := lastCompletion.Add(env.Spec.EditorIdleTimeout.Duration)
	if now := ctx.Now(); now.Before(deadline) {
		ctx.RequeueAfter(deadline.Sub(now))
		return nil
	}

	_, err = ctx.DeleteOne(editor)
	if err != nil {
		return fmt.Errorf("delete idle Environment editor Pod: %w", err)
	}

	return reconcilex.Stop()
}

func replaceEditorIfChanged(ctx *environmentContext, env *workspacesv1alpha1.WorkspaceEnvironment, editor *corev1.Pod) (bool, error) {
	expectedTopology, err := workspaceobj.EnvironmentEditorTopologyHash(env)
	if err != nil {
		return false, err
	}

	editorTopology := editor.Annotations[workspaceobj.EnvironmentEditorTopologyAnnotation]
	topologyChanged := (editorTopology != "" && editorTopology != expectedTopology) ||
		(editorTopology == "" && env.Status.ObservedGeneration < env.Generation)
	// TODO: editors use the built-in preset of their RuntimeClass, not the
	// RuntimeDefinition that applies to them. Ticket T4 resolves Environment
	// editors through the shared RuntimeDefinition resolver.
	preset := runtimedef.ResolveDefault(ptr.Deref(editor.Spec.RuntimeClassName, ""))
	replaceForResources := !topologyChanged && workspaceobj.IsPodRebuildRequiredForResourcesChanges(editor, env.Spec.Resources, &preset)
	if !topologyChanged && !replaceForResources {
		return false, nil
	}

	execs, err := workspaceexecs.FindManyInEnvironment(ctx, env.Namespace, env.Name)
	if err != nil {
		return false, err
	}

	blockedMsg, restartMsg := "Environment editor runtime changed while processes are active", "Environment editor Pod is restarting with updated runtime settings"
	if replaceForResources {
		blockedMsg, restartMsg = "Environment editor resources changed while processes are active", "Environment editor Pod is restarting with updated compute resources"
	}

	if workspaceexecs.HasActive(execs) {
		workspaceobj.ApplyEnvironmentDraftCondition(env, "RuntimeChangeBlocked", blockedMsg)
		return true, nil
	}

	if editor.DeletionTimestamp == nil {
		_, err = ctx.DeleteOne(editor)
		if err != nil {
			return false, fmt.Errorf("replace Environment editor Pod: %w", err)
		}
	}

	workspaceobj.ApplyEnvironmentDraftCondition(env, "ReplacingEditor", restartMsg)

	return true, nil
}

func lastCompletionTime(env *workspacesv1alpha1.WorkspaceEnvironment, processes []workspacesv1alpha1.WorkspaceExec) (*metav1.Time, bool) {
	lastCompletion := env.Status.LastExecutionCompletedAt.DeepCopy()

	for index := range processes {
		process := &processes[index]
		if !process.Status.Phase.Terminal() {
			return nil, true
		}

		if process.Status.CompletedAt != nil && (lastCompletion == nil || process.Status.CompletedAt.After(lastCompletion.Time)) {
			lastCompletion = process.Status.CompletedAt
		}
	}

	return lastCompletion, false
}

func unboundClaimCondition(ctx *environmentContext, claim *corev1.PersistentVolumeClaim, provisioningMessage string) (metav1.Condition, error) {
	reason, message, err := volumeclaim.FailureReason(ctx, ctx.Kube().Client(), claim)
	if err != nil {
		return metav1.Condition{}, err
	}

	if reason != "" {
		return metav1.Condition{Reason: reason, Message: message}, nil
	}

	return metav1.Condition{Reason: workspaceobj.ReasonProvisioning, Message: provisioningMessage}, nil
}

func (r *WorkspaceEnvironmentReconciler) stepCurrentVolume(ctx *environmentContext) error {
	env := ctx.Object()
	revision := max(env.Status.CurrentRevision, 1)
	cfg := r.environmentConfig(ctx, env)
	committedImage := cmp.Or(env.Status.CurrentImage, cfg.RunnerImage().ToValue())

	claim, err := ensureCurrentVolume(ctx, env, cfg, revision, committedImage)
	if err != nil {
		return err
	}

	env.Status.CurrentRevision = revision
	env.Status.CurrentImage = committedImage
	env.Status.CurrentVolumeClaimName = claim.Name

	err = syncStorageExpansion(ctx, env, claim)
	if err != nil {
		return err
	}

	storageCond := workspaceobj.StorageReadyCondition(metav1.ConditionTrue, workspacesv1alpha1.ReasonVolumeClaimBound, fmt.Sprintf("Environment current PVC %s is bound", claim.Name))
	workspaceobj.ApplyEnvironmentStatus(env, revision, committedImage, claim.Name, metav1.ConditionTrue, "EnvironmentReady", "Current Environment revision is ready", storageCond)

	needsImage, err := needsCapturedSystemImage(ctx, env)
	if err != nil {
		return err
	}

	sysStatus := metav1.ConditionFalse
	sysReason := "NoUncapturedSystemChanges"
	sysMessage := "Workspaces can use the current revision: it changes no system files that an image would have to carry"
	if needsImage {
		sysStatus = metav1.ConditionTrue
		sysReason = "SystemNotCaptured"
		sysMessage = "The current revision changes the system (system packages or layers) but has no captured image, and Workspaces cannot use system changes without one, so they refuse this revision; " +
			"set spec.distribution.image so the next commit or build captures the system part into an image, or remove the system part from the EnvSpec"
	}

	setEnvCondition(env, workspacesv1alpha1.WorkspaceEnvironmentConditionSystemChangesNeedImage, sysStatus, sysReason, sysMessage)

	return pruneRevisions(ctx, env)
}

func ensureCurrentVolume(ctx *environmentContext, env *workspacesv1alpha1.WorkspaceEnvironment, cfg managerconfig.ResolvedEnvironmentConfig, revision int64, committedImage string) (*corev1.PersistentVolumeClaim, error) {
	stopNotReady := func(claimName, reason, message string) (*corev1.PersistentVolumeClaim, error) {
		workspaceobj.ApplyEnvironmentStatus(env, revision, committedImage, claimName, metav1.ConditionFalse, reason, message, workspaceobj.StorageReadyCondition(metav1.ConditionFalse, reason, message))
		return nil, reconcilex.Stop()
	}

	claimName, claim, err := volumeclaim.Resolve(ctx, ctx.Kube().Client(), env, volumeclaim.EnvironmentCurrent, revision, env.Status.CurrentVolumeClaimName)
	if err != nil {
		if volumeclaim.IsConflict(err) {
			return stopNotReady(env.Status.CurrentVolumeClaimName, workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error())
		}

		return nil, fmt.Errorf("get WorkspaceEnvironment current PersistentVolumeClaim: %w", err)
	}

	if claim == nil && env.Status.CurrentVolumeClaimName != "" {
		// A recorded current PVC holds the committed revision. Recreating it
		// would silently replace committed content with an empty volume.
		return stopNotReady(claimName, workspacesv1alpha1.ReasonVolumeClaimLost, fmt.Sprintf("Environment current PVC %s is missing; restore it or recreate the Environment", claimName))
	}

	if claim == nil {
		claim = environmentclaims.New(env, environmentclaims.Inputs{
			Name:             claimName,
			VolumeMode:       cfg.VolumeMode().ToValue(),
			StorageClassName: cfg.StorageClass().ToValue(),
		})

		err = environmentclaims.Create(ctx, env, claim)
		if err != nil {
			return nil, fmt.Errorf("create WorkspaceEnvironment current PersistentVolumeClaim: %w", err)
		}

		logf.FromContext(ctx).Info("Created WorkspaceEnvironment current PersistentVolumeClaim", "name", claim.Name)

		return stopNotReady(claim.Name, workspaceobj.ReasonProvisioning, "Current volume is provisioning")
	}

	if !workspaceobj.EnvironmentStorageShapeMatches(claim, env.Spec.Storage) {
		return stopNotReady(claim.Name, "VolumeClaimSpecChanged", "Changing committed Environment storage is not supported")
	}

	if !environmentclaims.IsBound(claim) {
		cond, condErr := unboundClaimCondition(ctx, claim, "Current volume is provisioning")
		if condErr != nil {
			return nil, condErr
		}

		return stopNotReady(claim.Name, cond.Reason, cond.Message)
	}

	return claim, nil
}

func syncStorageExpansion(ctx *environmentContext, env *workspacesv1alpha1.WorkspaceEnvironment, claim *corev1.PersistentVolumeClaim) error {
	capacity, cond, err := workspaceobj.SyncPVCSize(ctx, claim, env.Spec.Storage.Size)
	if err != nil {
		return err
	}

	workspaceobj.ApplyEnvironmentStorageResizeStatus(env, capacity, cond)

	if env.Status.DraftVolumeClaimName == "" {
		return nil
	}

	draft, err := ctx.GetCachedOne[*corev1.PersistentVolumeClaim](envKey(env.Namespace, env.Status.DraftVolumeClaimName))
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}

		return fmt.Errorf("get WorkspaceEnvironment draft PersistentVolumeClaim: %w", err)
	}

	if environmentclaims.IsBound(draft) {
		_, _, err = workspaceobj.SyncPVCSize(ctx, draft, env.Spec.Storage.Size)
		if err != nil {
			return err
		}
	}

	return nil
}

// stepDraftEditor provisions the draft PVC, namespace access RBAC, and editor
// Pod whenever at least one active WorkspaceExec targets this ready Environment.
func (r *WorkspaceEnvironmentReconciler) stepDraftEditor(ctx *environmentContext) error {
	env := ctx.Object()

	execs, err := workspaceexecs.FindManyInEnvironment(ctx, env.Namespace, env.Name)
	if err != nil {
		return fmt.Errorf("list Environment draft processes: %w", err)
	}

	if !workspaceexecs.HasActive(execs) {
		return nil
	}

	cfg := r.environmentConfig(ctx, env)

	draftClaim, err := ensureDraftVolume(ctx, env, cfg)
	if err != nil || draftClaim == nil {
		return err
	}

	err = workspaceaccess.Upsert(ctx, env.Namespace)
	if err != nil {
		return err
	}

	return ensureEditorPod(ctx, env, draftClaim, cfg)
}

func ensureDraftVolume(ctx *environmentContext, env *workspacesv1alpha1.WorkspaceEnvironment, cfg managerconfig.ResolvedEnvironmentConfig) (*corev1.PersistentVolumeClaim, error) {
	notReady := func(reason, message string) (*corev1.PersistentVolumeClaim, error) {
		workspaceobj.ApplyEnvironmentDraftCondition(env, reason, message)
		return nil, nil
	}

	draftName, draft, err := volumeclaim.Resolve(ctx, ctx.Kube().Client(), env, volumeclaim.EnvironmentDraft, env.Status.CurrentRevision+1, env.Status.DraftVolumeClaimName)
	if err != nil {
		if volumeclaim.IsConflict(err) {
			return notReady(workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error())
		}

		return nil, fmt.Errorf("get WorkspaceEnvironment draft PersistentVolumeClaim: %w", err)
	}

	if draft == nil {
		source := env.Status.CurrentVolumeClaimName

		sourceClaim, findErr := environmentclaims.FindOneLive(ctx, env.Namespace, source)
		if findErr != nil {
			return nil, fmt.Errorf("get source PVC %s: %w", source, findErr)
		}

		mode, valErr := environmentclaims.ValidateCloneSource(env, source, sourceClaim, workspaceobj.DefaultDependencyRequeue)
		if condErr, ok := stderrors.AsType[*reconcilex.ConditionError](valErr); ok {
			if condErr.RequeueAfter > 0 {
				ctx.RequeueAfter(workspaceobj.DefaultDependencyRequeue)
				return notReady(workspaceobj.ReasonProvisioning, condErr.Message)
			}

			return notReady(condErr.Reason, condErr.Message)
		}

		if valErr != nil {
			return nil, valErr
		}

		draft = environmentclaims.New(env, environmentclaims.Inputs{
			Name:             draftName,
			SourceClaimName:  source,
			VolumeMode:       mode,
			StorageClassName: cfg.StorageClass().ToValue(),
		})

		err = environmentclaims.Create(ctx, env, draft)
		if err != nil {
			return nil, fmt.Errorf("create WorkspaceEnvironment draft PersistentVolumeClaim: %w", err)
		}

		logf.FromContext(ctx).Info("Created WorkspaceEnvironment draft PersistentVolumeClaim", "name", draft.Name)

		env.Status.DraftVolumeClaimName = draft.Name
		env.Status.EditorPodName = ""

		return notReady(workspaceobj.ReasonProvisioning, "Environment draft volume is provisioning")
	}

	env.Status.DraftVolumeClaimName = draft.Name

	if !workspaceobj.EnvironmentClaimMatches(draft, env.Spec.Storage, env.Status.CurrentVolumeClaimName) {
		return notReady("DraftVolumeMismatch", "Environment draft volume does not clone current")
	}

	if !environmentclaims.IsBound(draft) {
		cond, condErr := unboundClaimCondition(ctx, draft, "Environment draft volume is provisioning")
		if condErr != nil {
			return nil, condErr
		}

		return notReady(cond.Reason, cond.Message)
	}

	return draft, nil
}

func ensureEditorPod(ctx *environmentContext, env *workspacesv1alpha1.WorkspaceEnvironment, draftClaim *corev1.PersistentVolumeClaim, cfg managerconfig.ResolvedEnvironmentConfig) error {
	editor, err := ctx.GetCachedOne[*corev1.Pod](envKey(env.Namespace, env.Name+"-editor"))
	switch {
	case apierrors.IsNotFound(err):
		draftBlockVolume := environmentclaims.VolumeMode(draftClaim) == corev1.PersistentVolumeBlock
		editor, err = workspaceobj.NewEditorPod(
			env,
			draftClaim.Name,
			cfg.EditorImage().ToValue(),
			cfg.RCKubeImage().ToValue(),
			workspaceobj.WithEditorBlockVolume(draftBlockVolume),
		)
		if err != nil {
			return fmt.Errorf("build WorkspaceEnvironment editor Pod: %w", err)
		}

		err = createOwned(ctx, env, editor, "editor Pod")
		if err != nil {
			return err
		}

		logf.FromContext(ctx).Info("Created WorkspaceEnvironment editor Pod", "name", editor.Name)
	case err != nil:
		return fmt.Errorf("get WorkspaceEnvironment editor Pod: %w", err)
	case !metav1.IsControlledBy(editor, env):
		workspaceobj.ApplyEnvironmentDraftCondition(env, "EditorPodConflict", fmt.Sprintf("Pod %s is not owned by WorkspaceEnvironment %s", editor.Name, env.Name))
		return nil
	}

	env.Status.EditorPodName = editor.Name

	if !editor.DeletionTimestamp.IsZero() || !conditions.IsPodReady(editor) {
		workspaceobj.ApplyEnvironmentDraftCondition(env, workspaceobj.ReasonStarting, "Environment editor Pod is starting")
		return nil
	}

	setEnvCondition(env, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady, metav1.ConditionTrue, "DraftReady", "Environment draft editor is ready")

	return nil
}
