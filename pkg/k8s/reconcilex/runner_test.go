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
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	testChildConfigMapName = "child-cm"
	testRunnerFinalizer    = "example.io/fin"
	testOtherFinalizer     = "example.io/other"
	testSourceLabel        = "source"
	testLiveOptsName       = "live-opts"
)

func TestControlErrors(t *testing.T) {
	t.Parallel()

	t.Run("nil error produces zero result", func(t *testing.T) {
		t.Parallel()

		res, err := reconcilex.ResultFromError(nil)
		require.NoError(t, err)
		assert.True(t, res.IsZero())
		assert.False(t, reconcilex.IsControlError(nil))
	})

	t.Run("RequeueAfter translates to RequeueAfter result without error", func(t *testing.T) {
		t.Parallel()

		ctrlErr := reconcilex.RequeueAfter(5 * time.Second)
		assert.True(t, reconcilex.IsControlError(ctrlErr))
		assert.Equal(t, "requeue after 5s", ctrlErr.Error())

		res, err := reconcilex.ResultFromError(ctrlErr)
		require.NoError(t, err)
		assert.Equal(t, 5*time.Second, res.RequeueAfter)

		require.ErrorIs(t, reconcilex.RequeueAfter(0), reconcilex.ErrNextLoop)
		require.ErrorIs(t, reconcilex.RequeueAfter(-time.Second), reconcilex.ErrNextLoop)
	})

	t.Run("NextLoop translates to short RequeueAfter without error", func(t *testing.T) {
		t.Parallel()

		ctrlErr := reconcilex.NextLoop()
		assert.True(t, reconcilex.IsControlError(ctrlErr))
		require.ErrorIs(t, ctrlErr, reconcilex.ErrNextLoop)

		res, err := reconcilex.ResultFromError(ctrlErr)
		require.NoError(t, err)
		assert.Equal(t, time.Millisecond, res.RequeueAfter)
	})

	t.Run("Stop skips remaining steps with zero result and no error", func(t *testing.T) {
		t.Parallel()

		ctrlErr := reconcilex.Stop()
		assert.True(t, reconcilex.IsControlError(ctrlErr))
		require.ErrorIs(t, ctrlErr, reconcilex.ErrStop)

		res, err := reconcilex.ResultFromError(ctrlErr)
		require.NoError(t, err)
		assert.True(t, res.IsZero())
	})

	t.Run("Terminal wraps in controller-runtime TerminalError", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, reconcilex.Terminal(nil))

		baseErr := errors.New("invalid spec")
		termErr := reconcilex.Terminal(baseErr)
		assert.False(t, reconcilex.IsControlError(termErr))
		require.ErrorIs(t, termErr, reconcile.TerminalError(nil))
		require.ErrorIs(t, termErr, baseErr)

		res, err := reconcilex.ResultFromError(termErr)
		assert.True(t, res.IsZero())
		require.ErrorIs(t, err, reconcile.TerminalError(nil))
	})
}

