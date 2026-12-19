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
	"errors"
	"fmt"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/storagearchive"
)

// archiveStatus carries the last successful snapshot through retries and
// failures. Only a completed push can replace that recovery point.
func archiveStatus(workspace *workspacesv1alpha1.Workspace, state workspacesv1alpha1.WorkspaceStorageArchiveState, detail string) *workspacesv1alpha1.WorkspaceStorageArchiveStatus {
	status := &workspacesv1alpha1.WorkspaceStorageArchiveStatus{State: state, LastError: detail}
	if previous := workspace.Status.StorageArchive; previous != nil {
		status.SnapshotID = previous.SnapshotID
		status.ArchivedAt = previous.ArchivedAt.DeepCopy()
	}
	return status
}

// Delete only the PVC observed before archiving or cancelling a restore.
// A new claim may already occupy the same name when cleanup reaches the API.
func (r *WorkspaceReconciler) deleteArchivedHome(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace) error {
	if resolved.HomeClaimMissing || resolved.HomeClaimName == "" {
		return nil
	}
	if resolved.HomeClaimUID == "" {
		return fmt.Errorf("delete archived home PVC %s: missing observed UID", resolved.HomeClaimName)
	}

	claim := &corev1.PersistentVolumeClaim{
		Namespace: workspace.Namespace,
		Name:      resolved.HomeClaimName,
	}
	deleted, err := r.kube().DeleteOne(ctx, claim, client.Preconditions{UID: &resolved.HomeClaimUID})
	if err != nil {
		return fmt.Errorf("delete archived home PVC: %w", err)
	}
	if deleted {
		logf.FromContext(ctx).Info("Deleted archived Workspace home PVC", "pvc", claim.Name)
	}

	return nil
}

func (r *WorkspaceReconciler) ensureArchiveHoldPod(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace, mgrCfg workspaceobj.ReconciledManagerConfig) error {
	if resolved == nil || resolved.HomeClaimName == "" {
		return nil
	}

	pod := new(corev1.Pod)
	key := client.ObjectKey{Namespace: workspace.Namespace, Name: storagearchive.HoldPodName(workspace)}

	err := r.APIReader.Get(ctx, key, pod)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("get archive hold Pod: %w", err)
		}
	} else {
		return checkArchiveOwner(workspace, pod)
	}

	hold := storagearchive.BuildHoldPod(workspace, resolved.HomeClaimName, resolved.HomeBlockVolume, mgrCfg.StorageArchive, mgrCfg.ArchivePlacement(workspace, resolved))

	err = controllerutil.SetControllerReference(workspace, hold, r.Scheme)
	if err != nil {
		return fmt.Errorf("set Workspace owner on archive hold Pod: %w", err)
	}

	err = r.Create(ctx, hold)
	if err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create archive hold Pod: %w", err)
	}

	return nil
}

// Archive names can be reused across Workspace incarnations. A successful
// push only authorizes removing Home if the Job belongs to this Workspace.
func checkArchiveOwner(workspace *workspacesv1alpha1.Workspace, obj client.Object) error {
	if !metav1.IsControlledBy(obj, workspace) {
		return fmt.Errorf("archive object %s is not controlled by Workspace %s", obj.GetName(), workspace.Name)
	}

	return nil
}

func (r *WorkspaceReconciler) deleteArchiveObject(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	key client.ObjectKey,
	obj client.Object,
	kind string,
) (bool, error) {
	err := r.APIReader.Get(ctx, key, obj)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return true, nil
		}

		return false, fmt.Errorf("get %s: %w", kind, err)
	}

	return r.deleteObservedArchiveObject(ctx, workspace, obj, kind)
}

// Use the UID read with the Job result, even across a Workspace status write.
func (r *WorkspaceReconciler) deleteObservedArchiveObject(ctx context.Context, workspace *workspacesv1alpha1.Workspace, obj client.Object, kind string) (bool, error) {
	err := checkArchiveOwner(workspace, obj)
	if err != nil {
		if !workspace.DeletionTimestamp.IsZero() {
			// An unrelated object must not block removal of the Workspace finalizer.
			return true, nil
		}

		return false, err
	}

	if !obj.GetDeletionTimestamp().IsZero() {
		return false, nil
	}

	uid := obj.GetUID()
	opts := []client.DeleteOption{client.Preconditions{UID: &uid}}
	if _, isJob := obj.(*batchv1.Job); isJob {
		opts = append(opts, client.PropagationPolicy(metav1.DeletePropagationBackground))
	}

	err = r.Delete(ctx, obj, opts...)
	if err != nil && !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("delete %s: %w", kind, err)
	}

	return false, nil
}

