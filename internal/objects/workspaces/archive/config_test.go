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
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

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
		t.Setenv("RC_ARCHIVE_KOPIA_TMPFS_SIZE", "3Gi")
		t.Setenv("RC_ARCHIVE_RESTORE_PARALLEL", "16")
		t.Setenv("RC_ARCHIVE_KOPIA_CONTENT_CACHE_MB", "128")
		t.Setenv("RC_ARCHIVE_KOPIA_METADATA_CACHE_MB", "256")
		t.Setenv("RC_ARCHIVE_RESTORE_MODE", managerconfig.ArchiveRestoreModeJob)
		t.Setenv("RC_ARCHIVE_FORMAT", FormatExt4Block)
		t.Setenv(testSessionDurationEnv, "1h")

		cfg, err := LoadConfigFromEnv()
		require.NoError(t, err)
		require.NotNil(t, cfg)
		assert.Equal(t, "cluster-a", cfg.ClusterName)
		assert.Equal(t, "my-bucket", cfg.DefaultBucket)
		assert.Equal(t, testRegion, cfg.DefaultRegion)
		assert.Equal(t, "http://minio.local:9000", cfg.Endpoint)
		assert.True(t, cfg.DisableTLS)
		assert.Equal(t, 30*time.Minute, cfg.DefaultAfterSuspended)
		assert.True(t, cfg.DefaultAfterSuspendedSet)
		require.NotNil(t, cfg.KopiaCPURequest)
		assert.Equal(t, resource.MustParse("250m"), *cfg.KopiaCPURequest)
		require.NotNil(t, cfg.KopiaMemoryLimit)
		assert.Equal(t, resource.MustParse("4Gi"), *cfg.KopiaMemoryLimit)
		require.NotNil(t, cfg.KopiaTmpfsSize)
		assert.Equal(t, resource.MustParse("3Gi"), *cfg.KopiaTmpfsSize)
		assert.Equal(t, 16, cfg.RestoreParallel)
		assert.Equal(t, 128, cfg.KopiaContentCacheMB)
		assert.Equal(t, 256, cfg.KopiaMetadataCacheMB)
		assert.Equal(t, managerconfig.ArchiveRestoreModeJob, cfg.RestoreMode)
		assert.Equal(t, FormatExt4Block, cfg.Format)
		assert.Equal(t, time.Hour, cfg.SessionDuration)
	})

	invalidCases := []struct {
		name  string
		env   string
		value string
	}{
		{
			name:  "negative after-suspended duration",
			env:   "RC_ARCHIVE_AFTER_SUSPENDED",
			value: "-5m",
		},
		{
			name:  "zero quantity",
			env:   "RC_ARCHIVE_KOPIA_CPU_REQUEST",
			value: "0",
		},
		{
			name:  "non-positive integer",
			env:   "RC_ARCHIVE_KOPIA_CONTENT_CACHE_MB",
			value: "0",
		},
		{
			name:  "invalid restore mode",
			env:   "RC_ARCHIVE_RESTORE_MODE",
			value: "invalid",
		},
		{
			name:  "invalid format",
			env:   "RC_ARCHIVE_FORMAT",
			value: "tarball",
		},
		{
			name:  "session duration below minimum",
			env:   testSessionDurationEnv,
			value: "5m",
		},
		{
			name:  "session duration above maximum",
			env:   testSessionDurationEnv,
			value: "13h",
		},
		{
			name:  "sub-second session duration",
			env:   testSessionDurationEnv,
			value: "15m500ms",
		},
	}

	for _, tc := range invalidCases {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			t.Setenv(tc.env, tc.value)

			cfg, err := LoadConfigFromEnv()
			require.Error(t, err)
			assert.Nil(t, cfg)
			assert.Contains(t, err.Error(), tc.env)
		})
	}
}