func TestKube(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))

	t.Run("separates cached and live reads", func(t *testing.T) {
		t.Parallel()

		cachedPod := &corev1.Pod{
			Name:      testDemoName,
			Namespace: testNamespace,
			Labels: map[string]string{
				testSourceLabel: testCachedSource,
			},
		}
		livePod := &corev1.Pod{
			Name:      testDemoName,
			Namespace: testNamespace,
			Labels: map[string]string{
				testSourceLabel: testLiveSource,
			},
		}

		cachedClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cachedPod).Build()
		liveClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(livePod).Build()

		kube := reconcilex.NewKube(
			cachedClient,
			reconcilex.WithLiveReader(liveClient),
			reconcilex.WithScheme(scheme),
		)
		assert.Equal(t, liveClient, kube.LiveReader())
		assert.Equal(t, scheme, kube.Scheme())

		key := types.NamespacedName{
			Name:      testDemoName,
			Namespace: testNamespace,
		}

		var gotCached corev1.Pod
		require.NoError(t, kube.GetCached(t.Context(), key, &gotCached))
		assert.Equal(t, "cached", gotCached.Labels[testSourceLabel])

		var gotLive corev1.Pod
		require.NoError(t, kube.GetLive(t.Context(), key, &gotLive))
		assert.Equal(t, "live", gotLive.Labels[testSourceLabel])

		var missing corev1.Pod

		err := kube.GetLive(t.Context(), types.NamespacedName{
			Name:      testMissingName,
			Namespace: testNamespace,
		}, &missing)
		require.Error(t, err)
		assert.True(t, apierrors.IsNotFound(err))
	})

	t.Run("EnsureOwned creates, skips no-op, patches changes, and DeleteIfExists cleans up", func(t *testing.T) {
		t.Parallel()

		owner := &corev1.Pod{
			Name:      testOwnerName,
			Namespace: testNamespace,
			UID:       types.UID("owner-uid"),
		}

		var patchCount atomic.Int32

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(owner).
			WithInterceptorFuncs(interceptor.Funcs{
				Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
					patchCount.Add(1)
					return c.Patch(ctx, obj, patch, opts...)
				},
			}).
			Build()

		kube := reconcilex.NewKube(kubeClient)

		cm := &corev1.ConfigMap{
			Name:      testChildConfigMapName,
			Namespace: testNamespace,
		}

		changed, err := kube.EnsureOwned(t.Context(), owner, cm, func() error {
			cm.Data = map[string]string{
				"k": "v1",
			}

			return nil
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Len(t, cm.OwnerReferences, 1)
		assert.Equal(t, owner.UID, cm.OwnerReferences[0].UID)

		// Second call with identical data should be a no-op (zero patches).
		cmAgain := &corev1.ConfigMap{
			Name:      testChildConfigMapName,
			Namespace: testNamespace,
		}
		changed, err = kube.EnsureOwned(t.Context(), owner, cmAgain, func() error {
			cmAgain.Data = map[string]string{
				"k": "v1",
			}

			return nil
		})
		require.NoError(t, err)
		assert.False(t, changed)
		assert.Equal(t, int32(0), patchCount.Load())

		// Third call mutating data should issue one patch.
		cmUpdate := &corev1.ConfigMap{
			Name:      testChildConfigMapName,
			Namespace: testNamespace,
		}
		changed, err = kube.EnsureOwned(t.Context(), owner, cmUpdate, func() error {
			cmUpdate.Data = map[string]string{
				"k": "v2",
			}

			return nil
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, int32(1), patchCount.Load())

		deleted, err := kube.DeleteIfExists(t.Context(), cmUpdate)
		require.NoError(t, err)
		assert.True(t, deleted)

		deleted, err = kube.DeleteIfExists(t.Context(), cmUpdate)
		require.NoError(t, err)
		assert.False(t, deleted)
	})

	t.Run("Ensure creates, skips no-op, and patches unowned objects", func(t *testing.T) {
		t.Parallel()

		var patchCount atomic.Int32

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithInterceptorFuncs(interceptor.Funcs{
				Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
					patchCount.Add(1)
					return c.Patch(ctx, obj, patch, opts...)
				},
			}).
			Build()

		const unownedConfigMapName = "unowned-cm"

		kube := reconcilex.NewKube(kubeClient)

		cm := &corev1.ConfigMap{
			Name:      unownedConfigMapName,
			Namespace: testNamespace,
		}

		changed, err := kube.Ensure(t.Context(), cm, func() error {
			cm.Data = map[string]string{
				"k": "v1",
			}

			return nil
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Empty(t, cm.OwnerReferences)

		cmAgain := &corev1.ConfigMap{
			Name:      unownedConfigMapName,
			Namespace: testNamespace,
		}
		changed, err = kube.Ensure(t.Context(), cmAgain, func() error {
			cmAgain.Data = map[string]string{
				"k": "v1",
			}

			return nil
		})
		require.NoError(t, err)
		assert.False(t, changed)
		assert.Equal(t, int32(0), patchCount.Load())

		cmUpdate := &corev1.ConfigMap{
			Name:      unownedConfigMapName,
			Namespace: testNamespace,
		}
		changed, err = kube.Ensure(t.Context(), cmUpdate, func() error {
			cmUpdate.Data = map[string]string{
				"k": "v2",
			}

			return nil
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, int32(1), patchCount.Load())
	})

	t.Run("EnsureOwned rejects nil owner or nil scheme", func(t *testing.T) {
		t.Parallel()

		kubeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
		kube := reconcilex.NewKube(kubeClient)

		cm := &corev1.ConfigMap{
			Name:      testChildConfigMapName,
			Namespace: testNamespace,
		}

		changed, err := kube.EnsureOwned(t.Context(), nil, cm, nil)
		require.Error(t, err)
		assert.False(t, changed)
		assert.Contains(t, err.Error(), "owner must not be nil")

		owner := &corev1.Pod{
			Name:      testOwnerName,
			Namespace: testNamespace,
			UID:       types.UID("owner-uid"),
		}
		nilSchemeKube := reconcilex.NewKube(nil)

		changed, err = nilSchemeKube.EnsureOwned(t.Context(), owner, cm, nil)
		require.Error(t, err)
		assert.False(t, changed)
		assert.Contains(t, err.Error(), "scheme must not be nil")
	})

	t.Run("Ensure, EnsureOwned, and DeleteIfExists return wrapped errors", func(t *testing.T) {
		t.Parallel()

		createErr := errors.New("create denied")
		deleteErr := errors.New("delete denied")
		mutateErr := errors.New("mutate failed")

		baseClient := fake.NewClientBuilder().WithScheme(scheme).Build()
		baseKube := reconcilex.NewKube(baseClient)

		// Ensure with nil mutate succeeds.
		cmNilMutate := &corev1.ConfigMap{
			Name:      "nil-mutate-cm",
			Namespace: testNamespace,
		}
		changed, err := baseKube.Ensure(t.Context(), cmNilMutate, nil)
		require.NoError(t, err)
		assert.True(t, changed)

		// Ensure mutate error.
		cmEnsureErr := &corev1.ConfigMap{
			Name:      "ensure-mutate-err",
			Namespace: testNamespace,
		}
		changed, err = baseKube.Ensure(t.Context(), cmEnsureErr, func() error {
			return mutateErr
		})
		require.ErrorIs(t, err, mutateErr)
		assert.False(t, changed)

		owner := &corev1.Pod{
			Name:      "owner-err",
			Namespace: testNamespace,
			UID:       types.UID("owner-err-uid"),
		}

		// EnsureOwned mutate error.
		cmOwnedMutateErr := &corev1.ConfigMap{
			Name:      "owned-mutate-err",
			Namespace: testNamespace,
		}
		changed, err = baseKube.EnsureOwned(t.Context(), owner, cmOwnedMutateErr, func() error {
			return mutateErr
		})
		require.ErrorIs(t, err, mutateErr)
		assert.False(t, changed)

		// EnsureOwned SetControllerReference error using an empty scheme.
		emptySchemeKube := reconcilex.NewKube(baseClient, reconcilex.WithScheme(runtime.NewScheme()))
		cmRefErr := &corev1.ConfigMap{
			Name:      "owned-ref-err",
			Namespace: testNamespace,
		}
		changed, err = emptySchemeKube.EnsureOwned(t.Context(), owner, cmRefErr, nil)
		require.Error(t, err)
		assert.False(t, changed)
		assert.Contains(t, err.Error(), "set controller reference")

		// Client Create and Delete errors.
		errClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(owner).
			WithInterceptorFuncs(interceptor.Funcs{
				Create: func(_ context.Context, _ client.WithWatch, _ client.Object, _ ...client.CreateOption) error {
					return createErr
				},
				Delete: func(_ context.Context, _ client.WithWatch, _ client.Object, _ ...client.DeleteOption) error {
					return deleteErr
				},
			}).
			Build()
		errKube := reconcilex.NewKube(errClient)

		changed, err = errKube.Ensure(t.Context(), &corev1.ConfigMap{
			Name:      "ensure-create-err",
			Namespace: testNamespace,
		}, nil)
		require.ErrorIs(t, err, createErr)
		assert.False(t, changed)

		changed, err = errKube.EnsureOwned(t.Context(), owner, &corev1.ConfigMap{
			Name:      "owned-create-err",
			Namespace: testNamespace,
		}, nil)
		require.ErrorIs(t, err, createErr)
		assert.False(t, changed)

		deleted, err := errKube.DeleteIfExists(t.Context(), owner)
		require.ErrorIs(t, err, deleteErr)
		assert.False(t, deleted)
	})
}

func TestScopeCheckpointAndFlush(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))

	t.Run("patches metadata and status together without losing status and skips no-op flush", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Name:       "scope-demo",
			Namespace:  testNamespace,
			Generation: 3,
		}

		var (
			statusPatchCount atomic.Int32
			objectPatchCount atomic.Int32
		)

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(pod).
			WithObjects(pod).
			WithInterceptorFuncs(interceptor.Funcs{
				Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
					objectPatchCount.Add(1)
					return c.Patch(ctx, obj, patch, opts...)
				},
				SubResourcePatch: func(ctx context.Context, c client.Client, subResourceName string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
					statusPatchCount.Add(1)
					return c.SubResource(subResourceName).Patch(ctx, obj, patch, opts...)
				},
			}).
			Build()

		var committedBefore, committedAfter string

		recorder := events.NewFakeRecorder(10)
		scope, err := reconcilex.NewScope(
			pod,
			reconcilex.NewKube(kubeClient),
			reconcilex.WithScopeEventRecorder[*corev1.Pod](recorder),
			reconcilex.WithScopeOptimisticLock[*corev1.Pod](),
			reconcilex.WithScopeOnStatusCommitted(func(before, after *corev1.Pod) {
				committedBefore = before.Status.Message
				committedAfter = after.Status.Message
			}),
		)
		require.NoError(t, err)
		assert.Equal(t, int64(3), scope.Generation())

		// Mutate both metadata and status before Checkpoint.
		scope.Object().Annotations = map[string]string{
			"example.io/checked": "true",
		}
		scope.Object().Status.Message = "starting"
		scope.RecordEvent(corev1.EventTypeNormal, "Starting", "Start", "Pod is starting")

		require.NoError(t, scope.Checkpoint(t.Context()))
		assert.Equal(t, int32(1), objectPatchCount.Load())
		assert.Equal(t, int32(1), statusPatchCount.Load())
		assert.Empty(t, committedBefore)
		assert.Equal(t, "starting", committedAfter)

		select {
		case ev := <-recorder.Events:
			assert.Contains(t, ev, "Starting")
			assert.Contains(t, ev, "Pod is starting")
		default:
			t.Fatal("expected event after Checkpoint")
		}

		// No further mutations -> Flush should perform zero patches.
		require.NoError(t, scope.Flush(t.Context()))
		assert.Equal(t, int32(1), objectPatchCount.Load())
		assert.Equal(t, int32(1), statusPatchCount.Load())

		// Mutate status again -> Flush patches only the delta.
		scope.Object().Status.Message = "running"
		require.NoError(t, scope.Flush(t.Context()))
		assert.Equal(t, int32(1), objectPatchCount.Load())
		assert.Equal(t, int32(2), statusPatchCount.Load())
		assert.Equal(t, "starting", committedBefore)
		assert.Equal(t, "running", committedAfter)

		var got corev1.Pod
		require.NoError(t, kubeClient.Get(t.Context(), scope.Key(), &got))
		assert.Equal(t, "true", got.Annotations["example.io/checked"])
		assert.Equal(t, "running", got.Status.Message)
	})

	t.Run("supports Kube, EnsureOwned, RecordRelatedEvent, and RefreshLive", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Name:      "scope-helpers",
			Namespace: testNamespace,
			UID:       types.UID("scope-helpers-uid"),
			Labels: map[string]string{
				"ver": "1",
			},
		}
		livePod := &corev1.Pod{
			Name:      "scope-helpers",
			Namespace: testNamespace,
			UID:       types.UID("scope-helpers-uid"),
			Labels: map[string]string{
				"ver": "2",
			},
		}

		cachedClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(pod).
			WithObjects(pod).
			Build()
		liveClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(livePod).
			WithObjects(livePod).
			Build()

		kube := reconcilex.NewKube(cachedClient, reconcilex.WithLiveReader(liveClient))
		recorder := events.NewFakeRecorder(10)

		scope, err := reconcilex.NewScope(
			pod,
			kube,
			reconcilex.WithScopeEventRecorder[*corev1.Pod](recorder),
		)
		require.NoError(t, err)
		assert.Equal(t, kube, scope.Kube())

		child := &corev1.ConfigMap{
			Name:      "scope-child",
			Namespace: testNamespace,
		}
		changed, err := scope.EnsureOwned(t.Context(), child, func() error {
			child.Data = map[string]string{
				"k": "v",
			}

			return nil
		})
		require.NoError(t, err)
		assert.True(t, changed)
		require.Len(t, child.OwnerReferences, 1)
		assert.Equal(t, pod.UID, child.OwnerReferences[0].UID)

		// Object-only mutation + related event flushed without optimistic lock.
		scope.Object().Annotations = map[string]string{
			"example.io/only-meta": "yes",
		}
		scope.RecordRelatedEvent(child, corev1.EventTypeNormal, "Synced", "Sync", "Synced child %s", child.Name)
		require.NoError(t, scope.Flush(t.Context()))

		select {
		case ev := <-recorder.Events:
			assert.Contains(t, ev, "Synced")
			assert.Contains(t, ev, "Synced child scope-child")
		default:
			t.Fatal("expected related event after Flush")
		}

		// Status-only mutation without optimistic lock.
		scope.Object().Status.Message = "done"
		require.NoError(t, scope.Flush(t.Context()))

		// RefreshLive updates scope object from live reader.
		require.NoError(t, scope.RefreshLive(t.Context(), func() *corev1.Pod { return new(corev1.Pod) }))
		assert.Equal(t, "2", scope.Object().Labels["ver"])

		// RefreshLive error path when live reader fails.
		liveErr := errors.New("live get failed")
		errLiveClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithInterceptorFuncs(interceptor.Funcs{
				Get: func(_ context.Context, _ client.WithWatch, _ client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
					return liveErr
				},
			}).
			Build()
		errScope, err := reconcilex.NewScope(pod, reconcilex.NewKube(cachedClient, reconcilex.WithLiveReader(errLiveClient)))
		require.NoError(t, err)
		require.ErrorIs(t, errScope.RefreshLive(t.Context(), func() *corev1.Pod { return new(corev1.Pod) }), liveErr)
	})

	// ROOT CAUSE:
	//
	// Scope.RecordEvent and Scope.RecordRelatedEvent buffer events until Flush
	// succeeds, so a 409 Conflict on optimistic-locked status patches drops
	// queued events. Holding back decision events is intended, but side-effect
	// fact events (for example a child Pod already deleted) were lost.
	//
	// EmitEvent and EmitRelatedEvent emit fact events immediately so they
	// survive a 409 Conflict on Flush, while RecordEvent/RecordRelatedEvent
	// remain gated on status commit.
	t.Run("emits fact events immediately even when Flush hits a 409 conflict", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Name:            "conflict-pod",
			Namespace:       testNamespace,
			UID:             types.UID("conflict-pod-uid"),
			ResourceVersion: "1",
		}
		child := &corev1.ConfigMap{
			Name:      "deleted-child",
			Namespace: testNamespace,
		}
		conflictErr := apierrors.NewConflict(
			schema.GroupResource{Resource: testPodsResource},
			pod.Name,
			errors.New("optimistic lock failed"),
		)
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(pod).
			WithObjects(pod).
			WithInterceptorFuncs(interceptor.Funcs{
				SubResourcePatch: func(_ context.Context, _ client.Client, _ string, _ client.Object, _ client.Patch, _ ...client.SubResourcePatchOption) error {
					return conflictErr
				},
			}).
			Build()

		recorder := events.NewFakeRecorder(10)
		scope, err := reconcilex.NewScope(
			pod,
			reconcilex.NewKube(kubeClient),
			reconcilex.WithScopeEventRecorder[*corev1.Pod](recorder),
			reconcilex.WithScopeOptimisticLock[*corev1.Pod](),
		)
		require.NoError(t, err)

		scope.EmitEvent(corev1.EventTypeNormal, "PodReplaced", "Replace", "Replaced runtime Pod")
		scope.EmitRelatedEvent(child, corev1.EventTypeNormal, "ChildDeleted", "Delete", "Deleted child %s", child.Name)
		scope.RecordEvent(corev1.EventTypeNormal, "DecisionPending", "Update", "Decision should stay gated")
		scope.Object().Status.Message = "replacing"

		err = scope.Flush(t.Context())
		require.ErrorIs(t, err, conflictErr)

		var got []string
		for len(recorder.Events) > 0 {
			got = append(got, <-recorder.Events)
		}

		require.Len(t, got, 2)
		assert.Contains(t, got[0], "PodReplaced")
		assert.Contains(t, got[1], "ChildDeleted")
		assert.Contains(t, got[1], "Deleted child deleted-child")
	})

	t.Run("handles object and status patch errors and NotFound differences between Flush and Checkpoint", func(t *testing.T) {
		t.Parallel()

		newPod := func(name string) *corev1.Pod {
			return &corev1.Pod{
				Name:      name,
				Namespace: testNamespace,
			}
		}

		// Object patch non-NotFound error.
		objPatchErr := errors.New("object patch failed")
		objErrPod := newPod("obj-err")
		objErrClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(objErrPod).
			WithObjects(objErrPod).
			WithInterceptorFuncs(interceptor.Funcs{
				Patch: func(_ context.Context, _ client.WithWatch, _ client.Object, _ client.Patch, _ ...client.PatchOption) error {
					return objPatchErr
				},
			}).
			Build()

		scope, err := reconcilex.NewScope(objErrPod, reconcilex.NewKube(objErrClient))
		require.NoError(t, err)

		scope.Object().Annotations = map[string]string{"a": "b"}
		require.ErrorIs(t, scope.Flush(t.Context()), objPatchErr)

		// Status patch non-NotFound error.
		statusPatchErr := errors.New("status patch failed")
		statusErrPod := newPod("status-err")
		statusErrClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(statusErrPod).
			WithObjects(statusErrPod).
			WithInterceptorFuncs(interceptor.Funcs{
				SubResourcePatch: func(_ context.Context, _ client.Client, _ string, _ client.Object, _ client.Patch, _ ...client.SubResourcePatchOption) error {
					return statusPatchErr
				},
			}).
			Build()

		scope, err = reconcilex.NewScope(statusErrPod, reconcilex.NewKube(statusErrClient))
		require.NoError(t, err)

		scope.Object().Status.Message = "broken"
		require.ErrorIs(t, scope.Flush(t.Context()), statusPatchErr)

		// Object patch NotFound: Checkpoint returns error, Flush ignores it.
		nfObjPod := newPod("nf-obj")
		nfObjClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(nfObjPod).
			WithInterceptorFuncs(interceptor.Funcs{
				Patch: func(_ context.Context, _ client.WithWatch, _ client.Object, _ client.Patch, _ ...client.PatchOption) error {
					return apierrors.NewNotFound(schema.GroupResource{Resource: testPodsResource}, nfObjPod.Name)
				},
			}).
			Build()

		scope, err = reconcilex.NewScope(nfObjPod, reconcilex.NewKube(nfObjClient))
		require.NoError(t, err)

		scope.Object().Annotations = map[string]string{"a": "b"}
		err = scope.Checkpoint(t.Context())
		require.Error(t, err)
		assert.True(t, apierrors.IsNotFound(err))

		require.NoError(t, scope.Flush(t.Context()))

		// Status patch NotFound: Checkpoint returns error, Flush ignores it.
		nfStatusPod := newPod("nf-status")
		nfStatusClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(nfStatusPod).
			WithInterceptorFuncs(interceptor.Funcs{
				SubResourcePatch: func(_ context.Context, _ client.Client, _ string, _ client.Object, _ client.Patch, _ ...client.SubResourcePatchOption) error {
					return apierrors.NewNotFound(schema.GroupResource{Resource: testPodsResource}, nfStatusPod.Name)
				},
			}).
			Build()

		scope, err = reconcilex.NewScope(nfStatusPod, reconcilex.NewKube(nfStatusClient))
		require.NoError(t, err)

		scope.Object().Status.Message = "gone"
		err = scope.Checkpoint(t.Context())
		require.Error(t, err)
		assert.True(t, apierrors.IsNotFound(err))

		require.NoError(t, scope.Flush(t.Context()))
	})
}

