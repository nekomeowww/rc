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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

func TestAwaitPrimitives(t *testing.T) {
	t.Parallel()

	t.Run("Await returns nil when ready and RequeueAfter when not ready", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, reconcilex.Await(true, 5*time.Second))

		waitErr := reconcilex.Await(false, 5*time.Second)
		assert.True(t, reconcilex.IsControlError(waitErr))

		res, err := reconcilex.ResultFromError(waitErr)
		require.NoError(t, err)
		assert.Equal(t, 5*time.Second, res.RequeueAfter)
	})

	t.Run("AwaitUntil waits for remaining duration and passes once reached", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)

		waitErr := reconcilex.AwaitUntil(now.Add(15*time.Second), now)
		res, err := reconcilex.ResultFromError(waitErr)
		require.NoError(t, err)
		assert.Equal(t, 15*time.Second, res.RequeueAfter)

		require.NoError(t, reconcilex.AwaitUntil(now, now))
		require.NoError(t, reconcilex.AwaitUntil(now.Add(-time.Second), now))
	})

	t.Run("AwaitCondition sets condition and returns RequeueAfter", func(t *testing.T) {
		t.Parallel()

		var conditions []metav1.Condition

		waitErr := reconcilex.AwaitCondition(&conditions, metav1.Condition{
			Type:               "Ready",
			Status:             metav1.ConditionFalse,
			Reason:             "Waiting",
			Message:            "waiting for dependency",
			ObservedGeneration: 2,
		}, 4*time.Second)

		res, err := reconcilex.ResultFromError(waitErr)
		require.NoError(t, err)
		assert.Equal(t, 4*time.Second, res.RequeueAfter)
		require.Len(t, conditions, 1)
		assert.Equal(t, "Waiting", conditions[0].Reason)
		assert.Equal(t, int64(2), conditions[0].ObservedGeneration)
	})

	t.Run("AwaitDeleted deletes existing object, requeues while terminating, and returns nil once gone", func(t *testing.T) {
		t.Parallel()

		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))

		pod := &corev1.Pod{
			Name:      "to-delete",
			Namespace: testNamespace,
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pod).Build()
		kube := reconcilex.NewKube(kubeClient)

		key := types.NamespacedName{
			Name:      "to-delete",
			Namespace: testNamespace,
		}

		// First call deletes the pod and asks to requeue.
		var target corev1.Pod

		waitErr := kube.AwaitDeleted(t.Context(), key, &target, 2*time.Second)
		res, err := reconcilex.ResultFromError(waitErr)
		require.NoError(t, err)
		assert.Equal(t, 2*time.Second, res.RequeueAfter)

		// Second call observes NotFound and returns nil.
		var gone corev1.Pod
		require.NoError(t, kube.AwaitDeleted(t.Context(), key, &gone, 2*time.Second))
	})

	t.Run("AwaitDeleted returns non-NotFound Get error and Delete error", func(t *testing.T) {
		t.Parallel()

		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))

		key := types.NamespacedName{
			Name:      "err-delete",
			Namespace: testNamespace,
		}

		getErr := errors.New("get failed")
		getErrClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithInterceptorFuncs(interceptor.Funcs{
				Get: func(_ context.Context, _ client.WithWatch, _ client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
					return getErr
				},
			}).
			Build()

		var getTarget corev1.Pod
		require.ErrorIs(t, reconcilex.NewKube(getErrClient).AwaitDeleted(t.Context(), key, &getTarget, time.Second), getErr)

		pod := &corev1.Pod{
			Name:      "err-delete",
			Namespace: testNamespace,
		}
		deleteErr := errors.New("delete failed")
		deleteErrClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(pod).
			WithInterceptorFuncs(interceptor.Funcs{
				Delete: func(_ context.Context, _ client.WithWatch, _ client.Object, _ ...client.DeleteOption) error {
					return deleteErr
				},
			}).
			Build()

		var deleteTarget corev1.Pod
		require.ErrorIs(t, reconcilex.NewKube(deleteErrClient).AwaitDeleted(t.Context(), key, &deleteTarget, time.Second), deleteErr)
	})
}
