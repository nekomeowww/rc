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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	testNamespace       = "default"
	testDemoName        = "demo"
	testMissingName     = "missing"
	testFinalizer       = "example.io/finalizer"
	testPodsResource    = "pods"
	testFirstController = "first"
)

func TestPatchStatusOnConflict(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))

	t.Run("patches status when mutate reports changed", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Name:      testDemoName,
			Namespace: testNamespace,
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(pod).
			WithObjects(pod).
			Build()

		key := types.NamespacedName{Name: testDemoName, Namespace: testNamespace}

		err := reconcilex.PatchStatusOnConflict(
			t.Context(),
			kubeClient,
			kubeClient.Status(),
			key,
			func() *corev1.Pod { return new(corev1.Pod) },
			func(current *corev1.Pod) (bool, error) {
				current.Status.Message = "ready"
				return true, nil
			},
			reconcilex.WithOptimisticLock(),
		)
		require.NoError(t, err)

		var got corev1.Pod
		require.NoError(t, kubeClient.Get(t.Context(), key, &got))
		assert.Equal(t, "ready", got.Status.Message)
	})

	t.Run("ignores not found objects", func(t *testing.T) {
		t.Parallel()

		kubeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
		key := types.NamespacedName{Name: testMissingName, Namespace: testNamespace}

		err := reconcilex.PatchStatusOnConflict(
			t.Context(),
			kubeClient,
			kubeClient.Status(),
			key,
			func() *corev1.Pod { return new(corev1.Pod) },
			func(_ *corev1.Pod) (bool, error) {
				return true, errors.New("should not run")
			},
		)
		require.NoError(t, err)
	})

	t.Run("skips patch when unchanged", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Name: "unchanged", Namespace: testNamespace,
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(pod).
			WithObjects(pod).
			Build()

		key := client.ObjectKeyFromObject(pod)

		err := reconcilex.PatchStatusOnConflict(
			t.Context(),
			kubeClient,
			kubeClient.Status(),
			key,
			func() *corev1.Pod { return new(corev1.Pod) },
			func(_ *corev1.Pod) (bool, error) {
				return false, nil
			},
		)
		require.NoError(t, err)
	})

	t.Run("patches status without optimistic lock", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Name:      "no-lock",
			Namespace: testNamespace,
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(pod).
			WithObjects(pod).
			Build()

		key := client.ObjectKeyFromObject(pod)

		err := reconcilex.PatchStatusOnConflict(
			t.Context(),
			kubeClient,
			kubeClient.Status(),
			key,
			func() *corev1.Pod { return new(corev1.Pod) },
			func(current *corev1.Pod) (bool, error) {
				current.Status.Message = "patched"
				return true, nil
			},
			nil,
		)
		require.NoError(t, err)

		var got corev1.Pod
		require.NoError(t, kubeClient.Get(t.Context(), key, &got))
		assert.Equal(t, "patched", got.Status.Message)
	})

	t.Run("returns mutate error", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Name:      "mutate-err",
			Namespace: testNamespace,
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(pod).
			WithObjects(pod).
			Build()

		mutateErr := errors.New("mutate failed")

		err := reconcilex.PatchStatusOnConflict(
			t.Context(),
			kubeClient,
			kubeClient.Status(),
			client.ObjectKeyFromObject(pod),
			func() *corev1.Pod { return new(corev1.Pod) },
			func(_ *corev1.Pod) (bool, error) {
				return false, mutateErr
			},
		)
		require.ErrorIs(t, err, mutateErr)
	})

	t.Run("returns non-NotFound Get error", func(t *testing.T) {
		t.Parallel()

		getErr := errors.New("apiserver unavailable")
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithInterceptorFuncs(interceptor.Funcs{
				Get: func(_ context.Context, _ client.WithWatch, _ client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
					return getErr
				},
			}).
			Build()

		err := reconcilex.PatchStatusOnConflict(
			t.Context(),
			kubeClient,
			kubeClient.Status(),
			types.NamespacedName{
				Name:      testDemoName,
				Namespace: testNamespace,
			},
			func() *corev1.Pod { return new(corev1.Pod) },
			func(_ *corev1.Pod) (bool, error) {
				return true, nil
			},
		)
		require.ErrorIs(t, err, getErr)
	})

	t.Run("handles status patch error and ignores NotFound on status patch", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Name:      "patch-err",
			Namespace: testNamespace,
		}

		patchErr := errors.New("status patch rejected")
		errClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(pod).
			WithObjects(pod).
			WithInterceptorFuncs(interceptor.Funcs{
				SubResourcePatch: func(_ context.Context, _ client.Client, _ string, _ client.Object, _ client.Patch, _ ...client.SubResourcePatchOption) error {
					return patchErr
				},
			}).
			Build()

		err := reconcilex.PatchStatusOnConflict(
			t.Context(),
			errClient,
			errClient.Status(),
			client.ObjectKeyFromObject(pod),
			func() *corev1.Pod { return new(corev1.Pod) },
			func(current *corev1.Pod) (bool, error) {
				current.Status.Message = "changed"
				return true, nil
			},
		)
		require.ErrorIs(t, err, patchErr)

		notFoundClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(pod).
			WithObjects(pod).
			WithInterceptorFuncs(interceptor.Funcs{
				SubResourcePatch: func(_ context.Context, _ client.Client, _ string, _ client.Object, _ client.Patch, _ ...client.SubResourcePatchOption) error {
					return apierrors.NewNotFound(schema.GroupResource{Resource: testPodsResource}, pod.Name)
				},
			}).
			Build()

		err = reconcilex.PatchStatusOnConflict(
			t.Context(),
			notFoundClient,
			notFoundClient.Status(),
			client.ObjectKeyFromObject(pod),
			func() *corev1.Pod { return new(corev1.Pod) },
			func(current *corev1.Pod) (bool, error) {
				current.Status.Message = "changed"
				return true, nil
			},
		)
		require.NoError(t, err)
	})
}