func TestRunner(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))

	t.Run("runs steps, flushes status on RequeueAfter, runs post-hook, and records spans", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Name:      "runner-demo",
			Namespace: testNamespace,
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(pod).
			WithObjects(pod).
			Build()

		exporter := tracetest.NewInMemoryExporter()
		tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))

		t.Cleanup(func() {
			_ = tp.Shutdown(context.Background())
		})

		var (
			stepTwoCalled bool
			postHookKey   client.ObjectKey
		)

		runner := reconcilex.NewRunner(
			testDemoName,
			reconcilex.NewKube(kubeClient),
			func() *corev1.Pod { return new(corev1.Pod) },
			reconcilex.WithFinalizer(testRunnerFinalizer, func(_ context.Context, _ *reconcilex.Scope[*corev1.Pod]) error {
				return nil
			}),
			reconcilex.WithTracer[*corev1.Pod](tp.Tracer("test")),
			reconcilex.WithPostReconcile[*corev1.Pod](func(_ context.Context, key client.ObjectKey) error {
				postHookKey = key
				return nil
			}),
			reconcilex.WithSteps(
				nil,
				reconcilex.StepFunc("prepare", func(_ context.Context, s *reconcilex.Scope[*corev1.Pod]) error {
					s.Object().Status.Message = "waiting"
					return reconcilex.RequeueAfter(3 * time.Second)
				}),
				reconcilex.StepFunc("never-reached", func(_ context.Context, _ *reconcilex.Scope[*corev1.Pod]) error {
					stepTwoCalled = true
					return nil
				}),
			),
		)

		key := types.NamespacedName{
			Name:      "runner-demo",
			Namespace: testNamespace,
		}

		res, err := runner.Reconcile(t.Context(), ctrl.Request{NamespacedName: key})
		require.NoError(t, err)
		assert.Equal(t, 3*time.Second, res.RequeueAfter)
		assert.False(t, stepTwoCalled)
		assert.Equal(t, key, postHookKey)

		var got corev1.Pod
		require.NoError(t, kubeClient.Get(t.Context(), key, &got))
		assert.True(t, controllerutil.ContainsFinalizer(&got, testRunnerFinalizer))
		assert.Equal(t, "waiting", got.Status.Message)

		spans := exporter.GetSpans()

		spanNames := make([]string, 0, len(spans))
		for _, sp := range spans {
			spanNames = append(spanNames, sp.Name)
		}

		assert.Contains(t, spanNames, "demo.Reconcile")
		assert.Contains(t, spanNames, "demo.prepare")
	})

	t.Run("finalizes deleting object, flushes status before removing finalizer, and skips post-hook on error", func(t *testing.T) {
		t.Parallel()

		now := metav1.Now()
		pod := &corev1.Pod{
			Name:              "deleting-demo",
			Namespace:         testNamespace,
			DeletionTimestamp: &now,
			Finalizers: []string{
				testRunnerFinalizer,
				testOtherFinalizer,
			},
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(pod).
			WithObjects(pod).
			Build()

		var finalized bool

		runner := reconcilex.NewRunner(
			testDemoName,
			reconcilex.NewKube(kubeClient),
			func() *corev1.Pod { return new(corev1.Pod) },
			reconcilex.WithFinalizer(testRunnerFinalizer, func(_ context.Context, s *reconcilex.Scope[*corev1.Pod]) error {
				finalized = true
				s.Object().Status.Message = "cleaned"

				return nil
			}),
			reconcilex.WithSteps(
				reconcilex.StepFunc("should-not-run", func(_ context.Context, _ *reconcilex.Scope[*corev1.Pod]) error {
					return errors.New("must not run during deletion")
				}),
			),
		)

		key := types.NamespacedName{
			Name:      "deleting-demo",
			Namespace: testNamespace,
		}

		res, err := runner.Reconcile(t.Context(), ctrl.Request{NamespacedName: key})
		require.NoError(t, err)
		assert.True(t, res.IsZero())
		assert.True(t, finalized)

		var got corev1.Pod
		require.NoError(t, kubeClient.Get(t.Context(), key, &got))
		assert.False(t, controllerutil.ContainsFinalizer(&got, testRunnerFinalizer))
		assert.True(t, controllerutil.ContainsFinalizer(&got, testOtherFinalizer))
		assert.Equal(t, "cleaned", got.Status.Message)
	})

	t.Run("skips finalize callback when deleting object does not have runner finalizer", func(t *testing.T) {
		t.Parallel()

		now := metav1.Now()
		pod := &corev1.Pod{
			Name:              "deleting-without-fin",
			Namespace:         testNamespace,
			DeletionTimestamp: &now,
			Finalizers: []string{
				testOtherFinalizer,
			},
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(pod).
			WithObjects(pod).
			Build()

		var finalized bool

		runner := reconcilex.NewRunner(
			testDemoName,
			reconcilex.NewKube(kubeClient),
			func() *corev1.Pod { return new(corev1.Pod) },
			reconcilex.WithFinalizer(testRunnerFinalizer, func(_ context.Context, _ *reconcilex.Scope[*corev1.Pod]) error {
				finalized = true
				return nil
			}),
		)

		key := types.NamespacedName{
			Name:      "deleting-without-fin",
			Namespace: testNamespace,
		}

		res, err := runner.Reconcile(t.Context(), ctrl.Request{NamespacedName: key})
		require.NoError(t, err)
		assert.True(t, res.IsZero())
		assert.False(t, finalized)
	})

	t.Run("supports WithLiveFetch, WithEventRecorder, WithRunnerOptimisticLock, and WithOnStatusCommitted without tracer", func(t *testing.T) {
		t.Parallel()

		cachedPod := &corev1.Pod{
			Name:      testLiveOptsName,
			Namespace: testNamespace,
			Labels: map[string]string{
				testSourceLabel: testCachedSource,
			},
		}
		livePod := &corev1.Pod{
			Name:      testLiveOptsName,
			Namespace: testNamespace,
			Labels: map[string]string{
				testSourceLabel: testLiveSource,
			},
		}

		cachedClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(cachedPod).
			WithObjects(cachedPod).
			Build()
		liveClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(livePod).
			WithObjects(livePod).
			Build()

		recorder := events.NewFakeRecorder(10)

		var (
			seenSource     string
			committedAfter string
		)

		runner := reconcilex.NewRunner(
			testDemoName,
			reconcilex.NewKube(cachedClient, reconcilex.WithLiveReader(liveClient)),
			func() *corev1.Pod { return new(corev1.Pod) },
			reconcilex.WithLiveFetch[*corev1.Pod](),
			reconcilex.WithEventRecorder[*corev1.Pod](recorder),
			reconcilex.WithRunnerOptimisticLock[*corev1.Pod](),
			reconcilex.WithOnStatusCommitted(func(_, after *corev1.Pod) {
				committedAfter = after.Status.Message
			}),
			reconcilex.WithSteps(
				reconcilex.StepFunc("observe", func(_ context.Context, s *reconcilex.Scope[*corev1.Pod]) error {
					seenSource = s.Object().Labels[testSourceLabel]
					s.Object().Status.Message = "ready"
					s.RecordEvent(corev1.EventTypeNormal, "Ready", "Reconcile", "Pod ready")

					return nil
				}),
			),
		)

		key := types.NamespacedName{
			Name:      testLiveOptsName,
			Namespace: testNamespace,
		}

		res, err := runner.Reconcile(t.Context(), ctrl.Request{NamespacedName: key})
		require.NoError(t, err)
		assert.True(t, res.IsZero())
		assert.Equal(t, "live", seenSource)
		assert.Equal(t, "ready", committedAfter)

		select {
		case ev := <-recorder.Events:
			assert.Contains(t, ev, "Pod ready")
		default:
			t.Fatal("expected event emitted by runner")
		}
	})

	t.Run("ignores NotFound on fetch and returns non-NotFound fetch errors", func(t *testing.T) {
		t.Parallel()

		emptyClient := fake.NewClientBuilder().WithScheme(scheme).Build()
		runner := reconcilex.NewRunner(
			testDemoName,
			reconcilex.NewKube(emptyClient),
			func() *corev1.Pod { return new(corev1.Pod) },
		)

		missingKey := types.NamespacedName{
			Name:      testMissingName,
			Namespace: testNamespace,
		}

		res, err := runner.Reconcile(t.Context(), ctrl.Request{NamespacedName: missingKey})
		require.NoError(t, err)
		assert.True(t, res.IsZero())

		fetchErr := errors.New("cache unavailable")
		errClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithInterceptorFuncs(interceptor.Funcs{
				Get: func(_ context.Context, _ client.WithWatch, _ client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
					return fetchErr
				},
			}).
			Build()

		errRunner := reconcilex.NewRunner(
			testDemoName,
			reconcilex.NewKube(errClient),
			func() *corev1.Pod { return new(corev1.Pod) },
		)

		demoKey := types.NamespacedName{
			Name:      testDemoName,
			Namespace: testNamespace,
		}

		_, err = errRunner.Reconcile(t.Context(), ctrl.Request{NamespacedName: demoKey})
		require.ErrorIs(t, err, fetchErr)
	})

	t.Run("records error spans on step failure, combines runErr with flushErr, and handles flushErr on RequeueAfter and postReconcile error", func(t *testing.T) {
		t.Parallel()

		// Step error + tracer records error status on both step and reconcile spans.
		pod := &corev1.Pod{
			Name:      "step-err",
			Namespace: testNamespace,
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(pod).
			WithObjects(pod).
			Build()

		exporter := tracetest.NewInMemoryExporter()
		tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
		t.Cleanup(func() {
			_ = tp.Shutdown(context.Background())
		})

		stepErr := errors.New("step boom")

		var postCalled bool

		runner := reconcilex.NewRunner(
			testDemoName,
			reconcilex.NewKube(kubeClient),
			func() *corev1.Pod { return new(corev1.Pod) },
			reconcilex.WithTracer[*corev1.Pod](tp.Tracer("test")),
			reconcilex.WithPostReconcile[*corev1.Pod](func(_ context.Context, _ client.ObjectKey) error {
				postCalled = true
				return nil
			}),
			reconcilex.WithSteps(
				reconcilex.StepFunc("failing", func(_ context.Context, _ *reconcilex.Scope[*corev1.Pod]) error {
					return stepErr
				}),
			),
		)

		_, err := runner.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pod)})
		require.ErrorIs(t, err, stepErr)
		assert.False(t, postCalled)

		spans := exporter.GetSpans()
		require.Len(t, spans, 2)

		for _, sp := range spans {
			assert.Equal(t, codes.Error, sp.Status.Code)
		}

		// Flush error joined with runErr.
		flushErr := errors.New("status flush failed")
		flushErrPod := &corev1.Pod{
			Name:      "join-err",
			Namespace: testNamespace,
		}
		flushErrClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(flushErrPod).
			WithObjects(flushErrPod).
			WithInterceptorFuncs(interceptor.Funcs{
				SubResourcePatch: func(_ context.Context, _ client.Client, _ string, _ client.Object, _ client.Patch, _ ...client.SubResourcePatchOption) error {
					return flushErr
				},
			}).
			Build()

		joinRunner := reconcilex.NewRunner(
			testDemoName,
			reconcilex.NewKube(flushErrClient),
			func() *corev1.Pod { return new(corev1.Pod) },
			reconcilex.WithSteps(
				reconcilex.StepFunc("mutate-and-fail", func(_ context.Context, s *reconcilex.Scope[*corev1.Pod]) error {
					s.Object().Status.Message = "failing"
					return stepErr
				}),
			),
		)

		_, err = joinRunner.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(flushErrPod)})
		require.ErrorIs(t, err, stepErr)
		require.ErrorIs(t, err, flushErr)

		// Flush error when runErr is RequeueAfter returns flushErr.
		requeueFlushRunner := reconcilex.NewRunner(
			testDemoName,
			reconcilex.NewKube(flushErrClient),
			func() *corev1.Pod { return new(corev1.Pod) },
			reconcilex.WithSteps(
				reconcilex.StepFunc("mutate-and-requeue", func(_ context.Context, s *reconcilex.Scope[*corev1.Pod]) error {
					s.Object().Status.Message = "requeue"
					return reconcilex.RequeueAfter(time.Second)
				}),
			),
		)

		_, err = requeueFlushRunner.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(flushErrPod)})
		require.ErrorIs(t, err, flushErr)

		// postReconcile error is returned.
		postErr := errors.New("post hook failed")
		postRunner := reconcilex.NewRunner(
			testDemoName,
			reconcilex.NewKube(kubeClient),
			func() *corev1.Pod { return new(corev1.Pod) },
			reconcilex.WithPostReconcile[*corev1.Pod](func(_ context.Context, _ client.ObjectKey) error {
				return postErr
			}),
		)

		_, err = postRunner.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pod)})
		require.ErrorIs(t, err, postErr)
	})

	t.Run("handles EnsureFinalizer error and runFinalize error/NotFound/empty-finalizer branches", func(t *testing.T) {
		t.Parallel()

		// EnsureFinalizer patch error.
		finAddErr := errors.New("add finalizer failed")
		addErrPod := &corev1.Pod{
			Name:      "add-fin-err",
			Namespace: testNamespace,
		}
		addErrClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(addErrPod).
			WithInterceptorFuncs(interceptor.Funcs{
				Patch: func(_ context.Context, _ client.WithWatch, _ client.Object, _ client.Patch, _ ...client.PatchOption) error {
					return finAddErr
				},
			}).
			Build()

		addErrRunner := reconcilex.NewRunner(
			testDemoName,
			reconcilex.NewKube(addErrClient),
			func() *corev1.Pod { return new(corev1.Pod) },
			reconcilex.WithFinalizer(testRunnerFinalizer, func(_ context.Context, _ *reconcilex.Scope[*corev1.Pod]) error {
				return nil
			}),
		)

		_, err := addErrRunner.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(addErrPod)})
		require.ErrorIs(t, err, finAddErr)

		now := metav1.Now()

		// finalize callback returns error.
		finCallbackErr := errors.New("cleanup blocked")
		finErrPod := &corev1.Pod{
			Name:              "fin-cb-err",
			Namespace:         testNamespace,
			DeletionTimestamp: &now,
			Finalizers:        []string{testRunnerFinalizer},
		}
		finErrClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(finErrPod).
			WithObjects(finErrPod).
			Build()

		finErrRunner := reconcilex.NewRunner(
			testDemoName,
			reconcilex.NewKube(finErrClient),
			func() *corev1.Pod { return new(corev1.Pod) },
			reconcilex.WithFinalizer(testRunnerFinalizer, func(_ context.Context, _ *reconcilex.Scope[*corev1.Pod]) error {
				return finCallbackErr
			}),
		)

		_, err = finErrRunner.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(finErrPod)})
		require.ErrorIs(t, err, finCallbackErr)

		// Deleting object with no runner finalizer configured.
		noFinPod := &corev1.Pod{
			Name:              "deleting-no-fin",
			Namespace:         testNamespace,
			DeletionTimestamp: &now,
			Finalizers:        []string{testOtherFinalizer},
		}
		noFinClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(noFinPod).
			WithObjects(noFinPod).
			Build()

		noFinRunner := reconcilex.NewRunner(
			testDemoName,
			reconcilex.NewKube(noFinClient),
			func() *corev1.Pod { return new(corev1.Pod) },
		)

		res, err := noFinRunner.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(noFinPod)})
		require.NoError(t, err)
		assert.True(t, res.IsZero())

		// Flush error inside runFinalize before removing finalizer.
		finFlushErr := errors.New("finalize flush failed")
		finFlushPod := &corev1.Pod{
			Name:              "fin-flush-err",
			Namespace:         testNamespace,
			DeletionTimestamp: &now,
			Finalizers:        []string{testRunnerFinalizer},
		}
		finFlushClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(finFlushPod).
			WithObjects(finFlushPod).
			WithInterceptorFuncs(interceptor.Funcs{
				SubResourcePatch: func(_ context.Context, _ client.Client, _ string, _ client.Object, _ client.Patch, _ ...client.SubResourcePatchOption) error {
					return finFlushErr
				},
			}).
			Build()

		finFlushRunner := reconcilex.NewRunner(
			testDemoName,
			reconcilex.NewKube(finFlushClient),
			func() *corev1.Pod { return new(corev1.Pod) },
			reconcilex.WithFinalizer(testRunnerFinalizer, func(_ context.Context, s *reconcilex.Scope[*corev1.Pod]) error {
				s.Object().Status.Message = "clearing"
				return nil
			}),
		)

		_, err = finFlushRunner.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(finFlushPod)})
		require.ErrorIs(t, err, finFlushErr)

		// RemoveFinalizer non-NotFound error.
		finRemoveErr := errors.New("remove finalizer failed")
		finRemovePod := &corev1.Pod{
			Name:              "fin-remove-err",
			Namespace:         testNamespace,
			DeletionTimestamp: &now,
			Finalizers:        []string{testRunnerFinalizer},
		}
		finRemoveClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(finRemovePod).
			WithObjects(finRemovePod).
			WithInterceptorFuncs(interceptor.Funcs{
				Patch: func(_ context.Context, _ client.WithWatch, _ client.Object, _ client.Patch, _ ...client.PatchOption) error {
					return finRemoveErr
				},
			}).
			Build()

		finRemoveRunner := reconcilex.NewRunner(
			testDemoName,
			reconcilex.NewKube(finRemoveClient),
			func() *corev1.Pod { return new(corev1.Pod) },
			reconcilex.WithFinalizer(testRunnerFinalizer, func(_ context.Context, _ *reconcilex.Scope[*corev1.Pod]) error {
				return nil
			}),
		)

		_, err = finRemoveRunner.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(finRemovePod)})
		require.ErrorIs(t, err, finRemoveErr)
		assert.Contains(t, err.Error(), "remove finalizer")

		// RemoveFinalizer NotFound is ignored cleanly.
		finNFPod := &corev1.Pod{
			Name:              "fin-remove-nf",
			Namespace:         testNamespace,
			DeletionTimestamp: &now,
			Finalizers:        []string{testRunnerFinalizer},
		}
		finNFClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(finNFPod).
			WithObjects(finNFPod).
			WithInterceptorFuncs(interceptor.Funcs{
				Patch: func(_ context.Context, _ client.WithWatch, _ client.Object, _ client.Patch, _ ...client.PatchOption) error {
					return apierrors.NewNotFound(schema.GroupResource{Resource: testPodsResource}, finNFPod.Name)
				},
			}).
			Build()

		finNFRunner := reconcilex.NewRunner(
			testDemoName,
			reconcilex.NewKube(finNFClient),
			func() *corev1.Pod { return new(corev1.Pod) },
			reconcilex.WithFinalizer(testRunnerFinalizer, func(_ context.Context, _ *reconcilex.Scope[*corev1.Pod]) error {
				return nil
			}),
		)

		res, err = finNFRunner.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(finNFPod)})
		require.NoError(t, err)
		assert.True(t, res.IsZero())
	})
}

