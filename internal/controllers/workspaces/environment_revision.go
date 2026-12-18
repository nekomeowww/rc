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
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	// environmentRevisionsKept is how many of the newest revisions garbage
	// collection keeps besides the pinned ones.
	environmentRevisionsKept = 3
	// environmentReferenceIndex indexes Workspaces by the WorkspaceEnvironments
	// they list in spec.environments or pin in status.environments.
	environmentReferenceIndex = "workspaces.rc.ayaka.io/environment-references"
	// environmentRevisionLabel records the revision of a revision ConfigMap.
	environmentRevisionLabel = "workspaces.rc.ayaka.io/environment-revision"
	// environmentRevisionImageAnnotation records the captured image of a
	// revision ConfigMap so interrupted commits preserve it across recovery.
	environmentRevisionImageAnnotation = "workspaces.rc.ayaka.io/revision-image"
)

// createEnvironmentRevision creates the immutable revision ConfigMap when
// content has an EnvSpec and returns the status.revisions entry of revision,
// whose content is in volumeClaimName. A ConfigMap left by an interrupted
// promotion is reused with its own content.
func (r *WorkspaceEnvironmentReconciler) createEnvironmentRevision(
	ctx context.Context,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	revision int64,
	volumeClaimName string,
	content workspaceobj.EnvironmentRevisionContent,
) (workspacesv1alpha1.EnvironmentRevision, error) {
	entry := workspacesv1alpha1.EnvironmentRevision{
		Revision:        revision,
		VolumeClaimName: volumeClaimName,
	}
	if len(content.EnvSpec) == 0 {
		entry.Activation = workspaceobj.ComposeEnvironmentActivation(content.Activation, nil, environment.Spec)
		return entry, nil
	}

	immutable := true

	configMap := &corev1.ConfigMap{
		Name:      workspaceobj.EnvironmentRevisionConfigMapName(environment.Name, revision),
		Namespace: environment.Namespace,
		Labels: map[string]string{
			workspaceobj.EnvironmentManagedByLabel: environment.Name,
			environmentRevisionLabel:               strconv.FormatInt(revision, 10),
		},
		Immutable: &immutable,
		Data: map[string]string{
			workspacesv1alpha1.EnvironmentEnvSpecKey: string(content.EnvSpec),
		},
	}

	if content.Image != "" {
		configMap.Annotations = map[string]string{
			environmentRevisionImageAnnotation: content.Image,
		}
	}

	if content.Activation != nil {
		data, err := json.Marshal(content.Activation)
		if err != nil {
			return workspacesv1alpha1.EnvironmentRevision{}, fmt.Errorf("encode revision activation: %w", err)
		}

		configMap.Data[workspacesv1alpha1.EnvironmentActivationKey] = string(data)
	}

	err := controllerutil.SetControllerReference(environment, configMap, r.Scheme)
	if err != nil {
		return workspacesv1alpha1.EnvironmentRevision{}, fmt.Errorf("set WorkspaceEnvironment owner on revision ConfigMap: %w", err)
	}

	err = r.Create(ctx, configMap)
	if apierrors.IsAlreadyExists(err) { //nolint:nestif // legacy multi-step branch
		existing := new(corev1.ConfigMap)

		err := r.Get(ctx, client.ObjectKeyFromObject(configMap), existing)
		if err != nil {
			return workspacesv1alpha1.EnvironmentRevision{}, fmt.Errorf("get revision ConfigMap: %w", err)
		}

		if !metav1.IsControlledBy(existing, environment) {
			return workspacesv1alpha1.EnvironmentRevision{}, fmt.Errorf("revision ConfigMap %s is not owned by WorkspaceEnvironment %s", existing.Name, environment.Name)
		}

		if !maps.Equal(existing.Data, configMap.Data) ||
			existing.Annotations[environmentRevisionImageAnnotation] != configMap.Annotations[environmentRevisionImageAnnotation] {
			// An earlier interrupted promotion left a stale immutable ConfigMap
			// for this unrecorded revision number; replace it with the new content.
			err := r.Delete(ctx, existing)
			if err != nil && !apierrors.IsNotFound(err) {
				return workspacesv1alpha1.EnvironmentRevision{}, fmt.Errorf("delete stale revision ConfigMap: %w", err)
			}

			err = r.Create(ctx, configMap)
			if err != nil {
				return workspacesv1alpha1.EnvironmentRevision{}, fmt.Errorf("recreate revision ConfigMap: %w", err)
			}
		}
	} else if err != nil {
		return workspacesv1alpha1.EnvironmentRevision{}, fmt.Errorf("create revision ConfigMap: %w", err)
	}

	entry.EnvSpecRef = &workspacesv1alpha1.LocalReference{Name: configMap.Name}
	entry.EnvSpecDigest = content.Digest()
	entry.Activation = workspaceobj.ComposeEnvironmentActivation(content.Activation, content.Spec, environment.Spec)

	return entry, nil
}

