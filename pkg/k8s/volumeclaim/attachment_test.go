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

package volumeclaim

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestVolumeAttachmentHelpers(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, storagev1.AddToScheme(scheme))

	t.Run("empty pv name skips API lookup even when storagev1 is unregistered", func(t *testing.T) {
		t.Parallel()

		minimal := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(minimal))

		kube := fake.NewClientBuilder().WithScheme(minimal).Build()

		attached, err := HasVolumeAttachment(t.Context(), kube, "")
		require.NoError(t, err)
		assert.False(t, attached)

		attached, err = ClaimHasVolumeAttachment(t.Context(), kube, &corev1.PersistentVolumeClaim{
			Namespace: testNamespace, Name: "unbound",
		})
		require.NoError(t, err)
		assert.False(t, attached)
	})

	t.Run("detects active and terminating VolumeAttachments", func(t *testing.T) {
		t.Parallel()

		pvAttached := "pvc-attached"
		pvTerminating := "pvc-terminating"
		pvFree := "pvc-free"
		now := metav1.NewTime(time.Now())

		kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
			&corev1.PersistentVolumeClaim{
				Namespace: testNamespace, Name: "claim-attached",
				Spec: corev1.PersistentVolumeClaimSpec{VolumeName: pvAttached},
			},
			&corev1.PersistentVolumeClaim{
				Namespace: testNamespace, Name: "claim-terminating",
				Spec: corev1.PersistentVolumeClaimSpec{VolumeName: pvTerminating},
			},
			&corev1.PersistentVolumeClaim{
				Namespace: testNamespace, Name: "claim-free",
				Spec: corev1.PersistentVolumeClaimSpec{VolumeName: pvFree},
			},
			&storagev1.VolumeAttachment{
				Name: "csi-attached",
				Spec: storagev1.VolumeAttachmentSpec{
					Attacher: "tns.csi.io",
					NodeName: "node-1",
					Source:   storagev1.VolumeAttachmentSource{PersistentVolumeName: &pvAttached},
				},
				Status: storagev1.VolumeAttachmentStatus{Attached: true},
			},
			&storagev1.VolumeAttachment{
				Name:              "csi-terminating",
				DeletionTimestamp: &now,
				Finalizers:        []string{"external-attacher/tns-csi-io"},
				Spec: storagev1.VolumeAttachmentSpec{
					Attacher: "tns.csi.io",
					NodeName: "node-1",
					Source:   storagev1.VolumeAttachmentSource{PersistentVolumeName: &pvTerminating},
				},
				Status: storagev1.VolumeAttachmentStatus{Attached: false},
			},
		).Build()

		attached, err := ClaimNameHasVolumeAttachment(t.Context(), kube, testNamespace, "claim-attached")
		require.NoError(t, err)
		assert.True(t, attached)

		attached, err = ClaimNameHasVolumeAttachment(t.Context(), kube, testNamespace, "claim-terminating")
		require.NoError(t, err)
		assert.True(t, attached, "a terminating VolumeAttachment with finalizer still blocks detach")

		attached, err = ClaimNameHasVolumeAttachment(t.Context(), kube, testNamespace, "claim-free")
		require.NoError(t, err)
		assert.False(t, attached)

		attached, err = ClaimNameHasVolumeAttachment(t.Context(), kube, testNamespace, "claim-missing")
		require.NoError(t, err)
		assert.False(t, attached)
	})
}
