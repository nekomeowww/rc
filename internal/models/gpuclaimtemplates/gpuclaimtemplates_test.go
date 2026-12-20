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

package gpuclaimtemplates_test

import (
	"context"
	stderrors "errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/gpuclaimtemplates"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const testNamespace = "default"

func newTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()

	s := runtime.NewScheme()
	require.NoError(t, resourcev1.AddToScheme(s))
	require.NoError(t, workspacesv1alpha1.AddToScheme(s))

	return s
}

func TestUpsert(t *testing.T) {
	t.Parallel()

	ws := &workspacesv1alpha1.Workspace{
		Name:      "ws-gpu",
		Namespace: testNamespace,
		UID:       "ws-gpu-uid",
	}
	ownerRef := *metav1.NewControllerRef(ws, workspacesv1alpha1.GroupVersion.WithKind("Workspace"))

	t.Run("creates template once and emits zero writes on steady-state repeat", func(t *testing.T) {
		t.Parallel()

		ws := ws.DeepCopy()
		scheme := newTestScheme(t)
		base := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws).Build()

		var writes int

		cl := interceptor.NewClient(base, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				writes++
				return c.Create(ctx, obj, opts...)
			},
		})
		s := reconcilex.NewSession(context.Background(), reconcilex.NewKube(cl, reconcilex.WithScheme(scheme)))

		desired := &resourcev1.ResourceClaimTemplate{
			Name:            "ws-gpu-abc123",
			Namespace:       testNamespace,
			OwnerReferences: []metav1.OwnerReference{ownerRef},
			Labels:          map[string]string{workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name},
		}

		require.NoError(t, gpuclaimtemplates.Upsert(s, ws, desired, 2*time.Second))
		assert.Equal(t, 1, writes)

		writes = 0

		require.NoError(t, gpuclaimtemplates.Upsert(s, ws, desired.DeepCopy(), 2*time.Second))
		assert.Zero(t, writes, "steady-state Upsert must emit zero writes")
	})

	t.Run("rejects foreign-owned and terminating templates", func(t *testing.T) {
		t.Parallel()

		ws := ws.DeepCopy()
		scheme := newTestScheme(t)
		foreign := &resourcev1.ResourceClaimTemplate{
			Name:      "ws-gpu-foreign",
			Namespace: testNamespace,
		}
		now := metav1.Now()
		terminating := &resourcev1.ResourceClaimTemplate{
			Name:              "ws-gpu-term",
			Namespace:         testNamespace,
			DeletionTimestamp: &now,
			Finalizers:        []string{"example.com/hold"},
			OwnerReferences:   []metav1.OwnerReference{ownerRef},
		}
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, foreign, terminating).Build()
		s := reconcilex.NewSession(context.Background(), reconcilex.NewKube(cl, reconcilex.WithScheme(scheme)))

		err := gpuclaimtemplates.Upsert(s, ws, &resourcev1.ResourceClaimTemplate{
			Name:      foreign.Name,
			Namespace: testNamespace,
		}, 2*time.Second)
		ce, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, gpuclaimtemplates.ReasonConflict, ce.Reason)
		assert.Zero(t, ce.RequeueAfter)

		err = gpuclaimtemplates.Upsert(s, ws, &resourcev1.ResourceClaimTemplate{
			Name:      terminating.Name,
			Namespace: testNamespace,
		}, 2*time.Second)
		ce, ok = stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, gpuclaimtemplates.ReasonConflict, ce.Reason)
		assert.Equal(t, 2*time.Second, ce.RequeueAfter)
	})

	// ROOT CAUSE:
	// A second cache miss after AlreadyExists hid conflicting templates.
	// A live read distinguishes foreign ownership from a vanished template.
	t.Run("verifies ownership via live reader when Create hits AlreadyExists with stale cache", func(t *testing.T) {
		t.Parallel()

		ws := ws.DeepCopy()
		scheme := newTestScheme(t)
		foreign := &resourcev1.ResourceClaimTemplate{
			Name:      "ws-gpu-race",
			Namespace: testNamespace,
		}
		// Cache does not yet have foreign, while live APIReader does.
		cachedBase := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws).Build()
		live := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, foreign).Build()
		cl := interceptor.NewClient(cachedBase, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				return apierrors.NewAlreadyExists(schema.GroupResource{Group: "resource.k8s.io", Resource: "resourceclaimtemplates"}, obj.GetName())
			},
		})
		s := reconcilex.NewSession(context.Background(), reconcilex.NewKube(cl, reconcilex.WithLiveReader(live), reconcilex.WithScheme(scheme)))

		err := gpuclaimtemplates.Upsert(s, ws, &resourcev1.ResourceClaimTemplate{
			Name:            foreign.Name,
			Namespace:       testNamespace,
			OwnerReferences: []metav1.OwnerReference{ownerRef},
		}, 2*time.Second)
		ce, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, gpuclaimtemplates.ReasonConflict, ce.Reason)
		assert.Zero(t, ce.RequeueAfter)
	})

	t.Run("requeues when template disappears between AlreadyExists and live re-fetch", func(t *testing.T) {
		t.Parallel()

		ws := ws.DeepCopy()
		scheme := newTestScheme(t)
		empty := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws).Build()
		cl := interceptor.NewClient(empty, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				return apierrors.NewAlreadyExists(schema.GroupResource{Group: "resource.k8s.io", Resource: "resourceclaimtemplates"}, obj.GetName())
			},
		})
		s := reconcilex.NewSession(context.Background(), reconcilex.NewKube(cl, reconcilex.WithLiveReader(empty), reconcilex.WithScheme(scheme)))

		err := gpuclaimtemplates.Upsert(s, ws, &resourcev1.ResourceClaimTemplate{
			Name:            "ws-gpu-vanished",
			Namespace:       testNamespace,
			OwnerReferences: []metav1.OwnerReference{ownerRef},
		}, 2*time.Second)
		ce, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, gpuclaimtemplates.ReasonConflict, ce.Reason)
		assert.Equal(t, 2*time.Second, ce.RequeueAfter)
	})
}

