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

package workspaces

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
)

func TestWorkspaceHomeWaitForFirstConsumer(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name      string
		mode      storagev1.VolumeBindingMode
		wantPod   bool
		wantState string
	}{
		{
			name:      "WaitForFirstConsumerCreatesRuntimePod",
			mode:      storagev1.VolumeBindingWaitForFirstConsumer,
			wantPod:   true,
			wantState: "WaitingForFirstConsumer",
		},
		{
			name:      "ImmediateWaitsForBound",
			mode:      storagev1.VolumeBindingImmediate,
			wantPod:   false,
			wantState: "Provisioning",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			requirements := require.New(t)
			ctx := context.Background()

			scheme := runtime.NewScheme()
			for _, add := range []func(*runtime.Scheme) error{
				corev1.AddToScheme,
				coordinationv1.AddToScheme,
				rbacv1.AddToScheme,
				storagev1.AddToScheme,
				repositoriesv1alpha1.AddToScheme,
				workspacesv1alpha1.AddToScheme,
			} {
				requirements.NoError(add(scheme))
			}

			mode := test.mode
			class := &storagev1.StorageClass{
				Name:              "local-path",
				Provisioner:       "rancher.io/local-path",
				VolumeBindingMode: &mode,
			}
			workspace := &workspacesv1alpha1.Workspace{
				Name: "local-home", Namespace: testNamespace, UID: types.UID("local-home-uid"),
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image: testRuntimeImage,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						StorageClassName: class.Name,
						Size:             resource.MustParse("5Gi"),
					},
				},
			}
			kubeClient := fake.NewClientBuilder().WithScheme(scheme).
				WithStatusSubresource(workspace, &corev1.PersistentVolumeClaim{}).
				WithObjects(class, workspace).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
				Build()
			reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Config: newTestManagerConfigStore(t)}
			key := client.ObjectKeyFromObject(workspace)
			reconcileWorkspace := func() {
				t.Helper()

				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				requirements.NoError(err)
			}

			reconcileWorkspace()

			home := new(corev1.PersistentVolumeClaim)
			requirements.NoError(kubeClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: "workspace-" + workspace.Name + "-home"}, home))
			// The API server publishes Pending for a new claim; the fake client does not.
			home.Status.Phase = corev1.ClaimPending
			requirements.NoError(kubeClient.Status().Update(ctx, home))

			for range 3 {
				reconcileWorkspace()
			}

			err := kubeClient.Get(ctx, key, new(corev1.Pod))
			if test.wantPod {
				requirements.NoError(err, "create the runtime Pod so WaitForFirstConsumer binds the home volume")
			} else {
				requirements.True(apierrors.IsNotFound(err), "create the runtime only after an Immediate home volume binds")
			}

			requirements.NoError(kubeClient.Get(ctx, key, workspace))
			storage := meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.ConditionStorageReady)
			requirements.NotNil(storage)
			requirements.Equal(metav1.ConditionFalse, storage.Status)
			requirements.Equal(test.wantState, storage.Reason)
		})
	}
}

