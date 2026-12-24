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

package reconcilex_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/util/workqueue"
	"k8s.io/utils/clock"
	clocktesting "k8s.io/utils/clock/testing"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	testPodAName       = "pod-a"
	testCachedSource   = "cached"
	testLiveSource     = "live"
	testOwnerName      = "owner"
	testIndexedNode    = "node-1"
	testIndexedPodOne  = "pod-1"
	testIndexedNSAlpha = "ns-a"
	testIndexedNSBeta  = "ns-b"
	testMatchPodName   = "pod-match"
	testAppLabel       = "app"
	testTargetApp      = "target"
)

func testCoreScheme(t *testing.T) *runtime.Scheme {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))

	return scheme
}

type stubManager struct {
	ctrl.Manager

	mapper  meta.RESTMapper
	indexer client.FieldIndexer
}

func (m *stubManager) GetRESTMapper() meta.RESTMapper {
	return m.mapper
}

func (m *stubManager) GetFieldIndexer() client.FieldIndexer {
	return m.indexer
}

type recordingIndexer struct {
	field   string
	obj     client.Object
	extract client.IndexerFunc
	err     error
}

func (r *recordingIndexer) IndexField(_ context.Context, obj client.Object, field string, extractValue client.IndexerFunc) error {
	r.obj = obj
	r.field = field
	r.extract = extractValue

	return r.err
}

func TestClockOrReal(t *testing.T) {
	t.Parallel()

	t.Run("returns real clock when nil", func(t *testing.T) {
		t.Parallel()

		clk := reconcilex.ClockOrReal(nil)
		require.NotNil(t, clk)
		assert.False(t, clk.Now().IsZero())
	})

	t.Run("returns provided fake clock", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
		fakeClk := clocktesting.NewFakePassiveClock(now)

		clk := reconcilex.ClockOrReal(fakeClk)
		assert.Equal(t, now, clk.Now())
	})
}

func TestNewDynamicClock(t *testing.T) {
	t.Parallel()

	t.Run("falls back to real clock when getter or returned clock is nil", func(t *testing.T) {
		t.Parallel()

		nilGetterClk := reconcilex.NewDynamicClock(nil)
		assert.False(t, nilGetterClk.Now().IsZero())

		nilValueClk := reconcilex.NewDynamicClock(func() clock.PassiveClock {
			return nil
		})
		assert.False(t, nilValueClk.Now().IsZero())
		assert.GreaterOrEqual(t, nilValueClk.Since(nilValueClk.Now().Add(-time.Second)), time.Duration(0))
	})

	t.Run("tracks clock swapped after construction", func(t *testing.T) {
		t.Parallel()

		t1 := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
		t2 := t1.Add(30 * time.Second)

		var active clock.PassiveClock

		dyn := reconcilex.NewDynamicClock(func() clock.PassiveClock {
			return active
		})

		active = clocktesting.NewFakePassiveClock(t1)
		assert.Equal(t, t1, dyn.Now())

		active = clocktesting.NewFakePassiveClock(t2)
		assert.Equal(t, t2, dyn.Now())
		assert.Equal(t, 30*time.Second, dyn.Since(t1))
	})
}

