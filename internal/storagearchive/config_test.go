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

package storagearchive

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
)

func TestLoadConfigFromEnv(t *testing.T) {
	t.Run("parses valid RC_ARCHIVE_* env vars", func(t *testing.T) {
		t.Setenv("RC_ARCHIVE_CLUSTER_NAME", "cluster-a")
		t.Setenv("RC_ARCHIVE_S3_BUCKET", "my-bucket")
		t.Setenv("RC_ARCHIVE_AWS_REGION", testRegion)
		t.Setenv("RC_ARCHIVE_S3_ENDPOINT", "http://minio.local:9000")
		t.Setenv("RC_ARCHIVE_S3_DISABLE_TLS", "true")
		t.Setenv("RC_ARCHIVE_AFTER_SUSPENDED", "30m")
		t.Setenv("RC_ARCHIVE_KOPIA_CPU_REQUEST", "250m")
		t.Setenv("RC_ARCHIVE_KOPIA_MEMORY_LIMIT", "4Gi")
		t.Setenv("RC_ARCHIVE_RESTORE_PARALLEL", "16")
		t.Setenv("RC_ARCHIVE_KOPIA_CONTENT_CACHE_MB", "128")
		t.Setenv("RC_ARCHIVE_KOPIA_METADATA_CACHE_MB", "256")
		t.Setenv("RC_ARCHIVE_RESTORE_MODE", managerconfig.ArchiveRestoreModeJob)
		t.Setenv("RC_ARCHIVE_FORMAT", FormatExt4Block)
		t.Setenv("RC_ARCHIVE_SESSION_DURATION", "1h")

		cfg, err := LoadConfigFromEnv()
		require.NoError(t, err)
		assert.Equal(t, "cluster-a", cfg.ClusterName)
		assert.Equal(t, "my-bucket", cfg.DefaultBucket)
		assert.Equal(t, testRegion, cfg.DefaultRegion)
		assert.Equal(t, "http://minio.local:9000", cfg.Endpoint)
		assert.True(t, cfg.DisableTLS)
		assert.Equal(t, 30*time.Minute, cfg.DefaultAfterSuspended)
		require.NotNil(t, cfg.KopiaCPURequest)
		assert.Equal(t, resource.MustParse("250m"), *cfg.KopiaCPURequest)
		require.NotNil(t, cfg.KopiaMemoryLimit)
		assert.Equal(t, resource.MustParse("4Gi"), *cfg.KopiaMemoryLimit)
		assert.Equal(t, 16, cfg.RestoreParallel)
		assert.Equal(t, 128, cfg.KopiaContentCacheMB)
		assert.Equal(t, 256, cfg.KopiaMetadataCacheMB)
		assert.Equal(t, managerconfig.ArchiveRestoreModeJob, cfg.RestoreMode)
		assert.Equal(t, FormatExt4Block, cfg.Format)
		assert.Equal(t, time.Hour, cfg.SessionDuration)
	})

	t.Run("rejects invalid restore mode", func(t *testing.T) {
		t.Setenv("RC_ARCHIVE_RESTORE_MODE", "invalid")

		_, err := LoadConfigFromEnv()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "RC_ARCHIVE_RESTORE_MODE")
	})

	t.Run("rejects invalid format", func(t *testing.T) {
		t.Setenv("RC_ARCHIVE_FORMAT", "tarball")

		_, err := LoadConfigFromEnv()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "RC_ARCHIVE_FORMAT")
	})

	t.Run("rejects out-of-range session duration", func(t *testing.T) {
		t.Setenv("RC_ARCHIVE_SESSION_DURATION", "5m")

		_, err := LoadConfigFromEnv()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "RC_ARCHIVE_SESSION_DURATION")
	})
}

