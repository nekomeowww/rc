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
	"slices"

	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

// resolveEnvironments returns spec.environments for the Ready environments
// names, in order, with defaultName marked as the default. It also returns
// the environment the Workspace takes its placement from: the Home
// environment, else the first one, or nil without names. It rejects a
// second Home environment and a default that is not a listed Prefix
// environment, which the controller would otherwise report only after the
// Workspace exists.
func resolveEnvironments(
	ctx context.Context,
	kube client.Client,
	namespace string,
	names []string,
	defaultName string,
) ([]workspacesv1alpha1.WorkspaceEnvironmentReference, *workspacesv1alpha1.WorkspaceEnvironment, error) {
	if duplicates := lo.FindDuplicates(names); len(duplicates) > 0 {
		return nil, nil, errors.New("--env " + duplicates[0] + " is given twice")
	}

	if defaultName != "" && !slices.Contains(names, defaultName) {
		return nil, nil, errors.New("--default-env " + defaultName + " must be one of --env")
	}

	var (
		references []workspacesv1alpha1.WorkspaceEnvironmentReference
		placement  *workspacesv1alpha1.WorkspaceEnvironment
		home       *workspacesv1alpha1.WorkspaceEnvironment
	)

	for _, name := range names {
		environment := new(workspacesv1alpha1.WorkspaceEnvironment)

		err := kube.Get(ctx, client.ObjectKey{Name: name, Namespace: namespace}, environment)
		if err != nil {
			return nil, nil, fmt.Errorf("get WorkspaceEnvironment %q: %w", name, err)
		}

		if !meta.IsStatusConditionTrue(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady) {
			return nil, nil, fmt.Errorf("workspace environment %q is not Ready", name)
		}

		prefix := environment.Spec.Scope == workspacesv1alpha1.EnvironmentScopePrefix
		if !prefix && home != nil {
			return nil, nil, fmt.Errorf("workspace environments %q and %q are both Home environments; a Workspace mounts at most one", home.Name, name)
		}

		if name == defaultName && !prefix {
			return nil, nil, errors.New("--default-env " + name + " is a Home environment, which is always active; name a Prefix environment")
		}

		if !prefix {
			home = environment
		}

		if placement == nil || !prefix {
			placement = environment
		}

		references = append(references, workspacesv1alpha1.WorkspaceEnvironmentReference{
			Name:    name,
			Default: name == defaultName,
		})
	}

	return references, placement, nil
}