// reconcileEnvironmentActivation records the next revision, with the volume,
// image, and EnvSpec of the current one, when spec.pathPrepend or
// spec.shellHooks no longer compose into the current revision's activation.
// Workspaces created later activate the new values without a replay, and
// Workspaces pinned to the current revision keep theirs. Status changes are
// mutated on environment for Scope.Flush to persist.
func (r *WorkspaceEnvironmentReconciler) reconcileEnvironmentActivation(ctx context.Context, environment *workspacesv1alpha1.WorkspaceEnvironment) error {
	current := workspaceobj.FindEnvironmentRevision(environment.Status, environment.Status.CurrentRevision)
	if current == nil || current.VolumeClaimName == "" {
		return nil
	}

	content, err := r.fetchEnvironmentRevisionContent(ctx, environment.Namespace, current)
	if err != nil {
		return err
	}

	if equality.Semantic.DeepEqual(workspaceobj.ComposeEnvironmentActivation(content.Activation, content.Spec, environment.Spec), current.Activation) {
		return nil
	}

	revision := environment.Status.CurrentRevision + 1

	entry, err := r.createEnvironmentRevision(ctx, environment, revision, current.VolumeClaimName, content)
	if err != nil {
		return err
	}

	entry.Image = current.Image
	environment.Status.CurrentRevision = revision
	workspaceobj.RecordEnvironmentRevision(&environment.Status, entry)

	environment.Status.Activation = entry.Activation.DeepCopy()

	logf.FromContext(ctx).Info("Recorded WorkspaceEnvironment activation revision", "revision", revision, "volumeClaim", entry.VolumeClaimName)

	return nil
}

// fetchEnvironmentRevisionContent reads the content that entry stores, or
// returns an empty content when the revision has no EnvSpec.
func (r *WorkspaceEnvironmentReconciler) fetchEnvironmentRevisionContent(ctx context.Context, namespace string, entry *workspacesv1alpha1.EnvironmentRevision) (workspaceobj.EnvironmentRevisionContent, error) {
	if entry == nil || entry.EnvSpecRef == nil {
		return workspaceobj.EnvironmentRevisionContent{}, nil
	}

	configMap := new(corev1.ConfigMap)

	err := r.Get(ctx, types.NamespacedName{Name: entry.EnvSpecRef.Name, Namespace: namespace}, configMap)
	if err != nil {
		return workspaceobj.EnvironmentRevisionContent{}, fmt.Errorf("get revision %d ConfigMap: %w", entry.Revision, err)
	}

	return workspaceobj.DecodeEnvironmentRevisionContent(configMap)
}

// collectEnvironmentRevisions deletes the revisions beyond the newest
// environmentRevisionsKept that no Workspace pins, with the ConfigMaps and
// volume claims that only they use. It never collects the current revision.
func (r *WorkspaceEnvironmentReconciler) collectEnvironmentRevisions(ctx context.Context, key types.NamespacedName) error {
	environment := new(workspacesv1alpha1.WorkspaceEnvironment)

	err := r.Get(ctx, key, environment)
	if err != nil {
		return client.IgnoreNotFound(err)
	}

	changed, err := r.collectEnvironmentRevisionsForObject(ctx, environment)
	if err != nil || !changed {
		return err
	}

	err = r.Status().Update(ctx, environment)
	if err != nil {
		return fmt.Errorf("remove collected WorkspaceEnvironment revisions: %w", err)
	}

	return nil
}

