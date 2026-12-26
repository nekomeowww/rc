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

package managerconfig

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

const (
	eventReasonConfigReloaded     = "ConfigReloaded"
	eventReasonConfigReloadFailed = "ConfigReloadFailed"
)

// ReloadMetrics records OpenTelemetry metrics for manager config reloads.
type ReloadMetrics struct {
	reloads           metric.Int64Counter
	lastReloadSuccess metric.Int64Gauge
	lastReloadTime    metric.Float64Gauge
	generation        metric.Int64Gauge
}

// NewReloadMetrics constructs OTel instruments on meter.
func NewReloadMetrics(meter metric.Meter) (*ReloadMetrics, error) {
	reloads, err := meter.Int64Counter(
		"rc.manager.config.reloads",
		metric.WithDescription("Total number of manager ConfigMap reload attempts"),
	)
	if err != nil {
		return nil, fmt.Errorf("create reload counter: %w", err)
	}

	lastSuccess, err := meter.Int64Gauge(
		"rc.manager.config.last_reload_success",
		metric.WithDescription("Whether the most recent manager ConfigMap reload succeeded (1) or failed (0)"),
	)
	if err != nil {
		return nil, fmt.Errorf("create last_reload_success gauge: %w", err)
	}

	lastTime, err := meter.Float64Gauge(
		"rc.manager.config.last_reload_timestamp_seconds",
		metric.WithDescription("Unix timestamp of the most recent manager ConfigMap reload attempt"),
	)
	if err != nil {
		return nil, fmt.Errorf("create last_reload_timestamp gauge: %w", err)
	}

	gen, err := meter.Int64Gauge(
		"rc.manager.config.generation",
		metric.WithDescription("Monotonic generation of the active manager configuration"),
	)
	if err != nil {
		return nil, fmt.Errorf("create generation gauge: %w", err)
	}

	return &ReloadMetrics{
		reloads:           reloads,
		lastReloadSuccess: lastSuccess,
		lastReloadTime:    lastTime,
		generation:        gen,
	}, nil
}

func (m *ReloadMetrics) recordSuccess(ctx context.Context, generation uint64) {
	if m == nil {
		return
	}

	m.reloads.Add(ctx, 1, metric.WithAttributes(attribute.String("result", "success")))
	m.lastReloadSuccess.Record(ctx, 1)
	m.lastReloadTime.Record(ctx, float64(time.Now().Unix()))
	m.generation.Record(ctx, int64(generation))
}

func (m *ReloadMetrics) recordError(ctx context.Context) {
	if m == nil {
		return
	}

	m.reloads.Add(ctx, 1, metric.WithAttributes(attribute.String("result", "error")))
	m.lastReloadSuccess.Record(ctx, 0)
	m.lastReloadTime.Record(ctx, float64(time.Now().Unix()))
}

// ConfigMapReconciler watches a single ConfigMap in the manager's namespace and
// hot-reloads the shared Store when its data changes.
type ConfigMapReconciler struct {
	client.Client

	// Reader overrides Client when reading the watched ConfigMap.
	// SetupWithManager wires this to a dedicated namespaced cache filtered to
	// Namespace/Name so primary manager ConfigMap watches remain untouched.
	Reader    client.Reader
	Namespace string
	Name      string
	Key       string
	Store     *Store
	Recorder  events.EventRecorder
	Metrics   *ReloadMetrics
}

// Reconcile reloads the ConfigMap into Store. Invalid updates are rejected
// without replacing the active Snapshot and do not requeue until the ConfigMap
// is modified again.
func (r *ConfigMapReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return ctrl.Result{}, r.reload(ctx, req)
}

