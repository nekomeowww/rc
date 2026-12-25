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
	"strconv"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/environmentbuild"
	"github.com/nekomeowww/rc/internal/objects/workspaces/environmentrevision"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	reasonCommitted         = "Committed"
	reasonNoCommitRequested = "NoCommitRequested"
	reasonCommitting        = "Committing"
	reasonStoppingEditor    = "StoppingEditor"
	reasonDraftNotReady     = "DraftNotReady"
)

// CommittedPhase owns Committed: it promotes the draft into a revision on
// spec.commit.
type CommittedPhase struct{}

// NewCommittedPhaseParams are the dependencies of CommittedPhase: it has none.
type NewCommittedPhaseParams struct{}

// NewCommittedPhase returns the constructor of CommittedPhase.
func NewCommittedPhase() func(NewCommittedPhaseParams) (*CommittedPhase, error) {
	return func(NewCommittedPhaseParams) (*CommittedPhase, error) {
		return &CommittedPhase{}, nil
	}
}

// Observe reports the latest spec.commit request. A request in
// flight is observed by Act.
func (p *CommittedPhase) Observe(pass *environmentPass) (reconcilex.Observation, error) {
	if !pass.commitPending() {
		return committed(pass.Object()), nil
	}

	return pass.keep(condCommitted, reconcilex.Unknown(reasonCommitting, "Committing request %d", pass.Object().Spec.Commit)), nil
}

func committed(env *workspacesv1alpha1.WorkspaceEnvironment) reconcilex.Observation {
	if env.Status.CommittedRequest == 0 {
		return reconcilex.Healthy(reasonNoCommitRequested, "No commit was requested")
	}

	return reconcilex.Healthy(reasonCommitted, "Commit request %d was promoted to a revision", env.Status.CommittedRequest)
}

// commitSourceKind says where the content of an in-flight commit comes from.
type commitSourceKind int

const (
	// commitSourcePending is the pending commit ConfigMap rcctl wrote.
	commitSourcePending commitSourceKind = iota
	// commitSourceRecoveredRevision is the revision ConfigMap of a promotion
	// that crashed after it deleted the pending commit ConfigMap and before
	// status recorded the revision.
	commitSourceRecoveredRevision
	// commitSourceInherited is the previous revision's content, for a commit
	// of files only.
	commitSourceInherited
)

type commitSource struct {
	kind          commitSourceKind
	pending       *corev1.ConfigMap
	content       workspaceobj.EnvironmentRevisionContent
	capturedImage string
}

// Act promotes the draft into the next revision once spec.commit
// asks for it: it stops the editor, waits for processes, captures the system
// part into an image when the Environment distributes one, writes the
// committed EnvSpec back to spec.envSpec, and records the revision.
func (p *CommittedPhase) Act(pass *environmentPass) (reconcilex.Observation, error) {
	env := pass.Object()
	if !pass.commitPending() {
		return committed(env), nil
	}

	draft, blocked, err := prepareDraftForCommit(pass)
	if draft == nil {
		return blocked, err
	}

	source, err := readCommitSource(pass, env.Status.CurrentRevision+1)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if source.kind == commitSourcePending {
		var waiting reconcilex.Observation

		source.content, source.capturedImage, waiting, err = acceptPendingCommit(pass, draft, source.pending)
		if !waiting.IsZero() || err != nil {
			return waiting, err
		}
	}

	workspaceobj.EnsureCurrentEnvironmentRevision(env)
	revision := env.Status.CurrentRevision + 1
	source.content.Image = source.capturedImage

	entry, err := createRevision(pass, revision, draft.Name, source.content)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	entry.Image = source.capturedImage

	// Delete the pending commit ConfigMap before status acknowledges the
	// commit, so a failure or crash cannot strand it. If the status write
	// fails, the next pass recovers the content from the revision ConfigMap
	// created above.
	if source.pending != nil {
		err = pass.Delete(source.pending)
		if err != nil {
			return reconcilex.Observation{}, fmt.Errorf("delete pending commit ConfigMap: %w", err)
		}
	}

	environmentrevision.Promote(env, entry, pass.cfg.RunnerImage().ToValue())
	env.Status.DraftVolumeClaimName = ""
	env.Status.EditorPodName = ""
	env.Status.CommittedRequest = env.Spec.Commit

	logf.FromContext(pass).Info("Promoted WorkspaceEnvironment draft", "revision", revision, "envSpecDigest", entry.EnvSpecDigest)

	return committed(env), nil
}