func TestReconcilerFunc(t *testing.T) {
	t.Parallel()

	type podContext = reconcilex.Context[*corev1.Pod]

	type podFunc = reconcilex.ReconcilerFunc[*podContext]

	t.Run("wraps a nested chain and commits status on a clean stop", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{Name: testDemoName, Namespace: testNamespace}
		cl := fake.NewClientBuilder().WithStatusSubresource(pod).WithObjects(pod).Build()

		var calls []string

		hook := func(name string) reconcilex.Hook[*podContext] {
			return func(next podFunc) podFunc {
				return func(c *podContext) error {
					calls = append(calls, "enter "+name)
					err := next(c)

					calls = append(calls, "leave "+name)

					return err
				}
			}
		}
		observe := func(c *podContext) error {
			c.RequeueAfter(2 * time.Second)
			return nil
		}
		apply := func(c *podContext) error {
			calls = append(calls, "apply")
			c.Object().Status.Message = "waiting"

			return reconcilex.Stop()
		}
		unexpected := func(*podContext) error {
			return errors.New("continued after stop")
		}
		fn := reconcilex.WithHooks(reconcilex.Chain(observe, apply), hook("outer"), hook("inner"))
		runner := reconcilex.NewRunner(testDemoName, reconcilex.NewKube(cl), func() *corev1.Pod { return new(corev1.Pod) },
			reconcilex.WithReconciler(fn),
			reconcilex.WithReconciler(unexpected),
		)
		key := client.ObjectKeyFromObject(pod)
		result, err := runner.Reconcile(t.Context(), ctrl.Request{NamespacedName: key})
		require.NoError(t, err)
		assert.Equal(t, 2*time.Second, result.RequeueAfter)
		assert.Equal(t, []string{"enter outer", "enter inner", "apply", "leave inner", "leave outer"}, calls)

		stored := new(corev1.Pod)
		require.NoError(t, cl.Get(t.Context(), key, stored))
		assert.Equal(t, "waiting", stored.Status.Message)
	})

	t.Run("keeps the earliest wake and skips the remaining work", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{Name: testDemoName, Namespace: testNamespace}
		cl := fake.NewClientBuilder().WithObjects(pod).Build()
		fn := func(c *podContext) error {
			c.RequeueAfter(time.Second)
			return reconcilex.RequeueAfter(time.Minute)
		}
		runner := reconcilex.NewRunner(testDemoName, reconcilex.NewKube(cl), func() *corev1.Pod { return new(corev1.Pod) },
			reconcilex.WithReconciler(reconcilex.Chain(fn, func(*podContext) error {
				return errors.New("continued after retry")
			})),
		)
		result, err := runner.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pod)})
		require.NoError(t, err)
		assert.Equal(t, time.Second, result.RequeueAfter)
	})

	t.Run("allows a hook to reject before executing the body", func(t *testing.T) {
		t.Parallel()

		failure := errors.New("rejected")
		fn := reconcilex.WithHooks(func(context.Context) error {
			return errors.New("unexpected body")
		}, func(_ reconcilex.ReconcilerFunc[context.Context]) reconcilex.ReconcilerFunc[context.Context] {
			return func(context.Context) error { return failure }
		})
		err := fn(t.Context())
		require.ErrorIs(t, err, failure)
	})
}

