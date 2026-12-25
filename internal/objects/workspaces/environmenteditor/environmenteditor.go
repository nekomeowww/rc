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

// Package environmenteditor models the editor of a WorkspaceEnvironment: the
// Pod that mounts the draft volume for `rcctl env edit` processes. It holds
// pure decisions: when the editor no longer matches the spec, and when an
// idle editor stops. It never reads or writes the cluster.
package environmenteditor

import (
	"time"

	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"k8s.io/utils/ptr"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
)

// Name returns the name of the editor Pod of env.
func Name(env *workspacesv1alpha1.WorkspaceEnvironment) string {
	return env.Name + "-editor"
}

// Change is why an editor Pod must be replaced.
type Change int

const (
	// Unchanged means the editor matches the spec.
	Unchanged Change = iota
	// RuntimeChanged means the image, OS, scope, placement, or a resource
	// that cannot change in place changed.
	RuntimeChanged
	// ResourcesChanged means the compute resources changed in a way the
	// pods/resize subresource cannot apply.
	ResourcesChanged
)

// DetectChange reports whether editor, the running editor of env, must be
// replaced, and why. An editor without a recorded topology was rendered
// before the topology annotation existed; it is replaced once the spec moves
// past the generation status observed.
func DetectChange(env *workspacesv1alpha1.WorkspaceEnvironment, editor *corev1.Pod) (Change, error) {
	expected, err := workspaceobj.EnvironmentEditorTopologyHash(env)
	if err != nil {
		return Unchanged, err
	}

	recorded := editor.Annotations[workspaceobj.EnvironmentEditorTopologyAnnotation]
	switch {
	case recorded != "" && recorded != expected:
		return RuntimeChanged, nil
	case recorded == "" && env.Status.ObservedGeneration < env.Generation:
		return RuntimeChanged, nil
	// TODO: editors use the built-in preset of their RuntimeClass, not
	// the RuntimeDefinition that applies to them. Resolving them through
	// the shared RuntimeDefinition resolver (ADR 0016) also needs the editor
	// Pod builder to apply the definition, a RuntimeDefinition watch, and an
	// Environment status field that pins the applied definition, so it is
	// its own slice. Do it once Environments resolve a runtime the way
	// Workspaces do.
	case workspaceobj.IsPodRebuildRequiredForResourcesChanges(editor, env.Spec.Resources, new(runtimedef.ResolveDefault(ptr.Deref(editor.Spec.RuntimeClassName, "")))):
		return ResourcesChanged, nil
	default:
		return Unchanged, nil
	}
}

// IdleDeadline returns when the editor of env stops for being idle: its
// idle timeout after the last WorkspaceExec in processes completed. It
// returns false when env has no idle timeout, a process is still active, or
// no process ever completed.
func IdleDeadline(env *workspacesv1alpha1.WorkspaceEnvironment, processes []workspacesv1alpha1.WorkspaceExec) (time.Time, bool) {
	if env.Spec.EditorIdleTimeout == nil || env.Spec.EditorIdleTimeout.Duration == 0 {
		return time.Time{}, false
	}

	var last *metav1.Time
	if env.Status.LastExecutionCompletedAt != nil {
		last = env.Status.LastExecutionCompletedAt
	}

	for index := range processes {
		process := &processes[index]
		if !process.Status.Phase.Terminal() {
			return time.Time{}, false
		}

		if process.Status.CompletedAt != nil && (last == nil || process.Status.CompletedAt.After(last.Time)) {
			last = process.Status.CompletedAt
		}
	}

	if last == nil {
		return time.Time{}, false
	}

	return last.Add(env.Spec.EditorIdleTimeout.Duration), true
}
