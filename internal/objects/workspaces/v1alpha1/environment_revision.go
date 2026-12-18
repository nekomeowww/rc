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
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

const (
	// envSpecShellHookName names the shell hook of an EnvSpec's runtime in a
	// revision's activation.
	envSpecShellHookName = "envspec"
)

// EnvironmentRevisionContent is what a revision ConfigMap stores: the EnvSpec
// and the activation derived when it was materialized, without
// Spec.pathPrepend and spec.shellHooks.
type EnvironmentRevisionContent struct {
	EnvSpec    []byte
	Activation *workspacesv1alpha1.EnvironmentActivation
	// Spec is envSpec parsed, or nil without one.
	Spec *envspec.EnvSpec
	// Image is the captured image recorded alongside this revision.
	Image string
}

// DecodeEnvironmentRevisionContent reads the content of a pending commit or a
// revision ConfigMap. The EnvSpec must parse, so a revision never stores one
// that a replay would reject.
func DecodeEnvironmentRevisionContent(configMap *corev1.ConfigMap) (EnvironmentRevisionContent, error) {
	content := EnvironmentRevisionContent{EnvSpec: []byte(configMap.Data[workspacesv1alpha1.EnvironmentEnvSpecKey])}
	if len(content.EnvSpec) == 0 {
		return EnvironmentRevisionContent{}, fmt.Errorf("ConfigMap %s has no %s", configMap.Name, workspacesv1alpha1.EnvironmentEnvSpecKey)
	}

	spec, err := envspec.ParseYAML(content.EnvSpec)
	if err != nil {
		return EnvironmentRevisionContent{}, fmt.Errorf("ConfigMap %s: %w", configMap.Name, err)
	}

	content.Spec = spec
	if data := configMap.Data[workspacesv1alpha1.EnvironmentActivationKey]; data != "" {
		content.Activation = new(workspacesv1alpha1.EnvironmentActivation)

		err := json.Unmarshal([]byte(data), content.Activation)
		if err != nil {
			return EnvironmentRevisionContent{}, fmt.Errorf("ConfigMap %s: decode %s: %w", configMap.Name, workspacesv1alpha1.EnvironmentActivationKey, err)
		}
	}

	return content, nil
}

// Digest is the envSpecDigest of the content's EnvSpec.
func (content EnvironmentRevisionContent) Digest() string {
	return workspacesv1alpha1.ComputeEnvSpecDigest(content.EnvSpec)
}

// EnvironmentRevisionConfigMapName names the ConfigMap of one revision.
func EnvironmentRevisionConfigMapName(environment string, revision int64) string {
	return environment + "-rev-" + strconv.FormatInt(revision, 10)
}

// ComposeEnvironmentActivation returns the derived activation followed by
// the runtime of the revision's EnvSpec, when it has one, and by
// spec.pathPrepend and spec.shellHooks, whose scripts it records so a
// Workspace pinned to the revision never reads a later spec.
func ComposeEnvironmentActivation(derived *workspacesv1alpha1.EnvironmentActivation, envSpec *envspec.EnvSpec, spec workspacesv1alpha1.WorkspaceEnvironmentSpec) *workspacesv1alpha1.EnvironmentActivation {
	activation := new(workspacesv1alpha1.EnvironmentActivation)
	if derived != nil {
		activation = derived.DeepCopy()
	}

	if envSpec != nil {
		runtime := envSpec.Runtime
		for _, name := range slices.Sorted(maps.Keys(runtime.Env)) {
			activation.Env = append(lo.Reject(activation.Env, func(variable workspacesv1alpha1.EnvironmentVariable, _ int) bool {
				return variable.Name == name
			}), workspacesv1alpha1.EnvironmentVariable{
				Name:  name,
				Value: runtime.Env[name].Value,
			})
		}

		activation.PathPrepend = append(activation.PathPrepend, runtime.PathPrepend...)
		if runtime.ShellHook != "" {
			activation.ShellHooks = append(activation.ShellHooks, workspacesv1alpha1.EnvironmentActivationShellHook{
				Name:   envSpecShellHookName,
				Script: runtime.ShellHook,
			})
		}
	}

	activation.PathPrepend = append(activation.PathPrepend, spec.PathPrepend...)
	for _, hook := range spec.ShellHooks {
		activation.ShellHooks = append(activation.ShellHooks, workspacesv1alpha1.EnvironmentActivationShellHook{
			Name:   hook.Name,
			Script: hook.Script,
		})
	}

	if len(activation.Env) == 0 && len(activation.PathPrepend) == 0 && len(activation.ShellHooks) == 0 {
		return nil
	}

	return activation
}

