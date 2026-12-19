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

// newEnvironmentRevision builds a history entry and its optional immutable
// ConfigMap. Reuse matching content when recovering an interrupted promotion.
func (r *WorkspaceEnvironmentReconciler) newEnvironmentRevision(
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	revision int64,
	volumeClaimName string,
	content workspaceobj.EnvironmentRevisionContent,
) (workspacesv1alpha1.EnvironmentRevision, *corev1.ConfigMap, error) {
	entry := workspacesv1alpha1.EnvironmentRevision{
		Revision:        revision,
		VolumeClaimName: volumeClaimName,
	}
	if len(content.EnvSpec) == 0 {
		entry.Activation = workspaceobj.ComposeEnvironmentActivation(content.Activation, nil, environment.Spec)
		return entry, nil, nil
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
			return workspacesv1alpha1.EnvironmentRevision{}, nil, fmt.Errorf("encode revision activation: %w", err)
		}

		configMap.Data[workspacesv1alpha1.EnvironmentActivationKey] = string(data)
	}

	err := controllerutil.SetControllerReference(environment, configMap, r.Scheme)
	if err != nil {
		return workspacesv1alpha1.EnvironmentRevision{}, nil, fmt.Errorf("set WorkspaceEnvironment owner on revision ConfigMap: %w", err)
	}

	entry.EnvSpecRef = &workspacesv1alpha1.LocalReference{Name: configMap.Name}
	entry.EnvSpecDigest = content.Digest()
	entry.Activation = workspaceobj.ComposeEnvironmentActivation(content.Activation, content.Spec, environment.Spec)

	return entry, configMap, nil
}

// revisionConfigMap reads an interrupted promotion's immutable content.
// Never replace content belonging to another Environment incarnation.
func (r *WorkspaceEnvironmentReconciler) revisionConfigMap(ctx context.Context, environment *workspacesv1alpha1.WorkspaceEnvironment, desired *corev1.ConfigMap) (*corev1.ConfigMap, error) {
	existing := new(corev1.ConfigMap)
	err := r.apiReader().Get(ctx, client.ObjectKeyFromObject(desired), existing)
	if err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	if !metav1.IsControlledBy(existing, environment) {
		return nil, fmt.Errorf("revision ConfigMap %s is not owned by WorkspaceEnvironment %s", existing.Name, environment.Name)
	}

	return existing, nil
}

func sameRevisionContent(existing, desired *corev1.ConfigMap) bool {
	return maps.Equal(existing.Data, desired.Data) && existing.Annotations[environmentRevisionImageAnnotation] == desired.Annotations[environmentRevisionImageAnnotation]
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

	uid := object.GetUID()

	return client.IgnoreNotFound(r.Delete(ctx, object, client.Preconditions{UID: &uid}))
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
