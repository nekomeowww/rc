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

package archive

import (
	"context"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
)

// Credentials are short-lived AWS STS or static S3 credentials scoped to a
// single Workspace archive prefix.
type Credentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
	Expiration      time.Time
}

// Client abstracts credential minting and object-prefix cleanup so the
// Workspace controller stays cloud-agnostic and testable.
type Client interface {
	MintScopedCredentials(ctx context.Context, bucket, region, prefix string, sessionDuration time.Duration) (*Credentials, error)
	DeletePrefix(ctx context.Context, bucket, region, prefix string) error
}

// ApplyToSecret encodes credentials, an optional Kopia repository password,
// and the STS expiry annotation onto secret, clearing any stale StringData or
// expiry annotation when static credentials are used. When SessionToken is
// non-empty and Expiration is zero, fallbackExpiry is recorded as the expiry
// timestamp. It returns the effective UTC expiry timestamp (or zero when no
// session token is present).
func (c Credentials) ApplyToSecret(secret *corev1.Secret, repoPassword string, fallbackExpiry time.Time) time.Time {
	data := map[string][]byte{
		SecretKeyAccessKey: []byte(c.AccessKeyID),
		SecretKeySecretKey: []byte(c.SecretAccessKey),
	}
	if repoPassword != "" {
		data[SecretKeyRepoPassword] = []byte(repoPassword)
	}

	var expiresAt time.Time
	if c.SessionToken != "" {
		data[SecretKeySessionToken] = []byte(c.SessionToken)

		expiresAt = c.Expiration.UTC()
		if expiresAt.IsZero() && !fallbackExpiry.IsZero() {
			expiresAt = fallbackExpiry.UTC()
		}
	}

	if secret == nil {
		return expiresAt
	}

	if secret.Type == "" {
		secret.Type = corev1.SecretTypeOpaque
	}

	secret.Data = data
	secret.StringData = nil

	if expiresAt.IsZero() {
		delete(secret.Annotations, CredsExpiresAtAnnotation)
		return expiresAt
	}

	if secret.Annotations == nil {
		secret.Annotations = make(map[string]string)
	}

	secret.Annotations[CredsExpiresAtAnnotation] = expiresAt.Format(time.RFC3339)

	return expiresAt
}

// ParseCredsExpiresAt parses the STS expiry timestamp annotation from secret.
// It returns (zero, false, nil) when the annotation is absent, and returns an
// error when the annotation is present but not a valid RFC3339 timestamp so
// callers can surface or refresh corrupted credential metadata.
func ParseCredsExpiresAt(secret *corev1.Secret) (time.Time, bool, error) {
	if secret == nil || secret.Annotations == nil {
		return time.Time{}, false, nil
	}

	raw := strings.TrimSpace(secret.Annotations[CredsExpiresAtAnnotation])
	if raw == "" {
		return time.Time{}, false, nil
	}

	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("parse %s annotation %q: %w", CredsExpiresAtAnnotation, raw, err)
	}

	return parsed.UTC(), true, nil
}

// SecretHasSessionToken reports whether secret stores an STS session token.
func SecretHasSessionToken(secret *corev1.Secret) bool {
	if secret == nil {
		return false
	}

	return len(secret.Data[SecretKeySessionToken]) > 0 || secret.StringData[SecretKeySessionToken] != ""
}
