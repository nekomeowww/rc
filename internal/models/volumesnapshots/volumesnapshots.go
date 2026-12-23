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

// Package volumesnapshots provides stateless Kubernetes data access and
// builders for CSI VolumeSnapshot resources (snapshot.storage.k8s.io/v1)
// without coupling rc to external CSI snapshotter Go modules.
//
// External API reference (pinned):
//   - VolumeSnapshot group/version/kind and spec/status field names
//     (spec.source.persistentVolumeClaimName, spec.volumeSnapshotClassName,
//     status.readyToUse, status.error.message):
//     https://github.com/kubernetes-csi/external-snapshotter/blob/v8.2.0/client/apis/volumesnapshot/v1/types.go
package volumesnapshots

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	// ArchiveHomeUIDAnnotation records the UID of the Home PVC targeted by an
	// archive VolumeSnapshot so retries match the same in-flight snapshot.
	ArchiveHomeUIDAnnotation = "workspaces.rc.ayaka.io/archive-home-uid"
	// ArchiveGenerationAnnotation records the Workspace metadata.generation of
	// the suspend cycle that initiated the VolumeSnapshot, distinguishing
	// successive suspend cycles even before Status.SuspendedAt is stamped.
	ArchiveGenerationAnnotation = "workspaces.rc.ayaka.io/archive-generation"
	// ArchiveSuspendedAtAnnotation records the Workspace SuspendedAt timestamp
	// for the suspend cycle that initiated the VolumeSnapshot.
	ArchiveSuspendedAtAnnotation = "workspaces.rc.ayaka.io/archive-suspended-at"
)

// GVK is the GroupVersionKind of CSI VolumeSnapshot resources.
// Reference: https://github.com/kubernetes-csi/external-snapshotter/blob/v8.2.0/client/apis/volumesnapshot/v1/types.go
var GVK = schema.GroupVersionKind{
	Group:   "snapshot.storage.k8s.io",
	Version: "v1",
	Kind:    "VolumeSnapshot",
}

// ListGVK is the GroupVersionKind of CSI VolumeSnapshotList resources.
var ListGVK = schema.GroupVersionKind{
	Group:   "snapshot.storage.k8s.io",
	Version: "v1",
	Kind:    "VolumeSnapshotList",
}

// Option configures optional fields on a newly constructed VolumeSnapshot.
type Option func(*buildConfig)

type buildConfig struct {
	homeUID           types.UID
	generation        int64
	suspendedAt       *metav1.Time
	snapshotClassName string
}

// WithHomeUID records the Home PVC UID on the VolumeSnapshot annotations.
func WithHomeUID(uid types.UID) Option {
	return func(cfg *buildConfig) {
		cfg.homeUID = uid
	}
}

// WithGeneration records the Workspace generation of the suspend cycle on the
// VolumeSnapshot annotations when positive.
func WithGeneration(generation int64) Option {
	return func(cfg *buildConfig) {
		cfg.generation = generation
	}
}

// WithSuspendedAt records the Workspace SuspendedAt timestamp on the
// VolumeSnapshot annotations when non-nil and non-zero.
func WithSuspendedAt(t *metav1.Time) Option {
	return func(cfg *buildConfig) {
		cfg.suspendedAt = t
	}
}

// WithSnapshotClassName sets spec.volumeSnapshotClassName when non-empty.
func WithSnapshotClassName(name string) Option {
	return func(cfg *buildConfig) {
		cfg.snapshotClassName = strings.TrimSpace(name)
	}
}

// BuildName derives a unique DNS-1123 VolumeSnapshot name for workspaceName at
// timestamp and retry attempt.
func BuildName(workspaceName string, timestamp time.Time, attempt int) string {
	suffix := fmt.Sprintf("-snap-%d", timestamp.UTC().Unix())
	if attempt > 0 {
		suffix = fmt.Sprintf("-snap-%d-%d", timestamp.UTC().Unix(), attempt)
	}

	return k8sutils.FormatDNS1123LabelWithHash(workspaceName, suffix)
}

// New constructs an unstructured VolumeSnapshot targeting sourcePVCName.
func New(
	ws *workspacesv1alpha1.Workspace,
	name string,
	sourcePVCName string,
	opts ...Option,
) *unstructured.Unstructured {
	var cfg buildConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	spec := map[string]any{
		"source": map[string]any{
			"persistentVolumeClaimName": sourcePVCName,
		},
	}
	if cfg.snapshotClassName != "" {
		spec["volumeSnapshotClassName"] = cfg.snapshotClassName
	}

	annotations := map[string]string{}
	if cfg.homeUID != "" {
		annotations[ArchiveHomeUIDAnnotation] = string(cfg.homeUID)
	}
	if cfg.generation > 0 {
		annotations[ArchiveGenerationAnnotation] = strconv.FormatInt(cfg.generation, 10)
	}
	if cfg.suspendedAt != nil && !cfg.suspendedAt.IsZero() {
		annotations[ArchiveSuspendedAtAnnotation] = cfg.suspendedAt.UTC().Format(time.RFC3339Nano)
	}

	obj := &unstructured.Unstructured{
		Object: map[string]any{
			"spec": spec,
		},
	}
	obj.SetGroupVersionKind(GVK)
	obj.SetName(name)
	obj.SetNamespace(ws.Namespace)
	obj.SetLabels(map[string]string{
		workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name,
	})
	if len(annotations) > 0 {
		obj.SetAnnotations(annotations)
	}

	return obj
}