func TestConfigWithManagerConfig(t *testing.T) {
	t.Parallel()

	envSecrets := Config{
		StaticAccessKeyID:     "AKIA-TEST",
		StaticSecretAccessKey: "secret-key",
		RepoPasswordSecret:    "repo-secret",
	}

	merged := envSecrets.WithManagerConfig(managerconfig.StorageArchiveConfig{
		ClusterName: "prod",
		Bucket:      "archive-bucket",
		Region:      "us-east-1",
		Format:      FormatExt4Block,
		RestoreMode: managerconfig.ArchiveRestoreModeJob,
		DisableTLS:  new(true),
		Kopia: &managerconfig.KopiaConfig{
			Image:          "kopia/kopia:custom",
			ContentCacheMB: new(96),
		},
	})

	assert.Equal(t, "AKIA-TEST", merged.StaticAccessKeyID)
	assert.Equal(t, "secret-key", merged.StaticSecretAccessKey)
	assert.Equal(t, "repo-secret", merged.RepoPasswordSecret)
	assert.Equal(t, "prod", merged.ClusterName)
	assert.Equal(t, "archive-bucket", merged.DefaultBucket)
	assert.Equal(t, "us-east-1", merged.DefaultRegion)
	assert.Equal(t, FormatExt4Block, merged.Format)
	assert.True(t, merged.DisableTLS)
	assert.True(t, merged.UseRestoreJob())
	assert.Equal(t, "kopia/kopia:custom", merged.KopiaImageOrDefault())
	assert.Equal(t, 96, merged.KopiaContentCacheMB)

	t.Run("reload keeps only secrets when non-secret settings disappear", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, envSecrets, merged.WithManagerConfig(managerconfig.StorageArchiveConfig{}))
	})

	t.Run("preserves explicit zeroes and copies nested resources", func(t *testing.T) {
		t.Parallel()

		resources := &corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")},
		}
		cfg := merged.WithManagerConfig(managerconfig.StorageArchiveConfig{
			DisableTLS: new(false),
			KopiaImage: "example/legacy",
			Kopia: &managerconfig.KopiaConfig{
				ContentCacheMB: new(0),
				Resources:      resources,
				ExtraArgs:      []string{},
				ExtraEnvs:      []corev1.EnvVar{},
			},
		})
		assert.False(t, cfg.DisableTLS)
		assert.Zero(t, cfg.KopiaContentCacheMB)
		assert.Equal(t, "example/legacy", cfg.KopiaImage)
		assert.Nil(t, cfg.KopiaExtraArgs)
		assert.Nil(t, cfg.KopiaExtraEnvs)
		require.Equal(t, resources, cfg.KopiaResources)
		delete(cfg.KopiaResources.Requests, corev1.ResourceCPU)
		assert.Contains(t, resources.Requests, corev1.ResourceCPU)
	})
}

func TestResolveTarget(t *testing.T) {
	t.Parallel()

	cfg := Config{
		DefaultBucket: testBucket,
		DefaultRegion: testRegion,
	}
	ws := &workspacesv1alpha1.Workspace{
		Name:      "workspace",
		Namespace: "team",
	}
	target := cfg.ResolveTarget(ws)
	assert.Equal(t, "default/team/workspace", target.Prefix)
	assert.Empty(t, target.SnapshotID)

	ws.Spec.Storage = &workspacesv1alpha1.PersistentStorageSpec{
		Archive: &workspacesv1alpha1.StorageArchiveSpec{
			Prefix: "///",
			S3:     &workspacesv1alpha1.S3ArchiveTarget{Bucket: "override"},
		},
	}
	target.Bucket = "override"
	assert.Equal(t, target, cfg.ResolveTarget(ws))
}

