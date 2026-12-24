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
	stderrors "errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/environmentclaims"
	"github.com/nekomeowww/rc/internal/models/workspaceaccess"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/environmenteditor"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	reasonDraftReady           = "DraftReady"
	reasonEditorStopped        = "EditorStopped"
	reasonEditorStopping       = "EditorStopping"
	reasonEditorPodConflict    = "EditorPodConflict"
	reasonRuntimeChangeBlocked = "RuntimeChangeBlocked"
	reasonReplacingEditor      = "ReplacingEditor"
	reasonDraftVolumeMismatch  = "DraftVolumeMismatch"
)

// observeDraftReady reports whether the draft can run edit processes: a
// bound draft PVC, owned by the Environment and cloned from the current
// revision, mounted by a ready editor Pod.
func observeDraftReady(pass *environmentPass) (reconcilex.Observation, error) {
	env := pass.Object()
	if env.Status.DraftVolumeClaimName == "" {
		return reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonNoDraft, "Environment has no draft"), nil
	}

	draft, err := pass.Get[corev1.PersistentVolumeClaim](pass.key(env.Status.DraftVolumeClaimName))
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if draft == nil {
		return reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonDraftMissing, "Environment draft volume does not exist"), nil
	}

	observation, err := observeDraftClaim(pass, draft)
	if !observation.IsZero() || err != nil {
		return observation, err
	}

	return observeEditor(pass), nil
}

// observeDraftClaim reports what keeps draft from being mounted, or the
// zero Observation when nothing does.
func observeDraftClaim(pass *environmentPass, draft *corev1.PersistentVolumeClaim) (reconcilex.Observation, error) {
	env := pass.Object()

	err := volumeclaim.CheckOwner(draft, env)
	if err != nil {
		return reconcilex.Unhealthy(workspacesv1alpha1.ReasonVolumeClaimConflict, "%s", err.Error()), nil
	}

	if !workspaceobj.EnvironmentClaimMatches(draft, env.Spec.Storage, env.Status.CurrentVolumeClaimName) {
		return reconcilex.Unhealthy(reasonDraftVolumeMismatch, "Environment draft volume does not clone current"), nil
	}

	if !environmentclaims.IsBound(draft) {
		return observeUnboundClaim(pass, draft, "Environment draft volume is provisioning")
	}

	return reconcilex.Observation{}, nil
}

func observeEditor(pass *environmentPass) reconcilex.Observation {
	env := pass.Object()
	editor := pass.ownedEditor()

	switch {
	case editor == nil && pass.editor != nil:
		return reconcilex.Unhealthy(reasonEditorPodConflict, "Pod %s is not owned by WorkspaceEnvironment %s", pass.editor.Name, env.Name)
	case editor == nil:
		return reconcilex.Unhealthy(reasonEditorStopped, "Environment draft is retained while the editor is stopped")
	case !editor.DeletionTimestamp.IsZero():
		return reconcilex.Unhealthy(reasonEditorStopping, "Environment editor Pod %s is stopping", editor.Name)
	case !conditions.IsPodReady(editor):
		return reconcilex.Unhealthy(workspaceobj.ReasonStarting, "Environment editor Pod is starting")
	default:
		return reconcilex.Healthy(reasonDraftReady, "Environment draft editor is ready")
	}
}

// actDraftReady replaces an editor rendered for an earlier spec, and, while
// a WorkspaceExec targets the Environment, provisions the draft PVC, the
// namespace's Workspace access, and the editor Pod.
func actDraftReady(pass *environmentPass) (reconcilex.Observation, error) {
	env := pass.Object()
	if pass.commitPending() {
		// The commit owns the draft and stops the editor.
		return reconcilex.Observation{}, nil
	}

	editor := pass.ownedEditor()
	if editor != nil && editor.DeletionTimestamp.IsZero() {
		replacing, err := replaceChangedEditor(pass, editor)
		if !replacing.IsZero() || err != nil {
			return replacing, err
		}
	}

	env.Status.EditorPodName = ""
	if editor != nil {
		env.Status.EditorPodName = editor.Name
	}

	if !pass.activeExecs() {
		return reconcilex.Observation{}, nil
	}

	draft, waiting, err := ensureDraft(pass)
	if draft == nil {
		return waiting, err
	}

	// TODO: workspaceaccess.Upsert still takes the deprecated
	// reconcilex.Session. Pass it a client when the model helpers move off
	// Session (T10 of the reconcile redesign).
	err = workspaceaccess.Upsert(reconcilex.NewSession(pass, pass.Kube()), env.Namespace)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if editor != nil {
		return reconcilex.Observation{}, nil
	}

	if pass.editor != nil {
		return reconcilex.Unhealthy(reasonEditorPodConflict, "Pod %s is not owned by WorkspaceEnvironment %s", pass.editor.Name, env.Name), nil
	}

	editor, err = workspaceobj.NewEditorPod(
		env,
		draft.Name,
		pass.cfg.EditorImage().ToValue(),
		pass.cfg.RCKubeImage().ToValue(),
		workspaceobj.WithEditorBlockVolume(environmentclaims.VolumeMode(draft) == corev1.PersistentVolumeBlock),
	)
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("build WorkspaceEnvironment editor Pod: %w", err)
	}

	err = pass.Create(editor)
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("create WorkspaceEnvironment editor Pod: %w", err)
	}

	logf.FromContext(pass).Info("Created WorkspaceEnvironment editor Pod", "name", editor.Name)

	env.Status.EditorPodName = editor.Name

	return reconcilex.Unhealthy(workspaceobj.ReasonStarting, "Environment editor Pod is starting"), nil
}

