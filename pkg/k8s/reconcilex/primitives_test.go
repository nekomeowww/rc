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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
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

func TestRequireCached(t *testing.T) {
	t.Parallel()

	scheme := testCoreScheme(t)
	existing := &corev1.ConfigMap{
		Name:      "present",
		Namespace: testNamespace,
		Data: map[string]string{
			"key": "val",
		},
	}

	t.Run("returns object when present", func(t *testing.T) {
		t.Parallel()

		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(existing.DeepCopy()).Build()
		kube := reconcilex.NewKube(cl)
		scope, err := reconcilex.NewScope(existing.DeepCopy(), kube)
		require.NoError(t, err)

		rctx := &reconcilex.Context[*corev1.ConfigMap]{
			Context: t.Context(),
			Scope:   scope,
		}

		got, err := rctx.RequireCached[*corev1.ConfigMap](
			client.ObjectKeyFromObject(existing),
			"MissingConfigMap",
			"ConfigMap not found",
			5*time.Second,
		)
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, "val", got.Data["key"])
	})

	t.Run("returns RetryableRejection when NotFound and requeueAfter is positive", func(t *testing.T) {
		t.Parallel()

		cl := fake.NewClientBuilder().WithScheme(scheme).Build()
		kube := reconcilex.NewKube(cl)
		scope, err := reconcilex.NewScope(existing.DeepCopy(), kube)
		require.NoError(t, err)

		rctx := &reconcilex.Context[*corev1.ConfigMap]{
			Context: t.Context(),
			Scope:   scope,
		}

		got, err := rctx.RequireCached[*corev1.ConfigMap](
			client.ObjectKey{Namespace: testNamespace, Name: testMissingName},
			"DependencyMissing",
			"waiting for ConfigMap",
			10*time.Second,
		)
		assert.Nil(t, got)

		condErr, ok := errors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, "DependencyMissing", condErr.Reason)
		assert.Equal(t, "waiting for ConfigMap", condErr.Message)
		assert.Equal(t, 10*time.Second, condErr.RequeueAfter)
	})

	t.Run("returns PermanentRejection when NotFound and requeueAfter is non-positive", func(t *testing.T) {
		t.Parallel()

		cl := fake.NewClientBuilder().WithScheme(scheme).Build()
		kube := reconcilex.NewKube(cl)

		got, err := kube.RequireCached[*corev1.ConfigMap](
			t.Context(),
			client.ObjectKey{Namespace: testNamespace, Name: testMissingName},
			"DependencyMissing",
			"ConfigMap is required",
			0,
		)
		assert.Nil(t, got)

		condErr, ok := errors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, "DependencyMissing", condErr.Reason)
		assert.Equal(t, "ConfigMap is required", condErr.Message)
		assert.Zero(t, condErr.RequeueAfter)
	})

	t.Run("propagates non-NotFound API errors without wrapping as ConditionError", func(t *testing.T) {
		t.Parallel()

		boom := errors.New("apiserver unavailable")
		cl := fake.NewClientBuilder().
			WithScheme(scheme).
			WithInterceptorFuncs(interceptor.Funcs{
				Get: func(_ context.Context, _ client.WithWatch, _ client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
					return boom
				},
			}).
			Build()
		kube := reconcilex.NewKube(cl)

		got, err := kube.RequireCached[*corev1.ConfigMap](
			t.Context(),
			client.ObjectKey{Namespace: testNamespace, Name: "present"},
			"DependencyMissing",
			"ConfigMap is required",
			5*time.Second,
		)
		assert.Nil(t, got)
		require.ErrorIs(t, err, boom)

		_, isCond := errors.AsType[*reconcilex.ConditionError](err)
		assert.False(t, isCond)
	})
}

