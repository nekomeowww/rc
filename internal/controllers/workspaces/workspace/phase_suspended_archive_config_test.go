package workspacectrl

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/podvolume"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
)

func TestArchiveHelperPods(t *testing.T) {
	t.Parallel()

	t.Run("pass the target through the environment", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "env-ws",
			Namespace: testNamespace,
		}
		cfg := storagearchive.Config{
			Endpoint:   "http://s3.example.com:9000/",
			KopiaImage: "kopia/kopia:0.22.3",
		}

		target := storagearchive.Target{
			Bucket:   "my-bucket",
			Region:   testArchiveRegion,
			Prefix:   "cluster/ns/env-ws",
			Endpoint: "http://s3.example.com:9000/",
		}

		job := storagearchive.BuildPushJob(ws, "workspace-env-ws-home", false, "rc-kube:latest", cfg, target, rcplatform.Placement{})
		require.NotNil(t, job.Spec.ActiveDeadlineSeconds)
		assert.Equal(t, storagearchive.JobActiveDeadlineSeconds, *job.Spec.ActiveDeadlineSeconds)

		c := job.Spec.Template.Spec.Containers[0]
		envMap := make(map[string]string, len(c.Env))

		for _, e := range c.Env {
			envMap[e.Name] = e.Value
		}

		assert.Equal(t, "my-bucket", envMap["ARCHIVE_BUCKET"])
		assert.Equal(t, testArchiveRegion, envMap["ARCHIVE_REGION"])
		assert.Equal(t, "cluster/ns/env-ws/", envMap["ARCHIVE_PREFIX"])
		assert.Equal(t, "s3.example.com:9000", envMap["ARCHIVE_ENDPOINT"])
		assert.Equal(t, "true", envMap["ARCHIVE_DISABLE_TLS"])

		restoreTarget := target
		restoreTarget.SnapshotID = "snap-abc123"

		pod := &corev1.Pod{}
		storagearchive.InjectRestoreInitContainer(pod, &storagearchive.RestorePlan{
			Target:     restoreTarget,
			SecretName: storagearchive.CredsSecretName(ws),
			KopiaImage: "kopia/kopia:0.22.3",
		})
		require.Len(t, pod.Spec.InitContainers, 1)

		initEnv := make(map[string]string, len(pod.Spec.InitContainers[0].Env))

		for _, e := range pod.Spec.InitContainers[0].Env {
			initEnv[e.Name] = e.Value
		}

		assert.Equal(t, "snap-abc123", initEnv["ARCHIVE_SNAPSHOT_ID"])
	})

	t.Run("keep the PVC writable and mount it read-only", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "ro-test-ws",
			Namespace: testNamespace,
		}
		homeClaim := "workspace-ro-test-ws-home"
		cfg := storagearchive.Config{}
		placement := rcplatform.Placement{}

		t.Run("ArchiveHoldPod", func(t *testing.T) {
			t.Parallel()

			hold := storagearchive.BuildHoldPod(ws, homeClaim, false, cfg, placement)
			require.Len(t, hold.Spec.Volumes, 1)
			require.NotNil(t, hold.Spec.Volumes[0].PersistentVolumeClaim)
			assert.Equal(t, homeClaim, hold.Spec.Volumes[0].PersistentVolumeClaim.ClaimName)
			assert.False(t, hold.Spec.Volumes[0].PersistentVolumeClaim.ReadOnly, "PVC source must stay RW to avoid XFS RO superblock reuse on fast wake")

			require.Len(t, hold.Spec.Containers, 1)
			require.Len(t, hold.Spec.Containers[0].VolumeMounts, 1)
			assert.True(t, hold.Spec.Containers[0].VolumeMounts[0].ReadOnly, "container VolumeMount must stay RO")
		})

		t.Run("ArchivePushJob", func(t *testing.T) {
			t.Parallel()

			target := storagearchive.Target{
				Bucket: "my-bucket",
				Region: testArchiveRegion,
				Prefix: "cluster/ns/ro-test-ws",
			}

			job := storagearchive.BuildPushJob(ws, homeClaim, false, "rc-kube:latest", cfg, target, placement)
			podSpec := job.Spec.Template.Spec
			require.Len(t, podSpec.Volumes, 2)
			require.NotNil(t, podSpec.Volumes[0].PersistentVolumeClaim)
			assert.Equal(t, homeClaim, podSpec.Volumes[0].PersistentVolumeClaim.ClaimName)
			assert.False(t, podSpec.Volumes[0].PersistentVolumeClaim.ReadOnly, "PVC source must stay RW to avoid XFS RO superblock reuse on fast wake")
			require.NotNil(t, podSpec.Volumes[1].EmptyDir)
			assert.Equal(t, corev1.StorageMediumMemory, podSpec.Volumes[1].EmptyDir.Medium)

			require.Len(t, podSpec.Containers, 1)
			require.Len(t, podSpec.Containers[0].VolumeMounts, 2)
			assert.True(t, podSpec.Containers[0].VolumeMounts[0].ReadOnly, "container VolumeMount must stay RO")
			assert.Equal(t, storagearchive.KopiaTmpMountPath, podSpec.Containers[0].VolumeMounts[1].MountPath)
		})
	})

	t.Run("support the block volume mode", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "block-ws",
			Namespace: testNamespace,
		}
		homeClaim := "workspace-block-ws-home"
		cfg := storagearchive.Config{}
		placement := rcplatform.Placement{}
		target := storagearchive.Target{
			Bucket:     "block-bucket",
			Region:     testArchiveRegion,
			Prefix:     "cluster/ns/block-ws",
			SnapshotID: "snap-block-1",
		}

		expectedBlock := podvolume.BlockMount{Name: storagearchive.HomeVolumeName, PVCVolumeName: storagearchive.HomeVolumeName}

		t.Run("ArchiveHoldPodUsesBlockDevice", func(t *testing.T) {
			t.Parallel()

			hold := storagearchive.BuildHoldPod(ws, homeClaim, true, cfg, placement)
			require.Len(t, hold.Spec.Containers, 1)
			assert.Empty(t, hold.Spec.Containers[0].VolumeMounts)
			require.Len(t, hold.Spec.Containers[0].VolumeDevices, 1)
			assert.Equal(t, storagearchive.HomeVolumeName, hold.Spec.Containers[0].VolumeDevices[0].Name)
			assert.Equal(t, expectedBlock.DevicePath(), hold.Spec.Containers[0].VolumeDevices[0].DevicePath)
		})

		t.Run("ArchivePushJobUsesMountHomeReadOnly", func(t *testing.T) {
			t.Parallel()

			job := storagearchive.BuildPushJob(ws, homeClaim, true, "rc-kube:latest", cfg, target, placement)
			spec := job.Spec.Template.Spec
			require.Len(t, spec.InitContainers, 1)
			assert.Equal(t, expectedBlock.ContainerName(), spec.InitContainers[0].Name)
			assert.Contains(t, spec.InitContainers[0].Args, "--read-only")
			require.Len(t, spec.Containers, 1)
			require.Len(t, spec.Containers[0].VolumeMounts, 2)
			assert.Equal(t, expectedBlock.BridgeVolumeName(), spec.Containers[0].VolumeMounts[0].Name)
			assert.True(t, spec.Containers[0].VolumeMounts[0].ReadOnly)
			assert.Equal(t, storagearchive.KopiaTmpMountPath, spec.Containers[0].VolumeMounts[1].MountPath)
		})

		t.Run("ArchiveRestoreInitContainerFollowsMountHome", func(t *testing.T) {
			t.Parallel()

			pod := &corev1.Pod{
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{
						{Name: expectedBlock.ContainerName()},
						{Name: rcplatform.SeedHomeContainerName},
					},
				},
			}

			storagearchive.InjectRestoreInitContainer(pod, &storagearchive.RestorePlan{
				Target:          target,
				SecretName:      storagearchive.CredsSecretName(ws),
				KopiaImage:      storagearchive.DefaultKopiaImage,
				HomeBlockVolume: true,
			})

			require.Len(t, pod.Spec.InitContainers, 3)
			assert.Equal(t, expectedBlock.ContainerName(), pod.Spec.InitContainers[0].Name)
			assert.Equal(t, storagearchive.RestoreInitName, pod.Spec.InitContainers[1].Name)
			assert.Equal(t, rcplatform.SeedHomeContainerName, pod.Spec.InitContainers[2].Name)

			restore := pod.Spec.InitContainers[1]
			require.Len(t, restore.VolumeMounts, 2)
			assert.Equal(t, expectedBlock.BridgeVolumeName(), restore.VolumeMounts[0].Name)
			assert.Equal(t, storagearchive.HomeMountPath, restore.VolumeMounts[0].MountPath)
			require.NotNil(t, restore.VolumeMounts[0].MountPropagation)
			assert.Equal(t, corev1.MountPropagationHostToContainer, *restore.VolumeMounts[0].MountPropagation)
			assert.Equal(t, storagearchive.KopiaTmpMountPath, restore.VolumeMounts[1].MountPath)
		})
	})

	t.Run("tune the kopia script and tmpfs", func(t *testing.T) {
		t.Parallel()

		t.Run("ConfigurableKopiaCacheAndTmpfsSize", func(t *testing.T) {
			t.Parallel()

			customTmpfs := resource.MustParse("2Gi")
			cfg := storagearchive.Config{
				DefaultBucket:        "custom-cache-bucket",
				DefaultRegion:        testArchiveRegion,
				KopiaContentCacheMB:  96,
				KopiaMetadataCacheMB: 256,
				KopiaTmpfsSize:       &customTmpfs,
				KopiaExtraArgs:       []string{"--max-list-cache-duration=2m"},
				KopiaExtraEnvs: []corev1.EnvVar{
					{Name: "GOMEMLIMIT", Value: "3072MiB"},
					{Name: "KOPIA_CUSTOM_FLAG", Value: "enabled"},
				},
			}
			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-custom-cache",
				Namespace: testNamespace,
			}
			target := storagearchive.Target{
				Bucket:     "custom-cache-bucket",
				Region:     testArchiveRegion,
				Prefix:     "example-cluster/default/ws-custom-cache",
				SnapshotID: "snap-456",
			}
			placement := rcplatform.Placement{
				NodeSelector: map[string]string{"archive-pool": "workers"},
			}

			restoreJob := storagearchive.BuildRestoreJob(ws, "ws-custom-cache-home", false, "rc-kube:latest", cfg, target, placement)

			var foundVol *corev1.Volume

			for i := range restoreJob.Spec.Template.Spec.Volumes {
				if restoreJob.Spec.Template.Spec.Volumes[i].Name == storagearchive.KopiaTmpVolumeName {
					foundVol = &restoreJob.Spec.Template.Spec.Volumes[i]
					break
				}
			}

			require.NotNil(t, foundVol)
			require.NotNil(t, foundVol.EmptyDir)
			require.NotNil(t, foundVol.EmptyDir.SizeLimit)
			assert.True(t, customTmpfs.Equal(*foundVol.EmptyDir.SizeLimit))

			container := restoreJob.Spec.Template.Spec.Containers[0]
			require.Len(t, container.Command, 4)
			assert.Equal(t, "--", container.Command[3])
			assert.Equal(t, []string{"--max-list-cache-duration=2m"}, container.Args)

			envMap := make(map[string]string)
			for _, e := range container.Env {
				envMap[e.Name] = e.Value
			}

			assert.Equal(t, "96", envMap["ARCHIVE_KOPIA_CONTENT_CACHE_MB"])
			assert.Equal(t, "256", envMap["ARCHIVE_KOPIA_METADATA_CACHE_MB"])
			assert.Equal(t, "3072MiB", envMap["GOMEMLIMIT"])
			assert.Equal(t, "enabled", envMap["KOPIA_CUSTOM_FLAG"])
		})

		t.Run("MemoryEmptyDirMountedOnPushRestoreInitAndRestoreJob", func(t *testing.T) {
			t.Parallel()

			ws := &workspacesv1alpha1.Workspace{
				Name:      "ws-tuning",
				Namespace: testNamespace,
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Archive: &workspacesv1alpha1.StorageArchiveSpec{Enabled: true},
					},
				},
			}
			target := storagearchive.Target{
				Bucket:     "example-bucket",
				Region:     testArchiveRegion,
				Prefix:     "example-cluster/default/ws-tuning",
				SnapshotID: "snap-123",
			}
			cfg := storagearchive.Config{DefaultBucket: "example-bucket", DefaultRegion: testArchiveRegion}
			placement := rcplatform.Placement{
				NodeSelector: map[string]string{"pool": "devices"},
			}
			expectedLimit := resource.MustParse(storagearchive.DefaultKopiaTmpfsSize)

			assertKopiaTmpfs := func(t *testing.T, volumes []corev1.Volume, mounts []corev1.VolumeMount) {
				t.Helper()

				var foundVol *corev1.Volume

				for i := range volumes {
					if volumes[i].Name == storagearchive.KopiaTmpVolumeName {
						foundVol = &volumes[i]
						break
					}
				}

				require.NotNil(t, foundVol, "kopia-tmp volume must be present")
				require.NotNil(t, foundVol.EmptyDir)
				assert.Equal(t, corev1.StorageMediumMemory, foundVol.EmptyDir.Medium)
				require.NotNil(t, foundVol.EmptyDir.SizeLimit)
				assert.True(t, expectedLimit.Equal(*foundVol.EmptyDir.SizeLimit))

				var foundMount *corev1.VolumeMount

				for i := range mounts {
					if mounts[i].Name == storagearchive.KopiaTmpVolumeName {
						foundMount = &mounts[i]
						break
					}
				}

				require.NotNil(t, foundMount, "kopia-tmp mount must be present")
				assert.Equal(t, storagearchive.KopiaTmpMountPath, foundMount.MountPath)
			}

			pushJob := storagearchive.BuildPushJob(ws, "ws-tuning-home", false, "rc-kube:latest", cfg, target, placement)
			assertKopiaTmpfs(t, pushJob.Spec.Template.Spec.Volumes, pushJob.Spec.Template.Spec.Containers[0].VolumeMounts)

			restoreJob := storagearchive.BuildRestoreJob(ws, "ws-tuning-home", false, "rc-kube:latest", cfg, target, placement)
			assertKopiaTmpfs(t, restoreJob.Spec.Template.Spec.Volumes, restoreJob.Spec.Template.Spec.Containers[0].VolumeMounts)

			pod := &corev1.Pod{}
			storagearchive.InjectRestoreInitContainer(pod, &storagearchive.RestorePlan{
				Target:     target,
				SecretName: storagearchive.CredsSecretName(ws),
				KopiaImage: storagearchive.DefaultKopiaImage,
				Config:     cfg,
			})
			assertKopiaTmpfs(t, pod.Spec.Volumes, pod.Spec.InitContainers[0].VolumeMounts)
		})
	})

	t.Run("disable service links", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "ws-service-links",
			Namespace: testNamespace,
		}
		cfg := storagearchive.Config{
			Endpoint:          "https://s3.example.com",
			KopiaImage:        "kopia:test",
			BlockArchiveImage: "block-archive:test",
			Format:            managerconfig.ArchiveFormatExt4Block,
		}
		kopiaTarget := storagearchive.Target{
			Bucket:     "service-links-bucket",
			Region:     testArchiveRegion,
			Prefix:     "cluster/ns/ws",
			SnapshotID: "c0cc6df9a8ef3019cfed509a04cf3bf9",
		}
		blockTarget := storagearchive.Target{
			Bucket:     "service-links-bucket",
			Region:     testArchiveRegion,
			Prefix:     "cluster/ns/ws",
			SnapshotID: "ext4-block:20261214T120000Z",
		}
		placement := rcplatform.Placement{}

		holdPod := storagearchive.BuildHoldPod(ws, "ws-home", false, cfg, placement)
		require.NotNil(t, holdPod.Spec.EnableServiceLinks)
		assert.False(t, *holdPod.Spec.EnableServiceLinks, "hold Pod disables service links")

		pushJob := storagearchive.BuildPushJob(ws, "ws-home", false, "rc-kube:test", cfg, kopiaTarget, placement)
		require.NotNil(t, pushJob.Spec.Template.Spec.EnableServiceLinks)
		assert.False(t, *pushJob.Spec.Template.Spec.EnableServiceLinks, "kopia push Job disables service links")

		blockPushJob := storagearchive.BuildPushJob(ws, "ws-home", true, "rc-kube:test", cfg, blockTarget, placement)
		require.Len(t, blockPushJob.Spec.Template.Spec.Containers, 1)
		assert.Equal(t, storagearchive.BlockPushContainerName, blockPushJob.Spec.Template.Spec.Containers[0].Name)
		require.NotNil(t, blockPushJob.Spec.Template.Spec.EnableServiceLinks)
		assert.False(t, *blockPushJob.Spec.Template.Spec.EnableServiceLinks, "block push Job disables service links")

		restoreJob := storagearchive.BuildRestoreJob(ws, "ws-home", false, "rc-kube:test", cfg, kopiaTarget, placement)
		require.NotNil(t, restoreJob.Spec.Template.Spec.EnableServiceLinks)
		assert.False(t, *restoreJob.Spec.Template.Spec.EnableServiceLinks, "kopia restore Job disables service links")

		blockRestoreJob := storagearchive.BuildRestoreJob(ws, "ws-home", true, "rc-kube:test", cfg, blockTarget, placement)
		require.Len(t, blockRestoreJob.Spec.Template.Spec.Containers, 1)
		assert.Equal(t, storagearchive.BlockRestoreContainerName, blockRestoreJob.Spec.Template.Spec.Containers[0].Name)
		require.NotNil(t, blockRestoreJob.Spec.Template.Spec.EnableServiceLinks)
		assert.False(t, *blockRestoreJob.Spec.Template.Spec.EnableServiceLinks, "block restore Job disables service links")
	})
}

