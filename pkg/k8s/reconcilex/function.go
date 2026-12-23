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

	"slices"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Context shares the request cancellation, clock, object and status snapshot
// across all reconcilers and hooks in one pass.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use Pass.
type Context[T client.Object] struct {
	context.Context
	*Scope[T]
}

// Checkpoint persists pending changes before an external side effect.
func (c *Context[T]) Checkpoint() error {
	return c.Scope.Checkpoint(c.Context)
}

// GetOne fetches a fresh object using the configured live reader.
func (c *Context[T]) GetOne[U client.Object](key client.ObjectKey) (U, error) {
	return c.Kube().GetOne[U](c, key)
}

// GetCachedOne fetches an object using the informer-backed client.
func (c *Context[T]) GetCachedOne[U client.Object](key client.ObjectKey) (U, error) {
	return c.Kube().GetCachedOne[U](c, key)
}

// RequireCached fetches an object from the informer-backed client, returning a
// *ConditionError (RetryableRejection when requeueAfter > 0, otherwise
// PermanentRejection) when the object is missing.
func (c *Context[T]) RequireCached[U client.Object](
	key client.ObjectKey,
	notFoundReason string,
	notFoundMessage string,
	requeueAfter time.Duration,
) (U, error) {
	return c.Kube().RequireCached[U](c, key, notFoundReason, notFoundMessage, requeueAfter)
}

// ListMany lists matching objects using the configured live reader.
func (c *Context[T]) ListMany[L client.ObjectList](opts ...client.ListOption) (L, error) {
	return c.Kube().ListMany[L](c, opts...)
}

// ListCachedMany lists matching objects using the informer-backed client.
func (c *Context[T]) ListCachedMany[L client.ObjectList](opts ...client.ListOption) (L, error) {
	return c.Kube().ListCachedMany[L](c, opts...)
}

// EnsureOwnedOne creates or patches a child and reports whether it changed.
func (c *Context[T]) EnsureOwnedOne[Child client.Object](desired Child, mutate func(Child) error) (bool, error) {
	return c.Scope.EnsureOwnedOne(c, desired, mutate)
}

// Adopt transfers control of target using its resource version for conflict detection.
func (c *Context[T]) Adopt[Child client.Object](target Child, mutate func(Child) error) error {
	return c.Scope.Adopt(c, target, mutate)
}

// DeleteOne requests deletion and reports whether the object was found.
func (c *Context[T]) DeleteOne[U client.Object](obj U, opts ...client.DeleteOption) (bool, error) {
	return c.Kube().DeleteOne(c, obj, opts...)
}

// AwaitDeletedOne requests deletion and stops the chain with a retry until
// the informer-backed client reports absence.
func (c *Context[T]) AwaitDeletedOne[U client.Object](key client.ObjectKey, after time.Duration, opts ...client.DeleteOption) error {
	return c.Kube().AwaitDeletedOne[U](c, key, after, opts...)
}

// ReconcilerFunc reconciles one object or one of its dependencies.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use Phase.
type ReconcilerFunc[C context.Context] func(C) error

// Hook wraps a reconciler. It may skip next or call it once.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use Phase.
type Hook[C context.Context] func(next ReconcilerFunc[C]) ReconcilerFunc[C]

// WithHooks wraps the receiver with the first hook outermost.
func (fn ReconcilerFunc[C]) WithHooks(hooks ...Hook[C]) ReconcilerFunc[C] {
	for _, hook := range slices.Backward(hooks) {
		fn = hook(fn)
	}

	return fn
}

// Chain runs functions in order until one stops, requests a retry or fails.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use Controller.Phases.
func Chain[C context.Context](functions ...ReconcilerFunc[C]) ReconcilerFunc[C] {
	return func(c C) error {
		for _, fn := range functions {
			err := fn(c)
			if err != nil {
				return err
			}
		}

		return nil
	}
}

// WithReconciler registers a function on the normal path, after fetch and
// finalizer setup. Deletion is handled separately by WithFinalizer.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use Controller.Phases.
func WithReconciler[T client.Object](fn ReconcilerFunc[*Context[T]]) RunnerOption[T] {
	return func(r *Runner[T]) {
		r.functions = append(r.functions, fn)
	}
}
