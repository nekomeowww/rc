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

// Package repoindex holds the cache field indexes and watch mappers that the
// Repository, RepositorySync, RepositoryExec, Worktree, and WorktreeExec
// controllers share. A mapper reads an index, never a whole namespace.
package repoindex

import (
	"context"
	"sync"

	"golang.org/x/exp/collection/set"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// Index field names. Spec references are indexed instead of labels or status
// because they exist before an object's first reconcile.
const (
	RepositoryRefField   = "spec.repositoryRef.name"
	WorktreeRefField     = "spec.worktreeRef.name"
	JobNameField         = "status.jobName"
	VolumeClaimField     = "status.volumeClaimName"
	ClaimVolumeNameField = "spec.volumeName"
	// BootstrapJobField is the deterministic name of an object's bootstrap
	// Job, so a Job of another owner that holds the name maps back to it.
	BootstrapJobField   = "bootstrapJobName"
	repositoryNameField = "metadata.name"
)

// Indexes over the five kinds and the Workspace mounts that reference
// Worktrees.
var (
	WorktreeRepository = reconcilex.FieldIndex[*repositoriesv1alpha1.Worktree]{
		Field:   RepositoryRefField,
		Extract: func(w *repositoriesv1alpha1.Worktree) []string { return nonEmpty(w.Spec.RepositoryRef.Name) },
	}
	WorktreeVolumeClaim = reconcilex.FieldIndex[*repositoriesv1alpha1.Worktree]{
		Field:   VolumeClaimField,
		Extract: func(w *repositoriesv1alpha1.Worktree) []string { return nonEmpty(w.Status.VolumeClaimName) },
	}
	RepositoryVolumeClaim = reconcilex.FieldIndex[*repositoriesv1alpha1.Repository]{
		Field:   VolumeClaimField,
		Extract: func(r *repositoriesv1alpha1.Repository) []string { return nonEmpty(r.Status.VolumeClaimName) },
	}
	SyncRepository = reconcilex.FieldIndex[*repositoriesv1alpha1.RepositorySync]{
		Field:   RepositoryRefField,
		Extract: func(s *repositoriesv1alpha1.RepositorySync) []string { return nonEmpty(s.Spec.RepositoryRef.Name) },
	}
	SyncJob = reconcilex.FieldIndex[*repositoriesv1alpha1.RepositorySync]{
		Field:   JobNameField,
		Extract: func(s *repositoriesv1alpha1.RepositorySync) []string { return nonEmpty(s.Status.JobName) },
	}
	ExecRepository = reconcilex.FieldIndex[*repositoriesv1alpha1.RepositoryExec]{
		Field:   RepositoryRefField,
		Extract: func(e *repositoriesv1alpha1.RepositoryExec) []string { return nonEmpty(e.Spec.RepositoryRef.Name) },
	}
	ExecJob = reconcilex.FieldIndex[*repositoriesv1alpha1.RepositoryExec]{
		Field:   JobNameField,
		Extract: func(e *repositoriesv1alpha1.RepositoryExec) []string { return nonEmpty(e.Status.JobName) },
	}
	WorktreeExecWorktree = reconcilex.FieldIndex[*repositoriesv1alpha1.WorktreeExec]{
		Field:   WorktreeRefField,
		Extract: func(e *repositoriesv1alpha1.WorktreeExec) []string { return nonEmpty(e.Spec.WorktreeRef.Name) },
	}
	WorktreeExecJob = reconcilex.FieldIndex[*repositoriesv1alpha1.WorktreeExec]{
		Field:   JobNameField,
		Extract: func(e *repositoriesv1alpha1.WorktreeExec) []string { return nonEmpty(e.Status.JobName) },
	}
	WorktreeBootstrapJob = reconcilex.FieldIndex[*repositoriesv1alpha1.Worktree]{
		Field:   BootstrapJobField,
		Extract: func(w *repositoriesv1alpha1.Worktree) []string { return []string{repoobj.WorktreeBootstrapJobName(w)} },
	}
	RepositoryBootstrapJob = reconcilex.FieldIndex[*repositoriesv1alpha1.Repository]{
		Field: BootstrapJobField,
		Extract: func(r *repositoriesv1alpha1.Repository) []string {
			return []string{repoobj.RepositoryBootstrapJobName(r)}
		},
	}
	WorkspaceWorktree = reconcilex.FieldIndex[*workspacesv1alpha1.Workspace]{
		Field:   worktreeobj.WorkspaceWorktreeIndex,
		Extract: func(w *workspacesv1alpha1.Workspace) []string { return worktreeobj.WorkspaceWorktreeIndexValues(w) },
	}
	ClaimVolumeName = reconcilex.FieldIndex[*corev1.PersistentVolumeClaim]{
		Field:   ClaimVolumeNameField,
		Extract: func(c *corev1.PersistentVolumeClaim) []string { return nonEmpty(c.Spec.VolumeName) },
	}
)

var (
	registeredMu sync.Mutex
	registered   = make(set.Set[client.FieldIndexer])
)

// Register registers every index on indexer once. Each controller of the
// group calls it from its setup, so the controllers can be enabled one at a
// time; later calls with the same indexer do nothing.
func Register(ctx context.Context, indexer client.FieldIndexer) error {
	registeredMu.Lock()
	defer registeredMu.Unlock()

	if registered.Contains(indexer) {
		return nil
	}

	for _, register := range []func(context.Context, client.FieldIndexer) error{
		WorktreeRepository.RegisterIndexer,
		WorktreeVolumeClaim.RegisterIndexer,
		RepositoryVolumeClaim.RegisterIndexer,
		SyncRepository.RegisterIndexer,
		SyncJob.RegisterIndexer,
		ExecRepository.RegisterIndexer,
		ExecJob.RegisterIndexer,
		WorktreeExecWorktree.RegisterIndexer,
		WorktreeExecJob.RegisterIndexer,
		WorktreeBootstrapJob.RegisterIndexer,
		RepositoryBootstrapJob.RegisterIndexer,
		WorkspaceWorktree.RegisterIndexer,
		ClaimVolumeName.RegisterIndexer,
	} {
		err := register(ctx, indexer)
		if err != nil {
			return err
		}
	}

	registered.Insert(indexer)

	return nil
}

// ClaimNames returns the PersistentVolumeClaims pod mounts.
func ClaimNames(pod *corev1.Pod) []string {
	var names []string

	for _, volume := range pod.Spec.Volumes {
		if volume.PersistentVolumeClaim != nil && volume.PersistentVolumeClaim.ClaimName != "" {
			names = append(names, volume.PersistentVolumeClaim.ClaimName)
		}
	}

	return names
}

func nonEmpty(value string) []string {
	if value == "" {
		return nil
	}

	return []string{value}
}
