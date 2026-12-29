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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

func TestCredentialsApplyToSecret(t *testing.T) {
	t.Parallel()

	fallback := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)

	t.Run("encodes STS credentials, repo password, and explicit UTC expiry", func(t *testing.T) {
		t.Parallel()

		explicitExpiry := time.Date(2026, 12, 21, 12, 30, 0, 0, time.FixedZone("UTC+2", 2*3600))
		secret := &corev1.Secret{
			Annotations: map[string]string{
				"example.com/keep": "yes",
			},
			StringData: map[string]string{
				"stale": "remove-me",
			},
		}

		creds := Credentials{
			AccessKeyID:     testSTSAccessKeyID,
			SecretAccessKey: testSecretAccessKey,
			SessionToken:    testSessionToken,
			Expiration:      explicitExpiry,
		}

		gotExpiry := creds.ApplyToSecret(secret, "repo-pass", fallback)

		assert.Equal(t, explicitExpiry.UTC(), gotExpiry)
		assert.Equal(t, corev1.SecretTypeOpaque, secret.Type)
		assert.Nil(t, secret.StringData)
		assert.Equal(t, map[string][]byte{
			SecretKeyAccessKey:    []byte(testSTSAccessKeyID),
			SecretKeySecretKey:    []byte(testSecretAccessKey),
			SecretKeySessionToken: []byte(testSessionToken),
			SecretKeyRepoPassword: []byte("repo-pass"),
		}, secret.Data)
		assert.Equal(t, "yes", secret.Annotations["example.com/keep"])
		assert.True(t, SecretHasSessionToken(secret))

		parsedExpiry, ok, err := ParseCredsExpiresAt(secret)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, explicitExpiry.UTC(), parsedExpiry)
	})

	t.Run("falls back to fallbackExpiry when STS expiration is zero", func(t *testing.T) {
		t.Parallel()

		secret := new(corev1.Secret)
		creds := Credentials{
			AccessKeyID:     testSTSAccessKeyID,
			SecretAccessKey: testSecretAccessKey,
			SessionToken:    testSessionToken,
		}

		gotExpiry := creds.ApplyToSecret(secret, "", fallback)

		assert.Equal(t, fallback, gotExpiry)
		assert.NotContains(t, secret.Data, SecretKeyRepoPassword)
		assert.True(t, SecretHasSessionToken(secret))

		parsedExpiry, ok, err := ParseCredsExpiresAt(secret)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, fallback, parsedExpiry)
	})

	t.Run("encodes static credentials and clears stale STS expiry annotation", func(t *testing.T) {
		t.Parallel()

		secret := &corev1.Secret{
			Annotations: map[string]string{
				CredsExpiresAtAnnotation: fallback.Format(time.RFC3339),
				"example.com/keep":       "yes",
			},
			Data: map[string][]byte{
				SecretKeySessionToken: []byte("old-token"),
			},
		}
		creds := Credentials{
			AccessKeyID:     "AKIA-STATIC",
			SecretAccessKey: "static-secret",
		}

		gotExpiry := creds.ApplyToSecret(secret, "repo-pass", fallback)

		assert.True(t, gotExpiry.IsZero())
		assert.False(t, SecretHasSessionToken(secret))
		assert.Equal(t, map[string][]byte{
			SecretKeyAccessKey:    []byte("AKIA-STATIC"),
			SecretKeySecretKey:    []byte("static-secret"),
			SecretKeyRepoPassword: []byte("repo-pass"),
		}, secret.Data)
		assert.Equal(t, "yes", secret.Annotations["example.com/keep"])
		assert.NotContains(t, secret.Annotations, CredsExpiresAtAnnotation)

		_, ok, err := ParseCredsExpiresAt(secret)
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("handles nil and reports malformed expiry timestamps", func(t *testing.T) {
		t.Parallel()

		assert.False(t, SecretHasSessionToken(nil))

		_, ok, err := ParseCredsExpiresAt(nil)
		require.NoError(t, err)
		assert.False(t, ok)

		_, ok, err = ParseCredsExpiresAt(&corev1.Secret{
			Annotations: map[string]string{
				CredsExpiresAtAnnotation: "not-a-timestamp",
			},
		})
		require.Error(t, err)
		assert.False(t, ok)

		creds := Credentials{
			AccessKeyID:     testSTSAccessKeyID,
			SecretAccessKey: testSecretAccessKey,
			SessionToken:    testSessionToken,
		}
		assert.Equal(t, fallback, creds.ApplyToSecret(nil, "", fallback))
	})
}