func TestVolumeClaimExpansion(t *testing.T) {
	t.Parallel()

	t.Run("expands the Workspace home", func(t *testing.T) {
		t.Parallel()

		t.Run("expands home PVC online and reports StorageResizing until capacity matches", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			require.NoError(t, coordinationv1.AddToScheme(scheme))
			require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))
			require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

			workspace := &workspacesv1alpha1.Workspace{
				Name:       testResizeWorkspaceName,
				Namespace:  testNamespace,
				UID:        types.UID("workspace-uid"),
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					OS:           corev1.Linux,
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
					Image:        testResizeRunnerImageRef,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("50Gi"),
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: testResizeHomeClaimName,
				},
			}

			home := &corev1.PersistentVolumeClaim{
				Name:      testResizeHomeClaimName,
				Namespace: testNamespace,
				Labels:    map[string]string{workspaceobj.WorkspaceManagedByLabel: workspace.Name},
				Spec: corev1.PersistentVolumeClaimSpec{
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceStorage: resource.MustParse("20Gi"),
						},
					},
				},
				Status: corev1.PersistentVolumeClaimStatus{
					Phase: corev1.ClaimBound,
					Capacity: corev1.ResourceList{
						corev1.ResourceStorage: resource.MustParse("20Gi"),
					},
				},
			}
			require.NoError(t, controllerutil.SetControllerReference(workspace, home, scheme))

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
				WithStatusSubresource(workspace, home).
				WithObjects(workspace, home).
				Build()

			reconciler := &WorkspaceReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.Runtime.RunnerImage = testResizeRunnerImageRef
					cfg.Runtime.RCKubeImage = testRCKubeImage
				}),
			}
			key := types.NamespacedName{Name: workspace.Name, Namespace: workspace.Namespace}

			_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			require.NoError(t, err)

			updatedHome := new(corev1.PersistentVolumeClaim)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(home), updatedHome))
			assert.Equal(t, resource.MustParse("50Gi"), updatedHome.Spec.Resources.Requests[corev1.ResourceStorage])

			updatedWorkspace := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kubeClient.Get(ctx, key, updatedWorkspace))
			require.NotNil(t, updatedWorkspace.Status.HomeStorageCapacity)
			assert.Equal(t, resource.MustParse("20Gi"), *updatedWorkspace.Status.HomeStorageCapacity)
			resizing := meta.FindStatusCondition(updatedWorkspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionStorageResizing)
			require.NotNil(t, resizing)
			assert.Equal(t, metav1.ConditionTrue, resizing.Status)
			assert.Equal(t, workspacesv1alpha1.ReasonStorageResizing, resizing.Reason)

			// Once CSI completes the expansion, StorageResizing clears and capacity updates.
			updatedHome.Status.Capacity[corev1.ResourceStorage] = resource.MustParse("50Gi")
			require.NoError(t, kubeClient.Status().Update(ctx, updatedHome))

			_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			require.NoError(t, err)

			require.NoError(t, kubeClient.Get(ctx, key, updatedWorkspace))
			require.NotNil(t, updatedWorkspace.Status.HomeStorageCapacity)
			assert.Equal(t, resource.MustParse("50Gi"), *updatedWorkspace.Status.HomeStorageCapacity)
			assert.Nil(t, meta.FindStatusCondition(updatedWorkspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionStorageResizing))
		})

		t.Run("reports ShrinkUnsupported without modifying PVC when desired size is smaller", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))

			claim := &corev1.PersistentVolumeClaim{
				Name: testResizeHomeClaimName, Namespace: testNamespace,
				Spec: corev1.PersistentVolumeClaimSpec{
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceStorage: resource.MustParse("50Gi"),
						},
					},
				},
				Status: corev1.PersistentVolumeClaimStatus{
					Phase: corev1.ClaimBound,
					Capacity: corev1.ResourceList{
						corev1.ResourceStorage: resource.MustParse("50Gi"),
					},
				},
			}
			kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(claim).Build()

			capacity, cond, err := reconcilePersistentVolumeClaimSize(ctx, kubeClient, claim, resource.MustParse("20Gi"))
			require.NoError(t, err)
			require.NotNil(t, capacity)
			assert.Equal(t, resource.MustParse("50Gi"), *capacity)
			require.NotNil(t, cond)
			assert.Equal(t, metav1.ConditionFalse, cond.Status)
			assert.Equal(t, workspacesv1alpha1.ReasonStorageShrinkUnsupported, cond.Reason)
		})
	})

	t.Run("expands the WorkspaceEnvironment volume", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:      "py-env",
			Namespace: testNamespace,
			UID:       types.UID("env-uid"),
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				OS:    corev1.Linux,
				Image: testResizeRunnerImageRef,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("40Gi"),
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				CurrentRevision:        1,
				CurrentVolumeClaimName: "py-env-current",
				DraftVolumeClaimName:   "py-env-draft",
			},
		}

		previous := environment.DeepCopy()
		previous.Spec.Storage.Size = resource.MustParse("10Gi")

		currentClaim := environmentVolumeClaim(previous, "py-env-current", "")
		currentClaim.Status.Phase = corev1.ClaimBound
		currentClaim.Status.Capacity = corev1.ResourceList{
			corev1.ResourceStorage: resource.MustParse("10Gi"),
		}
		require.NoError(t, controllerutil.SetControllerReference(environment, currentClaim, scheme))

		draftClaim := environmentVolumeClaim(previous, "py-env-draft", "py-env-current")
		draftClaim.Status.Phase = corev1.ClaimBound
		draftClaim.Status.Capacity = corev1.ResourceList{
			corev1.ResourceStorage: resource.MustParse("10Gi"),
		}
		require.NoError(t, controllerutil.SetControllerReference(environment, draftClaim, scheme))

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, environmentReferenceIndex, environmentReferenceNames).
			WithStatusSubresource(environment, currentClaim, draftClaim).
			WithObjects(environment, currentClaim, draftClaim).
			Build()

		reconciler := &WorkspaceEnvironmentReconciler{
			Client: kubeClient,
			Scheme: scheme,
			Config: newTestManagerConfigStore(t),
		}
		key := types.NamespacedName{Name: environment.Name, Namespace: environment.Namespace}

		_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		require.NoError(t, err)

		updatedCurrent := new(corev1.PersistentVolumeClaim)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(currentClaim), updatedCurrent))
		assert.Equal(t, resource.MustParse("40Gi"), updatedCurrent.Spec.Resources.Requests[corev1.ResourceStorage])

		updatedDraft := new(corev1.PersistentVolumeClaim)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(draftClaim), updatedDraft))
		assert.Equal(t, resource.MustParse("40Gi"), updatedDraft.Spec.Resources.Requests[corev1.ResourceStorage])

		updatedEnv := new(workspacesv1alpha1.WorkspaceEnvironment)
		require.NoError(t, kubeClient.Get(ctx, key, updatedEnv))
		require.NotNil(t, updatedEnv.Status.StorageCapacity)
		assert.Equal(t, resource.MustParse("10Gi"), *updatedEnv.Status.StorageCapacity)
		resizing := meta.FindStatusCondition(updatedEnv.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionStorageResizing)
		require.NotNil(t, resizing)
		assert.Equal(t, metav1.ConditionTrue, resizing.Status)
	})
}
