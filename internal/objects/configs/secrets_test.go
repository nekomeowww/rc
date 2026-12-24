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
	corev1 "k8s.io/api/core/v1"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	configobj "github.com/nekomeowww/rc/internal/objects/configs"
)

const (
	plainName = "plain"
	appLabel  = "app"
	demoValue = "demo"
)

func ref(name, key string) configsv1alpha1.SecretKeyReference {
	return configsv1alpha1.SecretKeyReference{
		Name: name,
		Key:  key,
	}
}

func TestCredentialSecretRefs(t *testing.T) {
	t.Parallel()

	t.Run("lists both SSH references in spec order", func(t *testing.T) {
		t.Parallel()

		spec := configsv1alpha1.CredentialSpec{
			Type: configsv1alpha1.CredentialTypeSSHPrivateKey,
			SSHPrivateKey: &configsv1alpha1.SSHPrivateKeyCredential{
				PrivateKeyRef: ref("git-ssh", "id"),
				KnownHostsRef: ref("git-ssh", "known_hosts"),
			},
		}

		assert.Equal(t, []configsv1alpha1.SecretKeyReference{
			ref("git-ssh", "id"),
			ref("git-ssh", "known_hosts"),
		}, configobj.CredentialSecretRefs(spec))
	})

	t.Run("lists every header and process file", func(t *testing.T) {
		t.Parallel()

		headers := configsv1alpha1.CredentialSpec{
			Type: configsv1alpha1.CredentialTypeHTTPHeaders,
			HTTPHeaders: &configsv1alpha1.HTTPHeadersCredential{
				Headers: []configsv1alpha1.HTTPHeader{
					{
						Name:     "X-A",
						ValueRef: ref("a", "v"),
					},
					{
						Name:     "X-B",
						ValueRef: ref("b", "v"),
					},
				},
			},
		}
		process := configsv1alpha1.CredentialSpec{
			Type: configsv1alpha1.CredentialTypeProcess,
			Process: &configsv1alpha1.ProcessCredential{
				Files: []configsv1alpha1.CredentialFile{
					{
						DataRef:   ref("files", "one"),
						MountPath: "/one",
					},
				},
				Envs: []configsv1alpha1.CredentialEnv{
					{
						Name:  "PLAIN",
						Value: "literal",
					},
				},
			},
		}

		assert.Equal(t, []configsv1alpha1.SecretKeyReference{
			ref("a", "v"),
			ref("b", "v"),
		}, configobj.CredentialSecretRefs(headers))
		assert.Equal(t, []configsv1alpha1.SecretKeyReference{
			ref("files", "one"),
		}, configobj.CredentialSecretRefs(process))
	})

	t.Run("lists basic auth and bearer token references", func(t *testing.T) {
		t.Parallel()

		basic := configsv1alpha1.CredentialSpec{
			Type: configsv1alpha1.CredentialTypeHTTPBasicAuth,
			HTTPBasicAuth: &configsv1alpha1.HTTPBasicAuthCredential{
				Username:    "git",
				PasswordRef: ref("http", "password"),
			},
		}
		bearer := configsv1alpha1.CredentialSpec{
			Type: configsv1alpha1.CredentialTypeHTTPBearerToken,
			HTTPBearerToken: &configsv1alpha1.HTTPBearerTokenCredential{
				TokenRef: ref("http", "token"),
			},
		}

		assert.Equal(t, []configsv1alpha1.SecretKeyReference{ref("http", "password")}, configobj.CredentialSecretRefs(basic))
		assert.Equal(t, []configsv1alpha1.SecretKeyReference{ref("http", "token")}, configobj.CredentialSecretRefs(bearer))
	})

	t.Run("lists nothing when the payload is missing", func(t *testing.T) {
		t.Parallel()

		assert.Empty(t, configobj.CredentialSecretRefs(configsv1alpha1.CredentialSpec{Type: configsv1alpha1.CredentialTypeProcess}))
	})
}

