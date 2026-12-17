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

package configmapstore

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
)

// ReconcilerOption configures a Reconciler constructed by NewReconciler.
type ReconcilerOption[T any] func(*reconcilerOptions[T])

type reconcilerOptions[T any] struct {
	key      string
	onReload func(ctx context.Context, snap *Snapshot[T])
	onError  func(ctx context.Context, err error)
}

// WithConfigKey sets the ConfigMap data key containing the YAML configuration
// (defaults to "config.yaml").
func WithConfigKey[T any](key string) ReconcilerOption[T] {
	return func(o *reconcilerOptions[T]) {
		o.key = key
	}
}

// WithOnReload registers a callback invoked after a successful reload.
func WithOnReload[T any](fn func(ctx context.Context, snap *Snapshot[T])) ReconcilerOption[T] {
	return func(o *reconcilerOptions[T]) {
		o.onReload = fn
	}
}

// WithOnError registers a callback invoked when decoding or validation fails.
func WithOnError[T any](fn func(ctx context.Context, err error)) ReconcilerOption[T] {
	return func(o *reconcilerOptions[T]) {
		o.onError = fn
	}
}

// Reconciler watches a single ConfigMap and hot-reloads a shared Store[T].
// Invalid updates are rejected without replacing the active Snapshot and do not
// requeue until the ConfigMap is modified again.
type Reconciler[T any] struct {
	reader    client.Reader
	store     *Store[T]
	namespace string
	name      string
	key       string
	onReload  func(ctx context.Context, snap *Snapshot[T])
	onError   func(ctx context.Context, err error)
}

// NewReconciler constructs a ConfigMap Reconciler watching namespace/name for store.
func NewReconciler[T any](
	reader client.Reader,
	store *Store[T],
	namespace string,
	name string,
	opts ...ReconcilerOption[T],
) *Reconciler[T] {
	cfg := reconcilerOptions[T]{
		key: "config.yaml",
	}

	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	return &Reconciler[T]{
		reader:    reader,
		store:     store,
		namespace: namespace,
		name:      name,
		key:       cfg.key,
		onReload:  cfg.onReload,
		onError:   cfg.onError,
	}
}

// Reconcile reads the configured ConfigMap and reloads Store[T].
func (r *Reconciler[T]) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	if req.Namespace != r.namespace || req.Name != r.name {
		return ctrl.Result{}, nil
	}

	var configMap corev1.ConfigMap

	err := r.reader.Get(ctx, req.NamespacedName, &configMap)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, fmt.Errorf("get ConfigMap %s/%s: %w", r.namespace, r.name, err)
		}

		r.applyReload(ctx, nil, "")

		return ctrl.Result{}, nil
	}

	var raw []byte
	if val, ok := configMap.Data[r.key]; ok {
		raw = []byte(val)
	} else if bin, ok := configMap.BinaryData[r.key]; ok {
		raw = bin
	}

	r.applyReload(ctx, raw, configMap.ResourceVersion)

	return ctrl.Result{}, nil
}

func (r *Reconciler[T]) applyReload(ctx context.Context, raw []byte, resourceVersion string) {
	log := logf.FromContext(ctx)

	snap, reloadErr := r.store.ReloadFromYAML(raw, resourceVersion)
	if reloadErr != nil {
		log.Error(reloadErr, "Rejected invalid ConfigMap update", "resourceVersion", resourceVersion)

		if r.onError != nil {
			r.onError(ctx, reloadErr)
		}

		return
	}

	if r.onReload != nil {
		r.onReload(ctx, snap)
	}
}
