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

package agentcredentialctrl_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	agentcredentialctrl "github.com/nekomeowww/rc/internal/controllers/configs/agentcredential"
	configobj "github.com/nekomeowww/rc/internal/objects/configs"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	testNamespace  = "development"
	testSecretName = "codex-auth"
	testSecretKey  = "auth.json"
)

func newAgentCredential() *configsv1alpha1.AgentCredential {
	return &configsv1alpha1.AgentCredential{
		Name:       "codex",
		Namespace:  testNamespace,
		Generation: 1,
		Spec: configsv1alpha1.AgentCredentialSpec{
			Agent: configsv1alpha1.AgentTypeCodex,
			SecretKeyRef: configsv1alpha1.SecretKeyReference{
				Name: testSecretName,
				Key:  testSecretKey,
			},
		},
	}
}

func newSecret(labels map[string]string) *corev1.Secret {
	return &corev1.Secret{
		Name:      testSecretName,
		Namespace: testNamespace,
		Labels:    labels,
		Data: map[string][]byte{
			testSecretKey: []byte("{}"),
		},
	}
}

func TestTable(t *testing.T) {
	t.Parallel()

	t.Run("passes the phase table check", func(t *testing.T) {
		t.Parallel()

		table, err := agentcredentialctrl.NewController()
		require.NoError(t, err)
		require.NoError(t, table.Validate())
	})
}

func TestSecretsReady(t *testing.T) {
	t.Parallel()

	run := func(t *testing.T, secret *corev1.Secret) (client.WithWatch, *agentcredentialctrl.Reconciler, *k8stest.CallCounter, *k8stest.CallCounter) {
		t.Helper()

		objs := []client.Object{newAgentCredential()}
		if secret != nil {
			objs = append(objs, secret)
		}

		base := k8stest.NewFakeClient(t, objs...)
		cached := k8stest.NewCallCounter()
		live := k8stest.NewCallCounter()

		r, err := agentcredentialctrl.New(reconcilex.NewKube(
			cached.Wrap(base),
			reconcilex.WithLiveReader(live.Wrap(base)),
			reconcilex.WithScheme(base.Scheme()),
		))
		require.NoError(t, err)

		return base, r, cached, live
	}
	key := client.ObjectKeyFromObject(newAgentCredential())
	readyOf := func(t *testing.T, c client.Client) *metav1.Condition {
		t.Helper()

		got := new(configsv1alpha1.AgentCredential)
		require.NoError(t, c.Get(t.Context(), key, got))

		return meta.FindStatusCondition(got.Status.Conditions, configsv1alpha1.CredentialConditionReady)
	}

	t.Run("labels the auth Secret and becomes Ready", func(t *testing.T) {
		t.Parallel()

		c, r, _, _ := run(t, newSecret(nil))

		for range 2 {
			_, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
		}

		secret := new(corev1.Secret)
		require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: testNamespace, Name: testSecretName}, secret))
		assert.Equal(t, configobj.SecretConsumerCredentials, secret.Labels[metadata.LabelSecretConsumer])

		ready := readyOf(t, c)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionTrue, ready.Status)
	})

	t.Run("reports a missing auth Secret on Ready", func(t *testing.T) {
		t.Parallel()

		c, r, _, _ := run(t, nil)

		_, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		ready := readyOf(t, c)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, configsv1alpha1.CredentialReasonSecretNotFound, ready.Reason)
	})

	t.Run("a Ready AgentCredential makes no writes, no uncached reads, and no requeue", func(t *testing.T) {
		t.Parallel()

		_, r, cached, live := run(t, newSecret(map[string]string{metadata.LabelSecretConsumer: configobj.SecretConsumerCredentials}))

		_, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		cached.Reset()
		live.Reset()

		res, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		assert.Zero(t, res.RequeueAfter)
		assert.Zero(t, cached.Snapshot().ObjectWrites())
		assert.Zero(t, cached.Snapshot().StatusWrites())
		assert.Equal(t, int64(2), cached.Snapshot().Gets)
		assert.Zero(t, live.Snapshot().Reads())
	})
}
