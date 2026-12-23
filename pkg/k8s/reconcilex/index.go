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

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// FieldIndex defines a typed controller-runtime cache field index over objects
// of type T. When NewObj is nil, a fresh zero instance of T is allocated via
// reflection.
type FieldIndex[T client.Object] struct {
	Field   string
	NewObj  func() T
	Extract func(T) []string
}

func (f FieldIndex[T]) object() T {
	if f.NewObj != nil {
		return f.NewObj()
	}

	return newObject[T]()
}

// Register registers the field index on mgr's field indexer.
func (f FieldIndex[T]) Register(ctx context.Context, mgr ctrl.Manager) error {
	if mgr == nil {
		return fmt.Errorf("register field index %q: manager must not be nil", f.Field)
	}

	return f.RegisterIndexer(ctx, mgr.GetFieldIndexer())
}

// RegisterIndexer registers the field index on indexer directly.
func (f FieldIndex[T]) RegisterIndexer(ctx context.Context, indexer client.FieldIndexer) error {
	if indexer == nil {
		return fmt.Errorf("register field index %q: field indexer must not be nil", f.Field)
	}

	if f.Field == "" {
		return errors.New("register field index: field name must not be empty")
	}

	if f.Extract == nil {
		return fmt.Errorf("register field index %q: extract func must not be nil", f.Field)
	}

	obj := f.object()

	err := indexer.IndexField(ctx, obj, f.Field, func(raw client.Object) []string {
		typed, ok := raw.(T)
		if !ok {
			return nil
		}

		return f.Extract(typed)
	})
	if err != nil {
		return fmt.Errorf("register field index %q on %T: %w", f.Field, obj, err)
	}

	return nil
}

// Matching returns a client.MatchingFields option filtering on val.
func (f FieldIndex[T]) Matching(val string) client.MatchingFields {
	return client.MatchingFields{
		f.Field: val,
	}
}

// EnqueueMapper returns a handler.MapFunc that lists objects matching this
// field index and enqueues a reconcile.Request for each matching item. When
// keyFn is nil, the watched object's name is used as the lookup key. When the
// watched object is namespaced, the list is scoped to its namespace.
func (f FieldIndex[T]) EnqueueMapper(
	reader client.Reader,
	listFactory func() client.ObjectList,
	keyFn func(client.Object) string,
) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		if obj == nil || reader == nil || listFactory == nil || f.Field == "" {
			return nil
		}

		var value string
		if keyFn != nil {
			value = keyFn(obj)
		} else {
			value = obj.GetName()
		}

		if value == "" {
			return nil
		}

		opts := []client.ListOption{
			f.Matching(value),
		}
		if ns := obj.GetNamespace(); ns != "" {
			opts = append(opts, client.InNamespace(ns))
		}

		list := listFactory()
		if list == nil {
			return nil
		}

		err := reader.List(ctx, list, opts...)
		if err != nil {
			logf.FromContext(ctx).Error(err, "Could not list objects for field index", "field", f.Field, "value", value)
			return nil
		}

		var requests []reconcile.Request

		err = apimeta.EachListItem(list, func(item runtime.Object) error {
			co, ok := item.(client.Object)
			if !ok {
				return nil
			}

			requests = append(requests, reconcile.Request{
				NamespacedName: client.ObjectKeyFromObject(co),
			})

			return nil
		})
		if err != nil {
			logf.FromContext(ctx).Error(err, "Could not iterate objects for field index", "field", f.Field, "value", value)
			return nil
		}

		return requests
	}
}

// EnqueueMatching returns a handler.MapFunc that lists objects of list type L
// (scoped to the watched object's namespace when namespaced) and enqueues a
// reconcile.Request for every item of type T where match returns true.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use FieldIndex.EnqueueMapper, which reads a field index instead of listing a namespace.
func EnqueueMatching[L client.ObjectList, T client.Object](
	reader client.Reader,
	match func(T, client.Object) bool,
) handler.MapFunc {
	return func(ctx context.Context, trigger client.Object) []reconcile.Request {
		if trigger == nil || reader == nil || match == nil {
			return nil
		}

		var opts []client.ListOption
		if ns := trigger.GetNamespace(); ns != "" {
			opts = append(opts, client.InNamespace(ns))
		}

		list := newObject[L]()

		err := reader.List(ctx, list, opts...)
		if err != nil {
			logf.FromContext(ctx).Error(err, "Could not list objects for watch mapper", "listType", fmt.Sprintf("%T", list))
			return nil
		}

		var requests []reconcile.Request

		err = apimeta.EachListItem(list, func(item runtime.Object) error {
			typed, ok := item.(T)
			if !ok || !match(typed, trigger) {
				return nil
			}

			requests = append(requests, reconcile.Request{
				NamespacedName: client.ObjectKeyFromObject(typed),
			})

			return nil
		})
		if err != nil {
			logf.FromContext(ctx).Error(err, "Could not iterate objects for watch mapper", "listType", fmt.Sprintf("%T", list))
			return nil
		}

		return requests
	}
}

// NewWatchHandler creates an EventHandler for watches on objects of type T.
// Create, Delete, and Generic events pass the matched object; Update events
// pass both the old and new objects so matchers that narrow or widen still
// reconcile previously matched targets. A nil mapFunc returns a no-op handler.
func NewWatchHandler[T client.Object](
	mapFunc func(context.Context, ...T) []reconcile.Request,
) handler.EventHandler {
	if mapFunc == nil {
		return handler.Funcs{}
	}

	enqueueAll := func(
		ctx context.Context,
		queue workqueue.TypedRateLimitingInterface[reconcile.Request],
		raws ...client.Object,
	) {
		var typed []T

		for _, raw := range raws {
			if obj, ok := raw.(T); ok {
				typed = append(typed, obj)
			}
		}

		if len(typed) == 0 {
			return
		}

		for _, req := range mapFunc(ctx, typed...) {
			queue.Add(req)
		}
	}

	return handler.Funcs{
		CreateFunc: func(
			ctx context.Context,
			evt event.CreateEvent,
			queue workqueue.TypedRateLimitingInterface[reconcile.Request],
		) {
			enqueueAll(ctx, queue, evt.Object)
		},
		UpdateFunc: func(
			ctx context.Context,
			evt event.UpdateEvent,
			queue workqueue.TypedRateLimitingInterface[reconcile.Request],
		) {
			enqueueAll(ctx, queue, evt.ObjectOld, evt.ObjectNew)
		},
		DeleteFunc: func(
			ctx context.Context,
			evt event.DeleteEvent,
			queue workqueue.TypedRateLimitingInterface[reconcile.Request],
		) {
			enqueueAll(ctx, queue, evt.Object)
		},
		GenericFunc: func(
			ctx context.Context,
			evt event.GenericEvent,
			queue workqueue.TypedRateLimitingInterface[reconcile.Request],
		) {
			enqueueAll(ctx, queue, evt.Object)
		},
	}
}
