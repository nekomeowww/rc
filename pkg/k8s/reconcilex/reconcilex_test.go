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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const testNamespace = "default"

func TestPatchStatusOnConflict(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))

	t.Run("patches status when mutate reports changed", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "demo",
				Namespace: testNamespace,
			},
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(pod).
			WithObjects(pod).
			Build()

		key := types.NamespacedName{Name: "demo", Namespace: testNamespace}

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
		key := types.NamespacedName{Name: "missing", Namespace: testNamespace}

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
			ObjectMeta: metav1.ObjectMeta{Name: "unchanged", Namespace: testNamespace},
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
}

func TestFinalizers(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "fin-demo", Namespace: testNamespace},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pod).Build()

	ctx := context.Background()

	added, err := reconcilex.EnsureFinalizer(ctx, kubeClient, pod, "example.io/finalizer")
	require.NoError(t, err)
	assert.True(t, added)
	assert.True(t, controllerutil.ContainsFinalizer(pod, "example.io/finalizer"))

	added, err = reconcilex.EnsureFinalizer(ctx, kubeClient, pod, "example.io/finalizer")
	require.NoError(t, err)
	assert.False(t, added)

	removed, err := reconcilex.RemoveFinalizer(ctx, kubeClient, pod, "example.io/finalizer")
	require.NoError(t, err)
	assert.True(t, removed)
	assert.False(t, controllerutil.ContainsFinalizer(pod, "example.io/finalizer"))

	removed, err = reconcilex.RemoveFinalizer(ctx, kubeClient, pod, "example.io/finalizer")
	require.NoError(t, err)
	assert.False(t, removed)
}