func TestFinalizers(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))

	t.Run("adds and removes finalizer idempotently", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Name:      "fin-demo",
			Namespace: testNamespace,
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pod).Build()

		added, err := reconcilex.EnsureFinalizer(t.Context(), kubeClient, pod, testFinalizer)
		require.NoError(t, err)
		assert.True(t, added)
		assert.True(t, controllerutil.ContainsFinalizer(pod, testFinalizer))

		added, err = reconcilex.EnsureFinalizer(t.Context(), kubeClient, pod, testFinalizer)
		require.NoError(t, err)
		assert.False(t, added)

		removed, err := reconcilex.RemoveFinalizer(t.Context(), kubeClient, pod, testFinalizer)
		require.NoError(t, err)
		assert.True(t, removed)
		assert.False(t, controllerutil.ContainsFinalizer(pod, testFinalizer))

		removed, err = reconcilex.RemoveFinalizer(t.Context(), kubeClient, pod, testFinalizer)
		require.NoError(t, err)
		assert.False(t, removed)
	})

	t.Run("returns patch error on EnsureFinalizer and RemoveFinalizer", func(t *testing.T) {
		t.Parallel()

		patchErr := errors.New("patch denied")
		pod := &corev1.Pod{
			Name:      "fin-err",
			Namespace: testNamespace,
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(pod).
			WithInterceptorFuncs(interceptor.Funcs{
				Patch: func(_ context.Context, _ client.WithWatch, _ client.Object, _ client.Patch, _ ...client.PatchOption) error {
					return patchErr
				},
			}).
			Build()

		added, err := reconcilex.EnsureFinalizer(t.Context(), kubeClient, pod, testFinalizer)
		require.ErrorIs(t, err, patchErr)
		assert.False(t, added)

		podWithFin := &corev1.Pod{
			Name:       "fin-err-remove",
			Namespace:  testNamespace,
			Finalizers: []string{testFinalizer},
		}

		removed, err := reconcilex.RemoveFinalizer(t.Context(), kubeClient, podWithFin, testFinalizer)
		require.ErrorIs(t, err, patchErr)
		assert.False(t, removed)
	})
}

func TestRegisterAll(t *testing.T) {
	t.Parallel()

	t.Run("skips nil setup entries and runs remaining registrations in order", func(t *testing.T) {
		t.Parallel()

		var order []string

		err := reconcilex.RegisterAll(
			nil,
			reconcilex.Registration{
				Name:  "skipped",
				Setup: nil,
			},
			reconcilex.Registration{
				Name: testFirstController,
				Setup: func(_ ctrl.Manager) error {
					order = append(order, testFirstController)
					return nil
				},
			},
			reconcilex.Registration{
				Name: "second",
				Setup: func(_ ctrl.Manager) error {
					order = append(order, "second")
					return nil
				},
			},
		)
		require.NoError(t, err)
		assert.Equal(t, []string{testFirstController, "second"}, order)
	})

	t.Run("wraps setup error with controller name and stops", func(t *testing.T) {
		t.Parallel()

		setupErr := errors.New("webhook conflict")

		var thirdCalled bool

		err := reconcilex.RegisterAll(
			nil,
			reconcilex.Registration{
				Name: testFirstController,
				Setup: func(_ ctrl.Manager) error {
					return nil
				},
			},
			reconcilex.Registration{
				Name: "broken",
				Setup: func(_ ctrl.Manager) error {
					return setupErr
				},
			},
			reconcilex.Registration{
				Name: "third",
				Setup: func(_ ctrl.Manager) error {
					thirdCalled = true
					return nil
				},
			},
		)
		require.ErrorIs(t, err, setupErr)
		assert.Contains(t, err.Error(), "setup broken controller")
		assert.False(t, thirdCalled)
	})
}
