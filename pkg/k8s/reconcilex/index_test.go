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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/util/workqueue"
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