func (r *WorkspaceEnvironmentReconciler) collectEnvironmentRevisionsForObject(
	ctx context.Context,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
) (bool, error) {
	revisions := slices.SortedFunc(slices.Values(environment.Status.Revisions), func(left, right workspacesv1alpha1.EnvironmentRevision) int {
		return cmp.Compare(right.Revision, left.Revision)
	})
	// The blank revision holds nothing a later revision lacks, so it is
	// collected as soon as it is not current, unless a Workspace pins it.
	candidates := lo.Filter(revisions, func(entry workspacesv1alpha1.EnvironmentRevision, index int) bool {
		return (index >= environmentRevisionsKept || workspaceobj.IsBlankEnvironmentRevision(entry)) && entry.Revision != environment.Status.CurrentRevision
	})
	if len(candidates) == 0 {
		return false, nil
	}

	workspaces := new(workspacesv1alpha1.WorkspaceList)

	err := r.List(ctx, workspaces, client.InNamespace(environment.Namespace), client.MatchingFields{environmentReferenceIndex: environment.Name})
	if err != nil {
		return false, fmt.Errorf("list Workspaces of WorkspaceEnvironment: %w", err)
	}

	pinned := make(map[int64]bool)

	for _, workspace := range workspaces.Items {
		for _, pin := range workspace.Status.Environments {
			if pin.Name == environment.Name {
				pinned[pin.Revision] = true
			}
		}
	}

	collected := lo.Filter(candidates, func(entry workspacesv1alpha1.EnvironmentRevision, _ int) bool { return !pinned[entry.Revision] })
	if len(collected) == 0 {
		return false, nil
	}

	kept := lo.Reject(revisions, func(entry workspacesv1alpha1.EnvironmentRevision, _ int) bool {
		return lo.ContainsBy(collected, func(collected workspacesv1alpha1.EnvironmentRevision) bool {
			return collected.Revision == entry.Revision
		})
	})
	keptClaims := lo.Map(kept, func(entry workspacesv1alpha1.EnvironmentRevision, _ int) string { return entry.VolumeClaimName })
	keptClaims = append(keptClaims, environment.Status.CurrentVolumeClaimName, environment.Status.DraftVolumeClaimName)

	for _, entry := range collected {
		if entry.EnvSpecRef != nil {
			configMap := &corev1.ConfigMap{
				Name:      entry.EnvSpecRef.Name,
				Namespace: environment.Namespace,
			}

			err := r.deleteOwned(ctx, environment, configMap)
			if err != nil {
				return false, fmt.Errorf("delete revision %d ConfigMap: %w", entry.Revision, err)
			}
		}

		if entry.VolumeClaimName != "" && !lo.Contains(keptClaims, entry.VolumeClaimName) {
			claim := new(corev1.PersistentVolumeClaim)

			err := r.Get(ctx, types.NamespacedName{
				Name:      entry.VolumeClaimName,
				Namespace: environment.Namespace,
			}, claim)
			if err != nil {
				if !apierrors.IsNotFound(err) {
					return false, fmt.Errorf("get revision %d PersistentVolumeClaim: %w", entry.Revision, err)
				}
			} else if volumeclaim.CheckOwner(claim, environment) == nil {
				err := r.Delete(ctx, claim)
				if client.IgnoreNotFound(err) != nil {
					return false, fmt.Errorf("delete revision %d PersistentVolumeClaim: %w", entry.Revision, err)
				}
			}
		}
	}

	environment.Status.Revisions = kept

	logf.FromContext(ctx).Info("Collected WorkspaceEnvironment revisions", "revisions", lo.Map(collected, func(entry workspacesv1alpha1.EnvironmentRevision, _ int) int64 { return entry.Revision }))

	return true, nil
}

// deleteOwned deletes object when environment controls it. A missing object
// is already deleted, and one that another owner controls is left alone.
func (r *WorkspaceEnvironmentReconciler) deleteOwned(ctx context.Context, environment *workspacesv1alpha1.WorkspaceEnvironment, object client.Object) error {
	err := r.Get(ctx, client.ObjectKeyFromObject(object), object)
	if err != nil {
		return client.IgnoreNotFound(err)
	}

	if !metav1.IsControlledBy(object, environment) {
		return nil
	}

	return client.IgnoreNotFound(r.Delete(ctx, object))
}

// environmentReferenceNames indexes a Workspace by the WorkspaceEnvironments
// it lists or pins.
func environmentReferenceNames(object client.Object) []string {
	workspace, ok := object.(*workspacesv1alpha1.Workspace)
	if !ok {
		return nil
	}

	names := lo.Map(workspace.Spec.Environments, func(entry workspacesv1alpha1.WorkspaceEnvironmentReference, _ int) string { return entry.Name })
	names = append(names, lo.Map(workspace.Status.Environments, func(pin workspacesv1alpha1.PinnedEnvironment, _ int) string { return pin.Name })...)

	return lo.Uniq(names)
}