func TestConfigWithManagerConfig(t *testing.T) {
	t.Parallel()

	envSecrets := Config{
		StaticAccessKeyID:     testAccessKeyID,
		StaticSecretAccessKey: "secret-key",
		RepoPasswordSecret:    "repo-secret",
	}

	merged := envSecrets.WithManagerConfig(managerconfig.StorageArchiveConfig{
		ClusterName:   "prod",
		Bucket:        "archive-bucket",
		Region:        "us-east-1",
		Endpoint:      "https://s3.example.test",
		AccessRoleARN: testRoleARN,
		Format:        FormatExt4Block,
		RestoreMode:   managerconfig.ArchiveRestoreModeJob,
		DisableTLS:    new(true),
		Kopia: &managerconfig.KopiaConfig{
			Image:          "kopia/kopia:custom",
			ContentCacheMB: new(96),
		},
	})

	assert.Equal(t, testAccessKeyID, merged.StaticAccessKeyID)
	assert.Equal(t, "secret-key", merged.StaticSecretAccessKey)
	assert.Equal(t, "repo-secret", merged.RepoPasswordSecret)
	assert.Equal(t, "prod", merged.ClusterName)
	assert.Equal(t, "archive-bucket", merged.DefaultBucket)
	assert.Equal(t, "us-east-1", merged.DefaultRegion)
	assert.Equal(t, "https://s3.example.test", merged.Endpoint)
	assert.Equal(t, testRoleARN, merged.AccessRoleARN)
	assert.Equal(t, FormatExt4Block, merged.Format)
	assert.True(t, merged.DisableTLS)
	assert.True(t, merged.UseRestoreJob())
	assert.Equal(t, "kopia/kopia:custom", merged.KopiaImageOrDefault())
	assert.Equal(t, 96, merged.KopiaContentCacheMB)

	t.Run("reload keeps only secrets when non-secret settings disappear", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, envSecrets, merged.WithManagerConfig(managerconfig.StorageArchiveConfig{}))
	})

	t.Run("preserves explicit zeroes and deep-copies nested fields", func(t *testing.T) {
		t.Parallel()

		resources := &corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU: resource.MustParse("1"),
			},
		}
		tmpfs := resource.MustParse("3Gi")
		cpuReq := resource.MustParse("200m")
		extraArgs := []string{
			"--parallel=4",
		}
		extraEnvs := []corev1.EnvVar{
			{
				Name:  "GOGC",
				Value: "50",
			},
		}

		cfg := merged.WithManagerConfig(managerconfig.StorageArchiveConfig{
			DisableTLS: new(false),
			KopiaImage: "example/legacy",
			//nolint:staticcheck // Intentionally verifies deep-copy compatibility for deprecated KopiaResources.
			KopiaResources: &managerconfig.KopiaResourceQuantities{
				CPURequest: &cpuReq,
			},
			Kopia: &managerconfig.KopiaConfig{
				ContentCacheMB: new(0),
				Resources:      resources,
				TmpfsSize:      &tmpfs,
				ExtraArgs:      extraArgs,
				ExtraEnvs:      extraEnvs,
			},
		})
		assert.False(t, cfg.DisableTLS)
		assert.Zero(t, cfg.KopiaContentCacheMB)
		assert.Equal(t, "example/legacy", cfg.KopiaImage)
		require.Equal(t, resources, cfg.KopiaResources)

		// Mutating returned config fields must not alias source managerconfig.
		delete(cfg.KopiaResources.Requests, corev1.ResourceCPU)
		assert.Contains(t, resources.Requests, corev1.ResourceCPU)

		cfg.KopiaTmpfsSize.Set(1024)
		assert.Equal(t, resource.MustParse("3Gi"), tmpfs)

		cfg.KopiaCPURequest.Set(99)
		assert.Equal(t, resource.MustParse("200m"), cpuReq)

		cfg.KopiaExtraArgs[0] = "--mutated"

		assert.Equal(t, "--parallel=4", extraArgs[0])

		cfg.KopiaExtraEnvs[0].Value = "mutated"

		assert.Equal(t, "50", extraEnvs[0].Value)
	})

	t.Run("normalizes empty extra slices to nil", func(t *testing.T) {
		t.Parallel()

		cfg := merged.WithManagerConfig(managerconfig.StorageArchiveConfig{
			Kopia: &managerconfig.KopiaConfig{
				ExtraArgs: []string{},
				ExtraEnvs: []corev1.EnvVar{},
			},
		})
		assert.Nil(t, cfg.KopiaExtraArgs)
		assert.Nil(t, cfg.KopiaExtraEnvs)
	})
}