// ROOT CAUSE:
//
// Recursive errors.As on a joined error selected a control signal before
// checking its siblings. Walking each branch keeps operational failures
// visible and selects the earliest wake-up among control-only branches.
func TestControlSignals(t *testing.T) {
	t.Parallel()

	now := time.Unix(100, 0)
	require.NoError(t, reconcilex.RequeueUntil(now, time.Time{}))
	due, err := reconcilex.ResultFromError(reconcilex.RequeueUntil(now, now))
	require.NoError(t, err)
	assert.Equal(t, time.Millisecond, due.RequeueAfter)

	rejected := reconcilex.Reject("Unavailable", "missing dependency")

	var condition *reconcilex.ConditionError
	require.ErrorAs(t, rejected, &condition)
	assert.Equal(t, "Unavailable", condition.Reason)

	retry := reconcilex.RequeueUntil(now, now.Add(time.Minute))
	wrapped := fmt.Errorf("observe: %w", errors.Join(reconcilex.Stop(), retry, reconcilex.RequeueAfter(time.Second)))
	assert.True(t, reconcilex.IsControlError(wrapped))
	result, err := reconcilex.ResultFromError(wrapped)
	require.NoError(t, err)
	assert.Equal(t, time.Second, result.RequeueAfter)

	failure := errors.New("read failed")
	mixed := fmt.Errorf("flush: %w", errors.Join(rejected, wrapped, failure))
	assert.False(t, reconcilex.IsControlError(mixed))
	result, err = reconcilex.ResultFromError(mixed)
	require.ErrorIs(t, err, failure)
	assert.Zero(t, result)
}

