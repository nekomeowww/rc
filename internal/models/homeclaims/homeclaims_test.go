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

package homeclaims_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/homeclaims"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	testNamespace   = "default"
	testHomeClaim1  = "workspace-ws-1-home"
	testHomeClaimWS = "workspace-ws-home"
)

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

func TestFindOneLiveOf(t *testing.T) {
	t.Parallel()

	ws := &workspacesv1alpha1.Workspace{
		Name:      "ws-1",
		Namespace: testNamespace,
		UID:       "ws-uid-1",
	}

	t.Run("returns resolved name and nil claim when absent", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)
		cl := fake.NewClientBuilder().WithScheme(scheme).Build()
		s := newSession(scheme, cl, cl)

		name, claim, err := homeclaims.FindOneLiveOf(s, ws)
		require.NoError(t, err)
		assert.Equal(t, volumeclaim.Name(volumeclaim.WorkspaceHome, ws.Name, 0), name)
		assert.Nil(t, claim)
	})

	t.Run("reads recorded claim from live reader", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)
		recorded := ws.DeepCopy()
		recorded.Status.HomeVolumeClaimName = testHomeClaim1

		pvc := &corev1.PersistentVolumeClaim{
			Name:            testHomeClaim1,
			Namespace:       testNamespace,
			UID:             "pvc-uid-1",
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(recorded, workspacesv1alpha1.GroupVersion.WithKind("Workspace"))},
			Status:          corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}

		cached := fake.NewClientBuilder().WithScheme(scheme).Build()
		live := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc).Build()
		s := newSession(scheme, cached, live)

		name, claim, err := homeclaims.FindOneLiveOf(s, recorded)
		require.NoError(t, err)
		assert.Equal(t, testHomeClaim1, name)
		require.NotNil(t, claim)
		assert.Equal(t, types.UID("pvc-uid-1"), claim.UID)

		// Cached reader still sees nil until cache catches up.
		cachedName, cachedClaim, err := homeclaims.FindOneOf(s, recorded)
		require.NoError(t, err)
		assert.Equal(t, testHomeClaim1, cachedName)
		assert.Nil(t, cachedClaim)

		// When present in cache, FindOneOf returns it without hitting live reader.
		sCached := newSession(scheme, live, cached)
		cachedName, cachedClaim, err = homeclaims.FindOneOf(sCached, recorded)
		require.NoError(t, err)
		assert.Equal(t, testHomeClaim1, cachedName)
		require.NotNil(t, cachedClaim)
		assert.Equal(t, types.UID("pvc-uid-1"), cachedClaim.UID)
	})

	t.Run("reports conflict when existing claim has a different owner", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)
		pvc := &corev1.PersistentVolumeClaim{
			Name:      volumeclaim.Name(volumeclaim.WorkspaceHome, ws.Name, 0),
			Namespace: testNamespace,
		}
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc).Build()
		s := newSession(scheme, cl, cl)

		_, _, err := homeclaims.FindOneLiveOf(s, ws)
		require.Error(t, err)
		assert.True(t, volumeclaim.IsConflict(err))
	})
}

func TestNewAndCreate(t *testing.T) {
	t.Parallel()

	ws := &workspacesv1alpha1.Workspace{
		Name:      "ws-1",
		Namespace: testNamespace,
		UID:       "ws-uid-1",
	}

	t.Run("builds claim with storage class, clone source, and environment annotations", func(t *testing.T) {
		t.Parallel()

		block := corev1.PersistentVolumeBlock
		claim := homeclaims.New(ws, homeclaims.Inputs{
			Name: testHomeClaim1,
			Storage: workspacesv1alpha1.PersistentStorageSpec{
				Size:             resource.MustParse("20Gi"),
				StorageClassName: "fast-ssd",
				VolumeMode:       &block,
				AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOncePod},
			},
			Image:           "runner:v1",
			Revision:        3,
			Environment:     "dev-env",
			SourceClaimName: "environment-dev-env-current-3",
		})

		assert.Equal(t, testHomeClaim1, claim.Name)
		assert.Equal(t, testNamespace, claim.Namespace)
		assert.Equal(t, "ws-1", claim.Labels[workspacesv1alpha1.WorkspaceManagedByLabel])
		assert.Equal(t, "runner:v1", homeclaims.Image(claim))

		rev, ok := homeclaims.Revision(claim)
		assert.True(t, ok)
		assert.Equal(t, int64(3), rev)
		assert.Equal(t, "dev-env", homeclaims.SourceEnvironment(claim))
		assert.Equal(t, "fast-ssd", ptr.Deref(claim.Spec.StorageClassName, ""))
		assert.True(t, homeclaims.IsBlockVolume(claim))
		assert.True(t, homeclaims.IsReadWriteOncePod(claim))
		require.NotNil(t, claim.Spec.DataSource)
		assert.Equal(t, "PersistentVolumeClaim", claim.Spec.DataSource.Kind)
		assert.Equal(t, "environment-dev-env-current-3", claim.Spec.DataSource.Name)
		_, isSnap := homeclaims.SourceSnapshot(claim)
		assert.False(t, isSnap)
	})

	t.Run("builds claim restoring from VolumeSnapshot DataSource", func(t *testing.T) {
		t.Parallel()

		claim := homeclaims.New(ws, homeclaims.Inputs{
			Name: testHomeClaim1,
			Storage: workspacesv1alpha1.PersistentStorageSpec{
				Size:             resource.MustParse("20Gi"),
				StorageClassName: "gp3-wffc-prvi",
			},
			Image:              "runner:snap-v1",
			SourceSnapshotName: "ws-1-snap-1234",
		})

		require.NotNil(t, claim.Spec.DataSource)
		assert.Equal(t, "snapshot.storage.k8s.io", ptr.Deref(claim.Spec.DataSource.APIGroup, ""))
		assert.Equal(t, "VolumeSnapshot", claim.Spec.DataSource.Kind)
		assert.Equal(t, "ws-1-snap-1234", claim.Spec.DataSource.Name)

		snapName, ok := homeclaims.SourceSnapshot(claim)
		assert.True(t, ok)
		assert.Equal(t, "ws-1-snap-1234", snapName)
	})

	t.Run("sets controller reference and creates claim", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)
		cl := fake.NewClientBuilder().WithScheme(scheme).Build()
		s := newSession(scheme, cl, cl)

		claim := homeclaims.New(ws, homeclaims.Inputs{
			Name: testHomeClaim1,
			Storage: workspacesv1alpha1.PersistentStorageSpec{
				Size: resource.MustParse("10Gi"),
			},
			Image: "runner:v1",
		})

		require.NoError(t, homeclaims.Create(s, ws, claim))

		stored := new(corev1.PersistentVolumeClaim)
		require.NoError(t, cl.Get(context.Background(), client.ObjectKeyFromObject(claim), stored))
		assert.True(t, metav1.IsControlledBy(stored, ws))
		assert.Nil(t, stored.Spec.StorageClassName)
		assert.Nil(t, stored.Spec.DataSource)
		assert.Empty(t, homeclaims.SourceEnvironment(stored))
	})
}

