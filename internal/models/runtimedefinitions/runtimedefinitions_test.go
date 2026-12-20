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

package runtimedefinitions_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/runtimedefinitions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

func TestFindAll(t *testing.T) {
	t.Parallel()

	t.Run("lists RuntimeDefinitions from cached client", func(t *testing.T) {
		t.Parallel()

		scheme := runtime.NewScheme()
		require.NoError(t, configsv1alpha1.AddToScheme(scheme))

		cachedClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(
				&configsv1alpha1.RuntimeDefinition{
					Name: "def-a",
				},
				&configsv1alpha1.RuntimeDefinition{
					Name: "def-b",
				},
			).
			Build()
		liveClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(&configsv1alpha1.RuntimeDefinition{
				Name: "live-only",
			}).
			Build()

		session := reconcilex.NewSession(
			t.Context(),
			reconcilex.NewKube(cachedClient, reconcilex.WithLiveReader(liveClient)),
		)

		defs, err := runtimedefinitions.FindAll(session)
		require.NoError(t, err)
		require.Len(t, defs, 2)
		assert.ElementsMatch(t, []string{"def-a", "def-b"}, []string{defs[0].Name, defs[1].Name})
	})

	t.Run("returns nil without error when session or client is nil or CRD is unregistered", func(t *testing.T) {
		t.Parallel()

		defs, err := runtimedefinitions.FindAll(nil)
		require.NoError(t, err)
		assert.Nil(t, defs)

		nilClientSession := reconcilex.NewSession(t.Context(), reconcilex.NewKube(nil))
		defs, err = runtimedefinitions.FindAll(nilClientSession)
		require.NoError(t, err)
		assert.Nil(t, defs)

		// Scheme without RuntimeDefinition triggers runtime.IsNotRegisteredError.
		emptyScheme := runtime.NewScheme()
		unregisteredClient := fake.NewClientBuilder().WithScheme(emptyScheme).Build()
		unregisteredSession := reconcilex.NewSession(t.Context(), reconcilex.NewKube(unregisteredClient))

		defs, err = runtimedefinitions.FindAll(unregisteredSession)
		require.NoError(t, err)
		assert.Nil(t, defs)

		// meta.NoKindMatchError also returns nil without error.
		scheme := runtime.NewScheme()
		require.NoError(t, configsv1alpha1.AddToScheme(scheme))

		noMatchClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithInterceptorFuncs(interceptor.Funcs{
				List: func(_ context.Context, _ client.WithWatch, _ client.ObjectList, _ ...client.ListOption) error {
					return &meta.NoKindMatchError{
						GroupKind: schema.GroupKind{
							Group: configsv1alpha1.GroupVersion.Group,
							Kind:  "RuntimeDefinition",
						},
					}
				},
			}).
			Build()
		noMatchSession := reconcilex.NewSession(t.Context(), reconcilex.NewKube(noMatchClient))

		defs, err = runtimedefinitions.FindAll(noMatchSession)
		require.NoError(t, err)
		assert.Nil(t, defs)
	})

	t.Run("propagates unexpected API errors", func(t *testing.T) {
		t.Parallel()

		scheme := runtime.NewScheme()
		require.NoError(t, configsv1alpha1.AddToScheme(scheme))

		boom := errors.New("apiserver down")
		errClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithInterceptorFuncs(interceptor.Funcs{
				List: func(_ context.Context, _ client.WithWatch, _ client.ObjectList, _ ...client.ListOption) error {
					return boom
				},
			}).
			Build()
		session := reconcilex.NewSession(t.Context(), reconcilex.NewKube(errClient))

		defs, err := runtimedefinitions.FindAll(session)
		assert.Nil(t, defs)
		require.ErrorIs(t, err, boom)
	})
}