func TestAdapt(t *testing.T) {
	t.Parallel()

	type base = reconcilex.Context[*corev1.Pod]

	type pass struct {
		*base

		observed int
	}

	type fn = reconcilex.ReconcilerFunc[*pass]

	observe := func(c *pass) error {
		c.observed++
		return nil
	}
	verify := func(next fn) fn {
		return func(c *pass) error {
			assert.Zero(t, c.observed)
			err := next(c)
			assert.Equal(t, 2, c.observed)

			return err
		}
	}
	run := reconcilex.Chain(observe, observe).WithHooks(verify).Adapt(func(c *base) *pass {
		return &pass{base: c}
	})
	pod := &corev1.Pod{Name: testDemoName, Namespace: testNamespace}
	cl := fake.NewClientBuilder().WithObjects(pod).Build()

	runner := reconcilex.NewRunner(testDemoName, reconcilex.NewKube(cl), func() *corev1.Pod { return new(corev1.Pod) }, reconcilex.WithReconciler(run))
	for range 2 {
		_, err := runner.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pod)})
		require.NoError(t, err)
	}
}

func TestContextResources(t *testing.T) {
	t.Parallel()

	owner := &corev1.Pod{Name: "owner", Namespace: testNamespace, UID: "owner-id"}
	cached := &corev1.ConfigMap{Name: "config", Namespace: testNamespace, Data: map[string]string{"source": "cache"}}
	live := cached.DeepCopy()
	live.Data["source"] = "live"
	clientCache := fake.NewClientBuilder().WithObjects(owner, cached).Build()
	reader := fake.NewClientBuilder().WithObjects(live).Build()
	scope, err := reconcilex.NewScope(owner, reconcilex.NewKube(clientCache, reconcilex.WithLiveReader(reader)))
	require.NoError(t, err)
	c := &reconcilex.Context[*corev1.Pod]{Context: t.Context(), Scope: scope}
	key := client.ObjectKeyFromObject(cached)
	fresh, err := c.GetOne[*corev1.ConfigMap](key)
	require.NoError(t, err)
	assert.Equal(t, "live", fresh.Data["source"])

	observed, err := c.GetCachedOne[*corev1.ConfigMap](key)
	require.NoError(t, err)
	assert.Equal(t, "cache", observed.Data["source"])

	liveList, err := c.ListMany[*corev1.ConfigMapList](client.InNamespace(testNamespace))
	require.NoError(t, err)
	require.Len(t, liveList.Items, 1)
	assert.Equal(t, "live", liveList.Items[0].Data["source"])

	cacheList, err := c.ListCachedMany[*corev1.ConfigMapList](client.InNamespace(testNamespace))
	require.NoError(t, err)
	require.Len(t, cacheList.Items, 1)
	assert.Equal(t, "cache", cacheList.Items[0].Data["source"])

	empty, err := c.ListCachedMany[*corev1.ConfigMapList](client.InNamespace("other"))
	require.NoError(t, err)
	assert.Empty(t, empty.Items)

	require.NoError(t, c.Adopt(observed, nil))
	adopted, err := c.GetCachedOne[*corev1.ConfigMap](key)
	require.NoError(t, err)
	assert.True(t, metav1.IsControlledBy(adopted, owner))

	child := &corev1.Secret{Name: "child", Namespace: testNamespace}
	changed, err := c.EnsureOwnedOne(child, func(secret *corev1.Secret) error {
		secret.Type = corev1.SecretTypeOpaque
		return nil
	})
	require.NoError(t, err)
	assert.True(t, changed)

	stored, err := c.GetCachedOne[*corev1.Secret](client.ObjectKeyFromObject(child))
	require.NoError(t, err)
	assert.True(t, metav1.IsControlledBy(stored, owner))
	assert.Equal(t, corev1.SecretTypeOpaque, stored.Type)
	deleted, err := c.DeleteOne(stored)
	require.NoError(t, err)
	assert.True(t, deleted)
	deleted, err = c.DeleteOne(stored)
	require.NoError(t, err)
	assert.False(t, deleted)

	waiting, err := reconcilex.ResultFromError(c.AwaitDeletedOne[*corev1.ConfigMap](key, time.Second))
	require.NoError(t, err)
	assert.Equal(t, time.Second, waiting.RequeueAfter)
	err = c.AwaitDeletedOne[*corev1.ConfigMap](key, time.Second)
	require.NoError(t, err)
}