func TestFieldIndex(t *testing.T) {
	t.Parallel()

	idx := reconcilex.FieldIndex[*corev1.Pod]{
		Field: "spec.nodeName",
		Extract: func(p *corev1.Pod) []string {
			if p.Spec.NodeName == "" {
				return nil
			}

			return []string{p.Spec.NodeName}
		},
	}

	t.Run("registers the index and matches objects by its value", func(t *testing.T) {
		t.Parallel()

		rec := &recordingIndexer{}
		mgr := &stubManager{indexer: rec}

		require.NoError(t, idx.Register(t.Context(), mgr))
		assert.Equal(t, "spec.nodeName", rec.field)
		assert.Equal(t, []string{testIndexedNode}, rec.extract(&corev1.Pod{
			Spec: corev1.PodSpec{NodeName: testIndexedNode},
		}))
		assert.Nil(t, rec.extract(&corev1.ConfigMap{}))
		assert.Equal(t, client.MatchingFields{"spec.nodeName": testIndexedNode}, idx.Matching(testIndexedNode))
	})

	t.Run("maps an event to the objects indexed by its value", func(t *testing.T) {
		t.Parallel()

		scheme := testCoreScheme(t)
		c := fake.NewClientBuilder().
			WithScheme(scheme).
			WithIndex(&corev1.Pod{}, idx.Field, func(raw client.Object) []string {
				return idx.Extract(raw.(*corev1.Pod))
			}).
			WithObjects(
				&corev1.Pod{
					Name:      testIndexedPodOne,
					Namespace: testIndexedNSAlpha,
					Spec:      corev1.PodSpec{NodeName: testIndexedNode},
				},
				&corev1.Pod{
					Name:      "pod-2",
					Namespace: testIndexedNSBeta,
					Spec:      corev1.PodSpec{NodeName: testIndexedNode},
				},
			).
			Build()

		mapper := idx.EnqueueMapper(
			c,
			func() client.ObjectList { return new(corev1.PodList) },
			nil,
		)

		// Cluster-scoped Node object matches across namespaces.
		reqs := mapper(t.Context(), &corev1.Node{
			Name: testIndexedNode,
		})
		assert.ElementsMatch(t, []reconcile.Request{
			{Namespace: testIndexedNSAlpha, Name: testIndexedPodOne},
			{Namespace: testIndexedNSBeta, Name: "pod-2"},
		}, reqs)

		// Namespaced trigger scopes to its namespace.
		reqs = mapper(t.Context(), &corev1.ConfigMap{
			Namespace: testIndexedNSAlpha,
			Name:      testIndexedNode,
		})
		assert.Equal(t, []reconcile.Request{
			{Namespace: testIndexedNSAlpha, Name: testIndexedPodOne},
		}, reqs)

		// List error returns nil without panicking.
		errClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithInterceptorFuncs(interceptor.Funcs{
				List: func(_ context.Context, _ client.WithWatch, _ client.ObjectList, _ ...client.ListOption) error {
					return errors.New("list failed")
				},
			}).
			Build()
		errMapper := idx.EnqueueMapper(errClient, func() client.ObjectList { return new(corev1.PodList) }, nil)
		assert.Nil(t, errMapper(t.Context(), &corev1.Node{Name: testIndexedNode}))
	})
}

func TestRegisterIfAndHasGVK(t *testing.T) {
	t.Parallel()

	t.Run("skips a disabled entry", func(t *testing.T) {
		t.Parallel()

		var calls []string

		err := reconcilex.RegisterAll(
			nil,
			reconcilex.RegisterIf(false, "disabled", func(ctrl.Manager) error {
				calls = append(calls, "disabled")
				return nil
			}),
			reconcilex.RegisterIf(true, "enabled", func(ctrl.Manager) error {
				calls = append(calls, "enabled")
				return nil
			}),
		)
		require.NoError(t, err)
		assert.Equal(t, []string{"enabled"}, calls)
	})

	t.Run("reports whether the RESTMapper knows a kind", func(t *testing.T) {
		t.Parallel()

		mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{corev1.SchemeGroupVersion})
		mapper.Add(corev1.SchemeGroupVersion.WithKind("Pod"), meta.RESTScopeNamespace)

		mgr := &stubManager{mapper: mapper}

		assert.False(t, reconcilex.HasGVK(nil, corev1.SchemeGroupVersion.WithKind("Pod")))
		assert.True(t, reconcilex.HasGVK(mgr, corev1.SchemeGroupVersion.WithKind("Pod")))
		assert.False(t, reconcilex.HasGVK(mgr, schema.GroupVersionKind{
			Group:   "resource.k8s.io",
			Version: "v1",
			Kind:    "ResourceClaimTemplate",
		}))
	})
}

