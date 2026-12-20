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

package dataplanesecrets_test

import (
	"context"
	stderrors "errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/dataplanesecrets"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	testNamespace  = "team-a"
	testSecretName = "custom-token"
)

func newTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()

	s := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(s))
	require.NoError(t, workspacesv1alpha1.AddToScheme(s))

	return s
}

func TestValidateExternal(t *testing.T) {
	t.Parallel()

	t.Run("requeues when secret is nil", func(t *testing.T) {
		t.Parallel()

		err := dataplanesecrets.ValidateExternal(nil, testSecretName, "", 2*time.Second)
		ce, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonAccessTokenNotFound, ce.Reason)
		assert.Equal(t, 2*time.Second, ce.RequeueAfter)
	})

	t.Run("requeues when key is missing or token is too short", func(t *testing.T) {
		t.Parallel()

		secret := &corev1.Secret{
			Name:      testSecretName,
			Namespace: testNamespace,
			Data:      map[string][]byte{"other": []byte("value")},
		}
		err := dataplanesecrets.ValidateExternal(secret, testSecretName, "", 2*time.Second)
		ce, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonAccessTokenNotFound, ce.Reason)

		secret.Data[dataplanesecrets.DefaultTokenKey] = []byte("short")
		err = dataplanesecrets.ValidateExternal(secret, testSecretName, "", 2*time.Second)
		ce, ok = stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonInvalidAccessToken, ce.Reason)
	})

	t.Run("accepts valid token under default or custom key", func(t *testing.T) {
		t.Parallel()

		secret := &corev1.Secret{
			Name:      testSecretName,
			Namespace: testNamespace,
			Data: map[string][]byte{
				"bearer": []byte(strings.Repeat("a", dataplanesecrets.MinTokenSize)),
			},
		}
		require.NoError(t, dataplanesecrets.ValidateExternal(secret, testSecretName, "bearer", 2*time.Second))
	})
}

func TestUpsertGenerated(t *testing.T) {
	t.Parallel()

	ws := &workspacesv1alpha1.Workspace{
		Name:      "ws-1",
		Namespace: testNamespace,
		UID:       "ws-1-uid",
	}

	t.Run("creates token once and emits zero writes on steady-state repeat", func(t *testing.T) {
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
			Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				writes++
				return c.Update(ctx, obj, opts...)
			},
		})
		s := reconcilex.NewSession(context.Background(), reconcilex.NewKube(cl, reconcilex.WithScheme(scheme)))

		name, err := dataplanesecrets.UpsertGenerated(s, ws)
		require.NoError(t, err)
		assert.Equal(t, dataplanesecrets.Name(ws.Name), name)
		assert.Equal(t, 1, writes)

		stored, err := dataplanesecrets.FindOne(s, testNamespace, name)
		require.NoError(t, err)
		require.NotNil(t, stored)
		assert.True(t, metav1.IsControlledBy(stored, ws))
		firstToken := string(stored.Data[dataplanesecrets.DefaultTokenKey])
		assert.GreaterOrEqual(t, len(firstToken), dataplanesecrets.MinTokenSize)

		writes = 0
		name2, err := dataplanesecrets.UpsertGenerated(s, ws)
		require.NoError(t, err)
		assert.Equal(t, name, name2)
		assert.Zero(t, writes, "steady-state UpsertGenerated must emit zero writes")

		stored2, err := dataplanesecrets.FindOne(s, testNamespace, name)
		require.NoError(t, err)
		assert.Equal(t, firstToken, string(stored2.Data[dataplanesecrets.DefaultTokenKey]))
	})

	t.Run("regenerates token when owned existing secret has a short token", func(t *testing.T) {
		t.Parallel()

		ws := ws.DeepCopy()
		scheme := newTestScheme(t)
		ownerRef := *metav1.NewControllerRef(ws, workspacesv1alpha1.GroupVersion.WithKind("Workspace"))
		existing := &corev1.Secret{
			Name:            dataplanesecrets.Name(ws.Name),
			Namespace:       testNamespace,
			OwnerReferences: []metav1.OwnerReference{ownerRef},
			Data:            map[string][]byte{dataplanesecrets.DefaultTokenKey: []byte("tiny")},
		}
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, existing).Build()
		s := reconcilex.NewSession(context.Background(), reconcilex.NewKube(cl, reconcilex.WithScheme(scheme)))

		name, err := dataplanesecrets.UpsertGenerated(s, ws)
		require.NoError(t, err)

		stored, err := dataplanesecrets.FindOne(s, testNamespace, name)
		require.NoError(t, err)
		require.NotNil(t, stored)
		assert.GreaterOrEqual(t, len(stored.Data[dataplanesecrets.DefaultTokenKey]), dataplanesecrets.MinTokenSize)
		assert.True(t, metav1.IsControlledBy(stored, ws))
	})

	// ROOT CAUSE:
	// Token length and AlreadyExists could both bypass ownership checks.
	// Validate the controller on both cached and live reads before reuse.
	t.Run("rejects foreign-owned secrets on cached read and AlreadyExists race", func(t *testing.T) {
		t.Parallel()

		ws := ws.DeepCopy()
		scheme := newTestScheme(t)
		foreign := &corev1.Secret{
			Name:      dataplanesecrets.Name(ws.Name),
			Namespace: testNamespace,
			Data: map[string][]byte{
				dataplanesecrets.DefaultTokenKey: []byte(strings.Repeat("x", dataplanesecrets.MinTokenSize)),
			},
		}

		// Cached read rejects unowned/foreign secret even with valid-length token.
		clCached := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, foreign).Build()
		sCached := reconcilex.NewSession(context.Background(), reconcilex.NewKube(clCached, reconcilex.WithLiveReader(clCached), reconcilex.WithScheme(scheme)))

		_, err := dataplanesecrets.UpsertGenerated(sCached, ws)
		ce, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonInvalidAccessToken, ce.Reason)
		assert.Zero(t, ce.RequeueAfter)

		short := foreign.DeepCopy()
		short.Data[dataplanesecrets.DefaultTokenKey] = []byte("tiny")
		shortClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(short).Build()
		shortSession := reconcilex.NewSession(t.Context(), reconcilex.NewKube(shortClient, reconcilex.WithScheme(scheme)))
		_, err = dataplanesecrets.UpsertGenerated(shortSession, ws)
		require.ErrorAs(t, err, &ce)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonInvalidAccessToken, ce.Reason)

		// AlreadyExists with stale cache re-fetches live and rejects foreign secret.
		emptyCache := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws).Build()
		live := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, foreign.DeepCopy()).Build()
		clRace := interceptor.NewClient(emptyCache, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				return apierrors.NewAlreadyExists(schema.GroupResource{Resource: "secrets"}, obj.GetName())
			},
		})
		sRace := reconcilex.NewSession(context.Background(), reconcilex.NewKube(clRace, reconcilex.WithLiveReader(live), reconcilex.WithScheme(scheme)))

		_, err = dataplanesecrets.UpsertGenerated(sRace, ws)
		ce, ok = stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonInvalidAccessToken, ce.Reason)
	})
}
