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

package volumeclaim_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	testClaimName          = "home"
	testClaimNamespace     = "team"
	testPVCKind            = "PersistentVolumeClaim"
	testProvisioningFailed = "ProvisioningFailed"
)

func TestBindsOnFirstConsumer(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, storagev1.AddToScheme(scheme))

	wffc := storagev1.VolumeBindingWaitForFirstConsumer
	immediate := storagev1.VolumeBindingImmediate

	t.Run("returns true for Pending PVC with explicit WFFC StorageClass", func(t *testing.T) {
		t.Parallel()

		sc := &storagev1.StorageClass{
			Name:              "fast-local",
			VolumeBindingMode: &wffc,
		}
		claim := &corev1.PersistentVolumeClaim{
			Name:      testClaimName,
			Namespace: testClaimNamespace,
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: ptr.To(sc.Name),
			},
			Status: corev1.PersistentVolumeClaimStatus{
				Phase: corev1.ClaimPending,
			},
		}
		cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(sc).Build()

		binds, err := volumeclaim.BindsOnFirstConsumer(t.Context(), cli, claim)
		require.NoError(t, err)
		assert.True(t, binds)
	})

	t.Run("returns false when PVC is already Bound", func(t *testing.T) {
		t.Parallel()

		claim := &corev1.PersistentVolumeClaim{
			Name:      testClaimName,
			Namespace: testClaimNamespace,
			Status: corev1.PersistentVolumeClaimStatus{
				Phase: corev1.ClaimBound,
			},
		}
		cli := fake.NewClientBuilder().WithScheme(scheme).Build()

		binds, err := volumeclaim.BindsOnFirstConsumer(t.Context(), cli, claim)
		require.NoError(t, err)
		assert.False(t, binds)
	})

	t.Run("inspects cluster default StorageClass including beta annotation when storageClassName is omitted", func(t *testing.T) {
		t.Parallel()

		sc := &storagev1.StorageClass{
			Name: "default-wffc",
			Annotations: map[string]string{
				"storageclass.beta.kubernetes.io/is-default-class": "true",
			},
			VolumeBindingMode: &wffc,
		}
		claim := &corev1.PersistentVolumeClaim{
			Name:      testClaimName,
			Namespace: testClaimNamespace,
			Status: corev1.PersistentVolumeClaimStatus{
				Phase: corev1.ClaimPending,
			},
		}
		cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(sc).Build()

		binds, err := volumeclaim.BindsOnFirstConsumer(t.Context(), cli, claim)
		require.NoError(t, err)
		assert.True(t, binds)
	})

	t.Run("returns false for Immediate StorageClass or missing StorageClass", func(t *testing.T) {
		t.Parallel()

		sc := &storagev1.StorageClass{
			Name:              "immediate-sc",
			VolumeBindingMode: &immediate,
		}
		claim := &corev1.PersistentVolumeClaim{
			Name:      testClaimName,
			Namespace: testClaimNamespace,
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: ptr.To(sc.Name),
			},
			Status: corev1.PersistentVolumeClaimStatus{
				Phase: corev1.ClaimPending,
			},
		}
		cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(sc).Build()

		binds, err := volumeclaim.BindsOnFirstConsumer(t.Context(), cli, claim)
		require.NoError(t, err)
		assert.False(t, binds)

		missing := claim.DeepCopy()
		missing.Spec.StorageClassName = ptr.To("does-not-exist")
		binds, err = volumeclaim.BindsOnFirstConsumer(t.Context(), cli, missing)
		require.NoError(t, err)
		assert.False(t, binds)
	})
}

func TestIsNodeLocalCloneStorageClass(t *testing.T) {
	t.Parallel()

	const topolvmProvisioner = "topolvm.io"

	wffc := storagev1.VolumeBindingWaitForFirstConsumer
	immediate := storagev1.VolumeBindingImmediate

	t.Run("matches node-local CSI provisioners with WaitForFirstConsumer", func(t *testing.T) {
		t.Parallel()

		for _, provisioner := range []string{
			topolvmProvisioner,
			"rancher.io/local-path",
			"local.csi.openebs.io",
			"openebs.io/local",
		} {
			sc := &storagev1.StorageClass{
				Provisioner:       provisioner,
				VolumeBindingMode: &wffc,
			}
			assert.True(t, volumeclaim.IsNodeLocalCloneStorageClass(sc), "expected %s to match", provisioner)
		}
	})

	t.Run("rejects nil, non-WFFC, and network CSI provisioners", func(t *testing.T) {
		t.Parallel()

		assert.False(t, volumeclaim.IsNodeLocalCloneStorageClass(nil))
		assert.False(t, volumeclaim.IsNodeLocalCloneStorageClass(&storagev1.StorageClass{
			Provisioner:       topolvmProvisioner,
			VolumeBindingMode: &immediate,
		}))
		assert.False(t, volumeclaim.IsNodeLocalCloneStorageClass(&storagev1.StorageClass{
			Provisioner: topolvmProvisioner,
		}))
		assert.False(t, volumeclaim.IsNodeLocalCloneStorageClass(&storagev1.StorageClass{
			Provisioner:       "ebs.csi.aws.com",
			VolumeBindingMode: &wffc,
		}))
	})
}