// replaceChangedEditor deletes editor when it no longer matches the spec
// and no process runs in it. It returns the zero Observation when editor
// matches.
func replaceChangedEditor(pass *environmentPass, editor *corev1.Pod) (reconcilex.Observation, error) {
	change, err := environmenteditor.DetectChange(pass.Object(), editor)
	if err != nil || change == environmenteditor.Unchanged {
		return reconcilex.Observation{}, err
	}

	blocked, restarting := "Environment editor runtime changed while processes are active", "Environment editor Pod is restarting with updated runtime settings"
	if change == environmenteditor.ResourcesChanged {
		blocked, restarting = "Environment editor resources changed while processes are active", "Environment editor Pod is restarting with updated compute resources"
	}

	if pass.activeExecs() {
		return reconcilex.Unhealthy(reasonRuntimeChangeBlocked, "%s", blocked), nil
	}

	err = pass.Delete(editor)
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("replace Environment editor Pod: %w", err)
	}

	return reconcilex.Unhealthy(reasonReplacingEditor, "%s", restarting), nil
}

// ensureDraft returns the bound draft PVC, creating it as a clone of the
// current PVC when there is none, or what the draft waits for.
func ensureDraft(pass *environmentPass) (*corev1.PersistentVolumeClaim, reconcilex.Observation, error) {
	env := pass.Object()
	name := cmp.Or(env.Status.DraftVolumeClaimName, volumeclaim.Name(volumeclaim.EnvironmentDraft, env.Name, env.Status.CurrentRevision+1))

	draft, err := pass.Get[corev1.PersistentVolumeClaim](pass.key(name))
	if err != nil {
		return nil, reconcilex.Observation{}, err
	}

	if draft == nil {
		observation, err := createDraft(pass, name)
		return nil, observation, err
	}

	env.Status.DraftVolumeClaimName = draft.Name

	observation, err := observeDraftClaim(pass, draft)
	if !observation.IsZero() || err != nil {
		return nil, observation, err
	}

	return draft, reconcilex.Observation{}, nil
}

// createDraft creates the draft PVC name as a clone of the current PVC, with
// the volume mode the current PVC actually has.
func createDraft(pass *environmentPass, name string) (reconcilex.Observation, error) {
	env := pass.Object()
	source := env.Status.CurrentVolumeClaimName

	var sourceClaim *corev1.PersistentVolumeClaim
	if source != "" {
		var err error

		sourceClaim, err = pass.Get[corev1.PersistentVolumeClaim](pass.key(source))
		if err != nil {
			return reconcilex.Observation{}, err
		}

		if sourceClaim == nil {
			// The PVC watch wakes the pass when the source appears.
			return reconcilex.Unhealthy(workspaceobj.ReasonProvisioning, "Waiting for source PVC %s of WorkspaceEnvironment %s", source, env.Name), nil
		}
	}

	// With a fetched source, ValidateCloneSource returns only permanent
	// rejections, so its retry delay is unused.
	mode, err := environmentclaims.ValidateCloneSource(env, source, sourceClaim, 0)
	if rejection, ok := stderrors.AsType[*reconcilex.ConditionError](err); ok {
		return reconcilex.Unhealthy(rejection.Reason, "%s", rejection.Message), nil
	}

	if err != nil {
		return reconcilex.Observation{}, err
	}

	draft := environmentclaims.New(env, environmentclaims.Inputs{
		Name:             name,
		SourceClaimName:  source,
		VolumeMode:       mode,
		StorageClassName: pass.cfg.StorageClass().ToValue(),
	})

	err = pass.Create(draft)
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("create WorkspaceEnvironment draft PersistentVolumeClaim: %w", err)
	}

	logf.FromContext(pass).Info("Created WorkspaceEnvironment draft PersistentVolumeClaim", "name", draft.Name)

	env.Status.DraftVolumeClaimName = draft.Name
	env.Status.EditorPodName = ""

	return reconcilex.Unhealthy(workspaceobj.ReasonProvisioning, "Environment draft volume is provisioning"), nil
}
