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

// Package workspaceexecs provides stateless Kubernetes queries and pure
// predicates for WorkspaceExec resources.
package workspaceexecs

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

const (
	// TargetIndex is the field index and CRD selectable field for
	// WorkspaceExec.Spec.TargetRef.Name.
	TargetIndex = "spec.targetRef.name"

	// PodIndex is the field index for WorkspaceExec.Status.RuntimePodName.
	PodIndex = "status.runtimePodName"
)

// ProcessSummary summarizes WorkspaceExec activity and completion history for a
// Workspace.
type ProcessSummary struct {
	Active         int
	Any            bool
	LastCompletion *metav1.Time
}

// ExtractTargetNames is the field-index extractor for TargetIndex.
func ExtractTargetNames(object client.Object) []string {
	exec, ok := object.(*workspacesv1alpha1.WorkspaceExec)
	if !ok || exec == nil || exec.Spec.TargetRef.Name == "" {
		return nil
	}

	return []string{exec.Spec.TargetRef.Name}
}

// ExtractPodNames is the field-index extractor for PodIndex.
func ExtractPodNames(object client.Object) []string {
	exec, ok := object.(*workspacesv1alpha1.WorkspaceExec)
	if !ok || exec == nil || exec.Status.RuntimePodName == "" {
		return nil
	}

	return []string{exec.Status.RuntimePodName}
}

// ReadTarget fetches process's target object through reader and verifies
// controller UID ownership so same-name replacements are rejected. A nil
// object means the original target is gone. Callers that act on the result
// irreversibly pass an uncached reader.
func ReadTarget(ctx context.Context, reader client.Reader, process *workspacesv1alpha1.WorkspaceExec) (client.Object, error) {
	var target client.Object

	switch process.Spec.TargetRef.Kind {
	case workspacesv1alpha1.WorkspaceExecTargetWorkspace:
		target = new(workspacesv1alpha1.Workspace)
	case workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment:
		target = new(workspacesv1alpha1.WorkspaceEnvironment)
	default:
		return nil, nil
	}

	key := client.ObjectKey{
		Namespace: process.Namespace,
		Name:      process.Spec.TargetRef.Name,
	}

	err := reader.Get(ctx, key, target)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("get WorkspaceExec target %s %s: %w", process.Spec.TargetRef.Kind, process.Spec.TargetRef.Name, err)
	}

	owner := metav1.GetControllerOf(process)
	if owner == nil ||
		owner.APIVersion != workspacesv1alpha1.GroupVersion.String() ||
		owner.Kind != string(process.Spec.TargetRef.Kind) ||
		owner.Name != process.Spec.TargetRef.Name ||
		owner.UID == "" ||
		target.GetUID() == "" ||
		owner.UID != target.GetUID() {
		return nil, nil
	}

	return target, nil
}

// SummarizeForWorkspace summarizes WorkspaceExec activity for workspace using
// the informer-backed cache.
func SummarizeForWorkspace(ctx context.Context, kube client.Client, workspace *workspacesv1alpha1.Workspace) (ProcessSummary, error) {
	processes, err := FindManyInWorkspace(ctx, kube, workspace)
	if err != nil {
		return ProcessSummary{}, err
	}

	return summarizeProcesses(workspace, processes), nil
}

// SummarizeLiveForWorkspace summarizes WorkspaceExec activity for workspace
// directly from the live APIReader.
func SummarizeLiveForWorkspace(ctx context.Context, live client.Reader, workspace *workspacesv1alpha1.Workspace) (ProcessSummary, error) {
	processes, err := FindManyLiveInWorkspace(ctx, live, workspace)
	if err != nil {
		return ProcessSummary{}, err
	}

	return summarizeProcesses(workspace, processes), nil
}

func summarizeProcesses(workspace *workspacesv1alpha1.Workspace, processes []workspacesv1alpha1.WorkspaceExec) ProcessSummary {
	summary := ProcessSummary{
		Any:            workspace.Status.LastExecutionCompletedAt != nil || len(processes) > 0,
		LastCompletion: LatestCompletion(workspace.Status.LastExecutionCompletedAt, processes),
	}

	for i := range processes {
		if IsActive(&processes[i]) {
			summary.Active++
		}
	}

	return summary
}

// FindManyInWorkspace lists WorkspaceExecs targeting ws from the informer cache.
func FindManyInWorkspace(ctx context.Context, kube client.Client, ws *workspacesv1alpha1.Workspace) ([]workspacesv1alpha1.WorkspaceExec, error) {
	list := new(workspacesv1alpha1.WorkspaceExecList)
	err := kube.List(
		ctx, list, client.InNamespace(ws.Namespace),
		client.MatchingFields{TargetIndex: ws.Name})
	if err != nil {
		return nil, fmt.Errorf("list cached WorkspaceExecs for Workspace %s: %w", ws.Name, err)
	}

	return filterByTarget(list.Items, workspacesv1alpha1.WorkspaceExecTargetWorkspace, ws.Name), nil
}