// validateEnvSpecRuntime rejects the parts of an EnvSpec's runtime that
// activation cannot honor, so an EnvSpec never carries a field that is
// silently ignored: a working directory, which a Workspace's processes set
// themselves, and a secret variable, which activation has no value for.
func validateEnvSpecRuntime(spec *envspec.EnvSpec) error {
	var errs []error
	if spec.Runtime.Workdir != "" {
		errs = append(errs, errors.New("runtime.workdir is not applied: a Workspace's processes choose their own working directory"))
	}

	for _, name := range slices.Sorted(maps.Keys(spec.Runtime.Env)) {
		if spec.Runtime.Env[name].Type != envspec.EnvValueTypeLiteral {
			errs = append(errs, fmt.Errorf("runtime.env.%s is a %s reference, which activation cannot resolve; use a literal value", name, spec.Runtime.Env[name].Type))
		}
	}

	return errors.Join(errs...)
}

// FindEnvironmentRevision returns the status.revisions entry of revision.
func FindEnvironmentRevision(status workspacesv1alpha1.WorkspaceEnvironmentStatus, revision int64) *workspacesv1alpha1.EnvironmentRevision {
	index := slices.IndexFunc(status.Revisions, func(entry workspacesv1alpha1.EnvironmentRevision) bool { return entry.Revision == revision })
	if index < 0 {
		return nil
	}

	return &status.Revisions[index]
}

// RecordEnvironmentRevision adds entry to status.revisions, newest first,
// replacing an entry of the same revision.
func RecordEnvironmentRevision(status *workspacesv1alpha1.WorkspaceEnvironmentStatus, entry workspacesv1alpha1.EnvironmentRevision) {
	status.Revisions = lo.Reject(status.Revisions, func(existing workspacesv1alpha1.EnvironmentRevision, _ int) bool {
		return existing.Revision == entry.Revision
	})
	status.Revisions = append(status.Revisions, entry)
	slices.SortFunc(status.Revisions, func(left, right workspacesv1alpha1.EnvironmentRevision) int {
		return cmp.Compare(right.Revision, left.Revision)
	})
}

// IsBlankEnvironmentRevision reports whether entry is the blank revision 1
// that the controller creates for an Environment without an EnvSpec, which no
// commit or build filled: a commit or a build records revision 2 or later,
// and the first build of an EnvSpec Environment records its EnvSpec.
func IsBlankEnvironmentRevision(entry workspacesv1alpha1.EnvironmentRevision) bool {
	return entry.Revision == 1 && entry.EnvSpecDigest == "" && entry.EnvSpecRef == nil && entry.Image == ""
}

// CurrentRevisionIsBlank reports whether the current revision of status is
// the blank revision.
func CurrentRevisionIsBlank(status workspacesv1alpha1.WorkspaceEnvironmentStatus) bool {
	if status.CurrentRevision != 1 {
		return false
	}

	entry := FindEnvironmentRevision(status, 1)

	return entry == nil || IsBlankEnvironmentRevision(*entry)
}

// EnsureCurrentEnvironmentRevision records the current revision in
// status.revisions when it is missing, as for the blank revision that the
// controller creates first or an Environment committed before revisions were
// recorded, and repeats its activation in status.activation.
func EnsureCurrentEnvironmentRevision(environment *workspacesv1alpha1.WorkspaceEnvironment) {
	status := &environment.Status
	if status.CurrentRevision == 0 || status.CurrentVolumeClaimName == "" {
		return
	}

	if FindEnvironmentRevision(*status, status.CurrentRevision) == nil {
		RecordEnvironmentRevision(status, workspacesv1alpha1.EnvironmentRevision{
			Revision:        status.CurrentRevision,
			VolumeClaimName: status.CurrentVolumeClaimName,
			Activation:      ComposeEnvironmentActivation(nil, nil, environment.Spec),
		})
	}

	status.Activation = FindEnvironmentRevision(*status, status.CurrentRevision).Activation.DeepCopy()
}
