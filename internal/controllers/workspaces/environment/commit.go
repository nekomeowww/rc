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
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

type commitSourceKind int

const (
	commitSourcePending commitSourceKind = iota
	commitSourceRecoveredRevision
	commitSourceInherited
)

// commitSource is the strictly read-only resolution of an in-flight commit's
// inputs.
type commitSource struct {
	kind          commitSourceKind
	pending       *corev1.ConfigMap
	content       workspaceobj.EnvironmentRevisionContent
	capturedImage string
}

type acceptedCommit struct {
	content       workspaceobj.EnvironmentRevisionContent
	capturedImage string
}

func (r *WorkspaceEnvironmentReconciler) stepCommit(ctx *environmentContext) error {
	env := ctx.Object()
	if env.Spec.Commit <= env.Status.CommittedRequest {
		return nil
	}

	draft, err := prepareDraftForCommit(ctx, env)
	if err != nil {
		return err
	}

	if draft == nil {
		return reconcilex.Stop()
	}

	source, err := readCommitSource(ctx, env, env.Status.CurrentRevision+1)
	if err != nil {
		return err
	}

	if source.kind == commitSourcePending {
		accepted, acceptErr := r.acceptPendingCommit(ctx, env, draft.Name, source.pending)
		if acceptErr != nil {
			return acceptErr
		}

		if accepted == nil {
			return reconcilex.Stop()
		}

		source.content = accepted.content
		source.capturedImage = accepted.capturedImage
	}

	current := ctx.Object()
	workspaceobj.EnsureCurrentEnvironmentRevision(current)
	revision := current.Status.CurrentRevision + 1
	source.content.Image = source.capturedImage

	entry, err := createRevision(ctx, current, revision, draft.Name, source.content)
	if err != nil {
		return err
	}

	entry.Image = source.capturedImage

	// Delete the pending commit ConfigMap before updating CommittedRequest so a
	// delete failure or crash cannot permanently strand it. If the subsequent
	// status update fails, the next reconcile recovers content from the
	// already-persisted revision ConfigMap above.
	if source.pending != nil {
		_, err = ctx.DeleteOne(source.pending)
		if err != nil {
			return fmt.Errorf("delete pending commit ConfigMap: %w", err)
		}
	}

	recordCurrentRevision(current, entry, r.environmentConfig(ctx, current).RunnerImage().ToValue())
	current.Status.DraftVolumeClaimName = ""
	current.Status.EditorPodName = ""
	current.Status.CommittedRequest = current.Spec.Commit
	setEnvCondition(current, workspacesv1alpha1.WorkspaceEnvironmentConditionReady, metav1.ConditionTrue, "EnvironmentReady", "Committed Environment revision is ready")
	setEnvCondition(current, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady, metav1.ConditionFalse, "Committed", "Environment draft was promoted")

	err = ctx.Checkpoint()
	if err != nil {
		return fmt.Errorf("promote Environment draft: %w", err)
	}

	logf.FromContext(ctx).Info("Promoted WorkspaceEnvironment draft", "revision", revision, "envSpecDigest", entry.EnvSpecDigest)

	// The previous current PVC stays as the volume of its revision until
	// garbage collection removes the revision.
	err = pruneRevisions(ctx, ctx.Object())
	if err != nil {
		return err
	}

	return reconcilex.Stop()
}