func TestDeleteWithUID(t *testing.T) {
	t.Parallel()

	t.Run("passes UID precondition when deleting", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)
		pvc := &corev1.PersistentVolumeClaim{
			Name:      testHomeClaim1,
			Namespace: testNamespace,
			UID:       "pvc-uid-1",
		}

		var gotUID types.UID

		cl := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(pvc).
			WithInterceptorFuncs(interceptor.Funcs{
				Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					var delOpts client.DeleteOptions
					for _, opt := range opts {
						opt.ApplyToDelete(&delOpts)
					}

					if delOpts.Preconditions != nil && delOpts.Preconditions.UID != nil {
						gotUID = *delOpts.Preconditions.UID
					}

					return c.Delete(ctx, obj, opts...)
				},
			}).
			Build()
		s := newSession(scheme, cl, cl)

		deleted, err := homeclaims.DeleteWithUID(s, testNamespace, testHomeClaim1, "pvc-uid-1")
		require.NoError(t, err)
		assert.True(t, deleted)
		assert.Equal(t, types.UID("pvc-uid-1"), gotUID)
	})

	t.Run("returns error when UID is empty", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)
		cl := fake.NewClientBuilder().WithScheme(scheme).Build()
		s := newSession(scheme, cl, cl)

		_, err := homeclaims.DeleteWithUID(s, testNamespace, testHomeClaim1, "")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "missing observed UID")
	})

	t.Run("no-ops on empty name or missing PVC", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)
		cl := fake.NewClientBuilder().WithScheme(scheme).Build()
		s := newSession(scheme, cl, cl)

		deleted, err := homeclaims.DeleteWithUID(s, testNamespace, "", "")
		require.NoError(t, err)
		assert.False(t, deleted)

		deleted, err = homeclaims.DeleteWithUID(s, testNamespace, "missing", "pvc-uid-1")
		require.NoError(t, err)
		assert.False(t, deleted)
	})
}

func TestArchiveAndProvisioningPredicates(t *testing.T) {
	t.Parallel()

	t.Run("brand-new workspace needs provisioning", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{Name: "ws"}
		assert.False(t, homeclaims.RecoverableFromArchive(ws))
		assert.True(t, homeclaims.NeedsProvisioning(ws))
	})

	t.Run("recorded home without archive does not need provisioning", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name: "ws",
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: testHomeClaimWS,
			},
		}
		assert.False(t, homeclaims.RecoverableFromArchive(ws))
		assert.False(t, homeclaims.NeedsProvisioning(ws))
	})

	t.Run("archived workspace provisions only when not suspended", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name: "ws",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: testHomeClaimWS,
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
				},
			},
		}
		assert.True(t, homeclaims.RecoverableFromArchive(ws))
		assert.False(t, homeclaims.NeedsProvisioning(ws))

		ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
		assert.True(t, homeclaims.NeedsProvisioning(ws))
	})

	t.Run("restoring workspace is recoverable only when snapshot ID is recorded", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name: "ws",
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: testHomeClaimWS,
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State: workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
				},
			},
		}
		assert.False(t, homeclaims.RecoverableFromArchive(ws))
		assert.False(t, homeclaims.NeedsProvisioning(ws))

		ws.Status.StorageArchive.SnapshotID = "snap-1"
		assert.True(t, homeclaims.RecoverableFromArchive(ws))
		assert.True(t, homeclaims.NeedsProvisioning(ws))
	})
}

func TestClaimGetters(t *testing.T) {
	t.Parallel()

	assert.False(t, homeclaims.IsBound(nil))
	assert.False(t, homeclaims.IsBlockVolume(nil))
	assert.False(t, homeclaims.IsReadWriteOncePod(nil))
	assert.Empty(t, homeclaims.Image(nil))
	assert.Empty(t, homeclaims.SourceEnvironment(nil))

	_, ok := homeclaims.Revision(nil)
	assert.False(t, ok)

	bound := &corev1.PersistentVolumeClaim{
		Annotations: map[string]string{
			workspacesv1alpha1.WorkspaceRevisionAnnotation: "not-a-number",
		},
		Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
	}
	assert.True(t, homeclaims.IsBound(bound))

	_, ok = homeclaims.Revision(bound)
	assert.False(t, ok)
}
