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

	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
)

// ClaimTemplateStore reads immutable GPU templates and handles competing creates.
type ClaimTemplateStore struct {
	Client     client.Client
	LiveReader client.Reader
}

// CreateOrGet returns the existing template only when a competing create
// won. Read the winner live so the caller can verify Workspace ownership.
func (s ClaimTemplateStore) CreateOrGet(ctx context.Context, desired *resourcev1.ResourceClaimTemplate) (*resourcev1.ResourceClaimTemplate, error) {
	err := s.Client.Create(ctx, desired)
	if err == nil {
		return desired, nil
	}
	if !apierrors.IsAlreadyExists(err) {
		return nil, fmt.Errorf("create ResourceClaimTemplate %s: %w", desired.Name, err)
	}

	existing := new(resourcev1.ResourceClaimTemplate)
	err = s.LiveReader.Get(ctx, client.ObjectKeyFromObject(desired), existing)
	if err != nil {
		return nil, fmt.Errorf("re-fetch ResourceClaimTemplate %s: %w", desired.Name, err)
	}

	return existing, nil
}

// ListManyOf lists GC candidates, including foreign objects
// that share the label. The caller checks ownership before deletion.
func (s ClaimTemplateStore) ListManyOf(ctx context.Context, workspace *workspacesv1alpha1.Workspace) ([]resourcev1.ResourceClaimTemplate, error) {
	var list resourcev1.ResourceClaimTemplateList

	err := s.Client.List(ctx, &list, client.InNamespace(workspace.Namespace), client.MatchingLabels{
		workspaceobj.WorkspaceManagedByLabel: workspace.Name,
	})
	if err != nil {
		if runtime.IsNotRegisteredError(err) || meta.IsNoMatchError(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("list ResourceClaimTemplates: %w", err)
	}

	return list.Items, nil
}
