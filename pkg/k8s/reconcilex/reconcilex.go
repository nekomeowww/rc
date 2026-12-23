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

// Package reconcilex runs controller-runtime reconcilers as a table of
// phases that own conditions, free of project-specific CRD coupling.
//
// A controller declares a ConditionSet and a Controller phase table, and New
// turns it into a Reconciler. Each pass reads from the cache, runs every
// phase's Observe step, runs an Act step only when the conditions it needs
// are healthy, derives Ready, and writes status once at the end. Pass gives
// phases typed Kubernetes access that reads the controller's own writes.
// See the package example and README.md.
//
// The Runner, Scope, and Context model in this package is deprecated and is
// removed once every controller uses New.
package reconcilex

import (
	"context"
	"fmt"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// PatchOption configures PatchStatusOnConflict.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use Reconciler, which writes status once per pass.
type PatchOption func(*patchConfig)

type patchConfig struct {
	optimisticLock bool
}

// WithOptimisticLock attaches resourceVersion optimistic locking to the status
// merge patch so stale concurrent writers retry on conflict.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use Reconciler, which writes status once per pass.
func WithOptimisticLock() PatchOption {
	return func(cfg *patchConfig) {
		cfg.optimisticLock = true
	}
}

// PatchStatusOnConflict fetches key with reader, applies mutate inside a
// retry.RetryOnConflict loop, and patches the status subresource only when
// mutate reports changed == true. NotFound errors on Get or Patch are ignored.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use Reconciler, which writes status once per pass; see Pass.WriteAhead for the rare write-ahead record.
func PatchStatusOnConflict[T client.Object](
	ctx context.Context,
	reader client.Reader,
	statusWriter client.SubResourceWriter,
	key client.ObjectKey,
	newObject func() T,
	mutate func(current T) (bool, error),
	opts ...PatchOption,
) error {
	var cfg patchConfig

	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		current := newObject()

		err := reader.Get(ctx, key, current)
		if err != nil {
			return client.IgnoreNotFound(err)
		}

		before, ok := current.DeepCopyObject().(T)
		if !ok {
			return fmt.Errorf("deep copy %T for status patch", current)
		}

		changed, err := mutate(current)
		if err != nil {
			return err
		}

		if !changed {
			return nil
		}

		var patch client.Patch
		if cfg.optimisticLock {
			patch = client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})
		} else {
			patch = client.MergeFrom(before)
		}

		err = statusWriter.Patch(ctx, current, patch)
		if err != nil {
			return client.IgnoreNotFound(err)
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("patch status for %s: %w", key, err)
	}

	return nil
}

// EnsureFinalizer adds finalizer to obj and patches metadata when it is not
// already present. It returns true when the finalizer was added.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use Controller.Finalizer.
func EnsureFinalizer(ctx context.Context, kubeClient client.Client, obj client.Object, finalizer string) (bool, error) {
	if controllerutil.ContainsFinalizer(obj, finalizer) {
		return false, nil
	}

	before, ok := obj.DeepCopyObject().(client.Object)
	if !ok {
		return false, fmt.Errorf("deep copy %T for finalizer add", obj)
	}

	controllerutil.AddFinalizer(obj, finalizer)

	err := kubeClient.Patch(ctx, obj, client.MergeFrom(before))
	if err != nil {
		return false, fmt.Errorf("add finalizer %q on %s/%s: %w", finalizer, obj.GetNamespace(), obj.GetName(), err)
	}

	return true, nil
}

// removeFinalizer removes finalizer from obj and patches metadata when present.
// It returns true when the finalizer was removed.
func removeFinalizer(ctx context.Context, kubeClient client.Client, obj client.Object, finalizer string) (bool, error) {
	if !controllerutil.ContainsFinalizer(obj, finalizer) {
		return false, nil
	}

	before, ok := obj.DeepCopyObject().(client.Object)
	if !ok {
		return false, fmt.Errorf("deep copy %T for finalizer remove", obj)
	}

	controllerutil.RemoveFinalizer(obj, finalizer)

	err := kubeClient.Patch(ctx, obj, client.MergeFrom(before))
	if err != nil {
		return false, fmt.Errorf("remove finalizer %q on %s/%s: %w", finalizer, obj.GetNamespace(), obj.GetName(), err)
	}

	return true, nil
}

// Registration describes a named controller that can register itself with a Manager.
type Registration struct {
	Name  string
	Setup func(mgr ctrl.Manager) error
}

// RegisterIf returns a Registration when enabled is true, or a zero
// Registration (skipped by RegisterAll) when enabled is false.
func RegisterIf(enabled bool, name string, setup func(ctrl.Manager) error) Registration {
	if !enabled {
		return Registration{}
	}

	return Registration{
		Name:  name,
		Setup: setup,
	}
}

// RegisterAll registers each non-nil controller entry in order and returns the
// first setup error wrapped with the controller name.
func RegisterAll(mgr ctrl.Manager, entries ...Registration) error {
	for _, entry := range entries {
		if entry.Setup == nil {
			continue
		}

		err := entry.Setup(mgr)
		if err != nil {
			return fmt.Errorf("setup %s controller: %w", entry.Name, err)
		}
	}

	return nil
}

// HasGVK reports whether mgr's RESTMapper recognizes gvk.
func HasGVK(mgr ctrl.Manager, gvk schema.GroupVersionKind) bool {
	if mgr == nil || mgr.GetRESTMapper() == nil {
		return false
	}

	_, err := mgr.GetRESTMapper().RESTMapping(gvk.GroupKind(), gvk.Version)

	return err == nil
}
