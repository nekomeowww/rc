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
	"encoding/json"
	"fmt"
	"maps"
	"strconv"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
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

		err := r.apiReader().Get(ctx, client.ObjectKeyFromObject(configMap), existing)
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

// fetchEnvironmentRevisionContent reads the content that entry stores, or
// returns an empty content when the revision has no EnvSpec.
func (r *WorkspaceEnvironmentReconciler) fetchEnvironmentRevisionContent(ctx context.Context, namespace string, entry *workspacesv1alpha1.EnvironmentRevision) (workspaceobj.EnvironmentRevisionContent, error) {
	if entry == nil || entry.EnvSpecRef == nil {
		return workspaceobj.EnvironmentRevisionContent{}, nil
	}

	configMap := new(corev1.ConfigMap)

	err := r.apiReader().Get(ctx, types.NamespacedName{Name: entry.EnvSpecRef.Name, Namespace: namespace}, configMap)
	if err != nil {
		return workspaceobj.EnvironmentRevisionContent{}, fmt.Errorf("get revision %d ConfigMap: %w", entry.Revision, err)
	}

	return workspaceobj.DecodeEnvironmentRevisionContent(configMap)
}

// deleteOwned deletes object when environment controls it. A missing object
// is already deleted, and one that another owner controls is left alone.
func (r *WorkspaceEnvironmentReconciler) deleteOwned(ctx context.Context, environment *workspacesv1alpha1.WorkspaceEnvironment, object client.Object) error {
	err := r.apiReader().Get(ctx, client.ObjectKeyFromObject(object), object)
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
