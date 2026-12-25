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

package secretsready_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	"github.com/nekomeowww/rc/internal/controllers/configs/secretsready"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex/reconcilextest"
)

const (
	testNamespace  = "default"
	testSecretName = "git-token"
	testSecretKey  = "token"
)

// newTestState builds the pass state of a Credential that references the
// key testSecretKey of the Secret testSecretName, over a fake client that
// holds objs.
func newTestState(t *testing.T, objs ...client.Object) (*secretsready.State[*configsv1alpha1.Credential], client.Client) {
	t.Helper()

	cred := &configsv1alpha1.Credential{Namespace: testNamespace, Name: "git"}
	kubeClient := k8stest.NewFakeClient(t, append([]client.Object{cred.DeepCopy()}, objs...)...)
	refs := []configsv1alpha1.SecretKeyReference{{Name: testSecretName, Key: testSecretKey}}

	state, err := secretsready.NewState(func(*configsv1alpha1.Credential) []configsv1alpha1.SecretKeyReference { return refs })(
		reconcilextest.NewPassFromClient(t, kubeClient, cred))
	require.NoError(t, err)

	return state, kubeClient
}

func newTestPhase(t *testing.T) *secretsready.Phase[*configsv1alpha1.Credential] {
	t.Helper()

	phase, err := secretsready.NewPhase[*configsv1alpha1.Credential]()(secretsready.NewPhaseParams{})
	require.NoError(t, err)

	return phase
}

func TestPhase(t *testing.T) {
	t.Parallel()

	t.Run("reports a Secret that is still missing", func(t *testing.T) {
		t.Parallel()

		phase := newTestPhase(t)
		state, _ := newTestState(t)

		observed, err := phase.Observe(state)
		require.NoError(t, err)
		assert.Equal(t, configsv1alpha1.CredentialReasonSecretNotFound, observed.Reason())

		observed, err = phase.Act(state)
		require.NoError(t, err)
		assert.Equal(t, configsv1alpha1.CredentialReasonSecretNotFound, observed.Reason())
	})

	// ROOT CAUSE:
	//
	// The missing-Secret test checked only that Observe and Act both report
	// SecretNotFound, so an Act that skipped its live lookup and returned the
	// cached observation passed it too. Such an Act would never find, or
	// label, an unlabeled Secret that a label-filtered cache hides.
	//
	// The test now creates the Secret after Observe, where only the live
	// lookup of Act can find it, and checks that Act labels it.
	t.Run("labels a Secret that the cache missed after looking for it again", func(t *testing.T) {
		t.Parallel()

		phase := newTestPhase(t)
		state, kubeClient := newTestState(t)

		observed, err := phase.Observe(state)
		require.NoError(t, err)
		assert.Equal(t, configsv1alpha1.CredentialReasonSecretNotFound, observed.Reason())

		secret := &corev1.Secret{
			Namespace: testNamespace,
			Name:      testSecretName,
			Data:      map[string][]byte{testSecretKey: []byte("value")},
		}
		require.NoError(t, kubeClient.Create(t.Context(), secret))

		observed, err = phase.Act(state)
		require.NoError(t, err)
		assert.Equal(t, configsv1alpha1.CredentialReasonSecretLabeled, observed.Reason())

		var labeled corev1.Secret
		require.NoError(t, kubeClient.Get(t.Context(), client.ObjectKeyFromObject(secret), &labeled))
		assert.Contains(t, labeled.Labels, metadata.LabelSecretConsumer)
	})

	t.Run("labels a referenced Secret that has no cache label", func(t *testing.T) {
		t.Parallel()

		phase := newTestPhase(t)
		secret := &corev1.Secret{
			Namespace: testNamespace,
			Name:      testSecretName,
			Data:      map[string][]byte{testSecretKey: []byte("value")},
		}
		state, kubeClient := newTestState(t, secret)

		observed, err := phase.Observe(state)
		require.NoError(t, err)
		assert.Equal(t, configsv1alpha1.CredentialReasonSecretNotLabeled, observed.Reason())

		observed, err = phase.Act(state)
		require.NoError(t, err)
		assert.Equal(t, configsv1alpha1.CredentialReasonSecretLabeled, observed.Reason())

		var labeled corev1.Secret
		require.NoError(t, kubeClient.Get(t.Context(), client.ObjectKeyFromObject(secret), &labeled))
		assert.Contains(t, labeled.Labels, metadata.LabelSecretConsumer)
	})
}
