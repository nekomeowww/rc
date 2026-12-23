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

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// Step is a single focused phase inside a Runner pipeline.
type Step[T client.Object] interface {
	Name() string
	Reconcile(ctx context.Context, s *Scope[T]) error
}

type stepFunc[T client.Object] struct {
	name string
	fn   func(context.Context, *Scope[T]) error
}

func (f stepFunc[T]) Name() string {
	return f.name
}

func (f stepFunc[T]) Reconcile(ctx context.Context, s *Scope[T]) error {
	return f.fn(ctx, s)
}

// StepFunc adapts a plain function into a named Step.
func StepFunc[T client.Object](name string, fn func(context.Context, *Scope[T]) error) Step[T] {
	return stepFunc[T]{
		name: name,
		fn:   fn,
	}
}

// CompactSteps filters out nil steps so optional feature phases can be wired
// cleanly without conditional boilerplate.
func CompactSteps[T client.Object](steps ...Step[T]) []Step[T] {
	out := make([]Step[T], 0, len(steps))
	for _, step := range steps {
		if step != nil {
			out = append(out, step)
		}
	}

	return out
}

// FinalizeFunc cleans up resources owned by an object before its finalizer is
// removed. Returning nil allows Runner to remove the finalizer.
type FinalizeFunc[T client.Object] func(ctx context.Context, s *Scope[T]) error

// PostReconcileFunc runs after a reconcile pass completes without a real error
// (including RequeueAfter and NextLoop returns) and after Scope.Flush succeeds.
type PostReconcileFunc func(ctx context.Context, key client.ObjectKey) error

// RunnerOption configures a Runner.
type RunnerOption[T client.Object] func(*Runner[T])

// WithLiveFetch makes Runner fetch the reconciled object via Kube.GetLive
// instead of the informer cache.
func WithLiveFetch[T client.Object]() RunnerOption[T] {
	return func(r *Runner[T]) {
		r.liveFetch = true
	}
}

// WithFinalizer registers a finalizer managed automatically by Runner: added
// before Steps run, and removed once fn returns nil during deletion.
func WithFinalizer[T client.Object](finalizer string, fn FinalizeFunc[T]) RunnerOption[T] {
	return func(r *Runner[T]) {
		r.finalizer = finalizer
		r.finalize = fn
	}
}

// WithSteps appends ordered reconciliation steps to Runner. Nil steps are
// ignored.
func WithSteps[T client.Object](steps ...Step[T]) RunnerOption[T] {
	return func(r *Runner[T]) {
		for _, step := range CompactSteps(steps...) {
			r.functions = append(r.functions, func(c *Context[T]) error {
				return r.runStep(c.Context, c.Scope, step)
			})
		}
	}
}

// WithEventRecorder attaches an events.k8s.io/v1 EventRecorder to each Scope.
func WithEventRecorder[T client.Object](recorder events.EventRecorder) RunnerOption[T] {
	return func(r *Runner[T]) {
		r.recorder = recorder
	}
}

// WithTracer enables OpenTelemetry spans for Reconcile and each Step.
func WithTracer[T client.Object](tracer trace.Tracer) RunnerOption[T] {
	return func(r *Runner[T]) {
		r.tracer = tracer
	}
}

// WithRunnerOptimisticLock enables resourceVersion optimistic locking on status
// merge patches issued by Scope. A status conflict schedules a new pass
// without running the post-reconcile hook. Other failures still propagate.
func WithRunnerOptimisticLock[T client.Object]() RunnerOption[T] {
	return func(r *Runner[T]) {
		r.optimisticLock = true
	}
}

// WithOnStatusCommitted registers a callback invoked after every committed
// status patch with the pre-patch and post-patch snapshots.
func WithOnStatusCommitted[T client.Object](fn func(before, after T)) RunnerOption[T] {
	return func(r *Runner[T]) {
		r.onStatusCommitted = fn
	}
}

