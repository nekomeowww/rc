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

package workspace

import (
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/dockerpvcs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// TestSyncDataPlane checks that the Data Plane mode in status.runtime.features
// is the identity the rendered Pod mounts, whatever PodCertificateSigner
// would imply on its own.
func TestSyncDataPlane(t *testing.T) {
	t.Parallel()

	const managerConfig = `
runtime:
  runnerImage: registry.example.com/rc/runner:test
  rcKubeImage: registry.example.com/rc/rc-kube:test
dataPlane:
  gatewaySPIFFEID: spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway
`

	cases := []struct {
		name     string
		config   string
		wantMode runtimedef.SPIFFEMode
	}{
		{
			name:     "mounts the SPIFFE CSI volume without a signer",
			config:   managerConfig,
			wantMode: runtimedef.SPIFFEModeCSI,
		},
		{
			name:     "projects a PodCertificate with a signer",
			config:   managerConfig + "  podCertificateSigner: spiffe.io/spire\n",
			wantMode: runtimedef.SPIFFEModePodCertificate,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			raw := &workspacesv1alpha1.Workspace{
				Name:      "ws-data-plane",
				Namespace: testObjNamespace,
				UID:       "00000000-0000-0000-0000-000000000002",
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Storage:   &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("10Gi")},
					DataPlane: &workspacesv1alpha1.WorkspaceDataPlaneSpec{Enabled: true},
				},
			}

			store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte(testCase.config), "test")
			require.NoError(t, err)

			target, err := store.ResolveForWorkspace(t.Context(), raw, nil)
			require.NoError(t, err)

			resolved, err := workspaceobj.PlanPlatform(raw, workspaceobj.ReconcileHomeConfig(target, archiveobj.Config{}))
			require.NoError(t, err)
			require.NoError(t, workspaceobj.PlanBlankWorkspace(raw, resolved))
			require.NoError(t, resolved.ResolveRuntime(raw, nil, nil, false))

			kube := k8stest.NewFakeClient(t, raw)
			ws := New(raw)
			ws.Plan = resolved
			require.NoError(t, ws.SyncDataPlane(t.Context(), kube, kube))

			resolved.HomeClaimName = volumeclaim.Name(volumeclaim.WorkspaceHome, raw.Name, 0)
			pod, err := workspaceobj.BuildRuntimePod(raw, resolved)
			require.NoError(t, err)

			features := resolved.RuntimeDef.Resolution.Runtime().Features
			dataPlane, ok := lo.Find(features, func(f runtimedef.EnabledFeature) bool { return f.Name == runtimedef.FeatureDataPlane })
			require.True(t, ok, "status.runtime.features has a Data Plane Feature: %v", features)
			assert.Equal(t, string(testCase.wantMode), dataPlane.Mode)

			vol, ok := lo.Find(pod.Spec.Volumes, func(vol corev1.Volume) bool { return vol.Name == "spiffe-workload-api" })
			require.True(t, ok, "the Pod mounts the Data Plane identity")

			switch runtimedef.SPIFFEMode(dataPlane.Mode) {
			case runtimedef.SPIFFEModeCSI:
				assert.NotNil(t, vol.CSI, "a CSI Feature mounts the SPIFFE CSI driver")
				assert.Nil(t, vol.Projected)
			case runtimedef.SPIFFEModePodCertificate:
				assert.Nil(t, vol.CSI)
				require.NotNil(t, vol.Projected, "a PodCertificate Feature projects a PodCertificate")
				assert.NotNil(t, vol.Projected.Sources[0].PodCertificate)
			}
		})
	}
}

