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

package volumeclaim

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const testResizePVCName = "data"

func testResizeScheme(t *testing.T) *runtime.Scheme {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, storagev1.AddToScheme(scheme))

	return scheme
}

func TestAllowsExpansion(t *testing.T) {
	t.Parallel()

	scheme := testResizeScheme(t)
	expandable := &storagev1.StorageClass{
		Name:                 "fast",
		AllowVolumeExpansion: new(true),
	}
	fixed := &storagev1.StorageClass{
		Name:                 "fixed",
		AllowVolumeExpansion: new(false),
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(expandable, fixed).
		Build()

	t.Run("nil or unset storage class returns false without error", func(t *testing.T) {
		t.Parallel()

		ok, err := AllowsExpansion(t.Context(), c, nil)
		require.NoError(t, err)
		assert.False(t, ok)

		ok, err = AllowsExpansion(t.Context(), c, &corev1.PersistentVolumeClaim{})
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("missing storage class returns false without error", func(t *testing.T) {
		t.Parallel()

		ok, err := AllowsExpansion(t.Context(), c, &corev1.PersistentVolumeClaim{
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: new("missing"),
			},
		})
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("reads AllowVolumeExpansion from StorageClass", func(t *testing.T) {
		t.Parallel()

		ok, err := AllowsExpansion(t.Context(), c, &corev1.PersistentVolumeClaim{
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: new("fast"),
			},
		})
		require.NoError(t, err)
		assert.True(t, ok)

		ok, err = AllowsExpansion(t.Context(), c, &corev1.PersistentVolumeClaim{
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: new("fixed"),
			},
		})
		require.NoError(t, err)
		assert.False(t, ok)
	})
}

func TestObserveResize(t *testing.T) {
	t.Parallel()

	tenGi := resource.MustParse("10Gi")
	twentyGi := resource.MustParse("20Gi")

	t.Run("nil pvc is Ready", func(t *testing.T) {
		t.Parallel()

		res := ObserveResize(nil, tenGi)
		assert.Equal(t, Ready, res.State)
		assert.Nil(t, res.Capacity)
	})

	t.Run("resize error takes precedence over pending conditions", func(t *testing.T) {
		t.Parallel()

		pvc := &corev1.PersistentVolumeClaim{
			Name: testResizePVCName,
			Status: corev1.PersistentVolumeClaimStatus{
				Capacity: corev1.ResourceList{
					corev1.ResourceStorage: tenGi,
				},
				Conditions: []corev1.PersistentVolumeClaimCondition{
					{
						Type:   corev1.PersistentVolumeClaimFileSystemResizePending,
						Status: corev1.ConditionTrue,
					},
					{
						Type:    corev1.PersistentVolumeClaimControllerResizeError,
						Status:  corev1.ConditionTrue,
						Message: "quota exceeded",
					},
				},
			},
		}

		res := ObserveResize(pvc, twentyGi)
		assert.Equal(t, ResizeError, res.State)
		assert.Contains(t, res.Message, "quota exceeded")
	})

	t.Run("reports FileSystemResizePending and Resizing conditions", func(t *testing.T) {
		t.Parallel()

		fsPending := &corev1.PersistentVolumeClaim{
			Name: testResizePVCName,
			Status: corev1.PersistentVolumeClaimStatus{
				Conditions: []corev1.PersistentVolumeClaimCondition{
					{
						Type:   corev1.PersistentVolumeClaimFileSystemResizePending,
						Status: corev1.ConditionTrue,
					},
				},
			},
		}
		res := ObserveResize(fsPending, twentyGi)
		assert.Equal(t, FileSystemResizePending, res.State)
		assert.NotEmpty(t, res.Message)

		resizing := &corev1.PersistentVolumeClaim{
			Name: testResizePVCName,
			Status: corev1.PersistentVolumeClaimStatus{
				Conditions: []corev1.PersistentVolumeClaimCondition{
					{
						Type:    corev1.PersistentVolumeClaimResizing,
						Status:  corev1.ConditionTrue,
						Message: "in progress",
					},
				},
			},
		}
		res = ObserveResize(resizing, twentyGi)
		assert.Equal(t, Expanding, res.State)
		assert.Equal(t, "in progress", res.Message)
	})

	t.Run("reports Expanding when capacity lags desired and Ready when converged", func(t *testing.T) {
		t.Parallel()

		pvc := &corev1.PersistentVolumeClaim{
			Name: testResizePVCName,
			Status: corev1.PersistentVolumeClaimStatus{
				Capacity: corev1.ResourceList{
					corev1.ResourceStorage: tenGi,
				},
			},
		}

		res := ObserveResize(pvc, twentyGi)
		assert.Equal(t, Expanding, res.State)
		require.NotNil(t, res.Capacity)
		assert.Equal(t, 0, res.Capacity.Cmp(tenGi))

		res = ObserveResize(pvc, tenGi)
		assert.Equal(t, Ready, res.State)
	})
}

func TestEnsureSize(t *testing.T) {
	t.Parallel()

	fiveGi := resource.MustParse("5Gi")
	tenGi := resource.MustParse("10Gi")
	twentyGi := resource.MustParse("20Gi")

	t.Run("rejects shrinking without patching", func(t *testing.T) {
		t.Parallel()

		scheme := testResizeScheme(t)
		pvc := &corev1.PersistentVolumeClaim{
			Name:      testResizePVCName,
			Namespace: testNamespace,
			Spec: corev1.PersistentVolumeClaimSpec{
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceStorage: tenGi,
					},
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{
				Capacity: corev1.ResourceList{
					corev1.ResourceStorage: tenGi,
				},
			},
		}
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc).Build()

		res, err := EnsureSize(t.Context(), c, pvc, fiveGi)
		require.NoError(t, err)
		assert.Equal(t, ShrinkUnsupported, res.State)
		assert.Contains(t, res.Message, "smaller")
	})

	t.Run("patches upward and reports Expanding while capacity catches up", func(t *testing.T) {
		t.Parallel()

		scheme := testResizeScheme(t)
		pvc := &corev1.PersistentVolumeClaim{
			Name:      testResizePVCName,
			Namespace: testNamespace,
			Spec: corev1.PersistentVolumeClaimSpec{
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceStorage: tenGi,
					},
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{
				Capacity: corev1.ResourceList{
					corev1.ResourceStorage: tenGi,
				},
			},
		}
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc).Build()

		res, err := EnsureSize(t.Context(), c, pvc, twentyGi)
		require.NoError(t, err)
		assert.Equal(t, Expanding, res.State)

		stored := new(corev1.PersistentVolumeClaim)
		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(pvc), stored))
		gotReq := stored.Spec.Resources.Requests[corev1.ResourceStorage]
		assert.Equal(t, 0, gotReq.Cmp(twentyGi))
	})

	t.Run("maps permanent API rejection to Rejected and propagates transient errors", func(t *testing.T) {
		t.Parallel()

		scheme := testResizeScheme(t)
		makePVC := func() *corev1.PersistentVolumeClaim {
			return &corev1.PersistentVolumeClaim{
				Name:      testResizePVCName,
				Namespace: testNamespace,
				Spec: corev1.PersistentVolumeClaimSpec{
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceStorage: tenGi,
						},
					},
				},
			}
		}

		rejectedClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(makePVC()).
			WithInterceptorFuncs(interceptor.Funcs{
				Patch: func(_ context.Context, _ client.WithWatch, _ client.Object, _ client.Patch, _ ...client.PatchOption) error {
					return apierrors.NewForbidden(
						schema.GroupResource{Resource: "persistentvolumeclaims"},
						testResizePVCName,
						errors.New("storageclass does not allow expansion"),
					)
				},
			}).
			Build()

		res, err := EnsureSize(t.Context(), rejectedClient, makePVC(), twentyGi)
		require.NoError(t, err)
		assert.Equal(t, Rejected, res.State)
		assert.Contains(t, res.Message, "storageclass does not allow expansion")

		transientClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(makePVC()).
			WithInterceptorFuncs(interceptor.Funcs{
				Patch: func(_ context.Context, _ client.WithWatch, _ client.Object, _ client.Patch, _ ...client.PatchOption) error {
					return errors.New("apiserver unavailable")
				},
			}).
			Build()

		_, err = EnsureSize(t.Context(), transientClient, makePVC(), twentyGi)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "apiserver unavailable")
	})
}
