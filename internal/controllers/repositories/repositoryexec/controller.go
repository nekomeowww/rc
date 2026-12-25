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

// Package repositoryexecctrl reconciles RepositoryExec: one argv, run at most
// once as a Job against a Repository parent volume while holding the
// Repository's exclusive writer reservation.
package repositoryexecctrl

import (
	"context"
	"errors"
	"fmt"

	batchv1 "k8s.io/api/batch/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/oneshot"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repoindex"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// Finalizer keeps a RepositoryExec until its Job has stopped and its
// Repository reservation is released.
const Finalizer = "repositories.rc.ayaka.io/parent-access"

// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositoryexecs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositoryexecs/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositoryexecs/finalizers,verbs=update
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositories,verbs=get;list;watch
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create;patch;delete
// +kubebuilder:rbac:groups=coordination.k8s.io,resources=leases,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch

// Reconciler reconciles RepositoryExec objects.
type Reconciler struct {
	*reconcilex.Reconciler[*repositoriesv1alpha1.RepositoryExec]
}

// New builds the RepositoryExec Reconciler. runnerImage runs the command.
func New(kube *reconcilex.Kube, runnerImage string, opts ...reconcilex.Option) (*Reconciler, error) {
	if runnerImage == "" {
		return nil, errors.New("repository exec runner image must not be empty")
	}

	succeeded, err := NewSucceededPhase()(NewSucceededPhaseParams{RunnerImage: runnerImage})
	if err != nil {
		return nil, err
	}

	reconciler, err := reconcilex.New("repositoryexec", kube, reconcilex.NewController[*repositoriesv1alpha1.RepositoryExec, *pass](
		oneshot.Conditions,
		func(e *repositoriesv1alpha1.RepositoryExec) *[]metav1.Condition { return &e.Status.Conditions },
		func(p *reconcilex.Pass[*repositoriesv1alpha1.RepositoryExec]) (*pass, error) {
			return newPass(p), nil
		},
		[]*reconcilex.Phase[*pass]{
			// succeeded.go: admits the writer and runs the Job once.
			// Owns status.jobName and status.completedAt.
			{Owns: oneshot.ConditionSucceeded, Handler: succeeded},
			// release.go: releases the Repository after a terminal result.
			{Name: "ReleaseRepository", Handler: reconcilex.ActFunc[*pass](release)},
		},
		reconcilex.WithFinalizer(Finalizer, finalize),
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
	execs := repoindex.RepositoryExecs
	jobPods := repoindex.ForJobPod(cache, func() client.ObjectList { return new(repositoriesv1alpha1.RepositoryExecList) })
	consumerPods := repoindex.ForPod(cache, execs)

	return ctrl.NewControllerManagedBy(mgr).
		For(&repositoriesv1alpha1.RepositoryExec{}).
		Owns(&batchv1.Job{}).
		// Readiness, admission, and reservation changes of the Repository.
		Watches(&repositoriesv1alpha1.Repository{}, handler.EnqueueRequestsFromMapFunc(repoindex.ForRepository(cache, execs))).
		Watches(&coordinationv1.Lease{}, handler.EnqueueRequestsFromMapFunc(repoindex.ForAccessLease(cache, execs))).
		// Admission waits for Pods and pending clones of the parent volume;
		// release waits for the Job's own Pods.
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []reconcile.Request {
			return append(jobPods(ctx, obj), consumerPods(ctx, obj)...)
		})).
		Watches(&corev1.PersistentVolumeClaim{}, handler.EnqueueRequestsFromMapFunc(repoindex.ForClaim(cache, execs))).
		Named("repositories-repositoryexec").
		Complete(reconciler)
}

// pass is the state one pass shares.
type pass struct {
	*reconcilex.Pass[*repositoriesv1alpha1.RepositoryExec]

	record oneshot.Record
	holder string
}

func newPass(p *reconcilex.Pass[*repositoriesv1alpha1.RepositoryExec]) *pass {
	exec := p.Object()

	return &pass{
		Pass: p,
		record: oneshot.Record{
			JobName:     &exec.Status.JobName,
			CompletedAt: &exec.Status.CompletedAt,
			Conditions:  &exec.Status.Conditions,
		},
		holder: volumeaccess.Holder(volumeaccess.KindRepositoryExec, exec, volumeaccess.Write).Key(),
	}
}