// prepareDraftForCommit verifies that env has a bound, owned draft PVC with no
// active processes and stops any running editor Pod before promotion.
func prepareDraftForCommit(ctx *environmentContext, env *workspacesv1alpha1.WorkspaceEnvironment) (*corev1.PersistentVolumeClaim, error) {
	block := func(reason, message string) (*corev1.PersistentVolumeClaim, error) {
		workspaceobj.ApplyEnvironmentDraftCondition(env, reason, message)
		return nil, nil
	}

	if env.Status.DraftVolumeClaimName == "" {
		return block(workspacesv1alpha1.EnvironmentReasonNoDraft, "Environment has no draft to commit")
	}

	execs, err := workspaceexecs.FindManyInEnvironment(ctx, env.Namespace, env.Name)
	if err != nil {
		return nil, fmt.Errorf("list Environment draft processes: %w", err)
	}

	if workspaceexecs.HasActive(execs) {
		return block(workspacesv1alpha1.EnvironmentReasonActiveProcesses, "Environment draft cannot commit while processes are active")
	}

	// Stopping the editor also resets the edit session: its session file lives
	// in the editor Pod's runtime emptyDir, so the next edit session records
	// into a new file and never proposes commands this commit took.
	if env.Status.EditorPodName != "" {
		editor, editorErr := ctx.GetCachedOne[*corev1.Pod](envKey(env.Namespace, env.Status.EditorPodName))
		if editorErr != nil && !apierrors.IsNotFound(editorErr) {
			return nil, fmt.Errorf("get Environment editor Pod before commit: %w", editorErr)
		}

		if editorErr == nil {
			_, err = ctx.DeleteOne(editor)
			if err != nil {
				return nil, fmt.Errorf("delete Environment editor Pod before commit: %w", err)
			}

			return block("StoppingEditor", "Environment editor Pod is stopping before commit")
		}
	}

	draft, err := ctx.GetCachedOne[*corev1.PersistentVolumeClaim](envKey(env.Namespace, env.Status.DraftVolumeClaimName))
	if err != nil {
		if apierrors.IsNotFound(err) {
			return block(workspacesv1alpha1.EnvironmentReasonDraftMissing, "Environment draft volume does not exist")
		}

		return nil, fmt.Errorf("get Environment draft PersistentVolumeClaim: %w", err)
	}

	err = volumeclaim.CheckOwner(draft, env)
	if err != nil {
		return block(workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error())
	}

	if draft.Status.Phase != corev1.ClaimBound {
		return block("DraftNotReady", "Environment draft volume is not bound")
	}

	return draft, nil
}

// readCommitSource reads the inputs for an in-flight commit without performing
// any cluster writes or status mutations. It uses the live APIReader to avoid
// informer cache lag on a pending commit ConfigMap written right before
// spec.commit was incremented, falls back to recovering an unrecorded revision
// ConfigMap from an interrupted promotion, and otherwise inherits the previous
// revision's EnvSpec.
func readCommitSource(session reconcilex.Session, env *workspacesv1alpha1.WorkspaceEnvironment, nextRevision int64) (commitSource, error) {
	pending, err := session.Kube().GetOne[*corev1.ConfigMap](session, envKey(env.Namespace, workspacesv1alpha1.EnvironmentPendingCommitName(env.Name)))
	if err == nil {
		return commitSource{kind: commitSourcePending, pending: pending}, nil
	}

	if !apierrors.IsNotFound(err) {
		return commitSource{}, fmt.Errorf("get pending commit ConfigMap: %w", err)
	}

	existingRev, err := session.Kube().GetOne[*corev1.ConfigMap](session, envKey(env.Namespace, workspaceobj.EnvironmentRevisionConfigMapName(env.Name, nextRevision)))
	if err == nil && metav1.IsControlledBy(existingRev, env) {
		// An earlier promotion already persisted the revision ConfigMap and
		// deleted the pending commit ConfigMap before status was updated.
		content, decodeErr := workspaceobj.DecodeEnvironmentRevisionContent(existingRev)
		if decodeErr != nil {
			return commitSource{}, decodeErr
		}

		return commitSource{kind: commitSourceRecoveredRevision, content: content, capturedImage: existingRev.Annotations[revisionImageAnnotation]}, nil
	}

	if err != nil && !apierrors.IsNotFound(err) {
		return commitSource{}, fmt.Errorf("get existing revision ConfigMap: %w", err)
	}

	previous := workspaceobj.FindEnvironmentRevision(env.Status, env.Status.CurrentRevision)

	content, err := readRevisionContent(session, env.Namespace, previous)
	if err != nil {
		return commitSource{}, err
	}

	var image string
	if previous != nil {
		image = previous.Image
	}

	return commitSource{kind: commitSourceInherited, content: content, capturedImage: image}, nil
}

func needsCommitSystemCapture(env *workspacesv1alpha1.WorkspaceEnvironment, spec *envspec.EnvSpec) bool {
	return workspaceobj.EnvironmentCaptures(env) &&
		env.Spec.Scope != workspacesv1alpha1.EnvironmentScopePrefix &&
		workspaceobj.ChangesSystem(spec)
}