// WithPostReconcile registers a hook invoked after Flush when Reconcile
// finishes without a failure error.
func WithPostReconcile[T client.Object](fn PostReconcileFunc) RunnerOption[T] {
	return func(r *Runner[T]) {
		r.postReconcile = fn
	}
}

// WithClock configures the passive clock passed to each reconcile Scope.
func WithClock[T client.Object](clk clock.PassiveClock) RunnerOption[T] {
	return func(r *Runner[T]) {
		r.clock = ClockOrReal(clk)
	}
}

// WithOnConditionError registers a callback invoked before Scope.Flush when a
// reconcile step or finalizer returns a *ConditionError.
func WithOnConditionError[T client.Object](fn func(*Scope[T], *ConditionError)) RunnerOption[T] {
	return func(r *Runner[T]) {
		r.onConditionError = fn
	}
}

// Runner executes ordered reconcilers on top of controller-runtime,
// handling object fetch, finalizers, deferred status/metadata diff-patching,
// event emission, OpenTelemetry spans, and control-flow errors.
type Runner[T client.Object] struct {
	name              string
	kube              *Kube
	newObj            func() T
	liveFetch         bool
	finalizer         string
	finalize          FinalizeFunc[T]
	functions         []ReconcilerFunc[*Context[T]]
	clock             clock.PassiveClock
	recorder          events.EventRecorder
	tracer            trace.Tracer
	optimisticLock    bool
	onStatusCommitted func(before, after T)
	onConditionError  func(*Scope[T], *ConditionError)
	postReconcile     PostReconcileFunc
}

// NewRunner constructs a Runner for controller name.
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
	if r.tracer == nil {
		return r.reconcile(ctx, req)
	}

	ctx, span := r.tracer.Start(
		ctx,
		r.name+".Reconcile",
		trace.WithAttributes(
			attribute.String("k8s.controller", r.name),
			attribute.String("k8s.namespace", req.Namespace),
			attribute.String("k8s.name", req.Name),
		),
	)
	defer span.End()

	result, err := r.reconcile(ctx, req)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}

	return result, err
}

func (r *Runner[T]) reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	obj := r.newObj()

	var fetchErr error
	if r.liveFetch {
		fetchErr = r.kube.GetLive(ctx, req.NamespacedName, obj)
	} else {
		fetchErr = r.kube.GetCached(ctx, req.NamespacedName, obj)
	}

	if fetchErr != nil {
		return ctrl.Result{}, client.IgnoreNotFound(fetchErr)
	}

	scopeOpts := make([]ScopeOption[T], 0, 4)
	scopeOpts = append(scopeOpts, WithScopeClock[T](r.clock))

	if r.recorder != nil {
		scopeOpts = append(scopeOpts, WithScopeEventRecorder[T](r.recorder))
	}

	if r.optimisticLock {
		scopeOpts = append(scopeOpts, WithScopeOptimisticLock[T]())
	}

	if r.onStatusCommitted != nil {
		scopeOpts = append(scopeOpts, WithScopeOnStatusCommitted(r.onStatusCommitted))
	}

	scope, err := NewScope(obj, r.kube, scopeOpts...)
	if err != nil {
		return ctrl.Result{}, err
	}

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

	if r.postReconcile != nil {
		err = r.postReconcile(ctx, req.NamespacedName)
		if err != nil {
			return ctrl.Result{}, err
		}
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

	removed, err := RemoveFinalizer(ctx, r.kube.Client(), scope.Object(), r.finalizer)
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

func (r *Runner[T]) runStep(ctx context.Context, scope *Scope[T], step Step[T]) error {
	if r.tracer != nil {
		var span trace.Span

		ctx, span = r.tracer.Start(
			ctx,
			r.name+"."+step.Name(),
			trace.WithAttributes(
				attribute.String("k8s.controller", r.name),
				attribute.String("k8s.step", step.Name()),
			),
		)
		defer span.End()

		err := step.Reconcile(ctx, scope)
		if err != nil && !IsControlError(err) {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}

		return err
	}

	return step.Reconcile(ctx, scope)
}
