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

// Package worktreeexecctrl reconciles WorktreeExec: one argv, run at most
// once as a Job in a Worktree volume while holding the Worktree's exclusive
// writer holder. Workspace runtimes with writable mounts take the same mode.
package worktreeexecctrl

import (
	"context"
	"errors"
	"fmt"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/oneshot"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repoindex"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=worktreeexecs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=worktreeexecs/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=worktreeexecs/finalizers,verbs=update
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=worktrees,verbs=get;list;watch;patch
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create;delete
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;delete

// Reconciler reconciles WorktreeExec objects.
type Reconciler struct {
	*reconcilex.Reconciler[*repositoriesv1alpha1.WorktreeExec]
}

// New builds the WorktreeExec Reconciler. runnerImage runs the command.
//
// A WorktreeExec holds no finalizer: its writer holder lives on the Worktree,
// and the Worktree controller sweeps the holder once the exec is gone.
func New(kube *reconcilex.Kube, runnerImage string, opts ...reconcilex.Option) (*Reconciler, error) {
	if runnerImage == "" {
		return nil, errors.New("worktree exec runner image must not be empty")
	}

	succeeded, err := NewSucceededPhase()(NewSucceededPhaseParams{RunnerImage: runnerImage})
	if err != nil {
		return nil, err
	}

	reconciler, err := reconcilex.New("worktreeexec", kube, reconcilex.NewController[*repositoriesv1alpha1.WorktreeExec, *pass](
		oneshot.Conditions,
		func(e *repositoriesv1alpha1.WorktreeExec) *[]metav1.Condition { return &e.Status.Conditions },
		newPass,
		[]*reconcilex.Phase[*pass]{
			// job_run.go: admits the writer, runs the Job once, and stops
			// it when the writer is lost. Owns status.jobName and
			// status.completedAt.
			{Owns: oneshot.ConditionSucceeded, Handler: succeeded},
			// holdset_release.go: releases the writer after a terminal result.
			{Name: "ReleaseWriter", Handler: reconcilex.ActFunc[*pass](releaseWriter)},
		},
	), opts...)
	if err != nil {
		return nil, err
	}

	return &Reconciler{Reconciler: reconciler}, nil
}

// SetupWithManager builds the Reconciler and registers it with mgr.
func SetupWithManager(mgr ctrl.Manager, runnerImage string) error {
	kube := reconcilex.NewKube(mgr.GetClient(), reconcilex.WithLiveReader(mgr.GetAPIReader()), reconcilex.WithScheme(mgr.GetScheme()))

	reconciler, err := New(kube, runnerImage, reconcilex.WithManagerHooks(mgr))
	if err != nil {
		return err
	}

	err = repoindex.Register(context.Background(), mgr.GetFieldIndexer())
	if err != nil {
		return fmt.Errorf("register Repository indexes: %w", err)
	}

	cache := mgr.GetClient()

	return ctrl.NewControllerManagedBy(mgr).
		For(&repositoriesv1alpha1.WorktreeExec{}).
		Owns(&batchv1.Job{}).
		// Readiness, deletion fence, and hold set changes of the Worktree.
		Watches(&repositoriesv1alpha1.Worktree{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []ctrl.Request {
			return repoindex.WorktreeExecs.Requests(ctx, cache, obj.GetNamespace(), obj.GetName())
		})).
		// A lost Job's Pods keep the writer until they stop.
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(repoindex.ForJobPod(cache, func() client.ObjectList { return new(repositoriesv1alpha1.WorktreeExecList) }))).
		// Releasing the writer waits until CSI removes the child PV's VolumeAttachment.
		Watches(&storagev1.VolumeAttachment{}, handler.EnqueueRequestsFromMapFunc(repoindex.WorktreeExecsForVolumeAttachment(cache)), builder.WithPredicates(repoindex.VolumeAttachmentDeleted)).
		Named("repositories-worktreeexec").
		Complete(reconciler)
}
