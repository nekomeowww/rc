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

package credentialctrl_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	credentialctrl "github.com/nekomeowww/rc/internal/controllers/configs/credential"
	"github.com/nekomeowww/rc/internal/controllers/configs/secretsready"
	configobj "github.com/nekomeowww/rc/internal/objects/configs"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	testNamespace  = "development"
	testSecretName = "git-http"
	testSecretKey  = "token"
)

func newBearerCredential() *configsv1alpha1.Credential {
	return &configsv1alpha1.Credential{
		Name:       "git-token",
		Namespace:  testNamespace,
		Generation: 1,
		Spec: configsv1alpha1.CredentialSpec{
			Type: configsv1alpha1.CredentialTypeHTTPBearerToken,
			HTTPBearerToken: &configsv1alpha1.HTTPBearerTokenCredential{
				TokenRef: configsv1alpha1.SecretKeyReference{
					Name: testSecretName,
					Key:  testSecretKey,
				},
			},
		},
	}
}

func newSecret(labels map[string]string, keys ...string) *corev1.Secret {
	secret := &corev1.Secret{
		Name:      testSecretName,
		Namespace: testNamespace,
		Labels:    labels,
		Data:      map[string][]byte{},
	}
	for _, key := range keys {
		secret.Data[key] = []byte("value")
	}

	return secret
}

func cacheLabel() map[string]string {
	return map[string]string{metadata.LabelSecretConsumer: configobj.SecretConsumerCredentials}
}

type fixture struct {
	t      *testing.T
	client client.WithWatch
	cached *k8stest.CallCounter
	live   *k8stest.CallCounter
	r      *credentialctrl.Reconciler
	key    client.ObjectKey
}

func newFixture(t *testing.T, objs ...client.Object) *fixture {
	t.Helper()

	credential := newBearerCredential()
	base := k8stest.NewFakeClient(t, append([]client.Object{credential}, objs...)...)
	cached := k8stest.NewCallCounter()
	live := k8stest.NewCallCounter()

	r, err := credentialctrl.New(reconcilex.NewKube(
		cached.Wrap(base),
		reconcilex.WithLiveReader(live.Wrap(base)),
		reconcilex.WithScheme(base.Scheme()),
	), reconcilex.WithClock(clocktesting.NewFakePassiveClock(time.Now())))
	require.NoError(t, err)

	return &fixture{
		t:      t,
		client: base,
		cached: cached,
		live:   live,
		r:      r,
		key:    client.ObjectKeyFromObject(credential),
	}
}

// reconcilerRejectingSecretPatch returns a Credential reconciler over the
// fixture's objects whose Secret patches fail with err.
func (f *fixture) reconcilerRejectingSecretPatch(err error) *credentialctrl.Reconciler {
	f.t.Helper()

	r, newErr := credentialctrl.New(reconcilex.NewKube(
		interceptor.NewClient(f.client, interceptor.Funcs{
			Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
				if _, ok := obj.(*corev1.Secret); ok {
					return err
				}

				return c.Patch(ctx, obj, patch, opts...)
			},
		}),
		reconcilex.WithLiveReader(f.client),
		reconcilex.WithScheme(f.client.Scheme()),
	), reconcilex.WithClock(clocktesting.NewFakePassiveClock(time.Now())))
	require.NoError(f.t, newErr)

	return r
}

func (f *fixture) reconcile() reconcile.Result {
	f.t.Helper()

	res, err := f.r.Reconcile(f.t.Context(), reconcile.Request{NamespacedName: f.key})
	require.NoError(f.t, err)

	return res
}

func (f *fixture) condition(condType string) *metav1.Condition {
	f.t.Helper()

	got := new(configsv1alpha1.Credential)
	require.NoError(f.t, f.client.Get(f.t.Context(), f.key, got))

	return meta.FindStatusCondition(got.Status.Conditions, condType)
}

func (f *fixture) secret() *corev1.Secret {
	f.t.Helper()

	got := new(corev1.Secret)
	require.NoError(f.t, f.client.Get(f.t.Context(), client.ObjectKey{Namespace: testNamespace, Name: testSecretName}, got))

	return got
}

func TestTable(t *testing.T) {
	t.Parallel()

	t.Run("passes the phase table check", func(t *testing.T) {
		t.Parallel()

		table, err := credentialctrl.NewController()
		require.NoError(t, err)
		require.NoError(t, table.Validate())
	})
}

