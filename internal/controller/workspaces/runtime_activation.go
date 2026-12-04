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
	"errors"
	"fmt"
	"slices"

	"github.com/samber/lo"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
)

// buildRuntimeActivation builds the activation that the runtime Pod of
// workspace renders, from the environments it pinned in status.environments,
// in spec.environments order. environments must hold every pinned
// WorkspaceEnvironment, and prefixOf returns where the runtime mounts a
// Prefix environment. A collected or missing revision is an error that
// wraps errPinnedRevisionMissing. Each activation
// comes from the status.revisions entry of the pinned revision, never from
// the current one, so a collected or missing revision is an error.
//
// TODO: the bodies of inline hooks come from the environment's current
// spec.shellHooks, because a revision records only hook names. Read them from
// the revision once it stores the bodies.
func buildRuntimeActivation(
	workspace *workspacesv1alpha1.Workspace,
	environments []workspacesv1alpha1.WorkspaceEnvironment,
	prefixOf func(environment string) string,
) (processruntime.RuntimeActivation, error) {
	pinned := lo.SliceToMap(workspace.Status.Environments, func(pin workspacesv1alpha1.PinnedEnvironment) (string, int64) { return pin.Name, pin.Revision })
	byName := lo.SliceToMap(environments, func(environment workspacesv1alpha1.WorkspaceEnvironment) (string, workspacesv1alpha1.WorkspaceEnvironment) {
		return environment.Name, environment
	})

	var activation processruntime.RuntimeActivation
	homeName := ""
	for _, reference := range workspace.Spec.Environments {
		revision, isPinned := pinned[reference.Name]
		if !isPinned {
			continue
		}
		environment, found := byName[reference.Name]
		if !found {
			return processruntime.RuntimeActivation{}, fmt.Errorf("pinned WorkspaceEnvironment %s was not provided", reference.Name)
		}
		converted, err := convertActivation(environment, revision)
		if err != nil {
			return processruntime.RuntimeActivation{}, fmt.Errorf("WorkspaceEnvironment %s: %w", reference.Name, err)
		}
		if environment.Spec.Scope != workspacesv1alpha1.EnvironmentScopePrefix {
			if homeName != "" {
				return processruntime.RuntimeActivation{}, fmt.Errorf("WorkspaceEnvironments %s and %s are both Home environments", homeName, reference.Name)
			}
			homeName = reference.Name
			activation.Home = converted
			// The Home environment is always active, so default changes nothing.
			continue
		}
		activation.Environments = append(activation.Environments, processruntime.EnvironmentActivation{
			Name:       reference.Name,
			Prefix:     prefixOf(reference.Name),
			Activation: converted,
		})
		if reference.Default {
			activation.Default = reference.Name
		}
	}

	return activation, activation.Validate()
}

// errPinnedRevisionMissing is the error of a pinned revision that is not in
// the environment's status.revisions.
var errPinnedRevisionMissing = errors.New("it is missing or was collected")

// convertActivation converts the activation of one revision of an environment
// and resolves its named hooks against spec.shellHooks.
func convertActivation(environment workspacesv1alpha1.WorkspaceEnvironment, revision int64) (processruntime.Activation, error) {
	entry, found := lo.Find(environment.Status.Revisions, func(entry workspacesv1alpha1.EnvironmentRevision) bool { return entry.Revision == revision })
	if !found {
		return processruntime.Activation{}, fmt.Errorf("pinned revision %d is not in status.revisions; %w", revision, errPinnedRevisionMissing)
	}
	if entry.Activation == nil {
		return processruntime.Activation{}, nil
	}
	scripts := lo.SliceToMap(environment.Spec.ShellHooks, func(hook workspacesv1alpha1.EnvironmentShellHook) (string, string) { return hook.Name, hook.Script })
	activation := processruntime.Activation{PathPrepend: slices.Clone(entry.Activation.PathPrepend)}
	for _, variable := range entry.Activation.Env {
		activation.Env = append(activation.Env, processruntime.ActivationVariable{
			Name:  variable.Name,
			Value: variable.Value,
		})
	}
	for _, hook := range entry.Activation.ShellHooks {
		if hook.Path != "" {
			activation.ShellHooks = append(activation.ShellHooks, processruntime.ActivationShellHook{Path: hook.Path})
			continue
		}
		script, found := scripts[hook.Name]
		if !found {
			return processruntime.Activation{}, fmt.Errorf("activation shell hook %s is not in spec.shellHooks", hook.Name)
		}
		activation.ShellHooks = append(activation.ShellHooks, processruntime.ActivationShellHook{
			Name:   hook.Name,
			Script: script,
		})
	}

	return activation, nil
}
