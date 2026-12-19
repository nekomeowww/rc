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

package workspacemodel

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
)

// RevisionConfigMaps reads and writes immutable Environment snapshots.
type RevisionConfigMaps struct {
	LiveReader client.Reader
	Writer     client.Writer
}

// CompareNext builds the next history entry and checks whether an interrupted
// promotion already wrote its ConfigMap. Never replace another owner's content.
func (s RevisionConfigMaps) CompareNext(ctx context.Context, environment *workspacesv1alpha1.WorkspaceEnvironment, source workspaceobj.RevisionSource) (workspacesv1alpha1.EnvironmentRevision, workspaceobj.RevisionConfigMapDiff, error) {
	entry, desired, err := source.BuildRevision(environment)
	if err != nil || desired == nil {
		return entry, workspaceobj.RevisionConfigMapDiff{}, err
	}

	existing := new(corev1.ConfigMap)

	err = s.LiveReader.Get(ctx, client.ObjectKeyFromObject(desired), existing)
	switch {
	case errors.IsNotFound(err):
		existing = nil
	case err != nil:
		return workspacesv1alpha1.EnvironmentRevision{}, workspaceobj.RevisionConfigMapDiff{}, fmt.Errorf("get revision ConfigMap: %w", err)
	case !metav1.IsControlledBy(existing, environment):
		return workspacesv1alpha1.EnvironmentRevision{}, workspaceobj.RevisionConfigMapDiff{}, fmt.Errorf("revision ConfigMap %s is not owned by WorkspaceEnvironment %s", existing.Name, environment.Name)
	}

	return entry, workspaceobj.CompareRevisionConfigMaps(existing, desired), nil
}

// ReadContent reads the content that entry stores, or
// returns an empty content when the revision has no EnvSpec.
func (s RevisionConfigMaps) ReadContent(ctx context.Context, namespace string, entry *workspacesv1alpha1.EnvironmentRevision) (workspaceobj.EnvironmentRevisionContent, error) {
	if entry == nil || entry.EnvSpecRef == nil {
		return workspaceobj.EnvironmentRevisionContent{}, nil
	}

	configMap := new(corev1.ConfigMap)

	err := s.LiveReader.Get(ctx, client.ObjectKey{Name: entry.EnvSpecRef.Name, Namespace: namespace}, configMap)
	if err != nil {
		return workspaceobj.EnvironmentRevisionContent{}, fmt.Errorf("get revision %d ConfigMap: %w", entry.Revision, err)
	}

	return workspaceobj.DecodeEnvironmentRevisionContent(configMap)
}

// RecoverCommit reads the snapshot left by a commit interrupted after deleting
// its pending ConfigMap. A commit without new content inherits the last revision.
func (s RevisionConfigMaps) RecoverCommit(ctx context.Context, environment *workspacesv1alpha1.WorkspaceEnvironment) (workspaceobj.EnvironmentRevisionContent, error) {
	key := client.ObjectKey{
		Name:      workspaceobj.EnvironmentRevisionConfigMapName(environment.Name, environment.Status.CurrentRevision+1),
		Namespace: environment.Namespace,
	}
	snapshot := new(corev1.ConfigMap)
	err := s.LiveReader.Get(ctx, key, snapshot)
	if err != nil && !errors.IsNotFound(err) {
		return workspaceobj.EnvironmentRevisionContent{}, fmt.Errorf("get existing revision ConfigMap: %w", err)
	}
	if err == nil && metav1.IsControlledBy(snapshot, environment) {
		content, err := workspaceobj.DecodeEnvironmentRevisionContent(snapshot)
		if err != nil {
			return workspaceobj.EnvironmentRevisionContent{}, err
		}

		content.CommitImage = snapshot.Annotations[workspaceobj.EnvironmentRevisionImageAnnotation]

		return content, nil
	}

	previous := workspaceobj.FindEnvironmentRevision(environment.Status, environment.Status.CurrentRevision)
	content, err := s.ReadContent(ctx, environment.Namespace, previous)
	if err != nil {
		return workspaceobj.EnvironmentRevisionContent{}, err
	}
	if previous != nil {
		content.CommitImage = previous.Image
	}

	return content, nil
}

// DeleteStale deletes only the exact snapshot compared against the new revision.
func (s RevisionConfigMaps) DeleteStale(ctx context.Context, stale *corev1.ConfigMap) error {
	err := s.Writer.Delete(ctx, stale, client.Preconditions{UID: &stale.UID, ResourceVersion: &stale.ResourceVersion})
	if client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("delete stale revision ConfigMap: %w", err)
	}

	return nil
}

// Create publishes one immutable snapshot. AlreadyExists requires another
// comparison before the caller can publish the history entry.
func (s RevisionConfigMaps) Create(ctx context.Context, desired *corev1.ConfigMap) error {
	err := s.Writer.Create(ctx, desired)
	if err != nil {
		return fmt.Errorf("create revision ConfigMap: %w", err)
	}

	return nil
}