func TestNewWatchHandler(t *testing.T) {
	t.Parallel()

	drainQueue := func(queue workqueue.TypedRateLimitingInterface[reconcile.Request]) []reconcile.Request {
		var out []reconcile.Request

		for queue.Len() > 0 {
			item, shutdown := queue.Get()
			if shutdown {
				break
			}

			out = append(out, item)
			queue.Done(item)
		}

		return out
	}

	t.Run("handles create, update union, delete, and generic events", func(t *testing.T) {
		t.Parallel()

		mapFunc := func(_ context.Context, cms ...*corev1.ConfigMap) []reconcile.Request {
			reqs := make([]reconcile.Request, 0, len(cms))

			for _, cm := range cms {
				reqs = append(reqs, reconcile.Request{
					NamespacedName: client.ObjectKeyFromObject(cm),
				})
			}

			return reqs
		}

		watchHandler := reconcilex.NewWatchHandler(mapFunc)

		queue := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
		defer queue.ShutDown()

		watchHandler.Create(t.Context(), event.CreateEvent{
			Object: &corev1.ConfigMap{Namespace: testNamespace, Name: "created"},
		}, queue)
		assert.Equal(t, []reconcile.Request{{Namespace: testNamespace, Name: "created"}}, drainQueue(queue))

		watchHandler.Update(t.Context(), event.UpdateEvent{
			ObjectOld: &corev1.ConfigMap{Namespace: testNamespace, Name: "old-cm"},
			ObjectNew: &corev1.ConfigMap{Namespace: testNamespace, Name: "new-cm"},
		}, queue)
		assert.ElementsMatch(t, []reconcile.Request{
			{Namespace: testNamespace, Name: "old-cm"},
			{Namespace: testNamespace, Name: "new-cm"},
		}, drainQueue(queue))

		watchHandler.Delete(t.Context(), event.DeleteEvent{
			Object: &corev1.ConfigMap{Namespace: testNamespace, Name: "deleted"},
		}, queue)
		assert.Equal(t, []reconcile.Request{{Namespace: testNamespace, Name: "deleted"}}, drainQueue(queue))

		watchHandler.Generic(t.Context(), event.GenericEvent{
			Object: &corev1.ConfigMap{Namespace: testNamespace, Name: "generic"},
		}, queue)
		assert.Equal(t, []reconcile.Request{{Namespace: testNamespace, Name: "generic"}}, drainQueue(queue))

		// Wrong object type or nil object skips mapFunc without panicking.
		watchHandler.Create(t.Context(), event.CreateEvent{
			Object: &corev1.Pod{Namespace: testNamespace, Name: "not-a-cm"},
		}, queue)
		watchHandler.Delete(t.Context(), event.DeleteEvent{}, queue)
		assert.Empty(t, drainQueue(queue))

		// Update with one mismatched object still dispatches the matching one.
		watchHandler.Update(t.Context(), event.UpdateEvent{
			ObjectOld: &corev1.Pod{Name: "wrong"},
			ObjectNew: &corev1.ConfigMap{Namespace: testNamespace, Name: "only-new"},
		}, queue)
		assert.Equal(t, []reconcile.Request{{Namespace: testNamespace, Name: "only-new"}}, drainQueue(queue))
	})

	t.Run("ignores events when mapFunc is nil", func(t *testing.T) {
		t.Parallel()

		watchHandler := reconcilex.NewWatchHandler[*corev1.ConfigMap](nil)

		queue := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
		defer queue.ShutDown()

		watchHandler.Create(t.Context(), event.CreateEvent{
			Object: &corev1.ConfigMap{Namespace: testNamespace, Name: "ignored"},
		}, queue)
		assert.Equal(t, 0, queue.Len())
	})
}
