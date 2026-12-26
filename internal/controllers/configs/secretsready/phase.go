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

// Package secretsready is the SecretsReady phase that the Credential and
// AgentCredential controllers share: it reports whether the Secrets a kind
// references exist and hold their keys, and labels them for the rc Secret
// cache.
package secretsready

import (
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	configobj "github.com/nekomeowww/rc/internal/objects/configs"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// MissingSecretRecheck is how long a kind waits before it looks for a missing
// Secret again with an uncached read, or tries again to label a Secret whose
// label patch was refused.
//
// NOTICE: the manager may restrict its Secret cache to Secrets that carry
// metadata.LabelSecretConsumer. A Secret created later without that label
// then makes no watch event, so it is a system the controller cannot watch.
// Neither does an RBAC or admission policy fix that would let the label
// patch through. The recheck runs only while a referenced Secret is missing
// or cannot be labeled.
const MissingSecretRecheck = time.Minute

// State is the pass state of a kind whose only phase is SecretsReady: the
// Pass, the Secret keys the object references, and what Observe found.
type State[T client.Object] struct {
	*reconcilex.Pass[T]

	refs   []configsv1alpha1.SecretKeyReference
	review configobj.SecretReview
}

// NewState returns the NewState func of a kind whose referenced Secret keys
// come from refsOf.
func NewState[T client.Object](refsOf func(T) []configsv1alpha1.SecretKeyReference) func(*reconcilex.Pass[T]) (*State[T], error) {
	return func(p *reconcilex.Pass[T]) (*State[T], error) {
		return &State[T]{
			Pass: p,
			refs: refsOf(p.Object()),
		}, nil
	}
}

// Phase is the handler of the SecretsReady phase. Observe reads the
// referenced Secrets from the cache; Act labels the ones the cache label is
// missing from.
type Phase[T client.Object] struct{}

// NewPhaseParams are the dependencies of Phase: it has none.
type NewPhaseParams struct{}

// NewPhase returns the constructor of Phase.
func NewPhase[T client.Object]() func(NewPhaseParams) (*Phase[T], error) {
	return func(NewPhaseParams) (*Phase[T], error) {
		return &Phase[T]{}, nil
	}
}

func (p *Phase[T]) Observe(s *State[T]) (reconcilex.Observation, error) {
	secrets := make(map[string]*corev1.Secret)

	for _, name := range configobj.SecretNames(s.refs) {
		secret, err := s.Get[corev1.Secret](client.ObjectKey{Namespace: s.Object().GetNamespace(), Name: name})
		if err != nil {
			return reconcilex.Observation{}, err
		}

		if secret != nil {
			secrets[name] = secret
		}
	}

	s.review = configobj.ReviewSecrets(s.refs, secrets)

	return observe(s.review), nil
}

func observe(review configobj.SecretReview) reconcilex.Observation {
	switch {
	case len(review.Missing) > 0:
		return reconcilex.Unhealthy(configsv1alpha1.CredentialReasonSecretNotFound, "Referenced Secret %s does not exist", review.Missing[0])
	case len(review.MissingKeys) > 0:
		ref := review.MissingKeys[0]
		return reconcilex.Unhealthy(configsv1alpha1.CredentialReasonSecretKeyNotFound, "Referenced Secret %s has no key %s", ref.Name, ref.Key)
	case len(review.Unlabeled) > 0:
		return reconcilex.Unhealthy(configsv1alpha1.CredentialReasonSecretNotLabeled, "Referenced Secret %s has no label %s", review.Unlabeled[0].Name, metadata.LabelSecretConsumer)
	default:
		return reconcilex.Healthy(configsv1alpha1.CredentialReasonSecretsFound, "Every referenced Secret exists and holds its key")
	}
}

// Act adds the cache label to the referenced Secrets that lack it. A Secret
// missing from the cache may only be missing from a label-filtered cache, so
// it is read once from the API server.
func (p *Phase[T]) Act(state *State[T]) (reconcilex.Observation, error) {
	review := state.review

	if review.IsReady() {
		return reconcilex.Observation{}, nil
	}

	var labeled []string

	for _, secret := range review.Unlabeled {
		err := patchCacheLabel(state.Pass, secret)
		if err != nil {
			return labelFailure(state.Pass, secret.Name, err)
		}

		labeled = append(labeled, secret.Name)
	}

	var missing []string

	for _, name := range review.Missing {
		// NOTICE: uncached read. A label-filtered Secret cache cannot show a
		// Secret that has no label yet, so this read is the only way to find
		// it before labeling it. It runs only while the Secret is missing
		// from the cache, never in steady state.
		secret, err := state.GetLive[corev1.Secret](client.ObjectKey{Namespace: state.Object().GetNamespace(), Name: name})
		if err != nil {
			return reconcilex.Observation{}, err
		}

		switch {
		case secret == nil:
			missing = append(missing, name)
		case !configobj.HasCacheLabel(secret):
			err := patchCacheLabel(state.Pass, secret)
			if err != nil {
				return labelFailure(state.Pass, secret.Name, err)
			}

			labeled = append(labeled, secret.Name)
		}
	}

	if len(missing) > 0 {
		// NOTICE: see MissingSecretRecheck. A new unlabeled Secret makes no
		// event in a label-filtered cache.
		state.RequeueAt(state.Now().Add(MissingSecretRecheck))

		return reconcilex.Unhealthy(configsv1alpha1.CredentialReasonSecretNotFound, "Referenced Secret %s does not exist", missing[0]), nil
	}

	if len(labeled) > 0 {
		return reconcilex.Unhealthy(configsv1alpha1.CredentialReasonSecretLabeled, "Added label %s to Secret %s; waiting for the cache to show it", metadata.LabelSecretConsumer, labeled[0]), nil
	}

	return reconcilex.Observation{}, nil
}

// labelFailure maps a failed cache label patch of the Secret name. A refusal
// that lasts (Forbidden, Invalid) is an unhealthy observation, not an error:
// an error ends every pass with backoff for a Secret that may never be
// labeled. Other errors are transient and end the pass.
func labelFailure[T client.Object](p *reconcilex.Pass[T], name string, err error) (reconcilex.Observation, error) {
	if !apierrors.IsForbidden(err) && !apierrors.IsInvalid(err) {
		return reconcilex.Observation{}, reconcilex.Fail(configsv1alpha1.CredentialReasonSecretNotLabeled, err)
	}

	// NOTICE: see MissingSecretRecheck. Neither a policy fix nor a change to
	// the unlabeled Secret makes a watch event, so the label is retried at
	// that deadline.
	p.RequeueAt(p.Now().Add(MissingSecretRecheck))

	return reconcilex.Unhealthy(configsv1alpha1.CredentialReasonSecretNotLabeled, "Could not add label %s to Secret %s: %s", metadata.LabelSecretConsumer, name, err.Error()), nil
}

// patchCacheLabel adds the cache label to a Secret this controller does not
// own. It changes only the label, with an optimistic lock.
//
// TODO: the label stays when the last Credential stops referencing the Secret.
// Removing it needs a reference count across Credentials, AgentCredentials,
// and other rc consumers; add it when cache size makes stale labels matter.
func patchCacheLabel[T client.Object](p *reconcilex.Pass[T], secret *corev1.Secret) error {
	err := configobj.LabelSecretForCache(p, p.Kube().Client(), secret, configobj.SecretConsumerCredentials)
	if err != nil {
		return err
	}

	logf.FromContext(p).Info("Labeled Secret for the rc cache", "secret", secret.Name, "label", metadata.LabelSecretConsumer)

	return nil
}
