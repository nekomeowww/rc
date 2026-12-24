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

// Package environmentrevision models the revisions of a
// WorkspaceEnvironment: the immutable ConfigMap that stores a revision's
// EnvSpec and activation, the status.revisions entry that records it, and
// which revisions history keeps. It holds pure decisions and never reads or
// writes the cluster.
package environmentrevision

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"golang.org/x/exp/collection/set"
	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
)

const (
	// Kept is how many of the newest revisions history keeps, besides the
	// current one and those a Workspace pins.
	Kept = 3

	// Label records, on a revision ConfigMap, its revision number.
	Label = metadata.LabelEnvironmentRevision
	// ImageAnnotation records, on a revision ConfigMap, the image captured
	// with the revision, so a commit that crashed before status recorded it
	// recovers the image as well as the EnvSpec.
	ImageAnnotation = metadata.AnnotationEnvironmentRevisionImage
)

// Render returns the status.revisions entry of revision of env, which lives
// on volumeClaimName and holds content, and the immutable ConfigMap that
// stores content. The ConfigMap is nil for content without an EnvSpec, whose
// entry only records the activation of env's spec.
func Render(env *workspacesv1alpha1.WorkspaceEnvironment, revision int64, volumeClaimName string, content workspaceobj.EnvironmentRevisionContent) (workspacesv1alpha1.EnvironmentRevision, *corev1.ConfigMap, error) {
	entry := workspacesv1alpha1.EnvironmentRevision{
		Revision:        revision,
		VolumeClaimName: volumeClaimName,
	}
	if len(content.EnvSpec) == 0 {
		entry.Activation = workspaceobj.ComposeEnvironmentActivation(content.Activation, nil, env.Spec)
		return entry, nil, nil
	}

	configMap := &corev1.ConfigMap{
		Name:      workspaceobj.EnvironmentRevisionConfigMapName(env.Name, revision),
		Namespace: env.Namespace,
		Labels: map[string]string{
			workspaceobj.EnvironmentManagedByLabel: env.Name,
			Label:                                  strconv.FormatInt(revision, 10),
		},
		Immutable: new(true),
		Data: map[string]string{
			workspacesv1alpha1.EnvironmentEnvSpecKey: string(content.EnvSpec),
		},
	}
	if content.Image != "" {
		configMap.Annotations = map[string]string{ImageAnnotation: content.Image}
	}

	if content.Activation != nil {
		data, err := json.Marshal(content.Activation)
		if err != nil {
			return workspacesv1alpha1.EnvironmentRevision{}, nil, fmt.Errorf("encode revision activation: %w", err)
		}

		configMap.Data[workspacesv1alpha1.EnvironmentActivationKey] = string(data)
	}

	entry.EnvSpecRef = &workspacesv1alpha1.LocalReference{Name: configMap.Name}
	entry.EnvSpecDigest = content.Digest()
	entry.Activation = workspaceobj.ComposeEnvironmentActivation(content.Activation, content.Spec, env.Spec)

	return entry, configMap, nil
}

// SameContent reports whether existing, a revision ConfigMap, stores what
// desired stores.
func SameContent(existing, desired *corev1.ConfigMap) bool {
	return maps.Equal(existing.Data, desired.Data) &&
		existing.Annotations[ImageAnnotation] == desired.Annotations[ImageAnnotation]
}

// Promote records entry as the current revision of env. runnerImage is the
// image of a revision that captured none.
func Promote(env *workspacesv1alpha1.WorkspaceEnvironment, entry workspacesv1alpha1.EnvironmentRevision, runnerImage string) {
	env.Status.CurrentRevision = entry.Revision
	env.Status.CurrentImage = cmp.Or(entry.Image, runnerImage)
	env.Status.CurrentVolumeClaimName = entry.VolumeClaimName
	workspaceobj.RecordEnvironmentRevision(&env.Status, entry)
	env.Status.Activation = entry.Activation.DeepCopy()
}

// Collection is what history pruning removes from status.revisions.
type Collection struct {
	// Collected are the revisions to remove, newest first.
	Collected []workspacesv1alpha1.EnvironmentRevision
	// Kept are the revisions that stay, newest first.
	Kept []workspacesv1alpha1.EnvironmentRevision
	// keptClaims are the PVCs that a kept revision, the current revision,
	// or the draft still uses.
	keptClaims set.Set[string]
}

// DeletesClaim reports whether collecting entry deletes its PVC: no kept
// revision, current, or draft shares it.
func (c Collection) DeletesClaim(entry workspacesv1alpha1.EnvironmentRevision) bool {
	return entry.VolumeClaimName != "" && !c.keptClaims.Contains(entry.VolumeClaimName)
}

// HasCandidates reports whether any revision of status could be collected
// unless a Workspace pins it, so a caller lists Workspaces only then.
func HasCandidates(status workspacesv1alpha1.WorkspaceEnvironmentStatus) bool {
	for index, entry := range sortedNewestFirst(status.Revisions) {
		if isCandidate(status, index, entry) {
			return true
		}
	}

	return false
}

// SelectCollected decides which revisions of status history removes: those
// beyond the newest Kept, and the blank revision as soon as it is not
// current, unless it is current or pinned holds its number.
func SelectCollected(status workspacesv1alpha1.WorkspaceEnvironmentStatus, pinned set.Set[int64]) Collection {
	collection := Collection{
		keptClaims: set.Of[string](status.CurrentVolumeClaimName, status.DraftVolumeClaimName),
	}

	for index, entry := range sortedNewestFirst(status.Revisions) {
		if isCandidate(status, index, entry) && !pinned.Contains(entry.Revision) {
			collection.Collected = append(collection.Collected, entry)
			continue
		}

		collection.Kept = append(collection.Kept, entry)
		collection.keptClaims.Insert(entry.VolumeClaimName)
	}

	return collection
}

func sortedNewestFirst(revisions []workspacesv1alpha1.EnvironmentRevision) []workspacesv1alpha1.EnvironmentRevision {
	return slices.SortedFunc(slices.Values(revisions), func(left, right workspacesv1alpha1.EnvironmentRevision) int {
		return cmp.Compare(right.Revision, left.Revision)
	})
}

// isCandidate reports whether entry, at index among the revisions sorted
// newest first, may be collected. The blank revision holds nothing a later
// revision lacks, so it is collected as soon as it is not current.
func isCandidate(status workspacesv1alpha1.WorkspaceEnvironmentStatus, index int, entry workspacesv1alpha1.EnvironmentRevision) bool {
	return entry.Revision != status.CurrentRevision &&
		(index >= Kept || workspaceobj.IsBlankEnvironmentRevision(entry))
}
