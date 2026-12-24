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

package dockerclaims_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/dockerclaims"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const testNamespace = "default"

func newTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()

	s := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(s))
	require.NoError(t, workspacesv1alpha1.AddToScheme(s))

	return s
}

func newSession(scheme *runtime.Scheme, cl client.Client, live client.Reader) reconcilex.Session {
	return reconcilex.NewSession(
		context.Background(),
		reconcilex.NewKube(
			cl,
			reconcilex.WithLiveReader(live),
			reconcilex.WithScheme(scheme),
		),
	)
}

func TestNamesAndBuilders(t *testing.T) {
	t.Parallel()

	ws := &workspacesv1alpha1.Workspace{
		Name:      "ws-docker",
		Namespace: testNamespace,
		UID:       "ws-docker-uid",
	}

	assert.Equal(t, "ws-docker-docker", dockerclaims.PersistentName(ws))
	assert.Equal(t, "ws-docker-docker-ephemeral", dockerclaims.EphemeralName(ws.Name))

	recorded := ws.DeepCopy()
	recorded.Status.DockerVolumeClaimName = "custom-docker-pvc"
	assert.Equal(t, "custom-docker-pvc", dockerclaims.PersistentName(recorded))

	persistent := dockerclaims.NewPersistent(ws, "ws-docker-docker", workspacesv1alpha1.PersistentStorageSpec{
		StorageClassName: "gp3",
		Size:             resource.MustParse("30Gi"),
	})
	assert.Equal(t, "ws-docker", persistent.Labels[workspacesv1alpha1.WorkspaceManagedByLabel])
	assert.Empty(t, persistent.Labels[workspacesv1alpha1.WorkspaceVolumeRoleLabel])
	assert.Equal(t, "gp3", ptr.Deref(persistent.Spec.StorageClassName, ""))
	assert.Equal(t, []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, persistent.Spec.AccessModes)

	ephemeral := dockerclaims.NewEphemeral(ws, "topolvm", resource.MustParse("20Gi"), true)
	assert.Equal(t, dockerclaims.EphemeralName(ws.Name), ephemeral.Name)
	assert.Equal(t, workspacesv1alpha1.WorkspaceVolumeRoleEphemeralDocker, ephemeral.Labels[workspacesv1alpha1.WorkspaceVolumeRoleLabel])
	assert.True(t, dockerclaims.IsBlockVolume(ephemeral))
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
		regular := dockerclaims.NewEphemeral(ws, "fast", resource.MustParse("10Gi"), false)
		regular.OwnerReferences = []metav1.OwnerReference{ownerRef}

		persistent := dockerclaims.NewPersistent(ws, dockerclaims.PersistentName(ws), workspacesv1alpha1.PersistentStorageSpec{
			Size: resource.MustParse("30Gi"),
		})
		persistent.OwnerReferences = []metav1.OwnerReference{ownerRef}

		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, adopted, regular, persistent).Build()
		s := newSession(scheme, cl, cl)

		found, err := dockerclaims.FindAdoptedWarmLiveOf(s, ws)
		require.NoError(t, err)
		require.NotNil(t, found)
		assert.Equal(t, "warm-pod-1-docker", found.Name)
		assert.True(t, dockerclaims.IsBlockVolume(found))

		require.NoError(t, dockerclaims.DeleteEphemeralOf(s, ws))

		gotAdopted, err := dockerclaims.FindOneLive(s, testNamespace, adopted.Name)
		require.NoError(t, err)
		assert.Nil(t, gotAdopted)

		gotRegular, err := dockerclaims.FindOneLive(s, testNamespace, regular.Name)
		require.NoError(t, err)
		assert.Nil(t, gotRegular)

		gotPersistent, err := dockerclaims.FindOneLive(s, testNamespace, persistent.Name)
		require.NoError(t, err)
		assert.NotNil(t, gotPersistent, "persistent Docker PVC must not be deleted by DeleteEphemeralOf")
	})

	// ROOT CAUSE:
	//
	// DeleteEphemeralOf listed and fetched the ephemeral Docker PVCs live. It
	// runs in every suspended pass, so each suspend cost a live PVC list and
	// a live PVC GET per pass, also for a Workspace without Docker.
	//
	// It now reads the PVC cache. A PVC the cache has not seen yet triggers
	// a new pass through the Owns watch when it arrives.
	t.Run("reads nothing live", func(t *testing.T) {
		t.Parallel()

		ws := ws.DeepCopy()
		scheme := newTestScheme(t)
		regular := dockerclaims.NewEphemeral(ws, "fast", resource.MustParse("10Gi"), false)
		regular.OwnerReferences = []metav1.OwnerReference{ownerRef}

		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, regular).Build()
		live := k8stest.NewCallCounter()
		s := newSession(scheme, cl, live.Wrap(cl))

		require.NoError(t, dockerclaims.DeleteEphemeralOf(s, ws))
		assert.Zero(t, live.Snapshot().Reads())

		gotRegular, err := dockerclaims.FindOneLive(s, testNamespace, regular.Name)
		require.NoError(t, err)
		assert.Nil(t, gotRegular)
	})

	t.Run("creates PVC with controller reference and reads live", func(t *testing.T) {
		t.Parallel()

		ws := ws.DeepCopy()
		scheme := newTestScheme(t)
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws).Build()
		s := newSession(scheme, cl, cl)

		claim := dockerclaims.NewEphemeral(ws, "fast", resource.MustParse("10Gi"), false)
		require.NoError(t, dockerclaims.Create(s, ws, claim))

		stored, err := dockerclaims.FindOneLive(s, testNamespace, claim.Name)
		require.NoError(t, err)
		require.NotNil(t, stored)
		assert.True(t, dockerclaims.IsOwnedBy(stored, ws))
		assert.False(t, dockerclaims.IsBound(stored))
	})
}

func TestGettersOnNil(t *testing.T) {
	t.Parallel()

	assert.False(t, dockerclaims.IsOwnedBy(nil, nil))
	assert.False(t, dockerclaims.IsBound(nil))
	assert.False(t, dockerclaims.IsTerminating(nil))
	assert.False(t, dockerclaims.IsBlockVolume(nil))
}