func TestTargetAndPassword(t *testing.T) {
	t.Parallel()

	ws := &workspacesv1alpha1.Workspace{
		Name:      "dev-ws",
		Namespace: "team-a",
		UID:       types.UID("uid-123"),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			Storage: &workspacesv1alpha1.PersistentStorageSpec{
				Archive: &workspacesv1alpha1.StorageArchiveSpec{
					Enabled: true,
					Prefix:  "/custom/prefix/",
				},
			},
		},
		Status: workspacesv1alpha1.WorkspaceStatus{
			StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
				SnapshotID: Ext4BlockSnapshotPrefix + "snap-01",
			},
		},
	}

	cfg := Config{
		ClusterName:        "cluster-1",
		DefaultBucket:      testBucket,
		DefaultRegion:      testRegion,
		Endpoint:           "http://s3.internal:9000/",
		RepoPasswordSecret: "top-secret",
	}

	target := cfg.ResolveTarget(ws)
	require.NoError(t, ValidateTarget(target))
	assert.Equal(t, testBucket, target.Bucket)
	assert.Equal(t, testRegion, target.Region)
	assert.Equal(t, "custom/prefix", target.Prefix)
	assert.Equal(t, Ext4BlockSnapshotPrefix+"snap-01", target.SnapshotID)

	host, tlsDisabled := target.NormalizedEndpoint()
	assert.Equal(t, "s3.internal:9000", host)
	assert.True(t, tlsDisabled)
	assert.Equal(t, "http://s3.internal:9000", target.EndpointURL())

	require.Error(t, ValidateTarget(Target{}))

	pass1, err := cfg.DeriveRepoPassword(ws)
	require.NoError(t, err)
	pass2, err := cfg.DeriveRepoPassword(ws)
	require.NoError(t, err)
	assert.Equal(t, pass1, pass2)
	assert.Len(t, pass1, 64)

	_, err = (Config{}).DeriveRepoPassword(ws)
	require.Error(t, err)
}

func TestIsValidSnapshotID(t *testing.T) {
	t.Parallel()

	assert.True(t, IsValidSnapshotID("k1234567890abcdef"))
	assert.True(t, IsValidSnapshotID(Ext4BlockSnapshotPrefix+"2026-12-18_01"))
	assert.False(t, IsValidSnapshotID(""))
	assert.False(t, IsValidSnapshotID(Ext4BlockSnapshotPrefix))
	assert.False(t, IsValidSnapshotID("bad snapshot id"))
	assert.False(t, IsValidSnapshotID("secret=value"))
}

// ROOT CAUSE:
//
// Archive helper naming functions concatenated workspace.Name with
// "-archive-hold" (13 chars), "-archive-creds" (14 chars), "-archive-push"
// (13 chars), or "-archive-restore" (16 chars) directly without enforcing the
// 63-character Kubernetes DNS-1123 label limit. A 60-character Workspace name
// exceeded 63 characters and risked API rejection or label-length violations.
//
// All four helpers now delegate to k8sutils.FormatDNS1123LabelWithHash,
// preserving short names while truncating and hashing oversized names into
// valid, collision-resistant DNS-1123 labels <= 63 characters.
func TestArchiveJobNames(t *testing.T) {
	t.Parallel()

	t.Run("keeps short Workspace names unchanged", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{}
		ws.Name = "ws-1"

		assert.Equal(t, "ws-1-archive-hold", HoldPodName(ws))
		assert.Equal(t, "ws-1-archive-creds", CredsSecretName(ws))
		assert.Equal(t, "ws-1-archive-push", PushJobName(ws))
		assert.Equal(t, "ws-1-archive-restore", RestoreJobName(ws))
	})

	t.Run("bounds 60-character Workspace names to valid 63-character DNS-1123 labels", func(t *testing.T) {
		t.Parallel()

		base := strings.Repeat("w", 59)
		wsA := &workspacesv1alpha1.Workspace{}
		wsA.Name = base + "a"

		wsB := &workspacesv1alpha1.Workspace{}
		wsB.Name = base + "b"

		holdA := HoldPodName(wsA)
		holdB := HoldPodName(wsB)
		credsA := CredsSecretName(wsA)
		credsB := CredsSecretName(wsB)
		pushA := PushJobName(wsA)
		pushB := PushJobName(wsB)
		restoreA := RestoreJobName(wsA)
		restoreB := RestoreJobName(wsB)

		for _, name := range []string{
			holdA,
			holdB,
			credsA,
			credsB,
			pushA,
			pushB,
			restoreA,
			restoreB,
		} {
			assert.LessOrEqual(t, len(name), validation.DNS1123LabelMaxLength)
			assert.Empty(t, validation.IsDNS1123Label(name))
		}

		assert.NotEqual(t, holdA, holdB)
		assert.NotEqual(t, credsA, credsB)
		assert.NotEqual(t, pushA, pushB)
		assert.NotEqual(t, restoreA, restoreB)
		assert.Len(t, map[string]struct{}{
			holdA:    {},
			credsA:   {},
			pushA:    {},
			restoreA: {},
		}, 4)
	})
}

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
			AccessKeyID:     "ASIA-TEST",
			SecretAccessKey: "secret-val",
			SessionToken:    "token-val",
			Expiration:      explicitExpiry,
		}

		gotExpiry := creds.ApplyToSecret(secret, "repo-pass", fallback)

		assert.Equal(t, explicitExpiry.UTC(), gotExpiry)
		assert.Equal(t, corev1.SecretTypeOpaque, secret.Type)
		assert.Nil(t, secret.StringData)
		assert.Equal(t, map[string][]byte{
			SecretKeyAccessKey:    []byte("ASIA-TEST"),
			SecretKeySecretKey:    []byte("secret-val"),
			SecretKeySessionToken: []byte("token-val"),
			SecretKeyRepoPassword: []byte("repo-pass"),
		}, secret.Data)
		assert.Equal(t, "yes", secret.Annotations["example.com/keep"])
		assert.True(t, SecretHasSessionToken(secret))

		parsedExpiry, ok := CredsExpiresAt(secret)
		require.True(t, ok)
		assert.Equal(t, explicitExpiry.UTC(), parsedExpiry)
	})

	t.Run("falls back to fallbackExpiry when STS expiration is zero", func(t *testing.T) {
		t.Parallel()

		secret := new(corev1.Secret)
		creds := Credentials{
			AccessKeyID:     "ASIA-TEST",
			SecretAccessKey: "secret-val",
			SessionToken:    "token-val",
		}

		gotExpiry := creds.ApplyToSecret(secret, "", fallback)

		assert.Equal(t, fallback, gotExpiry)
		assert.NotContains(t, secret.Data, SecretKeyRepoPassword)
		assert.True(t, SecretHasSessionToken(secret))

		parsedExpiry, ok := CredsExpiresAt(secret)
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

		_, ok := CredsExpiresAt(secret)
		assert.False(t, ok)
	})
}