// prepareDraftForCommit returns the draft PVC once it is bound, owned, and
// free: no process runs and the editor Pod is gone. Otherwise it returns
// what the commit waits for.
func prepareDraftForCommit(pass *environmentPass) (*corev1.PersistentVolumeClaim, reconcilex.Observation, error) {
	env := pass.Object()
	if env.Status.DraftVolumeClaimName == "" {
		return nil, reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonNoDraft, "Environment has no draft to commit"), nil
	}

	if pass.activeExecs() {
		return nil, reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonActiveProcesses, "Environment draft cannot commit while processes are active"), nil
	}

	// Stopping the editor also resets the edit session: its session file
	// lives in the editor Pod's runtime emptyDir, so the next edit session
	// records into a new file and never proposes commands this commit took.
	if editor := pass.ownedEditor(); editor != nil {
		var err error
		if editor.DeletionTimestamp.IsZero() {
			err = pass.Delete(editor)
		}

		return nil, reconcilex.Unhealthy(reasonStoppingEditor, "Environment editor Pod is stopping before commit"), err
	}

	draft, err := pass.Get[corev1.PersistentVolumeClaim](pass.key(env.Status.DraftVolumeClaimName))
	if err != nil {
		return nil, reconcilex.Observation{}, err
	}

	if draft == nil {
		return nil, reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonDraftMissing, "Environment draft volume does not exist"), nil
	}

	err = volumeclaim.CheckOwner(draft, env)
	if err != nil {
		return nil, reconcilex.Unhealthy(workspacesv1alpha1.ReasonVolumeClaimConflict, "%s", err.Error()), nil
	}

	if draft.Status.Phase != corev1.ClaimBound {
		return nil, reconcilex.Unhealthy(reasonDraftNotReady, "Environment draft volume is not bound"), nil
	}

	return draft, reconcilex.Observation{}, nil
}

// readCommitSource reads the content of an in-flight commit: the pending
// commit ConfigMap; else the revision ConfigMap of an interrupted promotion;
// else the previous revision's content.
func readCommitSource(pass *environmentPass, nextRevision int64) (commitSource, error) {
	env := pass.Object()

	// NOTICE: uncached read right before promoting a commit, which cannot be
	// undone. rcctl writes the pending commit ConfigMap right before it
	// increments spec.commit, and a cache that has not seen the ConfigMap
	// yet would promote the draft with the previous revision's EnvSpec.
	pending, err := pass.GetLive[corev1.ConfigMap](pass.key(workspacesv1alpha1.EnvironmentPendingCommitName(env.Name)))
	if err != nil {
		return commitSource{}, err
	}

	if pending != nil {
		return commitSource{kind: commitSourcePending, pending: pending}, nil
	}

	recordKey := pass.key(workspaceobj.EnvironmentRevisionConfigMapName(env.Name, nextRevision))

	existing, err := pass.Get[corev1.ConfigMap](recordKey)
	if err != nil {
		return commitSource{}, err
	}

	if existing == nil {
		// NOTICE: uncached read right before promoting a commit with the
		// previous revision's content. After a crash between deleting the
		// pending commit and the status write, the revision ConfigMap is
		// the only record of the committed content, and a restarted
		// controller's cache may not have delivered it yet.
		existing, err = pass.GetLive[corev1.ConfigMap](recordKey)
		if err != nil {
			return commitSource{}, err
		}
	}

	if existing != nil && metav1.IsControlledBy(existing, env) {
		content, decodeErr := workspaceobj.DecodeEnvironmentRevisionContent(existing)
		if decodeErr != nil {
			return commitSource{}, decodeErr
		}

		return commitSource{
			kind:          commitSourceRecoveredRevision,
			content:       content,
			capturedImage: existing.Annotations[environmentrevision.ImageAnnotation],
		}, nil
	}

	previous := workspaceobj.FindEnvironmentRevision(env.Status, env.Status.CurrentRevision)

	content, err := readRevisionContent(pass, previous)
	if err != nil {
		return commitSource{}, err
	}

	var image string
	if previous != nil {
		image = previous.Image
	}

	return commitSource{kind: commitSourceInherited, content: content, capturedImage: image}, nil
}