// SetupWithManager registers a dedicated namespaced ConfigMap cache filtered
// server-side to Namespace/Name so hot reload never triggers a cluster-wide
// ConfigMap list/watch or truncates controllers watching user ConfigMaps.
func (r *ConfigMapReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Recorder == nil {
		r.Recorder = mgr.GetEventRecorder("rc-manager-config")
	}

	configCache, err := cache.New(mgr.GetConfig(), cache.Options{
		Scheme: mgr.GetScheme(),
		DefaultNamespaces: map[string]cache.Config{
			r.Namespace: {
				FieldSelector: fields.OneTermEqualSelector("metadata.name", r.Name),
			},
		},
	})
	if err != nil {
		return fmt.Errorf("create dedicated manager config cache: %w", err)
	}

	err = mgr.Add(configCache)
	if err != nil {
		return fmt.Errorf("register manager config cache: %w", err)
	}

	r.Reader = configCache

	ctrlInst, err := controller.New("rc-manager-config", mgr, controller.Options{
		Reconciler: r,
		// Watches a single ConfigMap (Namespace/Name), so extra concurrent
		// reconcile workers would remain idle.
		MaxConcurrentReconciles: 1,
	})
	if err != nil {
		return fmt.Errorf("create manager config controller: %w", err)
	}

	err = ctrlInst.Watch(source.Kind(configCache, &corev1.ConfigMap{}, &handler.TypedEnqueueRequestForObject[*corev1.ConfigMap]{}))
	if err != nil {
		return fmt.Errorf("watch manager ConfigMap: %w", err)
	}

	return nil
}

func (r *ConfigMapReconciler) reload(ctx context.Context, req ctrl.Request) error {
	if req.Namespace != r.Namespace || req.Name != r.Name {
		return nil
	}

	log := logf.FromContext(ctx)

	configMap := new(corev1.ConfigMap)

	err := r.reader().Get(ctx, req.NamespacedName, configMap)
	if apierrors.IsNotFound(err) {
		snap, reloadErr := r.Store.ReloadFromYAML(nil, "")
		if reloadErr != nil {
			r.Metrics.recordError(ctx)
			log.Error(reloadErr, "Failed to reset manager config after ConfigMap deletion; keeping previous snapshot")

			return nil
		}

		r.Metrics.recordSuccess(ctx, snap.Generation)
		log.Info("Manager ConfigMap deleted; reverted to defaults and CLI/env overrides", "generation", snap.Generation)

		return nil
	}

	if err != nil {
		return fmt.Errorf("get manager ConfigMap %s/%s: %w", req.Namespace, req.Name, err)
	}

	if cur := r.Store.Current(); cur != nil && cur.ResourceVersion != "" && cur.ResourceVersion == configMap.ResourceVersion {
		return nil
	}

	snap, reloadErr := r.Store.ReloadFromYAML(ExtractConfigYAML(configMap, r.Key), configMap.ResourceVersion)
	if reloadErr != nil {
		r.Metrics.recordError(ctx)

		var prevGen uint64
		if cur := r.Store.Current(); cur != nil {
			prevGen = cur.Generation
		}

		log.Error(reloadErr, "Rejected invalid manager ConfigMap; keeping previous snapshot",
			"configMap", req.String(),
			"resourceVersion", configMap.ResourceVersion,
			"activeGeneration", prevGen)

		if r.Recorder != nil {
			r.Recorder.Eventf(configMap, nil, corev1.EventTypeWarning, eventReasonConfigReloadFailed, "Reload",
				"Rejected invalid manager config; keeping previous generation=%d: %v", prevGen, reloadErr)
		}

		return nil
	}

	r.Metrics.recordSuccess(ctx, snap.Generation)
	log.Info("Reloaded manager configuration from ConfigMap",
		"configMap", req.String(),
		"resourceVersion", configMap.ResourceVersion,
		"generation", snap.Generation,
		"runtimeConfigHash", snap.RuntimeConfigHash)

	if r.Recorder != nil {
		r.Recorder.Eventf(configMap, nil, corev1.EventTypeNormal, eventReasonConfigReloaded, "Reload",
			"Applied manager config (generation=%d, resourceVersion=%s)", snap.Generation, configMap.ResourceVersion)
	}

	return nil
}

func (r *ConfigMapReconciler) reader() client.Reader {
	if r.Reader != nil {
		return r.Reader
	}

	return r.Client
}