func TestEnqueueMatching(t *testing.T) {
	t.Parallel()

	scheme := testCoreScheme(t)

	t.Run("enqueues matching namespaced objects scoped to trigger namespace", func(t *testing.T) {
		t.Parallel()

		cl := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(
				&corev1.Pod{
					Name:      testMatchPodName,
					Namespace: testIndexedNSAlpha,
					Labels: map[string]string{
						testAppLabel: testTargetApp,
					},
				},
				&corev1.Pod{
					Name:      "pod-other-label",
					Namespace: testIndexedNSAlpha,
					Labels: map[string]string{
						testAppLabel: "other",
					},
				},
				&corev1.Pod{
					Name:      "pod-other-ns",
					Namespace: testIndexedNSBeta,
					Labels: map[string]string{
						testAppLabel: testTargetApp,
					},
				},
			).
			Build()

		mapper := reconcilex.EnqueueMatching[*corev1.PodList](cl, func(pod *corev1.Pod, trigger client.Object) bool {
			return pod.Labels[testAppLabel] == trigger.GetName()
		})

		// Namespaced trigger scopes list to trigger's namespace.
		reqs := mapper(t.Context(), &corev1.ConfigMap{
			Name:      testTargetApp,
			Namespace: testIndexedNSAlpha,
		})
		assert.Equal(t, []reconcile.Request{
			{
				Namespace: testIndexedNSAlpha,
				Name:      testMatchPodName,
			},
		}, reqs)

		// Cluster-scoped trigger matches across all namespaces.
		reqs = mapper(t.Context(), &corev1.Node{
			Name: testTargetApp,
		})
		assert.ElementsMatch(t, []reconcile.Request{
			{
				Namespace: testIndexedNSAlpha,
				Name:      testMatchPodName,
			},
			{
				Namespace: testIndexedNSBeta,
				Name:      "pod-other-ns",
			},
		}, reqs)
	})

	t.Run("handles nil arguments and list errors gracefully", func(t *testing.T) {
		t.Parallel()

		errClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithInterceptorFuncs(interceptor.Funcs{
				List: func(_ context.Context, _ client.WithWatch, _ client.ObjectList, _ ...client.ListOption) error {
					return errors.New("list failed")
				},
			}).
			Build()

		mapper := reconcilex.EnqueueMatching[*corev1.PodList](errClient, func(*corev1.Pod, client.Object) bool {
			return true
		})
		assert.Nil(t, mapper(t.Context(), &corev1.ConfigMap{Name: "x", Namespace: testNamespace}))
		assert.Nil(t, mapper(t.Context(), nil))

		nilReaderMapper := reconcilex.EnqueueMatching[*corev1.PodList](nil, func(*corev1.Pod, client.Object) bool {
			return true
		})
		assert.Nil(t, nilReaderMapper(t.Context(), &corev1.ConfigMap{Name: "x", Namespace: testNamespace}))

		nilMatchMapper := reconcilex.EnqueueMatching[*corev1.PodList, *corev1.Pod](errClient, nil)
		assert.Nil(t, nilMatchMapper(t.Context(), &corev1.ConfigMap{Name: "x", Namespace: testNamespace}))
	})
}