// acceptPendingCommit checks the EnvSpec of the pending commit, captures its
// system part when it needs an image, and writes it back to spec.envSpec. It
// returns the content and captured image, or what the commit waits for.
func acceptPendingCommit(pass *environmentPass, draft *corev1.PersistentVolumeClaim, pending *corev1.ConfigMap) (workspaceobj.EnvironmentRevisionContent, string, reconcilex.Observation, error) {
	env := pass.Object()

	// rcctl sets a non-controller owner reference. A pending commit without
	// one for this Environment's UID was left by an earlier Environment of
	// the same name, or written by someone else.
	if !lo.ContainsBy(pending.OwnerReferences, func(ref metav1.OwnerReference) bool { return ref.UID == env.UID }) {
		return workspaceobj.EnvironmentRevisionContent{}, "", reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonInvalidPendingCommit,
			"ConfigMap %s is not owned by WorkspaceEnvironment %s; write the commit again with rcctl env commit", pending.Name, env.Name), nil
	}

	content, err := workspaceobj.DecodeEnvironmentRevisionContent(pending)
	if err != nil {
		return content, "", reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonInvalidPendingCommit, "%s", err.Error()), nil
	}

	if reason, message := workspaceobj.CheckEnvSpec(env, content.Spec); reason != "" {
		return content, "", reconcilex.Unhealthy(reason, "The EnvSpec cannot be committed: %s", message), nil
	}

	var image string
	if environmentbuild.NeedsCommitCapture(env, content.Spec) {
		var waiting reconcilex.Observation

		image, waiting, err = captureSystem(pass, draft, content)
		if image == "" {
			return content, "", waiting, err
		}
	}

	// Write back to spec.envSpec's ConfigMap first, so a later pass never
	// replays the EnvSpec the draft replaced.
	waiting, err := writeBackEnvSpec(pass, content.EnvSpec)
	if !waiting.IsZero() || err != nil {
		return content, "", waiting, err
	}

	return content, image, reconcilex.Observation{}, nil
}

// captureSystem creates or follows the build Pod that captures the system
// part of a committed Home EnvSpec into an image. It returns the image once
// the capture succeeded, or what the commit waits for.
func captureSystem(pass *environmentPass, draft *corev1.PersistentVolumeClaim, content workspaceobj.EnvironmentRevisionContent) (string, reconcilex.Observation, error) {
	env := pass.Object()
	request := strconv.FormatInt(env.Spec.Commit, 10)
	digest := content.Digest()
	pod := pass.buildPod

	switch {
	case pod != nil && !metav1.IsControlledBy(pod, env):
		return "", reconcilex.Unhealthy(reasonBuildPodConflict, "Pod %s is not owned by WorkspaceEnvironment %s", pod.Name, env.Name), nil
	case pod != nil && !pod.DeletionTimestamp.IsZero():
		return "", reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonCapturingSystem, "Waiting for the earlier build Pod %s to stop before capturing the system part", pod.Name), nil
	case pod != nil && (pod.Annotations[environmentbuild.CommitAnnotation] != request || pod.Annotations[environmentbuild.DigestAnnotation] != digest):
		// The kept Pod of an earlier build or capture makes room, as does a
		// capture of other content that rcctl rewrote under this request.
		return "", reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonCapturingSystem, "Replacing the earlier build Pod before capturing the system part"), deleteBuild(pass, pod)
	case pod == nil:
		applyCfg, buildCfg := workspaceobj.NewEnvironmentBuildConfigs(env, content.Spec, pass.platform)
		applyCfg.EnvSpec = environmentbuild.CaptureSpec(content.Spec)

		created, err := createBuildPod(pass, applyCfg, buildCfg, draft, map[string]string{
			environmentbuild.DigestAnnotation: digest,
			environmentbuild.CommitAnnotation: request,
		})
		if err != nil {
			return "", reconcilex.Observation{}, err
		}

		logf.FromContext(pass).Info("Created WorkspaceEnvironment capture Pod for a commit", "name", created.Name, "commit", request)

		pod = created
	}

	// The capture reports in status.build, so rcctl env logs follows it.
	build := environmentbuild.NewStatus(workspacesv1alpha1.EnvironmentBuildPhasePending, pod.Name, digest, 0, 0)

	switch pod.Status.Phase {
	case corev1.PodSucceeded:
		result, failure := environmentbuild.DecodeResult(pod, environmentbuild.ModeCapture)
		if failure != "" {
			return "", reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonCaptureFailed, "The capture of the system part failed: %s", failure), nil
		}

		result.ApplyStatus(build)
		build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseSucceeded
		env.Status.Build = build

		return environmentbuild.CapturedImage(result), reconcilex.Observation{}, nil
	case corev1.PodFailed:
		result, _ := workspaceobj.DecodeEnvironmentBuildResult(pod)
		result.ApplyStatus(build)
		build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseFailed
		env.Status.Build = build

		return "", reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonCaptureFailed, "%s; commit again to retry", environmentbuild.CaptureFailureMessage(pod, result)), nil
	case corev1.PodRunning:
		build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseRunning
	default:
	}

	env.Status.Build = build

	return "", reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonCapturingSystem, "Capturing the system part into an image in Pod %s before the revision becomes current", pod.Name), nil
}

