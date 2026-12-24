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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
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

func TestFailureReason(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))

	// ROOT CAUSE:
	//
	// persistentVolumeClaimFailure previously iterated EventList.Items backwards
	// assuming kube-apiserver returned Events in chronological order. Because
	// EventList ordering is undefined, an older Warning event could shadow a
	// newer failure reason.
	//
	// FailureReason selects the matching Warning event with the latest timestamp.
	t.Run("selects newest Warning event regardless of EventList order and filters by UID", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		claim := &corev1.PersistentVolumeClaim{
			Name:      testClaimName,
			Namespace: testClaimNamespace,
			UID:       types.UID("pvc-uid-2"),
		}

		newer := &corev1.Event{
			Name:          "a-newer",
			Namespace:     testClaimNamespace,
			Type:          corev1.EventTypeWarning,
			Reason:        testProvisioningFailed,
			Message:       "disk quota exceeded",
			LastTimestamp: metav1.NewTime(now),
			InvolvedObject: corev1.ObjectReference{
				Kind: testPVCKind,
				Name: testClaimName,
				UID:  types.UID("pvc-uid-2"),
			},
		}
		older := &corev1.Event{
			Name:          "z-older",
			Namespace:     testClaimNamespace,
			Type:          corev1.EventTypeWarning,
			Reason:        testProvisioningFailed,
			Message:       "stale error",
			LastTimestamp: metav1.NewTime(now.Add(-10 * time.Minute)),
			InvolvedObject: corev1.ObjectReference{
				Kind: testPVCKind,
				Name: testClaimName,
				UID:  types.UID("pvc-uid-2"),
			},
		}
		wrongUID := &corev1.Event{
			Name:          "zz-other-uid",
			Namespace:     testClaimNamespace,
			Type:          corev1.EventTypeWarning,
			Reason:        testProvisioningFailed,
			Message:       "wrong incarnation",
			LastTimestamp: metav1.NewTime(now.Add(time.Minute)),
			InvolvedObject: corev1.ObjectReference{
				Kind: testPVCKind,
				Name: testClaimName,
				UID:  types.UID("pvc-uid-1"),
			},
		}

		cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(newer, older, wrongUID).Build()

		reason, msg, err := volumeclaim.FailureReason(t.Context(), cli, claim)
		require.NoError(t, err)
		assert.Equal(t, volumeclaim.ReasonProvisioningFailed, reason)
		assert.Contains(t, msg, "disk quota exceeded")
	})

	// ROOT CAUSE:
	//
	// For a claim that names a StorageClass that does not exist, the PV
	// controller records a ProvisioningFailed Warning. The Warning stays
	// listed for the Event TTL after the class is created, so FailureReason
	// kept reporting it, and a WaitForFirstConsumer Home never got the Pod
	// that binds it.
	//
	// FailureReason ignores Warnings recorded before the claim's StorageClass
	// was created.
	t.Run("ignores a Warning recorded before the claim's StorageClass existed", func(t *testing.T) {
		t.Parallel()

		withStorage := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(withStorage))
		require.NoError(t, storagev1.AddToScheme(withStorage))

		created := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		class := &storagev1.StorageClass{
			Name:              "late",
			CreationTimestamp: metav1.NewTime(created),
		}
		claim := &corev1.PersistentVolumeClaim{
			Name:      testClaimName,
			Namespace: testClaimNamespace,
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: ptr.To(class.Name),
			},
		}
		missingClass := &corev1.Event{
			Name:          "missing-class",
			Namespace:     testClaimNamespace,
			Type:          corev1.EventTypeWarning,
			Reason:        testProvisioningFailed,
			Message:       `storageclass.storage.k8s.io "late" not found`,
			LastTimestamp: metav1.NewTime(created.Add(-time.Minute)),
			InvolvedObject: corev1.ObjectReference{
				Kind: testPVCKind,
				Name: testClaimName,
			},
		}

		cli := fake.NewClientBuilder().WithScheme(withStorage).WithObjects(class, missingClass).Build()

		reason, _, err := volumeclaim.FailureReason(t.Context(), cli, claim)
		require.NoError(t, err)
		assert.Empty(t, reason)

		later := missingClass.DeepCopy()
		later.Name = "quota"
		later.ResourceVersion = ""
		later.Message = "disk quota exceeded"
		later.LastTimestamp = metav1.NewTime(created.Add(time.Minute))
		require.NoError(t, cli.Create(t.Context(), later))

		reason, msg, err := volumeclaim.FailureReason(t.Context(), cli, claim)
		require.NoError(t, err)
		assert.Equal(t, volumeclaim.ReasonProvisioningFailed, reason)
		assert.Contains(t, msg, "disk quota exceeded")
	})

	t.Run("ignores Normal events and returns empty when no Warning matches", func(t *testing.T) {
		t.Parallel()

		claim := &corev1.PersistentVolumeClaim{
			Name:      testClaimName,
			Namespace: testClaimNamespace,
		}
		normal := &corev1.Event{
			Name:      "normal-ev",
			Namespace: testClaimNamespace,
			Type:      corev1.EventTypeNormal,
			Reason:    "ExternalProvisioning",
			Message:   "waiting",
			InvolvedObject: corev1.ObjectReference{
				Kind: testPVCKind,
				Name: testClaimName,
			},
		}
		cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(normal).Build()

		reason, msg, err := volumeclaim.FailureReason(t.Context(), cli, claim)
		require.NoError(t, err)
		assert.Empty(t, reason)
		assert.Empty(t, msg)
	})
}
