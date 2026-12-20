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

package environmentclaims_test

import (
	"context"
	stderrors "errors"
	"testing"
	"time"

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

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/environmentclaims"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	testNamespace   = "default"
	testSourceClaim = "env-cur-1"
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

func TestFindOneLive(t *testing.T) {
	t.Parallel()

	t.Run("returns nil when absent", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)
		cl := fake.NewClientBuilder().WithScheme(scheme).Build()
		s := newSession(scheme, cl, cl)

		claim, err := environmentclaims.FindOneLive(s, testNamespace, "missing")
		require.NoError(t, err)
		assert.Nil(t, claim)

		claim, err = environmentclaims.FindOneLive(s, testNamespace, "")
		require.NoError(t, err)
		assert.Nil(t, claim)
	})

	t.Run("reads directly from live reader", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)
		pvc := &corev1.PersistentVolumeClaim{
			Name:      testSourceClaim,
			Namespace: testNamespace,
			Status:    corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		cached := fake.NewClientBuilder().WithScheme(scheme).Build()
		live := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc).Build()
		s := newSession(scheme, cached, live)

		claim, err := environmentclaims.FindOneLive(s, testNamespace, testSourceClaim)
		require.NoError(t, err)
		require.NotNil(t, claim)
		assert.True(t, environmentclaims.IsBound(claim))
	})
}

func TestFindOnePrefixLiveOf(t *testing.T) {
	t.Parallel()

	ws := &workspacesv1alpha1.Workspace{
		Name:      "ws-1",
		Namespace: testNamespace,
		UID:       "ws-uid-1",
	}

	t.Run("returns resolved prefix claim owned by workspace", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)
		claimName := volumeclaim.WorkspaceEnvironmentName(ws.Name, "tools")
		pvc := &corev1.PersistentVolumeClaim{
			Name:            claimName,
			Namespace:       testNamespace,
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ws, workspacesv1alpha1.GroupVersion.WithKind("Workspace"))},
			Annotations:     map[string]string{workspacesv1alpha1.WorkspaceRevisionAnnotation: "4"},
		}
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc).Build()
		s := newSession(scheme, cl, cl)

		name, claim, err := environmentclaims.FindOnePrefixLiveOf(s, ws, "tools", claimName)
		require.NoError(t, err)
		assert.Equal(t, claimName, name)
		require.NotNil(t, claim)

		rev, ok := environmentclaims.Revision(claim)
		assert.True(t, ok)
		assert.Equal(t, int64(4), rev)
	})
}

func TestValidateCloneSource(t *testing.T) {
	t.Parallel()

	env := &workspacesv1alpha1.WorkspaceEnvironment{
		Name:      "dev",
		Namespace: testNamespace,
		UID:       "env-uid-1",
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			Storage: workspacesv1alpha1.PersistentStorageSpec{
				Size: resource.MustParse("10Gi"),
			},
		},
	}
	ownerRef := *metav1.NewControllerRef(env, workspacesv1alpha1.GroupVersion.WithKind("WorkspaceEnvironment"))

	t.Run("rejects empty source name permanently", func(t *testing.T) {
		t.Parallel()

		_, err := environmentclaims.ValidateCloneSource(env, "", nil, 2*time.Second)
		condErr, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimLost, condErr.Reason)
		assert.Zero(t, condErr.RequeueAfter)
	})

	t.Run("requeues when source claim does not exist yet", func(t *testing.T) {
		t.Parallel()

		_, err := environmentclaims.ValidateCloneSource(env, testSourceClaim, nil, 2*time.Second)
		condErr, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, "EnvironmentNotReady", condErr.Reason)
		assert.Equal(t, 2*time.Second, condErr.RequeueAfter)
	})

	t.Run("rejects claim not owned by environment", func(t *testing.T) {
		t.Parallel()

		foreign := &corev1.PersistentVolumeClaim{
			Name:      testSourceClaim,
			Namespace: testNamespace,
		}
		_, err := environmentclaims.ValidateCloneSource(env, testSourceClaim, foreign, 2*time.Second)
		condErr, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimConflict, condErr.Reason)
	})

	t.Run("rejects lost or terminating claim", func(t *testing.T) {
		t.Parallel()

		lost := &corev1.PersistentVolumeClaim{
			Name:            testSourceClaim,
			Namespace:       testNamespace,
			OwnerReferences: []metav1.OwnerReference{ownerRef},
			Status:          corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimLost},
		}
		_, err := environmentclaims.ValidateCloneSource(env, testSourceClaim, lost, 2*time.Second)
		condErr, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimLost, condErr.Reason)
	})

	t.Run("rejects volumeMode mismatch with requested storage spec", func(t *testing.T) {
		t.Parallel()

		block := corev1.PersistentVolumeBlock
		strictEnv := env.DeepCopy()
		strictEnv.Spec.Storage.VolumeMode = &block

		fsClaim := &corev1.PersistentVolumeClaim{
			Name:            testSourceClaim,
			Namespace:       testNamespace,
			OwnerReferences: []metav1.OwnerReference{ownerRef},
		}
		_, err := environmentclaims.ValidateCloneSource(strictEnv, testSourceClaim, fsClaim, 2*time.Second)
		condErr, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimConflict, condErr.Reason)
	})

	t.Run("returns actual volumeMode of owned source claim", func(t *testing.T) {
		t.Parallel()

		block := corev1.PersistentVolumeBlock
		blockClaim := &corev1.PersistentVolumeClaim{
			Name:            testSourceClaim,
			Namespace:       testNamespace,
			OwnerReferences: []metav1.OwnerReference{ownerRef},
			Spec:            corev1.PersistentVolumeClaimSpec{VolumeMode: &block},
		}
		mode, err := environmentclaims.ValidateCloneSource(env, testSourceClaim, blockClaim, 2*time.Second)
		require.NoError(t, err)
		assert.Equal(t, corev1.PersistentVolumeBlock, mode)
	})
}