// writeBackEnvSpec writes a committed EnvSpec into the ConfigMap that
// spec.envSpec selects. Without spec.envSpec, it writes the owned ConfigMap
// EnvironmentEnvSpecName and selects it in spec.envSpec; a ConfigMap of that
// name the Environment does not own is not written.
func writeBackEnvSpec(pass *environmentPass, envSpec []byte) (reconcilex.Observation, error) {
	env := pass.Object()

	reference := corev1.ConfigMapKeySelector{
		Name: workspacesv1alpha1.EnvironmentEnvSpecName(env.Name),
		Key:  workspacesv1alpha1.EnvironmentEnvSpecKey,
	}
	if env.Spec.EnvSpec != nil {
		reference = env.Spec.EnvSpec.ConfigMapRef
	}

	existing, err := pass.Get[corev1.ConfigMap](pass.key(reference.Name))
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if env.Spec.EnvSpec == nil && existing != nil && !metav1.IsControlledBy(existing, env) {
		return reconcilex.Unhealthy(workspacesv1alpha1.EnvironmentReasonEnvSpecConflict,
			"ConfigMap %s exists and is not owned by the Environment, so the committed EnvSpec is not written to it; rename or delete it, or point spec.envSpec at it to use it",
			reference.Name), nil
	}

	switch {
	case existing == nil:
		err = pass.Create(&corev1.ConfigMap{
			Name:      reference.Name,
			Namespace: env.Namespace,
			Data:      map[string]string{reference.Key: string(envSpec)},
		})
	case existing.Data[reference.Key] != string(envSpec) || existing.BinaryData[reference.Key] != nil:
		next := existing.DeepCopy()
		if next.Data == nil {
			next.Data = make(map[string]string)
		}

		delete(next.BinaryData, reference.Key)
		next.Data[reference.Key] = string(envSpec)

		// NOTICE: spec.envSpec may select a ConfigMap the user owns, so the
		// write keeps its other keys and its owner, which Pass.Apply would
		// replace.
		err = pass.Kube().Client().Patch(pass, next, client.MergeFromWithOptions(existing, client.MergeFromWithOptimisticLock{}))
	}

	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("write the committed EnvSpec to ConfigMap %s: %w", reference.Name, err)
	}

	if env.Spec.EnvSpec != nil {
		return reconcilex.Observation{}, nil
	}

	err = pass.PatchObject(func(target *workspacesv1alpha1.WorkspaceEnvironment) {
		target.Spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: reference}
	})
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("select the committed EnvSpec ConfigMap: %w", err)
	}

	logf.FromContext(pass).Info("Selected the committed EnvSpec ConfigMap", "configMap", reference.Name)

	return reconcilex.Observation{}, nil
}
