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

package reconcilex

import (
	"context"
	"errors"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// FinalizeFunc cleans up resources owned by an object before its finalizer is
// removed. Returning nil allows Runner to remove the finalizer.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use Controller.Finalize.
type FinalizeFunc[T client.Object] func(ctx context.Context, s *Scope[T]) error

// RunnerOption configures a Runner.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use Option.
type RunnerOption[T client.Object] func(*Runner[T])

// WithLiveFetch makes Runner fetch the reconciled object via Kube.GetLive
// instead of the informer cache.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use the cached read and stale-read guard of Reconciler.
func WithLiveFetch[T client.Object]() RunnerOption[T] {
	return func(r *Runner[T]) {
		r.liveFetch = true
	}
}

// WithFinalizer registers a finalizer managed automatically by Runner: added
// before Steps run, and removed once fn returns nil during deletion.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use Controller.Finalizer and Controller.Finalize.
func WithFinalizer[T client.Object](finalizer string, fn FinalizeFunc[T]) RunnerOption[T] {
	return func(r *Runner[T]) {
		r.finalizer = finalizer
		r.finalize = fn
	}
}

// WithRunnerOptimisticLock enables resourceVersion optimistic locking on status
// merge patches issued by Scope. A status conflict schedules a new pass
// without running the post-reconcile hook. Other failures still propagate.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use Reconciler, which always writes status with an optimistic lock.
func WithRunnerOptimisticLock[T client.Object]() RunnerOption[T] {
	return func(r *Runner[T]) {
		r.optimisticLock = true
	}
}

// WithOnStatusCommitted registers a callback invoked after every committed
// status patch with the pre-patch and post-patch snapshots.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use the status a phase sets; Reconciler writes it once, at the end of the pass.
func WithOnStatusCommitted[T client.Object](fn func(before, after T)) RunnerOption[T] {
	return func(r *Runner[T]) {
		r.onStatusCommitted = fn
	}
}

// WithRunnerClock configures the passive clock passed to each reconcile Scope.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use WithClock.
func WithRunnerClock[T client.Object](clk clock.PassiveClock) RunnerOption[T] {
	return func(r *Runner[T]) {
		r.clock = ClockOrReal(clk)
	}
}

// WithOnConditionError registers a callback invoked before Scope.Flush when a
// reconcile step or finalizer returns a *ConditionError.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use a Phase that owns its condition and Fail.
func WithOnConditionError[T client.Object](fn func(*Scope[T], *ConditionError)) RunnerOption[T] {
	return func(r *Runner[T]) {
		r.onConditionError = fn
	}
}

// Runner executes ordered reconcilers on top of controller-runtime,
// handling object fetch, finalizers, deferred status/metadata diff-patching,
// and control-flow errors.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use Reconciler.
type Runner[T client.Object] struct {
	name              string
	kube              *Kube
	newObj            func() T
	liveFetch         bool
	finalizer         string
	finalize          FinalizeFunc[T]
	functions         []ReconcilerFunc[*Context[T]]
	clock             clock.PassiveClock
	optimisticLock    bool
	onStatusCommitted func(before, after T)
	onConditionError  func(*Scope[T], *ConditionError)
}

// NewRunner constructs a Runner for controller name.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use New.
func NewRunner[T client.Object](
	name string,
	kube *Kube,
	newObj func() T,
	opts ...RunnerOption[T],
) *Runner[T] {
	r := &Runner[T]{
		name:   name,
		kube:   kube,
		newObj: newObj,
		clock:  ClockOrReal(nil),
	}

	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}

	return r
}

// Reconcile implements reconcile.Reconciler.
func (r *Runner[T]) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return r.reconcile(ctx, req)
}

func (r *Runner[T]) reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	obj := r.newObj()

	var fetchErr error
	if r.liveFetch {
		fetchErr = r.kube.getLive(ctx, req.NamespacedName, obj)
	} else {
		fetchErr = r.kube.getCached(ctx, req.NamespacedName, obj)
	}

	if fetchErr != nil {
		return ctrl.Result{}, client.IgnoreNotFound(fetchErr)
	}

	var scopeOpts []ScopeOption[T]
	if r.optimisticLock {
		scopeOpts = append(scopeOpts, WithScopeOptimisticLock[T]())
	}

	scope, err := NewScope(obj, r.kube, scopeOpts...)
	if err != nil {
		return ctrl.Result{}, err
	}

	scope.clock = r.clock
	scope.onStatusCommitted = r.onStatusCommitted

	flushed, runErr := r.run(ctx, scope)

	// A checkpoint or finalizer already tried to publish this stale snapshot.
	// ResultFromError preserves any independent failure joined to the conflict.
	if _, stale := errors.AsType[*statusConflictError](runErr); stale {
		return ResultFromError(runErr)
	}

	// Report the condition even when it wraps a real failure; that failure
	// still reaches the work queue below and backs off.
	if condErr, ok := errors.AsType[*ConditionError](runErr); ok && r.onConditionError != nil {
		r.onConditionError(scope, condErr)

		flushed = false
	}

	if !flushed {
		flushErr := scope.Flush(ctx)
		if flushErr != nil {
			if runErr == nil || IsControlError(runErr) {
				return ResultFromError(flushErr)
			}

			return ctrl.Result{}, errors.Join(runErr, flushErr)
		}
	}

	result, retErr := ResultFromError(runErr)
	if retErr != nil {
		return result, retErr
	}

	if scope.requeueAfter > 0 && (result.RequeueAfter <= 0 || scope.requeueAfter < result.RequeueAfter) {
		result.RequeueAfter = scope.requeueAfter
	}

	return result, nil
}

func (r *Runner[T]) run(ctx context.Context, scope *Scope[T]) (bool, error) {
	if !scope.Object().GetDeletionTimestamp().IsZero() {
		return r.runFinalize(ctx, scope)
	}

	if r.finalizer != "" {
		added, err := EnsureFinalizer(ctx, r.kube.Client(), scope.Object(), r.finalizer)
		if err != nil {
			return false, err
		}

		if added {
			err := scope.syncBefore()
			if err != nil {
				return false, err
			}
		}
	}

	err := Chain(r.functions...)(&Context[T]{
		Context: ctx,
		Scope:   scope,
	})

	return false, err
}

func (r *Runner[T]) runFinalize(ctx context.Context, scope *Scope[T]) (bool, error) {
	if r.finalizer != "" && !controllerutil.ContainsFinalizer(scope.Object(), r.finalizer) {
		return true, nil
	}

	if r.finalize != nil {
		err := r.finalize(ctx, scope)
		if err != nil {
			return false, err
		}
	}

	if r.finalizer == "" {
		return false, nil
	}

	// Flush any final status/condition updates before removing the finalizer so
	// resourceVersion stays current and DeletionBlocked-style conditions clear first.
	err := scope.Flush(ctx)
	if err != nil {
		return true, err
	}

	removed, err := removeFinalizer(ctx, r.kube.Client(), scope.Object(), r.finalizer)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return true, nil
		}

		return true, fmt.Errorf("remove finalizer: %w", err)
	}

	if removed {
		err := scope.syncBefore()
		if err != nil {
			return true, err
		}
	}

	return true, nil
}