func (r *WorkspaceEnvironmentReconciler) acceptPendingCommit(ctx *environmentContext, env *workspacesv1alpha1.WorkspaceEnvironment, draftName string, pending *corev1.ConfigMap) (*acceptedCommit, error) {
	content, err := workspaceobj.DecodeEnvironmentRevisionContent(pending)
	if err != nil {
		workspaceobj.ApplyEnvironmentDraftCondition(env, workspacesv1alpha1.EnvironmentReasonInvalidPendingCommit, err.Error())
		return nil, nil
	}

	if reason, message := workspaceobj.CheckEnvSpec(env, content.Spec); reason != "" {
		workspaceobj.ApplyEnvironmentDraftCondition(env, reason, "The EnvSpec cannot be committed: "+message)
		return nil, nil
	}

	var image string
	if needsCommitSystemCapture(env, content.Spec) {
		image, err = r.syncCommitSystemCapture(ctx, env, draftName, content)
		if err != nil || image == "" {
			return nil, err
		}
	}

	// Write back to spec.envSpec's ConfigMap first, so a later reconcile never
	// replays the EnvSpec the draft replaced.
	written, err := writeBackEnvSpec(ctx, env, content.EnvSpec)
	if err != nil || !written {
		return nil, err
	}

	err = ctx.RefreshLive(ctx, func() *workspacesv1alpha1.WorkspaceEnvironment { return new(workspacesv1alpha1.WorkspaceEnvironment) })
	if err != nil {
		return nil, fmt.Errorf("re-fetch WorkspaceEnvironment after writing its EnvSpec: %w", err)
	}

	return &acceptedCommit{content: content, capturedImage: image}, nil
}

// writeBackEnvSpec writes an accepted commit's EnvSpec into the ConfigMap
// selected by spec.envSpec. When spec.envSpec is unset, it writes the owned
// ConfigMap EnvironmentEnvSpecName and updates env.Spec.EnvSpec to select it;
// a foreign ConfigMap of that name is rejected with
// EnvironmentReasonEnvSpecConflict.
func writeBackEnvSpec(ctx *environmentContext, env *workspacesv1alpha1.WorkspaceEnvironment, envSpec []byte) (bool, error) {
	reference := corev1.ConfigMapKeySelector{Name: workspacesv1alpha1.EnvironmentEnvSpecName(env.Name), Key: workspacesv1alpha1.EnvironmentEnvSpecKey}
	if env.Spec.EnvSpec != nil {
		reference = env.Spec.EnvSpec.ConfigMapRef
	}

	kubeClient := ctx.Kube().Client()
	configMap := &corev1.ConfigMap{Name: reference.Name, Namespace: env.Namespace}

	if env.Spec.EnvSpec == nil {
		existing, err := ctx.GetCachedOne[*corev1.ConfigMap](client.ObjectKeyFromObject(configMap))
		if err != nil && !apierrors.IsNotFound(err) {
			return false, fmt.Errorf("get ConfigMap %s: %w", reference.Name, err)
		}

		if err == nil && !metav1.IsControlledBy(existing, env) {
			workspaceobj.ApplyEnvironmentDraftCondition(env, workspacesv1alpha1.EnvironmentReasonEnvSpecConflict, fmt.Sprintf("ConfigMap %s exists and is not owned by the Environment, so the committed EnvSpec is not written to it; rename or delete it, or point spec.envSpec at it to use it", reference.Name))
			return false, nil
		}
	}

	_, err := controllerutil.CreateOrUpdate(ctx, kubeClient, configMap, func() error {
		if configMap.Data == nil {
			configMap.Data = make(map[string]string)
		}

		delete(configMap.BinaryData, reference.Key)
		configMap.Data[reference.Key] = string(envSpec)

		if configMap.CreationTimestamp.IsZero() {
			return controllerutil.SetControllerReference(env, configMap, ctx.Kube().Scheme())
		}

		return nil
	})
	if err != nil {
		return false, fmt.Errorf("write the committed EnvSpec to ConfigMap %s: %w", reference.Name, err)
	}

	if env.Spec.EnvSpec != nil {
		return true, nil
	}

	updated, err := ctx.GetCachedOne[*workspacesv1alpha1.WorkspaceEnvironment](client.ObjectKeyFromObject(env))
	if err != nil {
		return false, fmt.Errorf("re-fetch WorkspaceEnvironment before selecting its EnvSpec: %w", err)
	}

	updated.Spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: reference}

	err = kubeClient.Update(ctx, updated)
	if err != nil {
		return false, fmt.Errorf("select the committed EnvSpec ConfigMap: %w", err)
	}

	logf.FromContext(ctx).Info("Selected the committed EnvSpec ConfigMap", "configMap", reference.Name)

	return true, nil
}
