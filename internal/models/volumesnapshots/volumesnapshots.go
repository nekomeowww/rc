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
package volumesnapshots

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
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
	// ArchiveSuspendedAtAnnotation records the Workspace SuspendedAt timestamp
	// for the suspend cycle that initiated the VolumeSnapshot.
	ArchiveSuspendedAtAnnotation = "workspaces.rc.ayaka.io/archive-suspended-at"
)

// GVK is the GroupVersionKind of CSI VolumeSnapshot resources.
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

// SnapshotName builds a DNS-1123 VolumeSnapshot name for ws at timestamp.
func SnapshotName(workspaceName string, timestamp time.Time) string {
	suffix := fmt.Sprintf("-snap-%d", timestamp.UTC().Unix())

	return k8sutils.FormatDNS1123LabelWithHash(workspaceName, suffix)
}

// New constructs an unstructured VolumeSnapshot targeting sourcePVCName.
func New(
	ws *workspacesv1alpha1.Workspace,
	name string,
	sourcePVCName string,
	homeUID types.UID,
	suspendedAt *metav1.Time,
	snapshotClassName string,
) *unstructured.Unstructured {
	spec := map[string]any{
		"source": map[string]any{
			"persistentVolumeClaimName": sourcePVCName,
		},
	}
	if strings.TrimSpace(snapshotClassName) != "" {
		spec["volumeSnapshotClassName"] = strings.TrimSpace(snapshotClassName)
	}

	annotations := map[string]string{}
	if homeUID != "" {
		annotations[ArchiveHomeUIDAnnotation] = string(homeUID)
	}
	if suspendedAt != nil && !suspendedAt.IsZero() {
		annotations[ArchiveSuspendedAtAnnotation] = suspendedAt.UTC().Format(time.RFC3339Nano)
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
// directly from the live APIReader.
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
		if apierrors.IsNotFound(err) {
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

// FindForArchiveCycle finds an existing non-terminating VolumeSnapshot
// targeting homeUID (and suspendedAt when recorded) among snaps.
func FindForArchiveCycle(
	snaps []unstructured.Unstructured,
	homeUID types.UID,
	suspendedAt *metav1.Time,
) *unstructured.Unstructured {
	wantUID := string(homeUID)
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
		if wantSuspended != "" && ann[ArchiveSuspendedAtAnnotation] != wantSuspended {
			continue
		}

		if matched == nil || snap.GetCreationTimestamp().After(matched.GetCreationTimestamp().Time) {
			matched = snap
		}
	}

	return matched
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
	if apierrors.IsNotFound(err) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("delete VolumeSnapshot %s: %w", snap.GetName(), err)
	}

	return false, nil
}

// PruneOldReady deletes older ready VolumeSnapshots owned by ws beyond
// keepLatest while always preserving preserveName.
func PruneOldReady(
	session reconcilex.Session,
	ws *workspacesv1alpha1.Workspace,
	snaps []unstructured.Unstructured,
	keepLatest int,
	preserveName string,
) error {
	if keepLatest < 1 {
		keepLatest = 1
	}

	ready := make([]unstructured.Unstructured, 0, len(snaps))
	for i := range snaps {
		if snaps[i].GetDeletionTimestamp().IsZero() && IsReadyToUse(&snaps[i]) {
			ready = append(ready, snaps[i])
		}
	}

	slices.SortFunc(ready, func(a, b unstructured.Unstructured) int {
		// Sort newest first; break ties by name descending for determinism.
		aTime := a.GetCreationTimestamp().Time
		bTime := b.GetCreationTimestamp().Time
		if !aTime.Equal(bTime) {
			if aTime.After(bTime) {
				return -1
			}

			return 1
		}

		return cmp.Compare(b.GetName(), a.GetName())
	})

	kept := 0
	for i := range ready {
		snap := &ready[i]
		if snap.GetName() == preserveName {
			kept++
			continue
		}
		if kept < keepLatest {
			kept++
			continue
		}

		_, err := Delete(session, snap)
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