func TestKubeGenericMethods(t *testing.T) {
	t.Parallel()

	t.Run("GetOne and GetCachedOne distinguish live vs cached readers", func(t *testing.T) {
		t.Parallel()

		scheme := testCoreScheme(t)
		key := client.ObjectKey{
			Namespace: testNamespace,
			Name:      testPodAName,
		}

		cachedClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(&corev1.Pod{
				Name:      testPodAName,
				Namespace: testNamespace,
				Labels: map[string]string{
					testSourceLabel: testCachedSource,
				},
			}).
			Build()

		liveClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(&corev1.Pod{
				Name:      testPodAName,
				Namespace: testNamespace,
				Labels: map[string]string{
					testSourceLabel: testLiveSource,
				},
			}).
			Build()

		kube := reconcilex.NewKube(cachedClient, reconcilex.WithLiveReader(liveClient))

		livePod, err := kube.GetOne[*corev1.Pod](t.Context(), key)
		require.NoError(t, err)
		assert.Equal(t, testLiveSource, livePod.Labels[testSourceLabel])

		cachedPod, err := kube.GetCachedOne[*corev1.Pod](t.Context(), key)
		require.NoError(t, err)
		assert.Equal(t, testCachedSource, cachedPod.Labels[testSourceLabel])

		missing, err := kube.GetOne[*corev1.Pod](t.Context(), client.ObjectKey{
			Namespace: testNamespace,
			Name:      "missing",
		})
		require.Error(t, err)
		assert.True(t, apierrors.IsNotFound(err))
		assert.Nil(t, missing)
	})

	t.Run("ListMany and ListCachedMany distinguish live vs cached readers", func(t *testing.T) {
		t.Parallel()

		scheme := testCoreScheme(t)

		cachedClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(&corev1.ConfigMap{
				Name:      "cm-cached",
				Namespace: testNamespace,
			}).
			Build()

		liveClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(
				&corev1.ConfigMap{
					Name:      "cm-live-1",
					Namespace: testNamespace,
				},
				&corev1.ConfigMap{
					Name:      "cm-live-2",
					Namespace: testNamespace,
				},
			).
			Build()

		kube := reconcilex.NewKube(cachedClient, reconcilex.WithLiveReader(liveClient))

		liveList, err := kube.ListMany[*corev1.ConfigMapList](t.Context(), client.InNamespace(testNamespace))
		require.NoError(t, err)
		assert.Len(t, liveList.Items, 2)

		cachedList, err := kube.ListCachedMany[*corev1.ConfigMapList](t.Context(), client.InNamespace(testNamespace))
		require.NoError(t, err)
		assert.Len(t, cachedList.Items, 1)
	})

	t.Run("EnsureOne, EnsureOwnedBy, DeleteOne, and AwaitDeletedOne", func(t *testing.T) {
		t.Parallel()

		scheme := testCoreScheme(t)
		owner := &corev1.Pod{
			Name:      testOwnerName,
			Namespace: testNamespace,
			UID:       types.UID("owner-uid"),
		}

		c := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(owner).
			Build()
		kube := reconcilex.NewKube(c)

		cm := &corev1.ConfigMap{
			Name:      "child-cm",
			Namespace: testNamespace,
		}

		changed, err := kube.EnsureOwnedBy(t.Context(), owner, cm, func(target *corev1.ConfigMap) error {
			target.Data = map[string]string{
				"k": "v1",
			}

			return nil
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.True(t, metav1.IsControlledBy(cm, owner))

		plain := &corev1.ConfigMap{
			Name:      "plain-cm",
			Namespace: testNamespace,
		}

		changed, err = kube.EnsureOne(t.Context(), plain, func(target *corev1.ConfigMap) error {
			target.Data = map[string]string{
				"a": "b",
			}

			return nil
		})
		require.NoError(t, err)
		assert.True(t, changed)

		deleted, err := kube.DeleteOne(t.Context(), plain)
		require.NoError(t, err)
		assert.True(t, deleted)

		deleted, err = kube.DeleteOne(t.Context(), plain)
		require.NoError(t, err)
		assert.False(t, deleted)

		// AwaitDeletedOne issues delete and returns RequeueAfter while object existed.
		waitErr := kube.AwaitDeletedOne[*corev1.ConfigMap](t.Context(), client.ObjectKeyFromObject(cm), 3*time.Second)
		require.Error(t, waitErr)
		assert.True(t, reconcilex.IsControlError(waitErr))

		// Second call sees NotFound and returns nil.
		require.NoError(t, kube.AwaitDeletedOne[*corev1.ConfigMap](t.Context(), client.ObjectKeyFromObject(cm), 3*time.Second))
	})

	t.Run("AdoptInto replaces owner reference and preserves CAS conflict", func(t *testing.T) {
		t.Parallel()

		scheme := testCoreScheme(t)
		oldOwner := &corev1.ConfigMap{
			Name:      "old-owner",
			Namespace: testNamespace,
			UID:       types.UID("old-uid"),
		}
		newOwner := &corev1.ConfigMap{
			Name:      "new-owner",
			Namespace: testNamespace,
			UID:       types.UID("new-uid"),
		}
		warmPod := &corev1.Pod{
			Name:      "warm-pod",
			Namespace: testNamespace,
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "v1",
					Kind:       "ConfigMap",
					Name:       oldOwner.Name,
					UID:        oldOwner.UID,
					Controller: new(true),
				},
			},
		}

		c := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(oldOwner, newOwner, warmPod).
			Build()
		kube := reconcilex.NewKube(c)

		livePod, err := kube.GetOne[*corev1.Pod](t.Context(), client.ObjectKeyFromObject(warmPod))
		require.NoError(t, err)

		staleCopy := livePod.DeepCopy()

		err = kube.AdoptInto(t.Context(), newOwner, livePod, func(p *corev1.Pod) error {
			if p.Labels == nil {
				p.Labels = map[string]string{}
			}

			p.Labels["claimed-by"] = newOwner.Name

			return nil
		})
		require.NoError(t, err)

		updated, err := kube.GetOne[*corev1.Pod](t.Context(), client.ObjectKeyFromObject(warmPod))
		require.NoError(t, err)
		assert.True(t, metav1.IsControlledBy(updated, newOwner))
		assert.Len(t, updated.OwnerReferences, 1)
		assert.Equal(t, newOwner.Name, updated.Labels["claimed-by"])

		// Concurrent adopter with stale ResourceVersion gets Conflict.
		conflictErr := kube.AdoptInto(t.Context(), oldOwner, staleCopy, nil)
		require.Error(t, conflictErr)
		assert.True(t, apierrors.IsConflict(conflictErr))

		// Rejects nil owner and nil scheme.
		require.Error(t, kube.AdoptInto(t.Context(), nil, updated, nil))

		nilSchemeKube := reconcilex.NewKube(nil)
		require.Error(t, nilSchemeKube.AdoptInto(t.Context(), newOwner, updated, nil))
	})
}