func TestConfigResolveAuth(t *testing.T) {
	t.Parallel()

	t.Run("returns nil without credentials", func(t *testing.T) {
		t.Parallel()

		auth, err := (Config{
			DefaultRegion: testRegion,
			Endpoint:      "https://s3.example.test",
		}).ResolveAuth()
		require.NoError(t, err)
		assert.Nil(t, auth)
	})

	t.Run("resolves role auth", func(t *testing.T) {
		t.Parallel()

		auth, err := (Config{
			DefaultRegion:   testRegion,
			AccessRoleARN:   testRoleARN,
			SessionDuration: 2 * time.Hour,
		}).ResolveAuth()
		require.NoError(t, err)
		require.NotNil(t, auth)
		assert.Equal(t, AuthModeRole, auth.Mode)
		assert.Equal(t, testRoleARN, auth.AccessRoleARN)
		assert.Equal(t, 2*time.Hour, auth.SessionDuration)
	})

	t.Run("resolves static auth and normalizes endpoint URL", func(t *testing.T) {
		t.Parallel()

		auth, err := (Config{
			DefaultRegion:         testRegion,
			Endpoint:              "s3.internal:9000/",
			StaticAccessKeyID:     testAccessKeyID,
			StaticSecretAccessKey: testSecretAccessKey,
			DisableTLS:            true,
		}).ResolveAuth()
		require.NoError(t, err)
		require.NotNil(t, auth)
		assert.Equal(t, AuthModeStatic, auth.Mode)
		assert.Equal(t, testAccessKeyID, auth.AccessKeyID)
		assert.Equal(t, testSecretAccessKey, auth.SecretAccessKey)
		assert.True(t, auth.DisableTLS)
		assert.Equal(t, "http://s3.internal:9000", auth.EndpointURL)
	})

	t.Run("rejects partial static credentials", func(t *testing.T) {
		t.Parallel()

		_, err := (Config{StaticAccessKeyID: "AKIA-ONLY"}).ResolveAuth()
		require.Error(t, err)

		_, err = (Config{StaticSecretAccessKey: "SECRET-ONLY"}).ResolveAuth()
		require.Error(t, err)
	})

	t.Run("rejects role and static credentials together", func(t *testing.T) {
		t.Parallel()

		_, err := (Config{
			AccessRoleARN:         testRoleARN,
			StaticAccessKeyID:     testAccessKeyID,
			StaticSecretAccessKey: testSecretAccessKey,
		}).ResolveAuth()
		require.ErrorContains(t, err, "not both")
	})
}

func TestConfigResolveAfterSuspended(t *testing.T) {
	t.Parallel()

	assert.Equal(t, time.Hour, (Config{}).ResolveAfterSuspended(nil))
	assert.Equal(t, time.Duration(0), (Config{DefaultAfterSuspendedSet: true}).ResolveAfterSuspended(nil))
	assert.Equal(t, 15*time.Minute, (Config{DefaultAfterSuspended: 15 * time.Minute}).ResolveAfterSuspended(nil))

	override := &workspacesv1alpha1.StorageArchiveSpec{
		AfterSuspended: &metav1.Duration{
			Duration: 5 * time.Minute,
		},
	}
	assert.Equal(t, 5*time.Minute, (Config{DefaultAfterSuspended: 15 * time.Minute}).ResolveAfterSuspended(override))
}

