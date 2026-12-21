package workspaces

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

// ROOT CAUSE:
//
// environmentVolumeClaimWithDefaults applies EnvDefaults.Storage.VolumeMode
// (for example Block) when environment.Spec.Storage.VolumeMode is nil, but
// environmentStorageShapeMatches compared claim.Spec.VolumeMode against
// storage.VolumeModeOrDefault() (which defaults to Filesystem). On every
// subsequent reconcile, the existing Block PVC failed the shape check and
// deadlocked the WorkspaceEnvironment in VolumeClaimSpecChanged.
//
// Only reject a VolumeMode mismatch when storage.VolumeMode is explicitly set.
func TestEnvironmentStorageShapeMatches(t *testing.T) {
	t.Parallel()

	t.Run("accepts block PVC created from env defaults when spec volumeMode is nil", func(t *testing.T) {
		t.Parallel()

		block := corev1.PersistentVolumeBlock
		claim := &corev1.PersistentVolumeClaim{
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{
					corev1.ReadWriteOnce,
				},
				VolumeMode: &block,
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceStorage: resource.MustParse("10Gi"),
					},
				},
			},
		}
		storage := workspacesv1alpha1.PersistentStorageSpec{
			Size: resource.MustParse("10Gi"),
		}

		assert.True(t, EnvironmentStorageShapeMatches(claim, storage))
	})

	t.Run("rejects volumeMode mismatch when spec volumeMode is explicitly set", func(t *testing.T) {
		t.Parallel()

		block := corev1.PersistentVolumeBlock
		fs := corev1.PersistentVolumeFilesystem
		claim := &corev1.PersistentVolumeClaim{
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{
					corev1.ReadWriteOnce,
				},
				VolumeMode: &block,
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceStorage: resource.MustParse("10Gi"),
					},
				},
			},
		}
		storage := workspacesv1alpha1.PersistentStorageSpec{
			Size:       resource.MustParse("10Gi"),
			VolumeMode: &fs,
		}

		assert.False(t, EnvironmentStorageShapeMatches(claim, storage))
	})
}