func TestSecretNames(t *testing.T) {
	t.Parallel()

	t.Run("returns each name once in first-use order", func(t *testing.T) {
		t.Parallel()

		names := configobj.SecretNames([]configsv1alpha1.SecretKeyReference{
			ref("b", "1"),
			ref("a", "1"),
			ref("b", "2"),
		})

		assert.Equal(t, []string{"b", "a"}, names)
	})
}

func TestReviewSecrets(t *testing.T) {
	t.Parallel()

	labeled := func(name string, keys ...string) *corev1.Secret {
		secret := &corev1.Secret{
			Name:   name,
			Labels: map[string]string{metadata.LabelSecretConsumer: configobj.SecretConsumerCredentials},
			Data:   map[string][]byte{},
		}
		for _, key := range keys {
			secret.Data[key] = []byte("value")
		}

		return secret
	}

	t.Run("finds nothing wrong when every Secret is labeled and holds its key", func(t *testing.T) {
		t.Parallel()

		review := configobj.ReviewSecrets(
			[]configsv1alpha1.SecretKeyReference{
				ref("a", "k"),
			},
			map[string]*corev1.Secret{
				"a": labeled("a", "k"),
			},
		)

		assert.True(t, review.IsReady())
		assert.Empty(t, review.Missing)
		assert.Empty(t, review.MissingKeys)
		assert.Empty(t, review.Unlabeled)
	})

	t.Run("reports a missing Secret once and skips its keys", func(t *testing.T) {
		t.Parallel()

		review := configobj.ReviewSecrets(
			[]configsv1alpha1.SecretKeyReference{
				ref("gone", "one"),
				ref("gone", "two"),
			},
			map[string]*corev1.Secret{},
		)

		assert.False(t, review.IsReady())
		assert.Equal(t, []string{"gone"}, review.Missing)
		assert.Empty(t, review.MissingKeys)
	})

	t.Run("reports a missing key", func(t *testing.T) {
		t.Parallel()

		review := configobj.ReviewSecrets(
			[]configsv1alpha1.SecretKeyReference{
				ref("a", "k"),
				ref("a", "other"),
			},
			map[string]*corev1.Secret{
				"a": labeled("a", "k"),
			},
		)

		assert.Equal(t, []configsv1alpha1.SecretKeyReference{ref("a", "other")}, review.MissingKeys)
	})

	t.Run("reports an unlabeled Secret once", func(t *testing.T) {
		t.Parallel()

		plain := &corev1.Secret{
			Name: plainName,
			Data: map[string][]byte{
				"one": []byte("1"),
				"two": []byte("2"),
			},
		}

		review := configobj.ReviewSecrets(
			[]configsv1alpha1.SecretKeyReference{
				ref(plainName, "one"),
				ref(plainName, "two"),
			},
			map[string]*corev1.Secret{
				plainName: plain,
			},
		)

		assert.Equal(t, []*corev1.Secret{plain}, review.Unlabeled)
		assert.False(t, review.IsReady())
	})

	t.Run("accepts a Secret labeled by another consumer", func(t *testing.T) {
		t.Parallel()

		other := labeled("shared", "k")
		other.Labels[metadata.LabelSecretConsumer] = "needy"

		review := configobj.ReviewSecrets(
			[]configsv1alpha1.SecretKeyReference{
				ref("shared", "k"),
			},
			map[string]*corev1.Secret{
				"shared": other,
			},
		)

		assert.True(t, review.IsReady())
	})
}

func TestLabelForCache(t *testing.T) {
	t.Parallel()

	t.Run("adds the consumer label without dropping other labels", func(t *testing.T) {
		t.Parallel()

		secret := &corev1.Secret{
			Name:   plainName,
			Labels: map[string]string{appLabel: demoValue},
		}

		labeled := configobj.LabelForCache(secret)

		assert.Equal(t, map[string]string{
			appLabel:                     demoValue,
			metadata.LabelSecretConsumer: configobj.SecretConsumerCredentials,
		}, labeled.Labels)
		assert.Equal(t, map[string]string{appLabel: demoValue}, secret.Labels, "leave the input unchanged")
	})
}