func TestSyncDocker(t *testing.T) {
	t.Parallel()

	const baseConfig = `
runtime:
  runnerImage: registry.example.com/rc/runner:test
  rcKubeImage: registry.example.com/rc/rc-kube:test
docker:
  runtimeClass: kata-clh
  storageClass: fast-iscsi
  storageVolumeMode: block
  defaultStorage: 20Gi
  dindImage: docker:29-dind
`

	resolve := func(t *testing.T, configYAML string, raw *workspacesv1alpha1.Workspace) *workspaceobj.ResolvedWorkspace {
		t.Helper()

		store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte(configYAML), "test")
		require.NoError(t, err)

		target, err := store.ResolveForWorkspace(t.Context(), raw, nil)
		require.NoError(t, err)

		resolved, err := workspaceobj.PlanPlatform(raw, workspaceobj.ReconcileHomeConfig(target, archiveobj.Config{}))
		require.NoError(t, err)
		require.NoError(t, workspaceobj.PlanBlankWorkspace(raw, resolved))
		require.NoError(t, resolved.ResolveRuntime(raw, nil, nil, false))

		return resolved
	}

	t.Run("persistent docker volume honors explicit Block volumeMode and mounts mount-docker-data", func(t *testing.T) {
		t.Parallel()

		raw := &workspacesv1alpha1.Workspace{
			Name:      "ws-docker-block",
			Namespace: testObjNamespace,
			UID:       "00000000-0000-0000-0000-000000000010",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				RuntimeClassName: ptr.To("kata-clh"),
				Storage:          &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("10Gi")},
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
					Enabled: true,
					Volume: &workspacesv1alpha1.PersistentStorageSpec{
						Size:       resource.MustParse("50Gi"),
						VolumeMode: ptr.To(corev1.PersistentVolumeBlock),
					},
				},
			},
		}

		kube := k8stest.NewFakeClient(t, raw)

		resolved := resolve(t, baseConfig, raw)
		ws := New(raw)
		ws.Plan = resolved

		err := ws.SyncDocker(t.Context(), kube)
		blocked, ok := conditions.AsBlockedError(err)
		require.True(t, ok, "first pass blocks while PVC provisions")
		assert.Equal(t, string(workspacesv1alpha1.WorkspaceReasonDockerVolumeProvisioning), blocked.Reason)

		claim := new(corev1.PersistentVolumeClaim)
		require.NoError(t, kube.Get(t.Context(), types.NamespacedName{
			Namespace: testObjNamespace,
			Name:      dockerpvcs.PersistentName(raw),
		}, claim))
		assert.True(t, dockerpvcs.IsBlockVolume(claim), "persistent Docker PVC must be Block mode")
		assert.Equal(t, "fast-iscsi", ptr.Deref(claim.Spec.StorageClassName, ""))

		claim.Status.Phase = corev1.ClaimBound
		require.NoError(t, kube.Status().Update(t.Context(), claim))

		resolved = resolve(t, baseConfig, raw)
		ws = New(raw)
		ws.Plan = resolved
		require.NoError(t, ws.SyncDocker(t.Context(), kube))
		require.NotNil(t, resolved.Docker)
		assert.True(t, resolved.Docker.BlockVolume)
		assert.Equal(t, claim.Name, resolved.Docker.DataClaimName)

		resolved.HomeClaimName = volumeclaim.Name(volumeclaim.WorkspaceHome, raw.Name, 0)
		pod, err := workspaceobj.BuildRuntimePod(raw, resolved)
		require.NoError(t, err)

		_, hasMountSidecar := lo.Find(pod.Spec.InitContainers, func(c corev1.Container) bool {
			return c.Name == podspec.DockerMountContainerName
		})
		assert.True(t, hasMountSidecar, "Block persistent Docker PVC must attach mount-docker-data sidecar")
	})

	t.Run("persistent docker volume inherits cluster block default when volumeMode is omitted", func(t *testing.T) {
		t.Parallel()

		raw := &workspacesv1alpha1.Workspace{
			Name:      "ws-docker-inherit-block",
			Namespace: testObjNamespace,
			UID:       "00000000-0000-0000-0000-000000000011",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				RuntimeClassName: ptr.To("kata-clh"),
				Storage:          &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("10Gi")},
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
					Enabled: true,
					Volume: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("40Gi"),
					},
				},
			},
		}

		kube := k8stest.NewFakeClient(t, raw)
		resolved := resolve(t, baseConfig, raw)
		ws := New(raw)
		ws.Plan = resolved

		err := ws.SyncDocker(t.Context(), kube)
		_, ok := conditions.AsBlockedError(err)
		require.True(t, ok)

		claim := new(corev1.PersistentVolumeClaim)
		require.NoError(t, kube.Get(t.Context(), types.NamespacedName{
			Namespace: testObjNamespace,
			Name:      dockerpvcs.PersistentName(raw),
		}, claim))
		assert.True(t, dockerpvcs.IsBlockVolume(claim))
	})

	t.Run("existing Filesystem persistent docker PVC stays Filesystem when volumeMode is omitted", func(t *testing.T) {
		t.Parallel()

		raw := &workspacesv1alpha1.Workspace{
			Name:      "ws-docker-existing-fs",
			Namespace: testObjNamespace,
			UID:       "00000000-0000-0000-0000-000000000012",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				RuntimeClassName: ptr.To("kata-clh"),
				Storage:          &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("10Gi")},
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
					Enabled: true,
					Volume: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("30Gi"),
					},
				},
			},
		}
		existing := &corev1.PersistentVolumeClaim{
			Name:            dockerpvcs.PersistentName(raw),
			Namespace:       testObjNamespace,
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(raw, workspacesv1alpha1.GroupVersion.WithKind("Workspace"))},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceStorage: resource.MustParse("30Gi"),
					},
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}

		kube := k8stest.NewFakeClient(t, raw, existing)
		resolved := resolve(t, baseConfig, raw)
		ws := New(raw)
		ws.Plan = resolved

		require.NoError(t, ws.SyncDocker(t.Context(), kube))
		require.NotNil(t, resolved.Docker)
		assert.False(t, resolved.Docker.BlockVolume)
	})

	t.Run("explicit Block volumeMode rejects conflicting Filesystem PVC and unsupported runtime", func(t *testing.T) {
		t.Parallel()

		raw := &workspacesv1alpha1.Workspace{
			Name:      "ws-docker-conflict",
			Namespace: testObjNamespace,
			UID:       "00000000-0000-0000-0000-000000000013",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				RuntimeClassName: ptr.To("kata-clh"),
				Storage:          &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("10Gi")},
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
					Enabled: true,
					Volume: &workspacesv1alpha1.PersistentStorageSpec{
						Size:       resource.MustParse("30Gi"),
						VolumeMode: ptr.To(corev1.PersistentVolumeBlock),
					},
				},
			},
		}
		existing := &corev1.PersistentVolumeClaim{
			Name:            dockerpvcs.PersistentName(raw),
			Namespace:       testObjNamespace,
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(raw, workspacesv1alpha1.GroupVersion.WithKind("Workspace"))},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceStorage: resource.MustParse("30Gi"),
					},
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}

		kube := k8stest.NewFakeClient(t, raw, existing)
		resolved := resolve(t, baseConfig, raw)
		ws := New(raw)
		ws.Plan = resolved

		err := ws.SyncDocker(t.Context(), kube)
		blocked, ok := conditions.AsBlockedError(err)
		require.True(t, ok)
		assert.Equal(t, workspaceobj.ReasonIncompatibleRuntimeCapabilities, blocked.Reason)

		sysboxWS := &workspacesv1alpha1.Workspace{
			Name:      "ws-docker-sysbox-block",
			Namespace: testObjNamespace,
			UID:       "00000000-0000-0000-0000-000000000014",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				RuntimeClassName: ptr.To("sysbox-runc"),
				Storage:          &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("10Gi")},
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
					Enabled: true,
					Volume: &workspacesv1alpha1.PersistentStorageSpec{
						Size:       resource.MustParse("30Gi"),
						VolumeMode: ptr.To(corev1.PersistentVolumeBlock),
					},
				},
			},
		}
		sysboxKube := k8stest.NewFakeClient(t, sysboxWS)
		sysboxResolved := resolve(t, baseConfig, sysboxWS)
		sysboxObj := New(sysboxWS)
		sysboxObj.Plan = sysboxResolved

		err = sysboxObj.SyncDocker(t.Context(), sysboxKube)
		blocked, ok = conditions.AsBlockedError(err)
		require.True(t, ok)
		assert.Equal(t, workspaceobj.ReasonIncompatibleRuntimeCapabilities, blocked.Reason)
	})

	// ROOT CAUSE:
	//
	// After a runtime change, SyncDocker reused retained Block claims even
	// though the unprivileged Docker renderer rejects block storage.
	// Validate the actual claim mode before publishing the Docker plan.
	// Reference: https://github.com/nekomeowww/rc/pull/712
	for _, name := range []string{
		dockerpvcs.EphemeralName("ws-retained"),
		workspaceobj.WorkspaceDockerClaimName("warm-slot"),
	} {
		t.Run("rejects retained Block storage on an unprivileged runtime/"+name, func(t *testing.T) {
			t.Parallel()

			raw := &workspacesv1alpha1.Workspace{
				Name:      "ws-retained",
				Namespace: testObjNamespace,
				UID:       "00000000-0000-0000-0000-000000000015",
				Spec: workspacesv1alpha1.WorkspaceSpec{
					RuntimeClassName: ptr.To("sysbox-runc"),
					Storage:          &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("10Gi")},
					Docker:           &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
				},
			}
			kube := k8stest.NewFakeClient(t, raw)
			claim := dockerpvcs.NewEphemeral(raw, "fast-iscsi", resource.MustParse("20Gi"), true)
			claim.Name = name
			require.NoError(t, dockerpvcs.Create(t.Context(), kube, raw, claim))
			claim.Status.Phase = corev1.ClaimBound
			require.NoError(t, kube.Status().Update(t.Context(), claim))

			ws := New(raw)
			ws.Plan = resolve(t, baseConfig, raw)
			require.Equal(t, runtimedef.DockerModeUnprivileged, ws.Plan.RuntimeDef.DockerMode)

			err := ws.SyncDocker(t.Context(), kube)
			blocked, ok := conditions.AsBlockedError(err)
			require.True(t, ok, "expected an incompatible runtime condition, got %v", err)
			assert.Equal(t, workspaceobj.ReasonIncompatibleRuntimeCapabilities, blocked.Reason)
			assert.Nil(t, ws.Plan.Docker)
		})
	}

	t.Run("spec.docker.tmpfs bypasses cluster StorageClass and mounts guest memory emptyDir", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name      string
			tmpfs     *workspacesv1alpha1.WorkspaceDockerTmpfsSpec
			wantLimit string
		}{
			{
				name:      "defaults sizeLimit to docker.defaultStorage",
				tmpfs:     &workspacesv1alpha1.WorkspaceDockerTmpfsSpec{},
				wantLimit: "20Gi",
			},
			{
				name: "honors explicit sizeLimit",
				tmpfs: &workspacesv1alpha1.WorkspaceDockerTmpfsSpec{
					SizeLimit: ptr.To(resource.MustParse("12Gi")),
				},
				wantLimit: "12Gi",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				raw := &workspacesv1alpha1.Workspace{
					Name:      "ws-docker-tmpfs",
					Namespace: testObjNamespace,
					UID:       "00000000-0000-0000-0000-000000000015",
					Spec: workspacesv1alpha1.WorkspaceSpec{
						RuntimeClassName: ptr.To("kata-clh"),
						Storage:          &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("10Gi")},
						Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
							Enabled: true,
							Tmpfs:   tc.tmpfs,
						},
					},
				}

				kube := k8stest.NewFakeClient(t, raw)
				resolved := resolve(t, baseConfig, raw)
				ws := New(raw)
				ws.Plan = resolved

				require.NoError(t, ws.SyncDocker(t.Context(), kube))
				require.NotNil(t, resolved.Docker)
				assert.Empty(t, resolved.Docker.DataClaimName)
				assert.Empty(t, resolved.Docker.StorageClassName)
				assert.False(t, resolved.Docker.BlockVolume)
				require.NotNil(t, resolved.Docker.EphemeralStorage)
				assert.Equal(t, resource.MustParse(tc.wantLimit), *resolved.Docker.EphemeralStorage)

				pvcs := new(corev1.PersistentVolumeClaimList)
				require.NoError(t, kube.List(t.Context(), pvcs))
				assert.Empty(t, pvcs.Items, "tmpfs mode must not create any Docker PVC")

				assert.False(t, workspaceobj.WorkspaceEligibleForWarmPool(raw, resolved, "pool-default"))

				resolved.HomeClaimName = volumeclaim.Name(volumeclaim.WorkspaceHome, raw.Name, 0)
				pod, err := workspaceobj.BuildRuntimePod(raw, resolved)
				require.NoError(t, err)

				_, hasMountSidecar := lo.Find(pod.Spec.InitContainers, func(c corev1.Container) bool {
					return c.Name == podspec.DockerMountContainerName
				})
				assert.False(t, hasMountSidecar, "tmpfs mode must not attach mount-docker-data")

				vol, ok := lo.Find(pod.Spec.Volumes, func(v corev1.Volume) bool {
					return v.Name == podspec.DockerDataVolumeName
				})
				require.True(t, ok)
				require.NotNil(t, vol.EmptyDir)
				assert.Equal(t, corev1.StorageMediumMemory, vol.EmptyDir.Medium)
				require.NotNil(t, vol.EmptyDir.SizeLimit)
				assert.Equal(t, resource.MustParse(tc.wantLimit), *vol.EmptyDir.SizeLimit)
			})
		}
	})
}