func TestConditionError(t *testing.T) {
	t.Parallel()

	t.Run("permanent rejection", func(t *testing.T) {
		t.Parallel()

		err := reconcilex.PermanentRejection("InvalidSpec", "missing image")
		assert.Equal(t, "InvalidSpec: missing image", err.Error())
		assert.True(t, reconcilex.IsControlError(err))

		res, outErr := reconcilex.ResultFromError(err)
		require.NoError(t, outErr)
		assert.Zero(t, res.RequeueAfter)
	})

	t.Run("retryable rejection", func(t *testing.T) {
		t.Parallel()

		err := reconcilex.RetryableRejection("QuotaExceeded", "wait for capacity", 15*time.Second)
		assert.True(t, reconcilex.IsControlError(err))

		res, outErr := reconcilex.ResultFromError(err)
		require.NoError(t, outErr)
		assert.Equal(t, 15*time.Second, res.RequeueAfter)

		clamped := reconcilex.RetryableRejection("Retry", "soon", 0)
		assert.Positive(t, clamped.RequeueAfter)
	})

	// ROOT CAUSE:
	//
	// classifyControl treated every *ConditionError as a control signal, so a
	// condition error that wrapped a failed API call returned no error to the
	// work queue and skipped its backoff.
	//
	// A ConditionError is now a control signal only when its cause is nil or
	// itself a control signal; a real cause reaches the queue.
	t.Run("keeps backoff when the cause is a real failure", func(t *testing.T) {
		t.Parallel()

		apiErr := apierrors.NewServiceUnavailable("etcd is down")
		err := &reconcilex.ConditionError{
			Reason:       "PodCreateFailed",
			Message:      "could not create Pod",
			RequeueAfter: time.Second,
			Err:          apiErr,
		}
		assert.False(t, reconcilex.IsControlError(err))

		_, outErr := reconcilex.ResultFromError(err)
		require.ErrorIs(t, outErr, apiErr)

		waiting := &reconcilex.ConditionError{Reason: "Waiting", Err: reconcilex.Stop()}
		assert.True(t, reconcilex.IsControlError(waiting))
	})

	t.Run("unwraps underlying cause and formats variants", func(t *testing.T) {
		t.Parallel()

		cause := errors.New("boom")
		err := &reconcilex.ConditionError{
			Reason: "Failed",
			Err:    cause,
		}
		require.ErrorIs(t, err, cause)
		assert.Equal(t, "Failed: boom", err.Error())

		assert.Equal(t, "msg only", (&reconcilex.ConditionError{Message: "msg only"}).Error())
		assert.Equal(t, "ReasonOnly", (&reconcilex.ConditionError{Reason: "ReasonOnly"}).Error())
		assert.Equal(t, "boom", (&reconcilex.ConditionError{Err: cause}).Error())

		var nilErr *reconcilex.ConditionError
		assert.Empty(t, nilErr.Error())
		assert.NoError(t, nilErr.Unwrap())
	})
}