func TestBuildersAndCreate(t *testing.T) {
	t.Parallel()

	env := &workspacesv1alpha1.WorkspaceEnvironment{
		Name:      "dev",
		Namespace: testNamespace,
		UID:       "env-uid-1",
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			Storage: workspacesv1alpha1.PersistentStorageSpec{
				Size: resource.MustParse("15Gi"),
			},
		},
	}

	ws := &workspacesv1alpha1.Workspace{
		Name:      "ws-1",
		Namespace: testNamespace,
		UID:       "ws-uid-1",
	}

	t.Run("builds and creates environment claim with annotations and dataSource", func(t *testing.T) {
		t.Parallel()

		scheme := newTestScheme(t)
		cl := fake.NewClientBuilder().WithScheme(scheme).Build()
		s := newSession(scheme, cl, cl)

		claim := environmentclaims.New(env, environmentclaims.Inputs{
			Name:             "environment-dev-draft-2",
			SourceClaimName:  "environment-dev-current-1",
			VolumeMode:       corev1.PersistentVolumeBlock,
			StorageClassName: "topolvm",
			Annotations:      map[string]string{"example.io/digest": "abc"},
		})

		require.NoError(t, environmentclaims.Create(s, env, claim))

		stored := new(corev1.PersistentVolumeClaim)
		require.NoError(t, cl.Get(context.Background(), client.ObjectKeyFromObject(claim), stored))
		assert.True(t, metav1.IsControlledBy(stored, env))
		assert.Equal(t, "dev", stored.Labels[workspacesv1alpha1.EnvironmentLabel])
		assert.Equal(t, "abc", stored.Annotations["example.io/digest"])
		assert.Equal(t, "topolvm", ptr.Deref(stored.Spec.StorageClassName, ""))
		assert.Equal(t, corev1.PersistentVolumeBlock, environmentclaims.VolumeMode(stored))
		require.NotNil(t, stored.Spec.DataSource)
		assert.Equal(t, "environment-dev-current-1", stored.Spec.DataSource.Name)

		duplicate := environmentclaims.New(env, environmentclaims.Inputs{
			Name:             "environment-dev-draft-2",
			SourceClaimName:  "environment-dev-current-1",
			VolumeMode:       corev1.PersistentVolumeBlock,
			StorageClassName: "topolvm",
		})
		err := environmentclaims.Create(s, env, duplicate)
		require.Error(t, err)
		assert.True(t, apierrors.IsAlreadyExists(err))
	})

	t.Run("builds prefix clone claim with RWO and dataSource", func(t *testing.T) {
		t.Parallel()

		block := corev1.PersistentVolumeBlock
		claim := environmentclaims.NewPrefix(ws, environmentclaims.PrefixInputs{
			Name:            "ws-1-env-tools",
			Revision:        2,
			Materialization: workspacesv1alpha1.EnvironmentMaterializationClone,
			SourceClaimName: "environment-tools-current-2",
			Storage: workspacesv1alpha1.PersistentStorageSpec{
				Size:             resource.MustParse("5Gi"),
				StorageClassName: "fast",
				VolumeMode:       &block,
				AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadOnlyMany},
			},
		})

		assert.Equal(t, "ws-1", claim.Labels[workspacesv1alpha1.WorkspaceManagedByLabel])
		assert.Equal(t, []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, claim.Spec.AccessModes)
		require.NotNil(t, claim.Spec.DataSource)
		assert.Equal(t, "environment-tools-current-2", claim.Spec.DataSource.Name)

		rev, ok := environmentclaims.Revision(claim)
		assert.True(t, ok)
		assert.Equal(t, int64(2), rev)
	})

	t.Run("builds prefix replay claim without dataSource", func(t *testing.T) {
		t.Parallel()

		claim := environmentclaims.NewPrefix(ws, environmentclaims.PrefixInputs{
			Name:            "ws-1-env-tools",
			Revision:        5,
			Materialization: workspacesv1alpha1.EnvironmentMaterializationReplay,
			Storage: workspacesv1alpha1.PersistentStorageSpec{
				Size: resource.MustParse("5Gi"),
			},
		})

		assert.Nil(t, claim.Spec.DataSource)
		assert.Equal(t, []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, claim.Spec.AccessModes)
	})
}

func TestGettersOnNil(t *testing.T) {
	t.Parallel()

	assert.False(t, environmentclaims.IsBound(nil))
	assert.False(t, environmentclaims.IsLost(nil))
	assert.Equal(t, corev1.PersistentVolumeFilesystem, environmentclaims.VolumeMode(nil))

	_, ok := environmentclaims.Revision(nil)
	assert.False(t, ok)
}
