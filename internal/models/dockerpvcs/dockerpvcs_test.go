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

package dockerpvcs_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/dockerpvcs"
)

const testNamespace = "default"

func newTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()

	s := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(s))
	require.NoError(t, workspacesv1alpha1.AddToScheme(s))

	return s
}

func TestNamesAndBuilders(t *testing.T) {
	t.Parallel()

	ws := &workspacesv1alpha1.Workspace{
		Name:      "ws-docker",
		Namespace: testNamespace,
		UID:       "ws-docker-uid",
	}

	assert.Equal(t, "ws-docker-docker", dockerpvcs.PersistentName(ws))
	assert.Equal(t, "ws-docker-docker-ephemeral", dockerpvcs.EphemeralName(ws.Name))

	recorded := ws.DeepCopy()
	recorded.Status.DockerVolumeClaimName = "custom-docker-pvc"
	assert.Equal(t, "custom-docker-pvc", dockerpvcs.PersistentName(recorded))

	persistent := dockerpvcs.NewPersistent(ws, "ws-docker-docker", workspacesv1alpha1.PersistentStorageSpec{
		StorageClassName: "gp3",
		Size:             resource.MustParse("30Gi"),
	})
	assert.Equal(t, "ws-docker", persistent.Labels[workspacesv1alpha1.WorkspaceManagedByLabel])
	assert.Empty(t, persistent.Labels[workspacesv1alpha1.WorkspaceVolumeRoleLabel])
	assert.Equal(t, "gp3", ptr.Deref(persistent.Spec.StorageClassName, ""))
	assert.Equal(t, []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, persistent.Spec.AccessModes)
	assert.Nil(t, persistent.Spec.VolumeMode)
	assert.False(t, dockerpvcs.IsBlockVolume(persistent))

	persistentBlock := dockerpvcs.NewPersistent(ws, "ws-docker-docker", workspacesv1alpha1.PersistentStorageSpec{
		StorageClassName: "iscsi-block",
		Size:             resource.MustParse("50Gi"),
		VolumeMode:       ptr.To(corev1.PersistentVolumeBlock),
	})
	assert.True(t, dockerpvcs.IsBlockVolume(persistentBlock))
	assert.Equal(t, corev1.PersistentVolumeBlock, ptr.Deref(persistentBlock.Spec.VolumeMode, ""))

	persistentFS := dockerpvcs.NewPersistent(ws, "ws-docker-docker", workspacesv1alpha1.PersistentStorageSpec{
		StorageClassName: "gp3",
		Size:             resource.MustParse("30Gi"),
		VolumeMode:       ptr.To(corev1.PersistentVolumeFilesystem),
	})
	assert.False(t, dockerpvcs.IsBlockVolume(persistentFS))
	assert.Equal(t, corev1.PersistentVolumeFilesystem, ptr.Deref(persistentFS.Spec.VolumeMode, ""))

	ephemeral := dockerpvcs.NewEphemeral(ws, "topolvm", resource.MustParse("20Gi"), true)
	assert.Equal(t, dockerpvcs.EphemeralName(ws.Name), ephemeral.Name)
	assert.Equal(t, workspacesv1alpha1.WorkspaceVolumeRoleEphemeralDocker, ephemeral.Labels[workspacesv1alpha1.WorkspaceVolumeRoleLabel])
	assert.True(t, dockerpvcs.IsBlockVolume(ephemeral))
}