// FindManyLiveInWorkspace lists WorkspaceExecs targeting ws directly from the
// live APIReader (used for pod-loss fencing and deletion boundaries).
func FindManyLiveInWorkspace(ctx context.Context, live client.Reader, ws *workspacesv1alpha1.Workspace) ([]workspacesv1alpha1.WorkspaceExec, error) {
	list := new(workspacesv1alpha1.WorkspaceExecList)
	err := live.List(
		ctx, list, client.InNamespace(ws.Namespace),
		client.MatchingFields{TargetIndex: ws.Name})
	if err != nil {
		return nil, fmt.Errorf("list WorkspaceExecs for Workspace %s: %w", ws.Name, err)
	}

	return filterByTarget(list.Items, workspacesv1alpha1.WorkspaceExecTargetWorkspace, ws.Name), nil
}

// FindManyInEnvironment lists WorkspaceExecs targeting the named
// WorkspaceEnvironment from the informer cache.
func FindManyInEnvironment(ctx context.Context, kube client.Client, namespace, name string) ([]workspacesv1alpha1.WorkspaceExec, error) {
	list := new(workspacesv1alpha1.WorkspaceExecList)
	err := kube.List(
		ctx, list, client.InNamespace(namespace),
		client.MatchingFields{TargetIndex: name})
	if err != nil {
		return nil, fmt.Errorf("list cached WorkspaceExecs for WorkspaceEnvironment %s: %w", name, err)
	}

	return filterByTarget(list.Items, workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment, name), nil
}

// LatestCompletion returns the later of recorded and the completion times of
// processes. A target controller records it as its idle clock
// (status.lastExecutionCompletedAt), so the clock survives the deletion of
// the WorkspaceExecs it came from.
func LatestCompletion(recorded *metav1.Time, processes []workspacesv1alpha1.WorkspaceExec) *metav1.Time {
	latest := recorded
	for i := range processes {
		completed := processes[i].Status.CompletedAt
		if completed != nil && (latest == nil || completed.After(latest.Time)) {
			latest = completed
		}
	}

	return latest.DeepCopy()
}

// CompletionRecorded reports whether the idle clock recorded on a target
// covers completedAt. A nil completedAt needs no record.
//
// NOTICE: status times are stored with second precision, so completedAt is
// compared at that precision; a completion set in memory in this pass still
// has nanoseconds.
func CompletionRecorded(recorded, completedAt *metav1.Time) bool {
	if completedAt == nil {
		return true
	}

	return recorded != nil && !completedAt.Rfc3339Copy().After(recorded.Time)
}

// AwaitsIdleClock reports whether exec is deleting and its finalizer waits
// until the target's idle clock covers its completion.
func AwaitsIdleClock(exec *workspacesv1alpha1.WorkspaceExec) bool {
	return exec != nil && !exec.DeletionTimestamp.IsZero() && exec.Status.CompletedAt != nil
}

// IsActive reports whether exec has not yet reached a terminal phase.
func IsActive(exec *workspacesv1alpha1.WorkspaceExec) bool {
	return exec != nil && !exec.Status.Phase.Terminal()
}

// IsBoundToPod reports whether exec is bound to pod's exact Name and UID.
func IsBoundToPod(exec *workspacesv1alpha1.WorkspaceExec, pod *corev1.Pod) bool {
	return exec != nil && pod != nil &&
		exec.Status.RuntimePodName == pod.Name &&
		exec.Status.RuntimePodUID == string(pod.UID)
}

// HasActive reports whether any WorkspaceExec in items is still non-terminal.
func HasActive(items []workspacesv1alpha1.WorkspaceExec) bool {
	for i := range items {
		if IsActive(&items[i]) {
			return true
		}
	}

	return false
}

// HasActiveOnPod reports whether any non-terminal WorkspaceExec in items is
// bound to pod's exact Name and UID.
func HasActiveOnPod(items []workspacesv1alpha1.WorkspaceExec, pod *corev1.Pod) bool {
	if pod == nil {
		return false
	}

	for i := range items {
		if IsActive(&items[i]) && IsBoundToPod(&items[i], pod) {
			return true
		}
	}

	return false
}

func filterByTarget(
	items []workspacesv1alpha1.WorkspaceExec,
	kind workspacesv1alpha1.WorkspaceExecTargetKind,
	name string,
) []workspacesv1alpha1.WorkspaceExec {
	out := make([]workspacesv1alpha1.WorkspaceExec, 0, len(items))

	for i := range items {
		item := items[i]
		if item.Spec.TargetRef.Kind == kind && item.Spec.TargetRef.Name == name {
			out = append(out, item)
		}
	}

	return out
}