func TestStorageArchiveKopiaResourcesConfig(t *testing.T) {
	t.Run("LoadsCustomResourcesAndParallelFromEnv", func(t *testing.T) {
		t.Setenv("RC_ARCHIVE_KOPIA_CPU_REQUEST", "500m")
		t.Setenv("RC_ARCHIVE_KOPIA_MEMORY_REQUEST", "1Gi")
		t.Setenv("RC_ARCHIVE_KOPIA_CPU_LIMIT", "4")
		t.Setenv("RC_ARCHIVE_KOPIA_MEMORY_LIMIT", "4Gi")
		t.Setenv("RC_ARCHIVE_RESTORE_PARALLEL", "12")

		cfg, err := storagearchive.LoadConfigFromEnv()
		require.NoError(t, err)
		require.NotNil(t, cfg.KopiaCPURequest)
		require.NotNil(t, cfg.KopiaMemoryRequest)
		require.NotNil(t, cfg.KopiaCPULimit)
		require.NotNil(t, cfg.KopiaMemoryLimit)
		assert.Equal(t, 12, cfg.RestoreParallel)

		ws := &workspacesv1alpha1.Workspace{
			Name:      "res-test-ws",
			Namespace: testNamespace,
		}
		target := storagearchive.Target{
			Bucket:     "res-test-bucket",
			Region:     testArchiveRegion,
			Prefix:     "cluster/ns/res-test-ws/",
			SnapshotID: "snap-1",
		}

		pod := &corev1.Pod{}
		storagearchive.InjectRestoreInitContainer(pod, &storagearchive.RestorePlan{
			Target:     target,
			SecretName: storagearchive.CredsSecretName(ws),
			KopiaImage: storagearchive.DefaultKopiaImage,
			Config:     cfg,
		})
		require.Len(t, pod.Spec.InitContainers, 1)
		initRes := pod.Spec.InitContainers[0].Resources
		assert.Equal(t, "500m", initRes.Requests.Cpu().String())
		assert.Equal(t, "1Gi", initRes.Requests.Memory().String())
		assert.Equal(t, "4", initRes.Limits.Cpu().String())
		assert.Equal(t, "4Gi", initRes.Limits.Memory().String())

		initEnv := make(map[string]string, len(pod.Spec.InitContainers[0].Env))
		for _, e := range pod.Spec.InitContainers[0].Env {
			initEnv[e.Name] = e.Value
		}

		assert.Equal(t, "3276MiB", initEnv["GOMEMLIMIT"])
		assert.Equal(t, "12", initEnv["ARCHIVE_RESTORE_PARALLEL"])

		job := storagearchive.BuildPushJob(ws, "workspace-res-test-ws-home", false, "", cfg, target, rcplatform.Placement{})
		require.Len(t, job.Spec.Template.Spec.Containers, 1)
		pushRes := job.Spec.Template.Spec.Containers[0].Resources
		assert.Equal(t, "4Gi", pushRes.Limits.Memory().String())

		pushEnv := make(map[string]string, len(job.Spec.Template.Spec.Containers[0].Env))
		for _, e := range job.Spec.Template.Spec.Containers[0].Env {
			pushEnv[e.Name] = e.Value
		}

		assert.Equal(t, "3276MiB", pushEnv["GOMEMLIMIT"])
		assert.Empty(t, pushEnv["ARCHIVE_RESTORE_PARALLEL"])
	})

	t.Run("RejectsInvalidParallel", func(t *testing.T) {
		t.Setenv("RC_ARCHIVE_RESTORE_PARALLEL", "0")

		_, err := storagearchive.LoadConfigFromEnv()
		require.Error(t, err)
	})
}

