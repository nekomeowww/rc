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
	"context"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/environmenteditor"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// WorkspaceReferenceIndex indexes Workspaces by the WorkspaceEnvironments they
// reference or pin.
var WorkspaceReferenceIndex = reconcilex.FieldIndex[*workspacesv1alpha1.Workspace]{
	Field:   ReferenceIndexField,
	Extract: ExtractWorkspaceReferences,
}

// EnvSpecSourceIndex indexes WorkspaceEnvironments by their EnvSpec ConfigMap.
var EnvSpecSourceIndex = reconcilex.FieldIndex[*workspacesv1alpha1.WorkspaceEnvironment]{
	Field:   envSpecSourceIndexField,
	Extract: extractEnvSpecSources,
}

// ChildNameIndex indexes WorkspaceEnvironments by the names of the Pods and
// PVCs they create or record: a foreign object with one of these names
// blocks the Environment until it is deleted.
var ChildNameIndex = reconcilex.FieldIndex[*workspacesv1alpha1.WorkspaceEnvironment]{
	Field:   childNameIndexField,
	Extract: extractChildNames,
}

func extractChildNames(env *workspacesv1alpha1.WorkspaceEnvironment) []string {
	if env == nil {
		return nil
	}

	next := env.Status.CurrentRevision + 1

	return lo.Uniq(lo.Compact([]string{
		workspaceobj.EnvironmentBuildName(env.Name),
		environmenteditor.Name(env),
		env.Status.CurrentVolumeClaimName,
		env.Status.DraftVolumeClaimName,
		volumeclaim.Name(volumeclaim.EnvironmentCurrent, env.Name, max(env.Status.CurrentRevision, 1)),
		volumeclaim.Name(volumeclaim.EnvironmentDraft, env.Name, next),
		volumeclaim.Name(volumeclaim.EnvironmentBuild, env.Name, next),
	}))
}

// childNameDeletes passes every deletion to the child-name index, which
// wakes each WorkspaceEnvironment the deleted name blocked.
//
// NOTICE: deletions of objects that an Environment controls pass too. Owns
// wakes only their owner, and a child name that another Environment's
// object holds blocks a different Environment. The owner may be enqueued
// twice; the workqueue merges the requests.
func childNameDeletes() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc:  func(event.CreateEvent) bool { return false },
		UpdateFunc:  func(event.UpdateEvent) bool { return false },
		GenericFunc: func(event.GenericEvent) bool { return false },
		DeleteFunc:  func(event.DeleteEvent) bool { return true },
	}
}

// claimWarningEvents passes the Warning Events about a PVC.
func claimWarningEvents() predicate.Predicate {
	return predicate.NewPredicateFuncs(func(obj client.Object) bool {
		ev, ok := obj.(*corev1.Event)

		return ok && ev.Type == corev1.EventTypeWarning && ev.InvolvedObject.Kind == "PersistentVolumeClaim"
	})
}

// environmentForClaimEvent wakes the WorkspaceEnvironment that controls the
// PVC an Event is about.
func (r *WorkspaceEnvironmentReconciler) environmentForClaimEvent(ctx context.Context, obj client.Object) []reconcile.Request {
	ev, ok := obj.(*corev1.Event)
	if !ok {
		return nil
	}

	claim := new(corev1.PersistentVolumeClaim)

	err := r.Get(ctx, client.ObjectKey{Namespace: ev.InvolvedObject.Namespace, Name: ev.InvolvedObject.Name}, claim)
	if err != nil {
		return nil
	}

	owner := metav1.GetControllerOf(claim)
	if owner == nil || owner.Kind != environmentKind || owner.APIVersion != workspacesv1alpha1.GroupVersion.String() {
		return nil
	}

	return []reconcile.Request{{Namespace: claim.Namespace, Name: owner.Name}}
}

// ExtractWorkspaceReferences extracts the unique WorkspaceEnvironment names
// listed in spec.environments or pinned in status.environments.
func ExtractWorkspaceReferences(ws *workspacesv1alpha1.Workspace) []string {
	if ws == nil {
		return nil
	}

	names := make([]string, 0, len(ws.Spec.Environments)+len(ws.Status.Environments))
	for _, entry := range ws.Spec.Environments {
		names = append(names, entry.Name)
	}

	for _, pin := range ws.Status.Environments {
		names = append(names, pin.Name)
	}

	return lo.Uniq(names)
}

func extractEnvSpecSources(env *workspacesv1alpha1.WorkspaceEnvironment) []string {
	if env == nil || env.Spec.EnvSpec == nil {
		return nil
	}

	return []string{env.Spec.EnvSpec.ConfigMapRef.Name}
}

func environmentsForWorkspace(_ context.Context, object client.Object) []reconcile.Request {
	ws, ok := object.(*workspacesv1alpha1.Workspace)
	if !ok {
		return nil
	}

	return lo.Map(ExtractWorkspaceReferences(ws), func(name string, _ int) reconcile.Request {
		return reconcile.Request{Name: name, Namespace: ws.Namespace}
	})
}

func environmentForExec(_ context.Context, object client.Object) []reconcile.Request {
	process, ok := object.(*workspacesv1alpha1.WorkspaceExec)
	if !ok || process == nil ||
		process.Spec.TargetRef.Kind != workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment ||
		process.Spec.TargetRef.Name == "" {
		return nil
	}

	return []reconcile.Request{{Namespace: process.Namespace, Name: process.Spec.TargetRef.Name}}
}
