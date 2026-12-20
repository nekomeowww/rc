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
	"fmt"
	"reflect"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

func newObject[T any]() T {
	typ := reflect.TypeFor[T]()
	if typ.Kind() == reflect.Pointer {
		if obj, ok := reflect.TypeAssert[T](reflect.New(typ.Elem())); ok {
			return obj
		}
	}

	var zero T

	return zero
}

// KubeOption configures a Kube client wrapper.
type KubeOption func(*Kube)

// WithLiveReader configures the uncached APIReader used by GetLive.
func WithLiveReader(reader client.Reader) KubeOption {
	return func(k *Kube) {
		if reader != nil {
			k.live = reader
		}
	}
}

// WithScheme configures the runtime.Scheme used when setting controller
// owner references.
func WithScheme(scheme *runtime.Scheme) KubeOption {
	return func(k *Kube) {
		if scheme != nil {
			k.scheme = scheme
		}
	}
}

// Kube wraps a cached controller-runtime Client, an optional uncached
// APIReader, and a runtime.Scheme so reconcilers do not thread all three
// through every helper.
type Kube struct {
	cached client.Client
	live   client.Reader
	scheme *runtime.Scheme
}

// NewKube constructs a Kube handle backed by cached. When WithLiveReader is
// omitted, GetLive falls back to cached. When WithScheme is omitted, Scheme
// defaults to cached.Scheme().
func NewKube(cached client.Client, opts ...KubeOption) *Kube {
	k := &Kube{
		cached: cached,
		live:   cached,
	}
	if cached != nil {
		k.scheme = cached.Scheme()
	}

	for _, opt := range opts {
		if opt != nil {
			opt(k)
		}
	}

	return k
}

// Client returns the underlying cached controller-runtime client.
func (k *Kube) Client() client.Client {
	return k.cached
}

// LiveReader returns the uncached reader used for strong-consistency reads.
func (k *Kube) LiveReader() client.Reader {
	return k.live
}

// Scheme returns the configured runtime.Scheme.
func (k *Kube) Scheme() *runtime.Scheme {
	return k.scheme
}

// GetCached reads key from the informer-backed client cache.
func (k *Kube) GetCached(ctx context.Context, key client.ObjectKey, obj client.Object) error {
	err := k.cached.Get(ctx, key, obj)
	if err != nil {
		return fmt.Errorf("get cached %T %s: %w", obj, key, err)
	}

	return nil
}

// GetLive reads key directly from the configured uncached APIReader.
func (k *Kube) GetLive(ctx context.Context, key client.ObjectKey, obj client.Object) error {
	err := k.live.Get(ctx, key, obj)
	if err != nil {
		return fmt.Errorf("get live %T %s: %w", obj, key, err)
	}

	return nil
}

// Ensure creates or merge-patches desired without setting a controller owner
// reference, skipping the patch when mutate produces no diff. It returns true
// when the object was created or patched.
func (k *Kube) Ensure(
	ctx context.Context,
	desired client.Object,
	mutate func() error,
) (bool, error) {
	op, err := controllerutil.CreateOrPatch(ctx, k.cached, desired, func() error {
		if mutate != nil {
			return mutate()
		}

		return nil
	})
	if err != nil {
		return false, fmt.Errorf("ensure %T %s: %w", desired, client.ObjectKeyFromObject(desired), err)
	}

	return op != controllerutil.OperationResultNone, nil
}

// EnsureOwned creates or merge-patches desired with owner set as its
// controller reference, skipping the patch when mutate produces no diff.
// It returns true when the object was created or patched.
func (k *Kube) EnsureOwned(
	ctx context.Context,
	owner client.Object,
	desired client.Object,
	mutate func() error,
) (bool, error) {
	if owner == nil {
		return false, fmt.Errorf("ensure owned %T %s: owner must not be nil", desired, client.ObjectKeyFromObject(desired))
	}

	if k.scheme == nil {
		return false, fmt.Errorf("ensure owned %T %s: scheme must not be nil", desired, client.ObjectKeyFromObject(desired))
	}

	op, err := controllerutil.CreateOrPatch(ctx, k.cached, desired, func() error {
		if mutate != nil {
			err := mutate()
			if err != nil {
				return err
			}
		}

		err := controllerutil.SetControllerReference(owner, desired, k.scheme)
		if err != nil {
			return fmt.Errorf("set controller reference: %w", err)
		}

		return nil
	})
	if err != nil {
		return false, fmt.Errorf("ensure owned %T %s: %w", desired, client.ObjectKeyFromObject(desired), err)
	}

	return op != controllerutil.OperationResultNone, nil
}

// DeleteIfExists deletes obj and ignores NotFound errors. It returns true when
// the delete request removed an existing object.
func (k *Kube) DeleteIfExists(ctx context.Context, obj client.Object, opts ...client.DeleteOption) (bool, error) {
	err := k.cached.Delete(ctx, obj, opts...)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}

		return false, fmt.Errorf("delete %T %s: %w", obj, client.ObjectKeyFromObject(obj), err)
	}

	return true, nil
}