func TestSecretsReady(t *testing.T) {
	t.Parallel()

	t.Run("is True when the labeled Secret holds the key", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t, newSecret(cacheLabel(), testSecretKey))
		res := f.reconcile()

		assert.Zero(t, res.RequeueAfter)

		cond := f.condition(configsv1alpha1.CredentialConditionSecretsReady)
		require.NotNil(t, cond)
		assert.Equal(t, metav1.ConditionTrue, cond.Status)
		assert.Equal(t, configsv1alpha1.CredentialReasonSecretsFound, cond.Reason)

		ready := f.condition(configsv1alpha1.CredentialConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionTrue, ready.Status)
		assert.Equal(t, configsv1alpha1.CredentialReasonReady, ready.Reason)
	})

	t.Run("reports a missing Secret and rechecks it later", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t)
		res := f.reconcile()

		assert.Equal(t, secretsready.MissingSecretRecheck, res.RequeueAfter)

		cond := f.condition(configsv1alpha1.CredentialConditionSecretsReady)
		require.NotNil(t, cond)
		assert.Equal(t, metav1.ConditionFalse, cond.Status)
		assert.Equal(t, configsv1alpha1.CredentialReasonSecretNotFound, cond.Reason)
		assert.Contains(t, cond.Message, testSecretName)

		ready := f.condition(configsv1alpha1.CredentialConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, configsv1alpha1.CredentialReasonSecretNotFound, ready.Reason, "Ready copies the first unhealthy condition")
	})

	t.Run("reports a Secret without the referenced key", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t, newSecret(cacheLabel(), "other"))
		res := f.reconcile()

		assert.Zero(t, res.RequeueAfter, "a Secret update wakes the Credential through the watch")

		cond := f.condition(configsv1alpha1.CredentialConditionSecretsReady)
		require.NotNil(t, cond)
		assert.Equal(t, metav1.ConditionFalse, cond.Status)
		assert.Equal(t, configsv1alpha1.CredentialReasonSecretKeyNotFound, cond.Reason)
		assert.Zero(t, f.live.Snapshot().Reads(), "a Secret in the cache needs no uncached read")
	})

	t.Run("labels an unlabeled Secret and becomes True on the next pass", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t, newSecret(map[string]string{"app": "demo"}, testSecretKey))
		f.reconcile()

		cond := f.condition(configsv1alpha1.CredentialConditionSecretsReady)
		require.NotNil(t, cond)
		assert.Equal(t, metav1.ConditionFalse, cond.Status)
		assert.Equal(t, configsv1alpha1.CredentialReasonSecretLabeled, cond.Reason)
		assert.Equal(t, map[string]string{
			"app":                        "demo",
			metadata.LabelSecretConsumer: configobj.SecretConsumerCredentials,
		}, f.secret().Labels, "keep the user's labels")

		f.reconcile()

		cond = f.condition(configsv1alpha1.CredentialConditionSecretsReady)
		require.NotNil(t, cond)
		assert.Equal(t, metav1.ConditionTrue, cond.Status)
	})

	// ROOT CAUSE:
	//
	// The SecretsReady phase returned reconcilex.Fail when the cache label
	// patch failed, for any error. A Secret that can never be labeled, such as
	// one an admission policy protects, then failed every pass with backoff
	// instead of reporting a lasting unhealthy condition.
	//
	// A Forbidden or Invalid patch is now an unhealthy SecretNotLabeled
	// observation with a timed recheck; transient errors still fail the pass.
	t.Run("reports a Secret it cannot label and rechecks it later", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t, newSecret(nil, testSecretKey))
		r := f.reconcilerRejectingSecretPatch(apierrors.NewForbidden(corev1.Resource("secrets"), testSecretName, errors.New("denied by admission policy")))

		res, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: f.key})
		require.NoError(t, err, "a lasting label rejection is an unhealthy observation, not a failed pass")
		assert.Equal(t, secretsready.MissingSecretRecheck, res.RequeueAfter)

		cond := f.condition(configsv1alpha1.CredentialConditionSecretsReady)
		require.NotNil(t, cond)
		assert.Equal(t, metav1.ConditionFalse, cond.Status)
		assert.Equal(t, configsv1alpha1.CredentialReasonSecretNotLabeled, cond.Reason)
	})

	t.Run("fails the pass on a transient label patch error", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t, newSecret(nil, testSecretKey))
		r := f.reconcilerRejectingSecretPatch(apierrors.NewServiceUnavailable("API server is restarting"))

		_, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: f.key})
		require.Error(t, err, "a transient error is retried with backoff")
	})

	t.Run("keeps a label value another consumer set", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t, newSecret(map[string]string{metadata.LabelSecretConsumer: "needy"}, testSecretKey))
		f.reconcile()

		assert.Equal(t, "needy", f.secret().Labels[metadata.LabelSecretConsumer])

		cond := f.condition(configsv1alpha1.CredentialConditionSecretsReady)
		require.NotNil(t, cond)
		assert.Equal(t, metav1.ConditionTrue, cond.Status)
	})
}

func TestCallBudget(t *testing.T) {
	t.Parallel()

	t.Run("a Ready Credential makes no writes, no uncached reads, and no requeue", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t, newSecret(cacheLabel(), testSecretKey))
		f.reconcile()
		f.cached.Reset()
		f.live.Reset()

		res := f.reconcile()

		assert.Zero(t, res.RequeueAfter)

		cached := f.cached.Snapshot()
		assert.Zero(t, cached.ObjectWrites())
		assert.Zero(t, cached.StatusWrites())
		assert.Equal(t, int64(2), cached.Gets, "one Credential and one Secret read from the cache")
		assert.Zero(t, cached.Lists)
		assert.Zero(t, f.live.Snapshot().Reads())
	})

	t.Run("a Credential waiting for a missing Secret makes one uncached read per recheck", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t)
		f.reconcile()
		f.cached.Reset()
		f.live.Reset()

		res := f.reconcile()

		assert.Equal(t, time.Minute, res.RequeueAfter)
		assert.Zero(t, f.cached.Snapshot().ObjectWrites())
		assert.Zero(t, f.cached.Snapshot().StatusWrites(), "the unchanged condition is not written again")
		assert.Equal(t, int64(1), f.live.Snapshot().Gets)
	})
}