func TestStorageArchiveConfigWithManagerConfig(t *testing.T) {
	t.Parallel()

	envSecrets := Config{
		StaticAccessKeyID:     "ak-env",
		StaticSecretAccessKey: "sk-env",
		RepoPasswordSecret:    "repo-pass",
	}

	merged := envSecrets.WithManagerConfig(managerconfig.StorageArchiveConfig{
		ClusterName:   "cluster-a",
		Bucket:        "archive-bucket",
		Region:        "us-west-2",
		Endpoint:      "https://s3.example.test",
		AccessRoleARN: "arn:aws:iam::123456789012:role/archive",
	})

	assert.Equal(t, "cluster-a", merged.ClusterName)
	assert.Equal(t, "archive-bucket", merged.DefaultBucket)
	assert.Equal(t, "us-west-2", merged.DefaultRegion)
	assert.Equal(t, "https://s3.example.test", merged.Endpoint)
	assert.Equal(t, "arn:aws:iam::123456789012:role/archive", merged.AccessRoleARN)
	assert.Equal(t, "ak-env", merged.StaticAccessKeyID)
	assert.Equal(t, "sk-env", merged.StaticSecretAccessKey)
	assert.Equal(t, "repo-pass", merged.RepoPasswordSecret)
}

func TestStorageArchiveSessionDurationConfig(t *testing.T) {
	assert.Equal(t, time.Hour, (Config{}).SessionDurationOrDefault(), "default STS session duration is 1 hour")

	t.Setenv("RC_ARCHIVE_SESSION_DURATION", "2h")

	cfg, err := LoadConfigFromEnv()
	require.NoError(t, err)
	assert.Equal(t, 2*time.Hour, cfg.SessionDuration)
	assert.Equal(t, 2*time.Hour, cfg.SessionDurationOrDefault())

	t.Setenv("RC_ARCHIVE_SESSION_DURATION", "10m")

	_, err = LoadConfigFromEnv()
	require.Error(t, err)

	t.Setenv("RC_ARCHIVE_SESSION_DURATION", "13h")

	_, err = LoadConfigFromEnv()
	require.Error(t, err)

	t.Setenv("RC_ARCHIVE_SESSION_DURATION", "15m500ms")

	_, err = LoadConfigFromEnv()
	require.Error(t, err)
}
