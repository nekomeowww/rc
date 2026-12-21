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
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	revisionsKept           = 3
	revisionLabel           = metadata.LabelEnvironmentRevision
	revisionImageAnnotation = metadata.AnnotationEnvironmentRevisionImage
)

func readRevisionContent(session reconcilex.Session, namespace string, entry *workspacesv1alpha1.EnvironmentRevision) (workspaceobj.EnvironmentRevisionContent, error) {
	if entry == nil || entry.EnvSpecRef == nil {
		return workspaceobj.EnvironmentRevisionContent{}, nil
	}

	configMap, err := session.Kube().GetCachedOne[*corev1.ConfigMap](session, envKey(namespace, entry.EnvSpecRef.Name))
	if err != nil {
		return workspaceobj.EnvironmentRevisionContent{}, fmt.Errorf("get revision %d ConfigMap: %w", entry.Revision, err)
	}

	return workspaceobj.DecodeEnvironmentRevisionContent(configMap)
}

func createRevision(ctx *environmentContext, env *workspacesv1alpha1.WorkspaceEnvironment, revision int64, volumeClaimName string, content workspaceobj.EnvironmentRevisionContent) (workspacesv1alpha1.EnvironmentRevision, error) {
	entry := workspacesv1alpha1.EnvironmentRevision{Revision: revision, VolumeClaimName: volumeClaimName}
	if len(content.EnvSpec) == 0 {
		entry.Activation = workspaceobj.ComposeEnvironmentActivation(content.Activation, nil, env.Spec)
		return entry, nil
	}

	configMap := &corev1.ConfigMap{
		Name:      workspaceobj.EnvironmentRevisionConfigMapName(env.Name, revision),
		Namespace: env.Namespace,
		Labels: map[string]string{
			workspaceobj.EnvironmentManagedByLabel: env.Name,
			revisionLabel:                          strconv.FormatInt(revision, 10),
		},
		Immutable: new(true),
		Data:      map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: string(content.EnvSpec)},
	}
	if content.Image != "" {
		configMap.Annotations = map[string]string{revisionImageAnnotation: content.Image}
	}

	if content.Activation != nil {
		data, err := json.Marshal(content.Activation)
		if err != nil {
			return workspacesv1alpha1.EnvironmentRevision{}, fmt.Errorf("encode revision activation: %w", err)
		}

		configMap.Data[workspacesv1alpha1.EnvironmentActivationKey] = string(data)
	}

	err := controllerutil.SetControllerReference(env, configMap, ctx.Kube().Scheme())
	if err != nil {
		return workspacesv1alpha1.EnvironmentRevision{}, fmt.Errorf("set WorkspaceEnvironment owner on revision ConfigMap: %w", err)
	}

	err = createOrReplaceImmutableConfigMap(ctx, env, configMap)
	if err != nil {
		return workspacesv1alpha1.EnvironmentRevision{}, err
	}

	entry.EnvSpecRef = &workspacesv1alpha1.LocalReference{Name: configMap.Name}
	entry.EnvSpecDigest = content.Digest()
	entry.Activation = workspaceobj.ComposeEnvironmentActivation(content.Activation, content.Spec, env.Spec)

	return entry, nil
}

func createOrReplaceImmutableConfigMap(ctx *environmentContext, env *workspacesv1alpha1.WorkspaceEnvironment, configMap *corev1.ConfigMap) error {
	kubeClient := ctx.Kube().Client()

	err := kubeClient.Create(ctx, configMap)
	if err == nil {
		return nil
	}

	if !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create revision ConfigMap: %w", err)
	}

	existing, err := ctx.GetCachedOne[*corev1.ConfigMap](client.ObjectKeyFromObject(configMap))
	if err != nil {
		return fmt.Errorf("get revision ConfigMap: %w", err)
	}

	if !metav1.IsControlledBy(existing, env) {
		return fmt.Errorf("revision ConfigMap %s is not owned by WorkspaceEnvironment %s", existing.Name, env.Name)
	}

	if maps.Equal(existing.Data, configMap.Data) &&
		existing.Annotations[revisionImageAnnotation] == configMap.Annotations[revisionImageAnnotation] {
		return nil
	}

	// An earlier interrupted promotion left a stale immutable ConfigMap for
	// this unrecorded revision number; replace it with the new content.
	_, err = ctx.DeleteOne(existing)
	if err != nil {
		return fmt.Errorf("delete stale revision ConfigMap: %w", err)
	}

	err = kubeClient.Create(ctx, configMap)
	if err != nil {
		return fmt.Errorf("recreate revision ConfigMap: %w", err)
	}

	return nil
}