func TestStorageArchiveConfig(t *testing.T) {
	t.Parallel()

	t.Run("applies CRD overrides", func(t *testing.T) {
		t.Parallel()

		envMemLim := resource.MustParse("2Gi")
		cfg := storagearchive.Config{
			KopiaMemoryLimit: &envMemLim,
			RestoreParallel:  8,
		}
		parallel := int32(24)

		const (
			wsPullSecret      = "workspace-pull-secret"
			sharedPullSecret  = "shared-pull-secret"
			archivePullSecret = "archive-pull-secret"
		)

		expectedPullSecrets := []corev1.LocalObjectReference{
			{Name: wsPullSecret},
			{Name: sharedPullSecret},
			{Name: archivePullSecret},
		}

		override := &workspacesv1alpha1.StorageArchiveSpec{
			Enabled:         true,
			Image:           "registry.example.com/custom-kopia:0.23.0",
			ImagePullPolicy: corev1.PullAlways,
			ImagePullSecrets: []corev1.LocalObjectReference{
				{Name: sharedPullSecret},
				{Name: archivePullSecret},
			},
			Env: []corev1.EnvVar{
				{
					Name:  "GOMEMLIMIT",
					Value: "6000MiB",
				},
				{
					Name:  "GOGC",
					Value: "50",
				},
			},
			RestoreParallel: &parallel,
			Resources: &corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceMemory: resource.MustParse("2Gi"),
				},
				Limits: corev1.ResourceList{
					corev1.ResourceMemory: resource.MustParse("8Gi"),
				},
			},
		}
		wsObj := &workspacesv1alpha1.Workspace{
			Name:      "crd-override-ws",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				ImagePullSecrets: []corev1.LocalObjectReference{
					{Name: wsPullSecret},
					{Name: sharedPullSecret},
				},
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size:    resource.MustParse("80Gi"),
					Archive: override,
				},
			},
		}
		target := storagearchive.Target{
			Bucket:     "res-test-bucket",
			Region:     testArchiveRegion,
			Prefix:     "cluster/ns/crd-override-ws/",
			SnapshotID: "snap-override",
		}

		pod := &corev1.Pod{
			Spec: corev1.PodSpec{
				ImagePullSecrets: wsObj.Spec.ImagePullSecrets,
			},
		}
		storagearchive.InjectRestoreInitContainer(pod, &storagearchive.RestorePlan{
			Target:     target,
			SecretName: storagearchive.CredsSecretName(wsObj),
			KopiaImage: storagearchive.DefaultKopiaImage,
			Config:     cfg,
			Override:   override,
		})
		require.Len(t, pod.Spec.InitContainers, 1)
		initC := pod.Spec.InitContainers[0]
		assert.Equal(t, "registry.example.com/custom-kopia:0.23.0", initC.Image)
		assert.Equal(t, corev1.PullAlways, initC.ImagePullPolicy)
		assert.Equal(t, expectedPullSecrets, pod.Spec.ImagePullSecrets, "restore Pod inherits workspace pull secrets and dedupes archive secrets")

		initRes := initC.Resources
		assert.Equal(t, "100m", initRes.Requests.Cpu().String(), "omitted CPU request falls back to default")
		assert.Equal(t, "2Gi", initRes.Requests.Memory().String())
		assert.Equal(t, "8Gi", initRes.Limits.Memory().String())

		initEnv := make(map[string]string, len(initC.Env))
		for _, e := range initC.Env {
			initEnv[e.Name] = e.Value
		}

		assert.Equal(t, "6000MiB", initEnv["GOMEMLIMIT"], "explicit env overrides auto-derived GOMEMLIMIT")
		assert.Equal(t, "50", initEnv["GOGC"])
		assert.Equal(t, "24", initEnv["ARCHIVE_RESTORE_PARALLEL"])

		job := storagearchive.BuildPushJob(wsObj, "workspace-crd-override-ws-home", false, "", cfg, target, rcplatform.Placement{})
		require.Len(t, job.Spec.Template.Spec.Containers, 1)
		pushC := job.Spec.Template.Spec.Containers[0]
		assert.Equal(t, "registry.example.com/custom-kopia:0.23.0", pushC.Image)
		assert.Equal(t, corev1.PullAlways, pushC.ImagePullPolicy)
		assert.Equal(t, "8Gi", pushC.Resources.Limits.Memory().String())
		assert.Equal(t, expectedPullSecrets, job.Spec.Template.Spec.ImagePullSecrets)

		pushEnv := make(map[string]string, len(pushC.Env))
		for _, e := range pushC.Env {
			pushEnv[e.Name] = e.Value
		}

		assert.Equal(t, "6000MiB", pushEnv["GOMEMLIMIT"])
		assert.Equal(t, "50", pushEnv["GOGC"])

		holdPod := storagearchive.BuildHoldPod(wsObj, "workspace-crd-override-ws-home", false, cfg, rcplatform.Placement{})
		assert.Equal(t, expectedPullSecrets, holdPod.Spec.ImagePullSecrets)
	})

	// ROOT CAUSE:
	//
	// ensureArchiveHoldPod, startArchiveJob, and startArchiveRestoreJob called
	// effectiveArchivePlacement(workspace, mgrCfg.docker), which fell back to
	// legacy mergeDockerPlacement and ignored resolved.runtimeDef.Placement. On
	// clusters where a RuntimeDefinition supplies nodeSelector or tolerations for
	// tainted node pools, archive hold Pods and push/restore Jobs lacked those
	// placement rules and stayed permanently Pending.
	//
	// Use resolved.runtimeDef.Placement (with RuntimeClassName cleared to nil so
	// archive Jobs run on native runc) when building archive hold Pods, push Jobs,
	// and restore Jobs.
	t.Run("places helpers from the RuntimeDefinition", func(t *testing.T) {
		t.Parallel()

		t.Run("propagates RuntimeDefinition placement with nil RuntimeClassName to hold pod, push job, and restore job", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := newArchiveTestScheme(t)
			archivedAt := metav1.NewTime(time.Now().Add(-time.Hour).UTC().Truncate(time.Second))

			ws := &workspacesv1alpha1.Workspace{
				Name:       "rtdef-archive-ws",
				Namespace:  testNamespace,
				UID:        "rtdef-archive-ws-uid",
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
					Image:        testRuntimeImage,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("10Gi"),
						Archive: &workspacesv1alpha1.StorageArchiveSpec{
							Enabled: true,
						},
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: "workspace-rtdef-archive-ws-home",
					StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
						State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
						SnapshotID: "snap-rtdef-1",
						ArchivedAt: &archivedAt,
					},
				},
			}

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(ws, &batchv1.Job{}).
				WithObjects(ws).
				Build()

			archiveCfg := storagearchive.Config{
				ClusterName:        testArchiveCluster,
				DefaultBucket:      auditTestArchiveBucket,
				DefaultRegion:      testArchiveRegion,
				RepoPasswordSecret: testArchiveHMACSecret,
				RestoreMode:        auditTestRestoreModeJob,
			}

			reconciler := &WorkspaceReconciler{
				Client:               kubeClient,
				APIReader:            kubeClient,
				Scheme:               scheme,
				Config:               newTestManagerConfigStore(t, withTestStorageArchive(archiveCfg)),
				StorageArchive:       archiveCfg,
				StorageArchiveClient: &fakeStorageArchiveClient{},
			}

			kataRC := auditTestKataRuntimeClass
			taintTol := corev1.Toleration{
				Key:      "runtime-pool",
				Operator: corev1.TolerationOpEqual,
				Value:    "kata",
				Effect:   corev1.TaintEffectNoSchedule,
			}
			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime:       testRCPlatform(t),
				HomeClaimName: ws.Status.HomeVolumeClaimName,
				RCKubeImage:   testRunnerImage,
				ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
				RuntimeDef: &workspaceobj.PlannedRuntimeDefinition{
					RuntimeClassName: kataRC,
					Placement: rcplatform.Placement{
						RuntimeClassName: &kataRC,
						NodeSelector: map[string]string{
							"runtime-pool": "kata",
						},
						Tolerations: []corev1.Toleration{
							taintTol,
						},
					},
				},
			}

			// 1. Hold Pod (warm suspend window)
			ws.Status.StorageArchive = nil
			err := reconciler.archiver().SyncSuspended(ctx, reconciler.kube().Client(), reconciler.kube().LiveReader(), newTestDomainWorkspace(ws, resolved))
			rej, ok := conditions.AsBlockedError(err)
			require.True(t, ok, "got %v", err)
			assert.Equal(t, workspaceobj.ReasonSuspended, rej.Reason)

			holdPod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.HoldPodName(ws)}, holdPod))
			assert.Nil(t, holdPod.Spec.RuntimeClassName, "hold Pod must run on native runc")
			assert.Equal(t, "kata", holdPod.Spec.NodeSelector["runtime-pool"])
			assert.Contains(t, holdPod.Spec.Tolerations, taintTol)

			// 2. Push Job (after removing hold Pod and entering archive phase)
			require.NoError(t, kubeClient.Delete(ctx, holdPod))

			ws.Status.StorageArchive = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
				State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
			}
			err = reconciler.archiver().SyncSuspended(ctx, reconciler.kube().Client(), reconciler.kube().LiveReader(), newTestDomainWorkspace(ws, resolved))
			rej, ok = conditions.AsBlockedError(err)
			require.True(t, ok, "got %v", err)
			assert.Equal(t, "Archiving", rej.Reason)
			assert.Zero(t, rej.RetryAfter, "the Owns watch on the push Job wakes the Workspace")

			pushJob := new(batchv1.Job)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.PushJobName(ws)}, pushJob))
			assert.Nil(t, pushJob.Spec.Template.Spec.RuntimeClassName, "push Job must run on native runc")
			assert.Equal(t, "kata", pushJob.Spec.Template.Spec.NodeSelector["runtime-pool"])
			assert.Contains(t, pushJob.Spec.Template.Spec.Tolerations, taintTol)

			// 3. Restore Job
			require.NoError(t, kubeClient.Delete(ctx, pushJob))

			ws.Status.StorageArchive = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
				State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
				SnapshotID: "snap-placement",
			}
			resolved.ManagerConfig.StorageArchive.RestoreMode = auditTestRestoreModeJob
			err = reconciler.archiver().PrepareWake(ctx, reconciler.kube().Client(), reconciler.kube().LiveReader(), newTestDomainWorkspace(ws, resolved))
			rej, ok = conditions.AsBlockedError(err)
			require.True(t, ok, "got %v", err)
			assert.Equal(t, "Restoring", rej.Reason)
			assert.Zero(t, rej.RetryAfter, "the Owns watch on the restore Job wakes the Workspace")

			restoreJob := new(batchv1.Job)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: storagearchive.RestoreJobName(ws)}, restoreJob))
			assert.Nil(t, restoreJob.Spec.Template.Spec.RuntimeClassName, "restore Job must run on native runc")
			assert.Equal(t, "kata", restoreJob.Spec.Template.Spec.NodeSelector["runtime-pool"])
			assert.Contains(t, restoreJob.Spec.Template.Spec.Tolerations, taintTol)
		})
	})
}

func TestStorageArchiveSessionDurationConfig(t *testing.T) {
	assert.Equal(t, time.Hour, (storagearchive.Config{}).SessionDurationOrDefault(), "default STS session duration is 1 hour")

	t.Setenv("RC_ARCHIVE_SESSION_DURATION", "2h")

	cfg, err := storagearchive.LoadConfigFromEnv()
	require.NoError(t, err)
	assert.Equal(t, 2*time.Hour, cfg.SessionDuration)
	assert.Equal(t, 2*time.Hour, cfg.SessionDurationOrDefault())

	t.Setenv("RC_ARCHIVE_SESSION_DURATION", "10m")

	_, err = storagearchive.LoadConfigFromEnv()
	require.Error(t, err)

	t.Setenv("RC_ARCHIVE_SESSION_DURATION", "13h")

	_, err = storagearchive.LoadConfigFromEnv()
	require.Error(t, err)

	t.Setenv("RC_ARCHIVE_SESSION_DURATION", "15m500ms")

	_, err = storagearchive.LoadConfigFromEnv()
	require.Error(t, err)
}