// CreateOwned sets ws as controller owner of snap and creates it.
func CreateOwned(session reconcilex.Session, ws *workspacesv1alpha1.Workspace, snap *unstructured.Unstructured) error {
	err := controllerutil.SetControllerReference(ws, snap, session.Kube().Scheme())
	if err != nil {
		return fmt.Errorf("set Workspace owner on VolumeSnapshot %s: %w", snap.GetName(), err)
	}

	err = session.Kube().Client().Create(session, snap)
	if err != nil {
		return fmt.Errorf("create VolumeSnapshot %s: %w", snap.GetName(), err)
	}

	return nil
}

// ListOwnedLive lists all VolumeSnapshots in ws.Namespace controlled by ws
// directly from the live APIReader. When the CSI VolumeSnapshot CRD is not
// installed in the cluster, it treats NoMatch/NotFound as an empty list so
// S3-archived Workspaces on clusters without external-snapshotter never block.
func ListOwnedLive(session reconcilex.Session, ws *workspacesv1alpha1.Workspace) ([]unstructured.Unstructured, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(ListGVK)

	err := session.Kube().LiveReader().List(
		session,
		list,
		client.InNamespace(ws.Namespace),
		client.MatchingLabels{
			workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name,
		},
	)
	if err != nil {
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("list VolumeSnapshots for Workspace %s: %w", ws.Name, err)
	}

	owned := make([]unstructured.Unstructured, 0, len(list.Items))
	for i := range list.Items {
		if metav1.IsControlledBy(&list.Items[i], ws) {
			owned = append(owned, list.Items[i])
		}
	}

	return owned, nil
}

// FindForArchiveCycle finds the newest non-terminating VolumeSnapshot
// targeting homeUID and the same suspend cycle. When both the snapshot and
// query carry SuspendedAt, those timestamps must match; when either is empty
// (such as a 0s afterSuspended snapshot created before WorkspaceRetentionReconciler
// stamps Status.SuspendedAt), ArchiveGenerationAnnotation must match generation
// so a snapshot from an earlier suspend cycle is never reused after a wake.
func FindForArchiveCycle(
	snaps []unstructured.Unstructured,
	homeUID types.UID,
	generation int64,
	suspendedAt *metav1.Time,
) *unstructured.Unstructured {
	wantUID := string(homeUID)
	wantGen := ""
	if generation > 0 {
		wantGen = strconv.FormatInt(generation, 10)
	}

	wantSuspended := ""
	if suspendedAt != nil && !suspendedAt.IsZero() {
		wantSuspended = suspendedAt.UTC().Format(time.RFC3339Nano)
	}

	var matched *unstructured.Unstructured
	for i := range snaps {
		snap := &snaps[i]
		if !snap.GetDeletionTimestamp().IsZero() {
			continue
		}

		ann := snap.GetAnnotations()
		if wantUID != "" && ann[ArchiveHomeUIDAnnotation] != wantUID {
			continue
		}

		snapSuspended := ann[ArchiveSuspendedAtAnnotation]
		if wantSuspended != "" && snapSuspended != "" {
			if snapSuspended != wantSuspended {
				continue
			}
		} else if wantGen == "" || ann[ArchiveGenerationAnnotation] != wantGen {
			continue
		}

		if matched == nil || compareSnapshotsNewestFirst(*snap, *matched) < 0 {
			matched = snap
		}
	}

	return matched
}