func (r *WorkspaceReconciler) deleteArchiveHoldPod(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (bool, error) {
	key := client.ObjectKey{Namespace: workspace.Namespace, Name: storagearchive.HoldPodName(workspace)}

	return r.deleteArchiveObject(ctx, workspace, key, new(corev1.Pod), "archive hold Pod")
}

// deleteArchivePushJob cancels and removes any in-flight or leftover archive
// Job so waking during Archiving cannot orphan the Job or cause a subsequent
// suspend to treat a stale Complete Job as a fresh archive.
func (r *WorkspaceReconciler) deleteArchivePushJob(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (bool, error) {
	key := client.ObjectKey{Namespace: workspace.Namespace, Name: storagearchive.PushJobName(workspace)}

	return r.deleteArchiveObject(ctx, workspace, key, new(batchv1.Job), "archive push Job")
}

func (r *WorkspaceReconciler) deleteArchiveRestoreJob(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (bool, error) {
	key := client.ObjectKey{Namespace: workspace.Namespace, Name: storagearchive.RestoreJobName(workspace)}

	return r.deleteArchiveObject(ctx, workspace, key, new(batchv1.Job), "archive restore Job")
}

func (r *WorkspaceReconciler) ensureArchiveCredsSecret(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	target storagearchive.Target,
	repoPass string,
	archiveCfg storagearchive.Config,
) (time.Time, error) {
	if r.StorageArchiveClient == nil {
		return time.Time{}, errors.New("storage archive client is not configured")
	}

	sessionDuration := archiveCfg.SessionDurationOrDefault()

	creds, err := r.StorageArchiveClient.MintScopedCredentials(ctx, target.Bucket, target.Region, target.Prefix, sessionDuration)
	if err != nil {
		return time.Time{}, fmt.Errorf("mint scoped archive STS credentials: %w", err)
	}

	data := map[string][]byte{
		storagearchive.SecretKeyAccessKey: []byte(creds.AccessKeyID),
		storagearchive.SecretKeySecretKey: []byte(creds.SecretAccessKey),
	}
	if repoPass != "" {
		data[storagearchive.SecretKeyRepoPassword] = []byte(repoPass)
	}

	var (
		annotations map[string]string
		expiresAt   time.Time
	)

	if creds.SessionToken != "" {
		data[storagearchive.SecretKeySessionToken] = []byte(creds.SessionToken)

		expiresAt = creds.Expiration.UTC()
		if expiresAt.IsZero() {
			expiresAt = r.clock().Now().UTC().Add(sessionDuration)
		}

		annotations = map[string]string{
			storagearchive.CredsExpiresAtAnnotation: expiresAt.Format(time.RFC3339),
		}
	}

	secret := &corev1.Secret{
		Name:        storagearchive.CredsSecretName(workspace),
		Namespace:   workspace.Namespace,
		Annotations: annotations,
		Labels: map[string]string{
			workspaceobj.WorkspaceManagedByLabel: workspace.Name,
		},
		Type: corev1.SecretTypeOpaque,
		Data: data,
	}

	err = controllerutil.SetControllerReference(workspace, secret, r.Scheme)
	if err != nil {
		return time.Time{}, fmt.Errorf("set Workspace owner on archive creds Secret: %w", err)
	}

	existing := new(corev1.Secret)

	err = r.APIReader.Get(ctx, client.ObjectKeyFromObject(secret), existing)
	if err != nil {
		if apierrors.IsNotFound(err) {
			err = r.Create(ctx, secret)
			if err != nil {
				return time.Time{}, fmt.Errorf("create archive creds Secret: %w", err)
			}

			return expiresAt, nil
		}

		return time.Time{}, fmt.Errorf("get archive creds Secret: %w", err)
	}

	existing.Data = secret.Data
	existing.StringData = nil

	if expiresAt.IsZero() {
		delete(existing.Annotations, storagearchive.CredsExpiresAtAnnotation)
	} else {
		if existing.Annotations == nil {
			existing.Annotations = map[string]string{}
		}

		existing.Annotations[storagearchive.CredsExpiresAtAnnotation] = expiresAt.Format(time.RFC3339)
	}

	err = r.Update(ctx, existing)
	if err != nil {
		return time.Time{}, fmt.Errorf("update archive creds Secret: %w", err)
	}

	return expiresAt, nil
}

// ensureArchiveRestoreCredsFresh refreshes the scoped STS credentials Secret
// while a Workspace is restoring and its restore-home initContainer has not yet
// exited 0. This recovers restores delayed by node provisioning, image pulls,
// or large snapshots that outlive the initial STS token.
func (r *WorkspaceReconciler) ensureArchiveRestoreCredsFresh(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
	pod *corev1.Pod,
) (time.Duration, error) {
	if !storagearchive.Enabled(workspace) || !storagearchive.IsRestoring(workspace) || resolved.Runtime.OS() != corev1.Linux {
		return 0, nil
	}

	if !storagearchive.PodHasRestoreInitContainer(pod) || storagearchive.RestoreInitSucceeded(pod) {
		return 0, nil
	}

	return r.refreshArchiveRestoreCredsSecret(ctx, workspace, r.effectiveManagerConfig(ctx, workspace, resolved).StorageArchive)
}

func (r *WorkspaceReconciler) refreshArchiveRestoreCredsSecret(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	archiveCfg storagearchive.Config,
) (time.Duration, error) {
	secret := new(corev1.Secret)
	key := client.ObjectKey{Namespace: workspace.Namespace, Name: storagearchive.CredsSecretName(workspace)}

	err := r.APIReader.Get(ctx, key, secret)
	if err != nil && !apierrors.IsNotFound(err) {
		return 0, fmt.Errorf("get archive creds Secret: %w", err)
	}

	now := r.clock().Now().UTC()

	if err == nil {
		expiresAt, hasExpiry := storagearchive.CredsExpiresAt(secret)
		if !hasExpiry && !storagearchive.SecretHasSessionToken(secret) {
			return 0, nil
		}

		if hasExpiry {
			refreshAt := expiresAt.Add(-storagearchive.CredsRefreshMargin)
			if now.Before(refreshAt) {
				return refreshAt.Sub(now), nil
			}
		}
	}

	target := archiveCfg.ResolveTarget(workspace)

	err = storagearchive.ValidateTarget(target)
	if err != nil {
		return 0, err
	}

	var repoPass string

	isBlockRestore := workspace.Status.StorageArchive != nil && storagearchive.IsExt4BlockSnapshot(workspace.Status.StorageArchive.SnapshotID)
	if !isBlockRestore || strings.TrimSpace(archiveCfg.RepoPasswordSecret) != "" {
		repoPass, err = archiveCfg.DeriveRepoPassword(workspace)
		if err != nil {
			return 0, err
		}
	}

	expiresAt, err := r.ensureArchiveCredsSecret(ctx, workspace, target, repoPass, archiveCfg)
	if err != nil {
		return 0, err
	}

	logf.FromContext(ctx).Info("Refreshed archive restore STS credentials Secret", "secret", key.Name)

	if expiresAt.IsZero() {
		return 0, nil
	}

	if delay := expiresAt.Add(-storagearchive.CredsRefreshMargin).Sub(now); delay > 0 {
		return delay, nil
	}

	return workspaceDependencyRequeue, nil
}

func (r *WorkspaceReconciler) deleteArchiveCredsSecret(ctx context.Context, workspace *workspacesv1alpha1.Workspace) error {
	secret := new(corev1.Secret)
	secret.Name = storagearchive.CredsSecretName(workspace)
	secret.Namespace = workspace.Namespace

	err := r.Delete(ctx, secret)
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete archive creds Secret: %w", err)
	}

	return nil
}

func (r *WorkspaceReconciler) findArchiveJobTerminatedStatus(
	ctx context.Context,
	job *batchv1.Job,
	match func(*corev1.ContainerStateTerminated) bool,
) *corev1.ContainerStateTerminated {
	pods := new(corev1.PodList)

	err := r.APIReader.List(ctx, pods,
		client.InNamespace(job.Namespace),
		client.MatchingLabels{"job-name": job.Name},
	)
	if err != nil {
		return nil
	}

	for i := range pods.Items {
		pod := &pods.Items[i]
		for _, cs := range pod.Status.ContainerStatuses {
			if cs.State.Terminated != nil && match(cs.State.Terminated) {
				return cs.State.Terminated
			}
		}
	}

	return nil
}

func (r *WorkspaceReconciler) readArchiveJobSnapshotID(ctx context.Context, job *batchv1.Job) string {
	term := r.findArchiveJobTerminatedStatus(ctx, job, func(t *corev1.ContainerStateTerminated) bool {
		return t.ExitCode == 0 && strings.TrimSpace(t.Message) != ""
	})
	if term == nil {
		return "latest"
	}

	candidate := strings.TrimSpace(term.Message)
	if !storagearchive.IsValidSnapshotID(candidate) {
		return "latest"
	}

	return candidate
}

// readArchiveJobFailureReason reports only the exit code and container Reason
// (never raw termination message text) so credential material from the Job
// container cannot be echoed into Workspace.Status.
func (r *WorkspaceReconciler) readArchiveJobFailureReason(ctx context.Context, job *batchv1.Job) string {
	return r.formatArchiveJobFailureReason(ctx, job, "archive Job", "keeping local PVC intact for retry")
}

func (r *WorkspaceReconciler) readArchiveRestoreJobFailureReason(ctx context.Context, job *batchv1.Job) string {
	return r.formatArchiveJobFailureReason(ctx, job, "archive restore Job", "will retry")
}

func (r *WorkspaceReconciler) formatArchiveJobFailureReason(ctx context.Context, job *batchv1.Job, subject, tail string) string {
	term := r.findArchiveJobTerminatedStatus(ctx, job, func(t *corev1.ContainerStateTerminated) bool {
		return t.ExitCode != 0
	})
	if term == nil {
		return fmt.Sprintf("%s failed; %s", subject, tail)
	}

	if term.Reason != "" {
		return fmt.Sprintf("%s failed (exit %d, %s); %s", subject, term.ExitCode, term.Reason, tail)
	}

	return fmt.Sprintf("%s failed (exit %d); %s", subject, term.ExitCode, tail)
}
