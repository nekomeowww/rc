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

// Package repositorysyncctrl reconciles RepositorySync: one authenticated
// sync of a Repository parent volume, run at most once as a Job while it holds
// the Repository's exclusive writer reservation. Its readiness and result are
// recorded before the reservation is released, so later clones never observe
// a partial reset.
package repositorysyncctrl

import (
	"context"
	"errors"
	"fmt"
	"time"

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
	"github.com/nekomeowww/rc/internal/repositoryaccess"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// Finalizer keeps a RepositorySync until its Job has stopped and its
// Repository reservation is released.
const Finalizer = "repositories.rc.ayaka.io/parent-access"

// DefaultTTL is how long a finished sync is kept when its spec sets no TTL.
const DefaultTTL = 72 * time.Hour

// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositorysyncs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositorysyncs/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositorysyncs/finalizers,verbs=update
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositories,verbs=get;list;watch
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositories/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=configs.rc.ayaka.io,resources=credentials,verbs=get
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create;patch;delete
// +kubebuilder:rbac:groups=coordination.k8s.io,resources=leases,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch

// Reconciler reconciles RepositorySync objects.
type Reconciler struct {
	*reconcilex.Reconciler[*repositoriesv1alpha1.RepositorySync]
}

// New builds the RepositorySync Reconciler. runnerImage runs the checkout.
func New(kube *reconcilex.Kube, runnerImage string, opts ...reconcilex.Option) (*Reconciler, error) {
	if runnerImage == "" {
		return nil, errors.New("repository sync runner image must not be empty")
	}

	reconciler, err := reconcilex.New("repositorysync", kube, reconcilex.Controller[*repositoriesv1alpha1.RepositorySync, *pass]{
		Conditions:   oneshot.Conditions,
		ConditionsOf: func(req *repositoriesv1alpha1.RepositorySync) *[]metav1.Condition { return &req.Status.Conditions },
		NewState: func(p *reconcilex.Pass[*repositoriesv1alpha1.RepositorySync]) (*pass, error) {
			return newPass(p, runnerImage)
		},
		Phases: []reconcilex.Phase[*pass]{
			// succeeded.go: admits the writer, runs the checkout Job once, and
			// records its result on the sync. The Repository controller
			// derives the Repository status from it. Owns status.jobName,
			// repositoryUID, repositoryGeneration, commit, submoduleFailures,
			// and completedAt.
			{Owns: oneshot.ConditionSucceeded, Observe: observeSucceeded, Act: run},
			// retire.go: waits for the Repository controller to release the
			// sync after a terminal result, then deletes the sync when its
			// retention ends.
			{Name: "Retire", Act: retire},
		},
		Finalizer: Finalizer,
		Finalize:  finalize,
	}, opts...)
	if err != nil {
		return nil, err
	}

	return &Reconciler{Reconciler: reconciler}, nil
}

// SetupWithManager builds the Reconciler and registers it with mgr.
func SetupWithManager(mgr ctrl.Manager, runnerImage string) error {
	kube := reconcilex.NewKube(mgr.GetClient(), reconcilex.WithLiveReader(mgr.GetAPIReader()), reconcilex.WithScheme(mgr.GetScheme()))

	reconciler, err := New(kube, runnerImage)
	if err != nil {
		return err
	}

	err = repoindex.Register(context.Background(), mgr.GetFieldIndexer())
	if err != nil {
		return fmt.Errorf("register Repository indexes: %w", err)
	}

	cache := mgr.GetClient()
	syncs := repoindex.RepositorySyncs
	jobPods := repoindex.ForJobPod(cache, func() client.ObjectList { return new(repositoriesv1alpha1.RepositorySyncList) })
	consumerPods := repoindex.ForPod(cache, syncs)

	return ctrl.NewControllerManagedBy(mgr).
		For(&repositoriesv1alpha1.RepositorySync{}).
		Owns(&batchv1.Job{}).
		Watches(&repositoriesv1alpha1.Repository{}, handler.EnqueueRequestsFromMapFunc(repoindex.ForRepository(cache, syncs))).
		Watches(&coordinationv1.Lease{}, handler.EnqueueRequestsFromMapFunc(repoindex.ForAccessLease(cache, syncs))).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []reconcile.Request {
			return append(jobPods(ctx, obj), consumerPods(ctx, obj)...)
		})).
		Watches(&corev1.PersistentVolumeClaim{}, handler.EnqueueRequestsFromMapFunc(repoindex.ForClaim(cache, syncs))).
		Named("repositories-repositorysync").
		Complete(reconciler)
}

// pass is the state one pass shares.
type pass struct {
	*reconcilex.Pass[*repositoriesv1alpha1.RepositorySync]

	runnerImage string
	record      oneshot.Record
	holder      string
	// repository is the referenced Repository from the cache, or nil.
	repository *repositoriesv1alpha1.Repository
	// terminalPersisted reports a terminal result read at the start of the
	// pass, so it is persisted and not only written in memory by this pass.
	terminalPersisted bool
}

func newPass(p *reconcilex.Pass[*repositoriesv1alpha1.RepositorySync], runnerImage string) (*pass, error) {
	request := p.Object()

	repository, err := p.Get[repositoriesv1alpha1.Repository](client.ObjectKey{Namespace: request.Namespace, Name: request.Spec.RepositoryRef.Name})
	if err != nil {
		return nil, err
	}

	record := oneshot.Record{
		JobName:     &request.Status.JobName,
		CompletedAt: &request.Status.CompletedAt,
		Conditions:  &request.Status.Conditions,
	}

	return &pass{
		Pass:              p,
		runnerImage:       runnerImage,
		record:            record,
		holder:            repositoryaccess.Holder(repositoryaccess.KindRepositorySync, request, repositoryaccess.Write).Key(),
		repository:        repository,
		terminalPersisted: record.Terminal() != nil,
	}, nil
}

func (req *pass) ttl() time.Duration {
	if ttl := req.Object().Spec.TTLSecondsAfterFinished; ttl != nil {
		return time.Duration(*ttl) * time.Second
	}

	return DefaultTTL
}
