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

// Package configs holds the pure domain logic of Credentials and
// AgentCredentials: which Secrets they reference, and what those Secrets lack.
package configs

import (
	"maps"

	corev1 "k8s.io/api/core/v1"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
)

// SecretConsumerCredentials is the value of metadata.LabelSecretConsumer on a
// Secret that a Credential or AgentCredential labeled.
const SecretConsumerCredentials = "credentials"

// CredentialSecretRefs returns the Secret keys a Credential reads, in spec
// order. A payload that does not match its type contributes nothing; the CRD
// rejects that combination at admission.
func CredentialSecretRefs(spec configsv1alpha1.CredentialSpec) []configsv1alpha1.SecretKeyReference {
	var refs []configsv1alpha1.SecretKeyReference

	switch spec.Type {
	case configsv1alpha1.CredentialTypeSSHPrivateKey:
		if spec.SSHPrivateKey != nil {
			refs = append(refs, spec.SSHPrivateKey.PrivateKeyRef, spec.SSHPrivateKey.KnownHostsRef)
		}
	case configsv1alpha1.CredentialTypeHTTPBasicAuth:
		if spec.HTTPBasicAuth != nil {
			refs = append(refs, spec.HTTPBasicAuth.PasswordRef)
		}
	case configsv1alpha1.CredentialTypeHTTPBearerToken:
		if spec.HTTPBearerToken != nil {
			refs = append(refs, spec.HTTPBearerToken.TokenRef)
		}
	case configsv1alpha1.CredentialTypeHTTPHeaders:
		if spec.HTTPHeaders != nil {
			for _, header := range spec.HTTPHeaders.Headers {
				refs = append(refs, header.ValueRef)
			}
		}
	case configsv1alpha1.CredentialTypeProcess:
		if spec.Process != nil {
			for _, file := range spec.Process.Files {
				refs = append(refs, file.DataRef)
			}
		}
	}

	return refs
}

// AgentCredentialSecretRefs returns the Secret keys an AgentCredential reads.
func AgentCredentialSecretRefs(spec configsv1alpha1.AgentCredentialSpec) []configsv1alpha1.SecretKeyReference {
	return []configsv1alpha1.SecretKeyReference{spec.SecretKeyRef}
}

// SecretNames returns the Secret names of refs, each once, in first-use order.
func SecretNames(refs []configsv1alpha1.SecretKeyReference) []string {
	seen := make(map[string]bool, len(refs))
	names := make([]string, 0, len(refs))

	for _, ref := range refs {
		if ref.Name == "" || seen[ref.Name] {
			continue
		}

		seen[ref.Name] = true
		names = append(names, ref.Name)
	}

	return names
}

// SecretReview is what the referenced Secrets lack. Each list is in first-use
// order of refs.
type SecretReview struct {
	// Missing names Secrets that do not exist.
	Missing []string
	// MissingKeys lists references whose Secret exists without the key.
	MissingKeys []configsv1alpha1.SecretKeyReference
	// Unlabeled lists existing Secrets without metadata.LabelSecretConsumer.
	Unlabeled []*corev1.Secret
}

// IsReady reports whether every referenced Secret exists, holds its key, and
// carries the cache label.
func (r SecretReview) IsReady() bool {
	return len(r.Missing) == 0 && len(r.MissingKeys) == 0 && len(r.Unlabeled) == 0
}

// ReviewSecrets checks refs against secrets, keyed by Secret name. A Secret
// absent from secrets is missing.
//
// TODO: type-specific payload validation (for example that an SSH private key
// parses) is deferred because its semantics are not owner-approved. The review
// checks only that Secrets and keys exist and carry the cache label.
func ReviewSecrets(refs []configsv1alpha1.SecretKeyReference, secrets map[string]*corev1.Secret) SecretReview {
	var review SecretReview

	for _, name := range SecretNames(refs) {
		secret := secrets[name]

		switch {
		case secret == nil:
			review.Missing = append(review.Missing, name)
		case !HasCacheLabel(secret):
			review.Unlabeled = append(review.Unlabeled, secret)
		}
	}

	for _, ref := range refs {
		secret := secrets[ref.Name]
		if secret == nil {
			continue
		}

		if _, ok := secret.Data[ref.Key]; !ok {
			review.MissingKeys = append(review.MissingKeys, ref)
		}
	}

	return review
}

// HasCacheLabel reports whether secret carries metadata.LabelSecretConsumer,
// with any value: a Secret another rc domain labeled is already cached.
func HasCacheLabel(secret *corev1.Secret) bool {
	_, ok := secret.Labels[metadata.LabelSecretConsumer]
	return ok
}

// LabelForCache returns a copy of secret that carries
// metadata.LabelSecretConsumer, so a label-filtered Secret cache holds it.
//
// TODO: the label stays when the last Credential stops referencing the Secret.
// Removing it needs a reference count across Credentials, AgentCredentials,
// and other rc consumers; add it when cache size makes stale labels matter.
func LabelForCache(secret *corev1.Secret) *corev1.Secret {
	labeled := secret.DeepCopy()

	labels := maps.Clone(labeled.Labels)
	if labels == nil {
		labels = map[string]string{}
	}

	labels[metadata.LabelSecretConsumer] = SecretConsumerCredentials
	labeled.Labels = labels

	return labeled
}