func TestDeleteSupersededOf(t *testing.T) {
	t.Parallel()

	ws := &workspacesv1alpha1.Workspace{
		Name:      "ws-gpu",
		Namespace: testNamespace,
		UID:       "ws-gpu-uid",
	}
	ownerRef := *metav1.NewControllerRef(ws, workspacesv1alpha1.GroupVersion.WithKind("Workspace"))

	t.Run("deletes owned superseded templates while preserving active and foreign templates", func(t *testing.T) {
		t.Parallel()

		ws := ws.DeepCopy()
		scheme := newTestScheme(t)
		active := &resourcev1.ResourceClaimTemplate{
			Name:            "ws-gpu-active",
			Namespace:       testNamespace,
			OwnerReferences: []metav1.OwnerReference{ownerRef},
			Labels:          map[string]string{workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name},
		}
		stale := &resourcev1.ResourceClaimTemplate{
			Name:            "ws-gpu-old",
			Namespace:       testNamespace,
			OwnerReferences: []metav1.OwnerReference{ownerRef},
			Labels:          map[string]string{workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name},
		}
		foreign := &resourcev1.ResourceClaimTemplate{
			Name:      "ws-gpu-foreign",
			Namespace: testNamespace,
			Labels:    map[string]string{workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name},
		}
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, active, stale, foreign).Build()
		s := reconcilex.NewSession(context.Background(), reconcilex.NewKube(cl, reconcilex.WithScheme(scheme)))

		require.NoError(t, gpuclaimtemplates.DeleteSupersededOf(s, ws, active.Name))

		gotActive, err := gpuclaimtemplates.FindOne(s, testNamespace, active.Name)
		require.NoError(t, err)
		assert.NotNil(t, gotActive)

		gotStale, err := gpuclaimtemplates.FindOne(s, testNamespace, stale.Name)
		require.NoError(t, err)
		assert.Nil(t, gotStale)

		gotForeign, err := gpuclaimtemplates.FindOne(s, testNamespace, foreign.Name)
		require.NoError(t, err)
		assert.NotNil(t, gotForeign)
	})

	t.Run("no-ops when resource.k8s.io/v1 is not registered in scheme", func(t *testing.T) {
		t.Parallel()

		ws := ws.DeepCopy()
		scheme := runtime.NewScheme()
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws).Build()
		s := reconcilex.NewSession(context.Background(), reconcilex.NewKube(cl, reconcilex.WithScheme(scheme)))

		require.NoError(t, gpuclaimtemplates.DeleteSupersededOf(s, ws, ""))
	})
}