func TestConfigResolveVolumeSnapshot(t *testing.T) {
	t.Parallel()

	clusterCfg := Config{
		Format: FormatVolumeSnapshot,
		VolumeSnapshot: VolumeSnapshotConfig{
			SnapshotClassName:        "csi-snapclass",
			KeepLatest:               3,
			RestoreStorageClassName:  "fast-restore-sc",
			FallbackStorageClassName: "fallback-sc",
		},
	}

	t.Run("uses cluster defaults when format is volume-snapshot", func(t *testing.T) {
		t.Parallel()

		policy := clusterCfg.ResolveVolumeSnapshot(&workspacesv1alpha1.Workspace{})
		assert.True(t, policy.Enabled)
		assert.Equal(t, "csi-snapclass", policy.SnapshotClassName)
		assert.Equal(t, 3, policy.KeepLatest)
		assert.Equal(t, "fast-restore-sc", policy.RestoreStorageClassName)
		assert.Equal(t, "fallback-sc", policy.FallbackStorageClassName)
		assert.True(t, clusterCfg.UseVolumeSnapshot(&workspacesv1alpha1.Workspace{}))
	})

	t.Run("explicit S3 target without volumeSnapshot opts out of cluster volume-snapshot", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						S3: &workspacesv1alpha1.S3ArchiveTarget{
							Bucket: testBucket,
						},
					},
				},
			},
		}
		assert.False(t, clusterCfg.UseVolumeSnapshot(ws))
	})

	t.Run("explicit per-Workspace volumeSnapshot opts in and merges overrides", func(t *testing.T) {
		t.Parallel()

		keep := int32(5)
		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						VolumeSnapshot: &workspacesv1alpha1.VolumeSnapshotArchiveTarget{
							SnapshotClassName:       "custom-snapclass",
							KeepLatest:              &keep,
							RestoreStorageClassName: "custom-sc",
						},
					},
				},
			},
		}
		base := Config{
			Format: FormatKopia,
			VolumeSnapshot: VolumeSnapshotConfig{
				FallbackStorageClassName: "cluster-fallback",
			},
		}

		policy := base.ResolveVolumeSnapshot(ws)
		assert.True(t, policy.Enabled)
		assert.Equal(t, "custom-snapclass", policy.SnapshotClassName)
		assert.Equal(t, 5, policy.KeepLatest)
		assert.Equal(t, "custom-sc", policy.RestoreStorageClassName)
		assert.Equal(t, "cluster-fallback", policy.FallbackStorageClassName)
	})

	t.Run("defaults keepLatest when unset", func(t *testing.T) {
		t.Parallel()

		policy := (Config{Format: FormatVolumeSnapshot}).ResolveVolumeSnapshot(nil)
		assert.Equal(t, DefaultVolumeSnapshotKeepLatest, policy.KeepLatest)
	})
}

func TestConfigDefaults(t *testing.T) {
	t.Parallel()

	empty := Config{}
	assert.Equal(t, time.Hour, empty.SessionDurationOrDefault())
	assert.Equal(t, DefaultKopiaImage, empty.KopiaImageOrDefault())
	assert.NotEmpty(t, empty.BlockArchiveImageOrDefault())
	assert.Equal(t, defaultHoldImage, empty.HoldImageOrDefault())
	assert.False(t, empty.UseRestoreJob())
	assert.False(t, empty.UseExt4BlockPush(true))

	configured := Config{
		SessionDuration:   2 * time.Hour,
		KopiaImage:        "custom/kopia:1",
		BlockArchiveImage: "custom/block:1",
		HoldImage:         "custom/pause:1",
		Format:            FormatExt4Block,
		RestoreMode:       managerconfig.ArchiveRestoreModeJob,
	}
	assert.Equal(t, 2*time.Hour, configured.SessionDurationOrDefault())
	assert.Equal(t, "custom/kopia:1", configured.KopiaImageOrDefault())
	assert.Equal(t, "custom/block:1", configured.BlockArchiveImageOrDefault())
	assert.Equal(t, "custom/pause:1", configured.HoldImageOrDefault())
	assert.True(t, configured.UseRestoreJob())
	assert.True(t, configured.UseExt4BlockPush(true))
	assert.False(t, configured.UseExt4BlockPush(false))
}