// GetOne reads key directly from the configured uncached APIReader into a
// freshly allocated T.
func (k *Kube) GetOne[T client.Object](ctx context.Context, key client.ObjectKey) (T, error) {
	var zero T

	obj := newObject[T]()

	err := k.live.Get(ctx, key, obj)
	if err != nil {
		return zero, fmt.Errorf("get live %T %s: %w", obj, key, err)
	}

	return obj, nil
}

// GetCachedOne reads key from the informer-backed client cache into a freshly
// allocated T.
func (k *Kube) GetCachedOne[T client.Object](ctx context.Context, key client.ObjectKey) (T, error) {
	var zero T

	obj := newObject[T]()

	err := k.cached.Get(ctx, key, obj)
	if err != nil {
		return zero, fmt.Errorf("get cached %T %s: %w", obj, key, err)
	}

	return obj, nil
}

// RequireCached reads key from the informer-backed client cache into a freshly
// allocated U. When the object is not found, it returns a *ConditionError
// (RetryableRejection when requeueAfter is positive, or PermanentRejection
// otherwise). Real API errors are returned directly.
func (k *Kube) RequireCached[U client.Object](
	ctx context.Context,
	key client.ObjectKey,
	notFoundReason string,
	notFoundMessage string,
	requeueAfter time.Duration,
) (U, error) {
	var zero U

	obj, err := k.GetCachedOne[U](ctx, key)
	if err != nil {
		if apierrors.IsNotFound(err) {
			if requeueAfter > 0 {
				return zero, RetryableRejection(notFoundReason, notFoundMessage, requeueAfter)
			}

			return zero, PermanentRejection(notFoundReason, notFoundMessage)
		}

		return zero, err
	}

	return obj, nil
}

// ListMany lists objects matching opts directly from the configured uncached
// APIReader into a freshly allocated L.
func (k *Kube) ListMany[L client.ObjectList](ctx context.Context, opts ...client.ListOption) (L, error) {
	var zero L

	list := newObject[L]()

	err := k.live.List(ctx, list, opts...)
	if err != nil {
		return zero, fmt.Errorf("list live %T: %w", list, err)
	}

	return list, nil
}

// ListCachedMany lists objects matching opts from the informer-backed client
// cache into a freshly allocated L.
func (k *Kube) ListCachedMany[L client.ObjectList](ctx context.Context, opts ...client.ListOption) (L, error) {
	var zero L

	list := newObject[L]()

	err := k.cached.List(ctx, list, opts...)
	if err != nil {
		return zero, fmt.Errorf("list cached %T: %w", list, err)
	}

	return list, nil
}

// DeleteOne deletes obj and ignores NotFound errors. It returns true when the
// delete request removed an existing object.
func (k *Kube) DeleteOne[T client.Object](ctx context.Context, obj T, opts ...client.DeleteOption) (bool, error) {
	return k.DeleteIfExists(ctx, obj, opts...)
}

// EnsureOne creates or merge-patches desired without setting a controller owner
// reference, skipping the patch when mutate produces no diff. It returns true
// when the object was created or patched.
func (k *Kube) EnsureOne[T client.Object](
	ctx context.Context,
	desired T,
	mutate func(T) error,
) (bool, error) {
	return k.Ensure(ctx, desired, func() error {
		if mutate != nil {
			return mutate(desired)
		}

		return nil
	})
}

// EnsureOwnedBy creates or merge-patches desired with owner set as its
// controller reference, skipping the patch when mutate produces no diff.
// It returns true when the object was created or patched.
func (k *Kube) EnsureOwnedBy[T client.Object](
	ctx context.Context,
	owner client.Object,
	desired T,
	mutate func(T) error,
) (bool, error) {
	return k.EnsureOwned(ctx, owner, desired, func() error {
		if mutate != nil {
			return mutate(desired)
		}

		return nil
	})
}

// AdoptInto transfers ownership of target to newOwner by clearing existing
// OwnerReferences, setting newOwner as controller reference, running mutate,
// and issuing an Update that preserves target's ResourceVersion CAS so
// concurrent adopters receive a Conflict error.
func (k *Kube) AdoptInto[T client.Object](
	ctx context.Context,
	newOwner client.Object,
	target T,
	mutate func(T) error,
) error {
	if newOwner == nil {
		return fmt.Errorf("adopt %T %s: owner must not be nil", target, client.ObjectKeyFromObject(target))
	}

	if k.scheme == nil {
		return fmt.Errorf("adopt %T %s: scheme must not be nil", target, client.ObjectKeyFromObject(target))
	}

	target.SetOwnerReferences(nil)

	err := controllerutil.SetControllerReference(newOwner, target, k.scheme)
	if err != nil {
		return fmt.Errorf("adopt %T %s: set controller reference: %w", target, client.ObjectKeyFromObject(target), err)
	}

	if mutate != nil {
		err = mutate(target)
		if err != nil {
			return fmt.Errorf("adopt %T %s: %w", target, client.ObjectKeyFromObject(target), err)
		}
	}

	err = k.cached.Update(ctx, target)
	if err != nil {
		return fmt.Errorf("adopt %T %s: %w", target, client.ObjectKeyFromObject(target), err)
	}

	return nil
}