func (r *WorkspaceEnvironmentReconciler) stepActivation(ctx *environmentContext) error {
	env := ctx.Object()

	current := workspaceobj.FindEnvironmentRevision(env.Status, env.Status.CurrentRevision)
	if current == nil || current.VolumeClaimName == "" {
		return nil
	}

	content, err := readRevisionContent(ctx, env.Namespace, current)
	if err != nil {
		return err
	}

	composed := workspaceobj.ComposeEnvironmentActivation(content.Activation, content.Spec, env.Spec)
	if equality.Semantic.DeepEqual(composed, current.Activation) {
		return nil
	}

	revision := env.Status.CurrentRevision + 1

	entry, err := createRevision(ctx, env, revision, current.VolumeClaimName, content)
	if err != nil {
		return err
	}

	entry.Image = current.Image
	env.Status.CurrentRevision = entry.Revision
	workspaceobj.RecordEnvironmentRevision(&env.Status, entry)
	env.Status.Activation = entry.Activation.DeepCopy()

	logf.FromContext(ctx).Info("Recorded WorkspaceEnvironment activation revision", "revision", revision, "volumeClaim", entry.VolumeClaimName)

	return nil
}

func needsCapturedSystemImage(ctx *environmentContext, env *workspacesv1alpha1.WorkspaceEnvironment) (bool, error) {
	entry := workspaceobj.FindEnvironmentRevision(env.Status, env.Status.CurrentRevision)

	content, err := readRevisionContent(ctx, env.Namespace, entry)
	if err != nil {
		return false, err
	}

	var spec *envspec.EnvSpec
	if len(content.EnvSpec) > 0 {
		spec, err = envspec.ParseYAML(content.EnvSpec)
		if err != nil {
			return false, err
		}
	}

	return workspaceobj.NeedsCapturedSystemImage(env, entry, spec), nil
}

func pruneRevisions(ctx *environmentContext, env *workspacesv1alpha1.WorkspaceEnvironment) error {
	revisions := slices.SortedFunc(slices.Values(env.Status.Revisions), func(left, right workspacesv1alpha1.EnvironmentRevision) int {
		return cmp.Compare(right.Revision, left.Revision)
	})

	// The blank revision holds nothing a later revision lacks, so it is
	// collected as soon as it is not current, unless a Workspace pins it.
	isCandidate := func(index int, entry workspacesv1alpha1.EnvironmentRevision) bool {
		return (index >= revisionsKept || workspaceobj.IsBlankEnvironmentRevision(entry)) && entry.Revision != env.Status.CurrentRevision
	}

	hasCandidate := false
	for index, entry := range revisions {
		if isCandidate(index, entry) {
			hasCandidate = true
			break
		}
	}

	if !hasCandidate {
		return nil
	}

	workspaces, err := ctx.ListCachedMany[*workspacesv1alpha1.WorkspaceList](client.InNamespace(env.Namespace), WorkspaceReferenceIndex.Matching(env.Name))
	if err != nil {
		return fmt.Errorf("list Workspaces of WorkspaceEnvironment: %w", err)
	}

	pinned := make(map[int64]bool)

	for index := range workspaces.Items {
		for _, pin := range workspaces.Items[index].Status.Environments {
			if pin.Name == env.Name {
				pinned[pin.Revision] = true
			}
		}
	}

	var (
		collected        []workspacesv1alpha1.EnvironmentRevision
		collectedNumbers []int64
		kept             []workspacesv1alpha1.EnvironmentRevision
	)

	keptClaims := map[string]bool{
		env.Status.CurrentVolumeClaimName: true,
		env.Status.DraftVolumeClaimName:   true,
	}

	for index, entry := range revisions {
		if isCandidate(index, entry) && !pinned[entry.Revision] {
			collected = append(collected, entry)
			collectedNumbers = append(collectedNumbers, entry.Revision)
		} else {
			kept = append(kept, entry)
			keptClaims[entry.VolumeClaimName] = true
		}
	}

	if len(collected) == 0 {
		return nil
	}

	for _, entry := range collected {
		if entry.EnvSpecRef != nil {
			err = deleteOwned[*corev1.ConfigMap](ctx, env, envKey(env.Namespace, entry.EnvSpecRef.Name))
			if err != nil {
				return fmt.Errorf("delete revision %d ConfigMap: %w", entry.Revision, err)
			}
		}

		if entry.VolumeClaimName != "" && !keptClaims[entry.VolumeClaimName] {
			err = deleteOwned[*corev1.PersistentVolumeClaim](ctx, env, envKey(env.Namespace, entry.VolumeClaimName))
			if err != nil {
				return fmt.Errorf("delete revision %d PersistentVolumeClaim: %w", entry.Revision, err)
			}
		}
	}

	env.Status.Revisions = kept

	logf.FromContext(ctx).Info("Collected WorkspaceEnvironment revisions", "revisions", collectedNumbers)

	return nil
}

func deleteOwned[T client.Object](ctx *environmentContext, owner client.Object, key client.ObjectKey) error {
	obj, err := ctx.GetCachedOne[T](key)
	if err != nil {
		return client.IgnoreNotFound(err)
	}

	if owner.GetUID() == "" || !metav1.IsControlledBy(obj, owner) || !obj.GetDeletionTimestamp().IsZero() {
		return nil
	}

	_, err = ctx.DeleteOne(obj)

	return err
}