// ROOT CAUSE:
//
// A competing status update invalidated the optimistic patch. Runner repeated
// a failed checkpoint at Flush with the same resourceVersion. A new pass must
// instead recompute the patch against the winner's status.
func TestRunnerStatusConflict(t *testing.T) {
	t.Parallel()

	failure := errors.New("cleanup failed")
	for _, tc := range []struct {
		name       string
		checkpoint bool
		failure    error
	}{
		{name: "final flush"},
		{name: "wrapped checkpoint", checkpoint: true},
		{name: "checkpoint joined with failure", checkpoint: true, failure: failure},
		{name: "final flush after failure", failure: failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			pod := &corev1.Pod{Name: "status-conflict", Namespace: testNamespace}
			key := client.ObjectKeyFromObject(pod)
			patches := 0
			c := fake.NewClientBuilder().WithStatusSubresource(pod).WithObjects(pod).
				WithInterceptorFuncs(interceptor.Funcs{
					SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
						patches++
						if patches == 1 {
							winner := new(corev1.Pod)
							require.NoError(t, c.Get(ctx, key, winner))
							winner.Status.Reason = "ConcurrentUpdate"
							require.NoError(t, c.Status().Update(ctx, winner))
						}

						return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
					},
				}).Build()
			postRuns := 0
			runner := reconcilex.NewRunner(testDemoName, reconcilex.NewKube(c),
				func() *corev1.Pod { return new(corev1.Pod) },
				reconcilex.WithRunnerOptimisticLock[*corev1.Pod](),
				reconcilex.WithPostReconcile[*corev1.Pod](func(context.Context, client.ObjectKey) error {
					postRuns++
					return nil
				}),
				reconcilex.WithReconciler(func(ctx *reconcilex.Context[*corev1.Pod]) error {
					ctx.Object().Status.Message = "observed " + ctx.Object().Status.Reason
					if tc.checkpoint {
						err := ctx.Checkpoint()
						if err != nil {
							return errors.Join(fmt.Errorf("save: %w", err), tc.failure)
						}
					}

					return tc.failure
				}),
			)
			req := ctrl.Request{NamespacedName: key}
			result, err := runner.Reconcile(t.Context(), req)
			assert.Equal(t, 1, patches)
			assert.Zero(t, postRuns)
			if tc.failure != nil {
				require.ErrorIs(t, err, tc.failure)
				assert.True(t, apierrors.IsConflict(err))

				return
			}

			require.NoError(t, err)
			assert.Positive(t, result.RequeueAfter)

			_, err = runner.Reconcile(t.Context(), req)
			require.NoError(t, err)
			assert.Equal(t, 2, patches)
			assert.Equal(t, 1, postRuns)
			require.NoError(t, c.Get(t.Context(), key, pod))
			assert.Equal(t, "ConcurrentUpdate", pod.Status.Reason)
			assert.Equal(t, "observed ConcurrentUpdate", pod.Status.Message)
		})
	}
}
