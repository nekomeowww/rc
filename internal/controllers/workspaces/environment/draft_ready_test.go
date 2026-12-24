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

package environmentctrl

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// ROOT CAUSE:
//
// Draft PVC creation used default storage VolumeMode instead of inspecting the
// source PVC's Spec.VolumeMode. When managerConfig defaulted env storage to
// Block while environment.Spec.Storage.VolumeMode was nil, current-1 was
// created with volumeMode: Block, but draft-2 was created with volumeMode:
// Filesystem, causing CSI volume cloning to fail.
//
// Preserve the source PVC's VolumeMode on cloned draft PVCs.
func TestEnvironmentCloneVolumeMode(t *testing.T) {
	t.Parallel()

	t.Run("draft inherits the current volume mode", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)

		env := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       "block-home",
			Namespace:  testNamespace,
			UID:        types.UID("block-home-uid"),
			Generation: 1,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image: testRuntimeImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass,
					Size:             resource.MustParse("10Gi"),
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				CurrentRevision:        1,
				CurrentImage:           testRuntimeImage,
				CurrentVolumeClaimName: testHomeRevision,
				Revisions: []workspacesv1alpha1.EnvironmentRevision{
					{
						Revision:        1,
						VolumeClaimName: testHomeRevision,
					},
				},
			},
		}

		source := environmentVolumeClaim(env, testHomeRevision, "")
		source.Spec.VolumeMode = new(corev1.PersistentVolumeBlock)
		require.NoError(t, controllerutil.SetControllerReference(env, source, scheme))
		source.Status.Phase = corev1.ClaimBound

		exec := &workspacesv1alpha1.WorkspaceExec{
			Name:      "edit-block-draft",
			Namespace: env.Namespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
					Name: env.Name,
				},
			},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
			WithStatusSubresource(env, source, &corev1.PersistentVolumeClaim{}, exec).
			WithObjects(env, source, exec).
			Build()

		envReconciler := &WorkspaceEnvironmentReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Config:    workspacetest.NewManagerConfigStore(t),
		}

		_, err := envReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(env)})
		require.NoError(t, err)

		draft := new(corev1.PersistentVolumeClaim)
		require.NoError(t, kubeClient.Get(ctx, types.NamespacedName{
			Name:      volumeclaim.Name(volumeclaim.EnvironmentDraft, env.Name, 2),
			Namespace: env.Namespace,
		}, draft))
		require.NotNil(t, draft.Spec.DataSource)
		assert.Equal(t, testHomeRevision, draft.Spec.DataSource.Name)
		assert.Equal(t, new(corev1.PersistentVolumeBlock), draft.Spec.VolumeMode)
	})
}
