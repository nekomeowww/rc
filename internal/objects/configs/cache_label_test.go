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

package configs_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	configobj "github.com/nekomeowww/rc/internal/objects/configs"
)

const secretNamespace = "default"

func TestSecretCacheSelector(t *testing.T) {
	t.Parallel()

	t.Run("selects a Secret with the consumer key and any value", func(t *testing.T) {
		t.Parallel()

		assert.True(t, configobj.SecretCacheSelector().Matches(labels.Set{metadata.LabelSecretConsumer: "anything"}))
		assert.True(t, configobj.SecretCacheSelector().Matches(labels.Set{metadata.LabelSecretConsumer: ""}))
	})

	t.Run("rejects a Secret without the consumer key", func(t *testing.T) {
		t.Parallel()

		assert.False(t, configobj.SecretCacheSelector().Matches(labels.Set{appLabel: demoValue}))
	})
}

func TestWithCacheLabel(t *testing.T) {
	t.Parallel()

	t.Run("adds the consumer to a copy of the labels", func(t *testing.T) {
		t.Parallel()

		original := map[string]string{appLabel: demoValue}
		got := configobj.WithCacheLabel(original, configobj.SecretConsumerWorkspaces)

		assert.Equal(t, map[string]string{appLabel: demoValue, metadata.LabelSecretConsumer: configobj.SecretConsumerWorkspaces}, got)
		assert.Equal(t, map[string]string{appLabel: demoValue}, original)
	})

	t.Run("keeps the value another consumer set", func(t *testing.T) {
		t.Parallel()

		got := configobj.WithCacheLabel(map[string]string{metadata.LabelSecretConsumer: configobj.SecretConsumerCredentials}, configobj.SecretConsumerDevices)

		assert.Equal(t, configobj.SecretConsumerCredentials, got[metadata.LabelSecretConsumer])
	})
}

func TestLabelSecretForCache(t *testing.T) {
	t.Parallel()

	t.Run("patches only the label onto an unlabeled Secret", func(t *testing.T) {
		t.Parallel()

		secret := &corev1.Secret{
			Name:      plainName,
			Namespace: secretNamespace,
			Labels:    map[string]string{appLabel: demoValue},
			Data:      map[string][]byte{"token": []byte("value")},
		}
		c := fake.NewClientBuilder().WithObjects(secret).Build()

		live := new(corev1.Secret)
		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(secret), live))
		require.NoError(t, configobj.LabelSecretForCache(t.Context(), c, live, configobj.SecretConsumerWorkspaces))

		got := new(corev1.Secret)
		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(secret), got))
		assert.Equal(t, map[string]string{appLabel: demoValue, metadata.LabelSecretConsumer: configobj.SecretConsumerWorkspaces}, got.Labels)
		assert.Equal(t, []byte("value"), got.Data["token"])
	})

	t.Run("fails on a Secret changed since it was read", func(t *testing.T) {
		t.Parallel()

		secret := &corev1.Secret{Name: plainName, Namespace: secretNamespace}
		c := fake.NewClientBuilder().WithObjects(secret).Build()

		read := new(corev1.Secret)
		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(secret), read))

		changed := read.DeepCopy()
		changed.Data = map[string][]byte{"token": []byte("new")}
		require.NoError(t, c.Update(t.Context(), changed))

		require.Error(t, configobj.LabelSecretForCache(t.Context(), c, read, configobj.SecretConsumerWorkspaces))
	})

	t.Run("does not patch a labeled Secret", func(t *testing.T) {
		t.Parallel()

		secret := &corev1.Secret{Name: plainName, Namespace: secretNamespace, Labels: map[string]string{metadata.LabelSecretConsumer: "needy"}}

		// A nil client panics on any call, so this proves no request is made.
		require.NoError(t, configobj.LabelSecretForCache(t.Context(), nil, secret, configobj.SecretConsumerWorkspaces))
	})
}