func TestFindAdoptedAndDeleteEphemeral(t *testing.T) {
	t.Parallel()

	ws := &workspacesv1alpha1.Workspace{
		Name:      "ws-docker",
		Namespace: testNamespace,
		UID:       "ws-docker-uid",
		Status: workspacesv1alpha1.WorkspaceStatus{
			PodName: "warm-pod-1",
		},
	}
	ownerRef := *metav1.NewControllerRef(ws, workspacesv1alpha1.GroupVersion.WithKind("Workspace"))

	t.Run("finds adopted warm Docker PVC and deletes all owned ephemeral Docker PVCs", func(t *testing.T) {
		t.Parallel()

		ws := ws.DeepCopy()
		scheme := newTestScheme(t)
		block := corev1.PersistentVolumeBlock
		adopted := &corev1.PersistentVolumeClaim{
			Name:            "warm-pod-1-docker",
			Namespace:       testNamespace,
			OwnerReferences: []metav1.OwnerReference{ownerRef},
			Labels: map[string]string{
				workspacesv1alpha1.WorkspaceManagedByLabel:  ws.Name,
				workspacesv1alpha1.WorkspaceVolumeRoleLabel: workspacesv1alpha1.WorkspaceVolumeRoleEphemeralDocker,
			},
			Spec: corev1.PersistentVolumeClaimSpec{VolumeMode: &block},
		}
		regular := dockerpvcs.NewEphemeral(ws, "fast", resource.MustParse("10Gi"), false)
		regular.OwnerReferences = []metav1.OwnerReference{ownerRef}

		persistent := dockerpvcs.NewPersistent(ws, dockerpvcs.PersistentName(ws), workspacesv1alpha1.PersistentStorageSpec{
			Size: resource.MustParse("30Gi"),
		})
		persistent.OwnerReferences = []metav1.OwnerReference{ownerRef}

		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, adopted, regular, persistent).Build()

		found, err := dockerpvcs.FindAdoptedWarmLiveOf(context.Background(), cl, ws)
		require.NoError(t, err)
		require.NotNil(t, found)
		assert.Equal(t, "warm-pod-1-docker", found.Name)
		assert.True(t, dockerpvcs.IsBlockVolume(found))

		require.NoError(t, dockerpvcs.DeleteEphemeralOf(context.Background(), cl, ws))

		gotAdopted, err := dockerpvcs.FindOneLive(context.Background(), cl, testNamespace, adopted.Name)
		require.NoError(t, err)
		assert.Nil(t, gotAdopted)

		gotRegular, err := dockerpvcs.FindOneLive(context.Background(), cl, testNamespace, regular.Name)
		require.NoError(t, err)
		assert.Nil(t, gotRegular)

		gotPersistent, err := dockerpvcs.FindOneLive(context.Background(), cl, testNamespace, persistent.Name)
		require.NoError(t, err)
		assert.NotNil(t, gotPersistent, "persistent Docker PVC must not be deleted by DeleteEphemeralOf")
	})

	// ROOT CAUSE:
	//
	// DeleteEphemeralOf deleted each ephemeral Docker PVC it read from the
	// cache by name only. When the cached claim was gone and a new claim with
	// the same name had been created, it deleted the new claim.
	//
	// The delete now carries the observed UID as a precondition, and the
	// conflict it gets for a replacement is left for the next pass to re-read.
	t.Run("leaves a same-name Docker PVC created after the cache read", func(t *testing.T) {
		t.Parallel()

		ws := ws.DeepCopy()
		observed := dockerpvcs.NewEphemeral(ws, "fast", resource.MustParse("10Gi"), false)
		observed.OwnerReferences = []metav1.OwnerReference{ownerRef}
		observed.UID = "observed-claim-uid"

		base := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(ws, observed).Build()
		cl := interceptor.NewClient(base, interceptor.Funcs{
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				// The cached claim was replaced after the cache read.
				replacement := observed.DeepCopy()
				replacement.ResourceVersion = ""
				replacement.UID = "replacement-claim-uid"

				require.NoError(t, c.Delete(ctx, observed.DeepCopy()))
				require.NoError(t, c.Create(ctx, replacement))

				// NOTICE: the fake client checks only a resourceVersion
				// precondition, so the API server's UID check is applied here.
				deleteOptions := new(client.DeleteOptions).ApplyOptions(opts)
				if deleteOptions.Preconditions != nil && deleteOptions.Preconditions.UID != nil && *deleteOptions.Preconditions.UID != replacement.UID {
					return apierrors.NewConflict(corev1.Resource("persistentvolumeclaims"), obj.GetName(), errors.New("UID precondition failed"))
				}

				return c.Delete(ctx, obj, opts...)
			},
		})

		require.NoError(t, dockerpvcs.DeleteEphemeralOf(context.Background(), cl, ws), "a UID conflict is re-read next pass, not an error")

		current, err := dockerpvcs.FindOneLive(context.Background(), base, testNamespace, observed.Name)
		require.NoError(t, err)
		require.NotNil(t, current, "the replacement Docker PVC survives")
		assert.Equal(t, "replacement-claim-uid", string(current.UID))
	})

	t.Run("creates PVC with controller reference and reads live", func(t *testing.T) {
		t.Parallel()

		ws := ws.DeepCopy()
		scheme := newTestScheme(t)
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws).Build()

		claim := dockerpvcs.NewEphemeral(ws, "fast", resource.MustParse("10Gi"), false)
		require.NoError(t, dockerpvcs.Create(context.Background(), cl, ws, claim))

		stored, err := dockerpvcs.FindOneLive(context.Background(), cl, testNamespace, claim.Name)
		require.NoError(t, err)
		require.NotNil(t, stored)
		assert.True(t, dockerpvcs.IsOwnedBy(stored, ws))
		assert.False(t, dockerpvcs.IsBound(stored))
	})

	// ROOT CAUSE:
	//
	// findAdoptedWarm ignored errors from reader.List and fell through to the
	// legacy name lookup, returning (nil, nil) when no legacy claim existed.
	// Callers then treated a transient list failure as "no adopted warm Docker
	// PVC" and created a duplicate ephemeral Docker PVC.
	//
	// findAdoptedWarm now returns the list error instead of swallowing it.
	t.Run("returns list errors when finding an adopted warm Docker PVC", func(t *testing.T) {
		t.Parallel()

		ws := ws.DeepCopy()
		ws.Status.PodName = ""

		listErr := errors.New("apiserver unavailable")
		base := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(ws).Build()
		cl := interceptor.NewClient(base, interceptor.Funcs{
			List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
				return listErr
			},
		})

		found, err := dockerpvcs.FindAdoptedWarmLiveOf(context.Background(), cl, ws)
		require.ErrorIs(t, err, listErr)
		assert.Nil(t, found)

		found, err = dockerpvcs.FindAdoptedWarmOf(context.Background(), cl, ws)
		require.ErrorIs(t, err, listErr)
		assert.Nil(t, found)
	})
}

func TestGettersOnNil(t *testing.T) {
	t.Parallel()

	assert.False(t, dockerpvcs.IsOwnedBy(nil, nil))
	assert.False(t, dockerpvcs.IsBound(nil))
	assert.False(t, dockerpvcs.IsTerminating(nil))
	assert.False(t, dockerpvcs.IsBlockVolume(nil))
}
