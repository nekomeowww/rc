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
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	testConfigMapName = "cfg"
	testSecretName    = "creds"
	testAbsentKey     = "absent"
	testProfileKey    = "profile.yaml"
	testTokenKey      = "token"
)

func TestReadConfigMapAndSecretKeys(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))

	cm := &corev1.ConfigMap{
		Name:      testConfigMapName,
		Namespace: testNamespace,
		Data: map[string]string{
			testProfileKey: "actor: default",
		},
	}
	secret := &corev1.Secret{
		Name:      testSecretName,
		Namespace: testNamespace,
		Data: map[string][]byte{
			testTokenKey: []byte("s3cr3t"),
		},
	}

	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cm, secret).Build()
	kube := reconcilex.NewKube(kubeClient)

	t.Run("reads existing ConfigMap and Secret keys", func(t *testing.T) {
		t.Parallel()

		val, found, err := kube.ReadConfigMapKey(t.Context(), testNamespace, &corev1.ConfigMapKeySelector{
			Name: testConfigMapName,
			Key:  testProfileKey,
		})
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, "actor: default", val)

		secVal, found, err := kube.ReadSecretKey(t.Context(), testNamespace, &corev1.SecretKeySelector{
			Name: testSecretName,
			Key:  testTokenKey,
		})
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, []byte("s3cr3t"), secVal)
	})

	t.Run("returns NotFound or ErrKeyNotFound for required refs and nil for optional refs", func(t *testing.T) {
		t.Parallel()

		optionalTrue := true

		_, found, err := kube.ReadConfigMapKey(t.Context(), testNamespace, &corev1.ConfigMapKeySelector{
			Name:     testMissingName,
			Key:      "k",
			Optional: &optionalTrue,
		})
		require.NoError(t, err)
		assert.False(t, found)

		_, _, err = kube.ReadConfigMapKey(t.Context(), testNamespace, &corev1.ConfigMapKeySelector{
			Name: testMissingName,
			Key:  "k",
		})
		require.Error(t, err)
		assert.True(t, apierrors.IsNotFound(err))

		_, found, err = kube.ReadConfigMapKey(t.Context(), testNamespace, &corev1.ConfigMapKeySelector{
			Name:     testConfigMapName,
			Key:      testAbsentKey,
			Optional: &optionalTrue,
		})
		require.NoError(t, err)
		assert.False(t, found)

		_, _, err = kube.ReadConfigMapKey(t.Context(), testNamespace, &corev1.ConfigMapKeySelector{
			Name: testConfigMapName,
			Key:  testAbsentKey,
		})
		require.ErrorIs(t, err, reconcilex.ErrKeyNotFound)

		_, found, err = kube.ReadSecretKey(t.Context(), testNamespace, &corev1.SecretKeySelector{
			Name:     testSecretName,
			Key:      testAbsentKey,
			Optional: &optionalTrue,
		})
		require.NoError(t, err)
		assert.False(t, found)

		_, _, err = kube.ReadSecretKey(t.Context(), testNamespace, &corev1.SecretKeySelector{
			Name: testSecretName,
			Key:  testAbsentKey,
		})
		require.ErrorIs(t, err, reconcilex.ErrKeyNotFound)

		_, found, err = kube.ReadSecretKey(t.Context(), testNamespace, &corev1.SecretKeySelector{
			Name:     testMissingName,
			Key:      testTokenKey,
			Optional: &optionalTrue,
		})
		require.NoError(t, err)
		assert.False(t, found)

		_, _, err = kube.ReadSecretKey(t.Context(), testNamespace, &corev1.SecretKeySelector{
			Name: testMissingName,
			Key:  testTokenKey,
		})
		require.Error(t, err)
		assert.True(t, apierrors.IsNotFound(err))
	})

	t.Run("rejects nil selectors", func(t *testing.T) {
		t.Parallel()

		val, found, err := kube.ReadConfigMapKey(t.Context(), testNamespace, nil)
		require.Error(t, err)
		assert.Empty(t, val)
		assert.False(t, found)
		assert.Contains(t, err.Error(), "configMapKeyRef is nil")

		secVal, found, err := kube.ReadSecretKey(t.Context(), testNamespace, nil)
		require.Error(t, err)
		assert.Nil(t, secVal)
		assert.False(t, found)
		assert.Contains(t, err.Error(), "secretKeyRef is nil")
	})

	t.Run("returns non-NotFound errors even when optional", func(t *testing.T) {
		t.Parallel()

		getErr := errors.New("connection refused")
		errClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithInterceptorFuncs(interceptor.Funcs{
				Get: func(_ context.Context, _ client.WithWatch, _ client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
					return getErr
				},
			}).
			Build()
		errKube := reconcilex.NewKube(errClient)
		optionalTrue := true

		_, found, err := errKube.ReadConfigMapKey(t.Context(), testNamespace, &corev1.ConfigMapKeySelector{
			Name:     testConfigMapName,
			Key:      testProfileKey,
			Optional: &optionalTrue,
		})
		require.ErrorIs(t, err, getErr)
		assert.False(t, found)

		_, found, err = errKube.ReadSecretKey(t.Context(), testNamespace, &corev1.SecretKeySelector{
			Name:     testSecretName,
			Key:      testTokenKey,
			Optional: &optionalTrue,
		})
		require.ErrorIs(t, err, getErr)
		assert.False(t, found)
	})

	t.Run("Scope delegates ReadConfigMapKey and ReadSecretKey using object namespace", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Name:      testDemoName,
			Namespace: testNamespace,
		}
		scope, err := reconcilex.NewScope(pod, kube)
		require.NoError(t, err)

		val, found, err := scope.ReadConfigMapKey(t.Context(), &corev1.ConfigMapKeySelector{
			Name: testConfigMapName,
			Key:  testProfileKey,
		})
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, "actor: default", val)

		secVal, found, err := scope.ReadSecretKey(t.Context(), &corev1.SecretKeySelector{
			Name: testSecretName,
			Key:  testTokenKey,
		})
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, []byte("s3cr3t"), secVal)
	})
}