// ResolveSourceMode reads the bound CSI content for archives created before
// the controller recorded the source volume mode. Check both sides of the
// binding before trusting a cluster-scoped object referenced by name.
func ResolveSourceMode(session reconcilex.Session, ws *workspacesv1alpha1.Workspace, name string) (corev1.PersistentVolumeMode, error) {
	reader := session.Kube().LiveReader()
	snap := new(unstructured.Unstructured)
	snap.SetGroupVersionKind(GVK)
	err := reader.Get(session, client.ObjectKey{Namespace: ws.Namespace, Name: name}, snap)
	if err != nil {
		return "", fmt.Errorf("get restore VolumeSnapshot %s: %w", name, err)
	}
	if !metav1.IsControlledBy(snap, ws) || !IsReadyToUse(snap) || snap.GetDeletionTimestamp() != nil || snap.GetUID() == "" {
		return "", fmt.Errorf("VolumeSnapshot %s is not a ready Workspace archive", name)
	}

	bound, _, err := unstructured.NestedString(snap.Object, "status", "boundVolumeSnapshotContentName")
	if err != nil || bound == "" {
		return "", fmt.Errorf("VolumeSnapshot %s has no bound content", name)
	}

	content := new(unstructured.Unstructured)
	content.SetGroupVersionKind(GVK.GroupVersion().WithKind("VolumeSnapshotContent"))
	err = reader.Get(session, client.ObjectKey{Name: bound}, content)
	if err != nil {
		return "", fmt.Errorf("get content for VolumeSnapshot %s: %w", name, err)
	}

	ref, _, err := unstructured.NestedMap(content.Object, "spec", "volumeSnapshotRef")
	if err != nil || ref["namespace"] != ws.Namespace || ref["name"] != name || ref["uid"] != string(snap.GetUID()) || content.GetDeletionTimestamp() != nil {
		return "", fmt.Errorf("VolumeSnapshot %s content binding does not match", name)
	}

	mode, _, err := unstructured.NestedString(content.Object, "spec", "sourceVolumeMode")
	if err != nil || (mode != string(corev1.PersistentVolumeBlock) && mode != string(corev1.PersistentVolumeFilesystem)) {
		return "", fmt.Errorf("VolumeSnapshot %s has no valid source volume mode", name)
	}

	return corev1.PersistentVolumeMode(mode), nil
}

// IsReadyToUse reports whether snap.status.readyToUse is true.
func IsReadyToUse(snap *unstructured.Unstructured) bool {
	if snap == nil {
		return false
	}

	ready, found, err := unstructured.NestedBool(snap.Object, "status", "readyToUse")

	return err == nil && found && ready
}

// ErrorMessage returns snap.status.error.message when present.
func ErrorMessage(snap *unstructured.Unstructured) string {
	if snap == nil {
		return ""
	}

	msg, found, err := unstructured.NestedString(snap.Object, "status", "error", "message")
	if err != nil || !found {
		return ""
	}

	return strings.TrimSpace(msg)
}

// Delete deletes snap if it is not already absent, returning whether removal
// has completed (true when already NotFound).
func Delete(session reconcilex.Session, snap *unstructured.Unstructured) (bool, error) {
	if snap == nil {
		return true, nil
	}
	if !snap.GetDeletionTimestamp().IsZero() {
		return false, nil
	}

	err := session.Kube().Client().Delete(session, snap)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return true, nil
		}

		return false, fmt.Errorf("delete VolumeSnapshot %s: %w", snap.GetName(), err)
	}

	return false, nil
}

// PruneOldReady deletes older ready VolumeSnapshots beyond keepLatest while
// always preserving preserveName, retaining at most keepLatest ready snapshots.
func PruneOldReady(
	session reconcilex.Session,
	snaps []unstructured.Unstructured,
	keepLatest int,
	preserveName string,
) error {
	if keepLatest < 1 {
		keepLatest = 1
	}

	others := make([]unstructured.Unstructured, 0, len(snaps))
	preservedFound := false

	for i := range snaps {
		if !snaps[i].GetDeletionTimestamp().IsZero() || !IsReadyToUse(&snaps[i]) {
			continue
		}
		if preserveName != "" && snaps[i].GetName() == preserveName {
			preservedFound = true
			continue
		}

		others = append(others, snaps[i])
	}

	slices.SortFunc(others, compareSnapshotsNewestFirst)

	otherQuota := keepLatest
	if preservedFound {
		otherQuota = keepLatest - 1
	}

	for i := otherQuota; i < len(others); i++ {
		_, err := Delete(session, &others[i])
		if err != nil {
			return err
		}
	}

	return nil
}

// DeleteAllOwned deletes every VolumeSnapshot owned by ws and returns true once
// none remain.
func DeleteAllOwned(session reconcilex.Session, ws *workspacesv1alpha1.Workspace) (bool, error) {
	snaps, err := ListOwnedLive(session, ws)
	if err != nil {
		return false, err
	}
	if len(snaps) == 0 {
		return true, nil
	}

	allRemoved := true
	for i := range snaps {
		removed, err := Delete(session, &snaps[i])
		if err != nil {
			return false, err
		}

		allRemoved = allRemoved && removed
	}

	return allRemoved, nil
}

func compareSnapshotsNewestFirst(a, b unstructured.Unstructured) int {
	aTime := a.GetCreationTimestamp().Time
	bTime := b.GetCreationTimestamp().Time
	if !aTime.Equal(bTime) {
		if aTime.After(bTime) {
			return -1
		}

		return 1
	}

	return cmp.Compare(b.GetName(), a.GetName())
}