func TestScopeClockRequeueAndGenericMethods(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	fakeClk := clocktesting.NewFakePassiveClock(now)

	scheme := testCoreScheme(t)
	owner := &corev1.ConfigMap{
		Name:      testOwnerName,
		Namespace: testNamespace,
		UID:       types.UID("owner-uid"),
	}
	warmPod := &corev1.Pod{
		Name:      "warm",
		Namespace: testNamespace,
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(owner, warmPod).
		Build()
	kube := reconcilex.NewKube(c)

	scope, err := reconcilex.NewScope(owner, kube, reconcilex.WithScopeClock[*corev1.ConfigMap](fakeClk))
	require.NoError(t, err)
	assert.Equal(t, now, scope.Now())
	assert.Equal(t, fakeClk, scope.Clock())

	// Non-positive and zero deadlines are ignored.
	scope.RequeueAfter(0)
	scope.RequeueAfter(-time.Second)
	scope.RequeueUntil(time.Time{})
	assert.Zero(t, scope.PendingRequeueAfter())

	// Earliest positive duration wins.
	scope.RequeueAfter(30 * time.Second)
	scope.RequeueAfter(45 * time.Second)
	assert.Equal(t, 30*time.Second, scope.PendingRequeueAfter())

	scope.RequeueUntil(now.Add(10 * time.Second))
	assert.Equal(t, 10*time.Second, scope.PendingRequeueAfter())

	// Past deadline clamps to nextLoopDelay.
	scope.RequeueUntil(now.Add(-5 * time.Second))
	assert.Equal(t, time.Millisecond, scope.PendingRequeueAfter())

	// EnsureOwnedOne & Adopt.
	child := &corev1.Secret{
		Name:      "child-secret",
		Namespace: testNamespace,
	}

	changed, err := scope.EnsureOwnedOne(t.Context(), child, func(s *corev1.Secret) error {
		s.StringData = map[string]string{
			"token": "abc",
		}

		return nil
	})
	require.NoError(t, err)
	assert.True(t, changed)
	assert.True(t, metav1.IsControlledBy(child, owner))

	liveWarm, err := kube.GetOne[*corev1.Pod](t.Context(), client.ObjectKeyFromObject(warmPod))
	require.NoError(t, err)
	require.NoError(t, scope.Adopt(t.Context(), liveWarm, nil))
	assert.True(t, metav1.IsControlledBy(liveWarm, owner))
}

func TestRunnerConditionErrorAndSoftRequeue(t *testing.T) {
	t.Parallel()

	t.Run("invokes WithOnConditionError before flushing status and returns RequeueAfter", func(t *testing.T) {
		t.Parallel()

		scheme := testCoreScheme(t)
		pod := &corev1.Pod{
			Name:      "demo",
			Namespace: testNamespace,
		}

		c := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(&corev1.Pod{}).
			WithObjects(pod).
			Build()

		runner := reconcilex.NewRunner(
			"demo",
			reconcilex.NewKube(c),
			func() *corev1.Pod { return new(corev1.Pod) },
			reconcilex.WithOnConditionError(func(s *reconcilex.Scope[*corev1.Pod], ce *reconcilex.ConditionError) {
				s.Object().Status.Reason = ce.Reason
				s.Object().Status.Message = ce.Message
			}),
			reconcilex.WithSteps(
				reconcilex.StepFunc("validate", func(_ context.Context, _ *reconcilex.Scope[*corev1.Pod]) error {
					return reconcilex.RetryableRejection("InvalidRuntime", "missing class", 12*time.Second)
				}),
			),
		)

		res, err := runner.Reconcile(t.Context(), ctrl.Request{
			NamespacedName: client.ObjectKeyFromObject(pod),
		})
		require.NoError(t, err)
		assert.Equal(t, 12*time.Second, res.RequeueAfter)

		persisted := new(corev1.Pod)
		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(pod), persisted))
		assert.Equal(t, "InvalidRuntime", persisted.Status.Reason)
		assert.Equal(t, "missing class", persisted.Status.Message)
	})

	t.Run("folds Scope.RequeueAfter and RequeueUntil with WithClock", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
		fakeClk := clocktesting.NewFakePassiveClock(now)

		scheme := testCoreScheme(t)
		pod := &corev1.Pod{
			Name:      "demo",
			Namespace: testNamespace,
		}

		c := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(pod).
			Build()

		runner := reconcilex.NewRunner(
			"demo",
			reconcilex.NewKube(c),
			func() *corev1.Pod { return new(corev1.Pod) },
			reconcilex.WithClock[*corev1.Pod](fakeClk),
			reconcilex.WithSteps(
				reconcilex.StepFunc("step-1", func(_ context.Context, s *reconcilex.Scope[*corev1.Pod]) error {
					s.RequeueAfter(20 * time.Second)
					return nil
				}),
				reconcilex.StepFunc("step-2", func(_ context.Context, s *reconcilex.Scope[*corev1.Pod]) error {
					s.RequeueUntil(s.Now().Add(7 * time.Second))
					return nil
				}),
			),
		)

		res, err := runner.Reconcile(t.Context(), ctrl.Request{
			NamespacedName: client.ObjectKeyFromObject(pod),
		})
		require.NoError(t, err)
		assert.Equal(t, 7*time.Second, res.RequeueAfter)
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

	t.Run("Register and Matching", func(t *testing.T) {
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

	t.Run("EnqueueMapper lists indexed objects", func(t *testing.T) {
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

	t.Run("RegisterIf skips disabled entries", func(t *testing.T) {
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

	t.Run("HasGVK checks RESTMapper", func(t *testing.T) {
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

	t.Run("nil mapFunc is a safe no-op", func(t *testing.T) {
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
