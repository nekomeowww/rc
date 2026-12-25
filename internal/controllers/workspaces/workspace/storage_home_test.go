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

package workspacectrl

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	testingclock "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	environmentctrl "github.com/nekomeowww/rc/internal/controllers/workspaces/environment"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/volumesnapshots"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
)

func TestWorkspaceHomeWaitForFirstConsumer(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name    string
		mode    storagev1.VolumeBindingMode
		wantPod bool
		// A WaitForFirstConsumer home is ready for the runtime Pod that binds
		// it, so StorageReady is True while it waits.
		wantStatus metav1.ConditionStatus
		wantState  string
	}{
		{
			name:       "WaitForFirstConsumerCreatesRuntimePod",
			mode:       storagev1.VolumeBindingWaitForFirstConsumer,
			wantPod:    true,
			wantStatus: metav1.ConditionTrue,
			wantState:  "WaitingForFirstConsumer",
		},
		{
			name:       "ImmediateWaitsForBound",
			mode:       storagev1.VolumeBindingImmediate,
			wantPod:    false,
			wantStatus: metav1.ConditionFalse,
			wantState:  "Provisioning",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			requirements := require.New(t)
			ctx := context.Background()

			scheme := newTestScheme(t)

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
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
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
			requirements.Equal(test.wantStatus, storage.Status)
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
			scheme := newTestScheme(t)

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
				Labels:    map[string]string{archiveobj.WorkspaceManagedByLabel: workspace.Name},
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
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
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
			resizing = meta.FindStatusCondition(updatedWorkspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionStorageResizing)
			require.NotNil(t, resizing)
			assert.Equal(t, metav1.ConditionFalse, resizing.Status)
		})

		// ROOT CAUSE:
		//
		// loadHome checked the Home PVC's owner through homeclaims.FindOneOf,
		// dropped the checked object, and read the claim again by name. When
		// the cache delivered a same-name replacement between the two reads,
		// the second object was never checked, so a foreign PVC became the
		// Home and was resized.
		//
		// The fix keeps the object FindOneOf checked.
		t.Run("does not resize a same-name PVC that replaced the Home between reads", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := newTestScheme(t)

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

			foreign := &corev1.PersistentVolumeClaim{
				Name:      testResizeHomeClaimName,
				Namespace: testNamespace,
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: testForeignOwnerAPIVersion,
						Kind:       "StatefulSet",
						Name:       testForeignOwnerName,
						UID:        types.UID("other-app-uid"),
						Controller: new(true),
					},
				},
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

			// The first cached read still shows the Workspace's own Home.
			owned := foreign.DeepCopy()
			owned.OwnerReferences = nil
			owned.Labels = map[string]string{archiveobj.WorkspaceManagedByLabel: workspace.Name}
			require.NoError(t, controllerutil.SetControllerReference(workspace, owned, scheme))

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				WithStatusSubresource(workspace, foreign).
				WithObjects(workspace, foreign).
				Build()

			homeReads := 0
			cached := interceptor.NewClient(kubeClient, interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					claim, ok := obj.(*corev1.PersistentVolumeClaim)
					if ok && key.Name == testResizeHomeClaimName {
						homeReads++
						if homeReads == 1 {
							owned.DeepCopyInto(claim)
							return nil
						}
					}

					return c.Get(ctx, key, obj, opts...)
				},
			})

			reconciler := &WorkspaceReconciler{
				Client:    cached,
				APIReader: kubeClient,
				Scheme:    scheme,
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.Runtime.RunnerImage = testResizeRunnerImageRef
					cfg.Runtime.RCKubeImage = testRCKubeImage
				}),
			}
			key := types.NamespacedName{Name: workspace.Name, Namespace: workspace.Namespace}

			_, _ = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})

			got := new(corev1.PersistentVolumeClaim)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(foreign), got))
			assert.Equal(t, resource.MustParse("20Gi"), got.Spec.Resources.Requests[corev1.ResourceStorage], "a foreign PVC must not be resized")
			assert.Equal(t, foreign.OwnerReferences, got.OwnerReferences)
		})

		t.Run("reports ShrinkUnsupported without modifying PVC when desired size is smaller", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := newTestScheme(t)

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

			capacity, cond, err := workspaceobj.SyncPVCSize(ctx, kubeClient, claim, resource.MustParse("20Gi"))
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
		scheme := newTestScheme(t)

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
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, environmentctrl.ReferenceIndexField, func(object client.Object) []string {
				ws, _ := object.(*workspacesv1alpha1.Workspace)
				return environmentctrl.ExtractWorkspaceReferences(ws)
			}).
			WithStatusSubresource(environment, currentClaim, draftClaim).
			WithObjects(environment, currentClaim, draftClaim).
			Build()

		reconciler := &environmentctrl.WorkspaceEnvironmentReconciler{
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

func TestWorkspaceHomeStorageClass(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE: see TestWorkspacesForStorageClass and the volumeclaim
	// TestFailureReason case for a Warning recorded before the class existed.
	t.Run("creates the Pod once a missing class appears as WaitForFirstConsumer", func(t *testing.T) {
		t.Parallel()

		missingSince := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

		requirements := require.New(t)
		ctx := context.Background()
		scheme := newTestScheme(t)

		workspace := &workspacesv1alpha1.Workspace{
			Name:      "late-class",
			Namespace: testNamespace,
			UID:       types.UID("late-class-uid"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image: testRuntimeImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testLateStorageClass,
					Size:             resource.MustParse("5Gi"),
				},
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).
			WithStatusSubresource(workspace, &corev1.PersistentVolumeClaim{}).
			WithObjects(workspace).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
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

		// The PV controller reports the missing class on the claim.
		requirements.NoError(kubeClient.Create(ctx, &corev1.Event{
			Name:      home.Name + ".missing-class",
			Namespace: testNamespace,
			InvolvedObject: corev1.ObjectReference{
				Kind:      testClaimEventKind,
				Namespace: testNamespace,
				Name:      home.Name,
				UID:       home.UID,
			},
			Type:          corev1.EventTypeWarning,
			Reason:        "ProvisioningFailed",
			Message:       `storageclass.storage.k8s.io "late" not found`,
			LastTimestamp: metav1.NewTime(missingSince),
		}))

		reconcileWorkspace()
		requirements.True(apierrors.IsNotFound(kubeClient.Get(ctx, key, new(corev1.Pod))), "no Pod while the class is missing")

		mode := storagev1.VolumeBindingWaitForFirstConsumer
		requirements.NoError(kubeClient.Create(ctx, &storagev1.StorageClass{
			Name: testLateStorageClass,
			// The fake client keeps the creationTimestamp; the API server sets it.
			CreationTimestamp: metav1.NewTime(missingSince.Add(time.Minute)),
			Provisioner:       "example.com/csi",
			VolumeBindingMode: &mode,
		}))

		for range 2 {
			reconcileWorkspace()
		}

		requirements.NoError(kubeClient.Get(ctx, key, new(corev1.Pod)), "create the runtime Pod so WaitForFirstConsumer binds the home volume")
	})
}

// ROOT CAUSE:
//
// When a local CSI controller deleted a Workspace's home PVC right after an
// archive-push Job completed but before the controller persisted State==Archived,
// reconcileHomeVolume checked only RecoverableFromArchive (Archived/Restoring)
// and permanently bricked the Workspace in VolumeClaimLost, never reaching
// syncPushJob even though the succeeded archive-push Job was still present.
//
// reconcileHomeVolume now calls FinalizeSucceededPushWithMissingHome when
// ws.Home is nil in State==Archiving, persisting Archived (with ext4-block:latest
// fallback for block push Jobs if the terminated Job Pod was already GC'd) and
// cleaning up push artifacts.
func TestStorageArchiveFinalizesSucceededPushWithMissingHome(t *testing.T) {
	t.Parallel()

	t.Run("finalizes completed block archive-push job when home PVC was deleted externally", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
		clk := testingclock.NewFakeClock(now)

		ws := &workspacesv1alpha1.Workspace{
			Name:       "lost-home-archiving-ws",
			Namespace:  testNamespace,
			UID:        types.UID("uid-lost-home-archiving-ws"),
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
				Image:        testRuntimeImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("10Gi"),
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled: true,
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-lost-home-archiving-ws-home",
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
					SnapshotID: archiveobj.Ext4BlockSnapshotPrefix + "20261217T163457Z",
				},
			},
		}

		pushJob := &batchv1.Job{
			Name:      archiveobj.PushJobName(ws),
			Namespace: testNamespace,
			UID:       types.UID("uid-push-job"),
			Spec: batchv1.JobSpec{
				Template: corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{
							{
								Name:  archiveobj.BlockPushContainerName,
								Image: "example.com/block-archive:v1",
							},
						},
					},
				},
			},
			Status: batchv1.JobStatus{
				Succeeded: 1,
				Conditions: []batchv1.JobCondition{
					{
						Type:   batchv1.JobComplete,
						Status: corev1.ConditionTrue,
					},
				},
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, pushJob, scheme))

		credsSecret := &corev1.Secret{
			Name:      archiveobj.CredsSecretName(ws),
			Namespace: testNamespace,
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, credsSecret, scheme))

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws, pushJob).
			WithObjects(ws, pushJob, credsSecret).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Clock:     clk,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.StorageArchive.ClusterName = testArchiveCluster
				cfg.StorageArchive.Bucket = auditTestArchiveBucket
				cfg.StorageArchive.Region = testArchiveRegion
			}),
		}

		key := client.ObjectKeyFromObject(ws)

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		updated := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, key, updated))
		require.NotNil(t, updated.Status.StorageArchive)
		assert.Equal(t, workspacesv1alpha1.WorkspaceStorageArchiveStateArchived, updated.Status.StorageArchive.State)
		assert.Equal(t, archiveobj.Ext4BlockSnapshotPrefix+"latest", updated.Status.StorageArchive.SnapshotID)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(pushJob), new(batchv1.Job)), "keep the push Job until Archived is persisted")

		// The status write starts the pass that cleans up.
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		err = kubeClient.Get(ctx, client.ObjectKeyFromObject(pushJob), new(batchv1.Job))
		assert.True(t, apierrors.IsNotFound(err), "succeeded archive-push Job must be cleaned up")

		err = kubeClient.Get(ctx, client.ObjectKeyFromObject(credsSecret), new(corev1.Secret))
		assert.True(t, apierrors.IsNotFound(err), "archive credentials Secret must be cleaned up")

		// Next reconcile converges cleanly to StorageReady=True(Archived), Ready=False(Suspended).
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		require.NoError(t, kubeClient.Get(ctx, key, updated))
		storageCond := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionStorageReady)
		require.NotNil(t, storageCond)
		assert.Equal(t, metav1.ConditionTrue, storageCond.Status)
		assert.Equal(t, "Archived", storageCond.Reason)
	})
}

// TestStorageReadyHomeConflict covers how a Home PVC that the Workspace
// cannot use yet is published.
func TestStorageReadyHomeConflict(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// The old reconcileWorkspace called handleHomeLoadError before it assigned
	// pass.resolved = ws.Plan. While the failed VolumeSnapshot Home PVC was
	// still terminating during a fallback retry, handleHomeLoadError wrote
	// StorageReady=False/VolumeSnapshotFallback onto ws.Plan and returned a
	// RetryableRejection. The OnConditionError hook then published status with
	// the nil pass.resolved, so the StorageReady write was dropped: Ready showed
	// the "Waiting ... to finish terminating" message while StorageReady kept
	// the message of the previous pass, and the pass polled every 2 seconds.
	//
	// StorageReady is now an observed condition: its Blocked hook reports the
	// conflict without a plan, Ready copies it, and the Owns watch on the PVC
	// wakes the Workspace when the PVC is gone instead of a poll.
	t.Run("publishes the VolumeSnapshotFallback wait while the failed Home PVC terminates", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)
		now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

		wffc := storagev1.VolumeBindingWaitForFirstConsumer
		primarySC := &storagev1.StorageClass{
			Name:              testVolSnapRestoreClass,
			Provisioner:       testVolSnapProvisioner,
			VolumeBindingMode: &wffc,
		}
		fallbackSC := &storagev1.StorageClass{
			Name:              testVolSnapFallbackClass,
			Provisioner:       testVolSnapProvisioner,
			VolumeBindingMode: &wffc,
		}

		ws := &workspacesv1alpha1.Workspace{
			Name:       "ws-fallback-terminating",
			Namespace:  testVolSnapNamespace,
			UID:        types.UID("ws-fallback-terminating-uid"),
			Generation: 1,
			Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
				Image:        testVolSnapImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					Size:             resource.MustParse("20Gi"),
					StorageClassName: testVolSnapFallbackClass,
					Archive: &workspacesv1alpha1.StorageArchiveSpec{
						Enabled: true,
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				HomeVolumeClaimName: "workspace-ws-fallback-terminating-home",
				StorageArchive: &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
					State:            workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
					SnapshotID:       archiveobj.VolumeSnapshotPrefix + "ws-fallback-snap-1",
					SourceVolumeMode: corev1.PersistentVolumeFilesystem,
				},
			},
		}

		apiGroup := volumesnapshots.GVK.Group
		failedPVC := &corev1.PersistentVolumeClaim{
			Name:      "workspace-ws-fallback-terminating-home",
			Namespace: testVolSnapNamespace,
			UID:       types.UID("failed-primary-pvc-uid"),
			// A test finalizer keeps the deleted PVC Terminating like pvc-protection.
			Finalizers: []string{"example.com/hold-home"},
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: ptr.To(testVolSnapRestoreClass),
				DataSource: &corev1.TypedLocalObjectReference{
					APIGroup: &apiGroup,
					Kind:     volumesnapshots.GVK.Kind,
					Name:     "ws-fallback-snap-1",
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
		}
		require.NoError(t, controllerutil.SetControllerReference(ws, failedPVC, scheme))

		failEvent := &corev1.Event{
			Name:      "pvc-primary-fail",
			Namespace: testVolSnapNamespace,
			InvolvedObject: corev1.ObjectReference{
				Kind:      workspaceobj.PersistentVolumeClaimKind,
				Namespace: testVolSnapNamespace,
				Name:      failedPVC.Name,
				UID:       failedPVC.UID,
			},
			Type:          corev1.EventTypeWarning,
			Reason:        testSnapshotProvisionFailure,
			Message:       "VolumeInitializationRate quota exceeded",
			LastTimestamp: metav1.NewTime(now),
		}

		cli := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(ws).
			WithObjects(primarySC, fallbackSC, ws, failedPVC, failEvent).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    cli,
			APIReader: cli,
			Scheme:    scheme,
			Clock:     testingclock.NewFakeClock(now),
			Config:    newVolumeSnapshotTestStore(t, 15*time.Minute),
		}
		req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)}

		// Pass 1 records the fallback, deletes the failed PVC, and publishes
		// StorageReady from a pass that has a resolved plan.
		_, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		terminating := new(corev1.PersistentVolumeClaim)
		require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(failedPVC), terminating))
		require.False(t, terminating.DeletionTimestamp.IsZero(), "the failed PVC must stay Terminating")

		afterFirst := new(workspacesv1alpha1.Workspace)
		require.NoError(t, cli.Get(ctx, req.NamespacedName, afterFirst))
		firstStorage := meta.FindStatusCondition(afterFirst.Status.Conditions, workspacesv1alpha1.ConditionStorageReady)
		require.NotNil(t, firstStorage)
		assert.Equal(t, "VolumeSnapshotFallback", firstStorage.Reason)
		assert.Equal(t, "Retrying VolumeSnapshot restore with fallback StorageClass "+testVolSnapFallbackClass, firstStorage.Message)

		// Pass 2 observes the Terminating Home PVC as a conflict.
		res, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter, "the Owns watch on the PVC wakes the Workspace")

		afterSecond := new(workspacesv1alpha1.Workspace)
		require.NoError(t, cli.Get(ctx, req.NamespacedName, afterSecond))

		ready := meta.FindStatusCondition(afterSecond.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, "VolumeSnapshotFallback", ready.Reason)
		assert.Equal(t, "Waiting for failed VolumeSnapshot home PVC to finish terminating before fallback retry", ready.Message)

		storage := meta.FindStatusCondition(afterSecond.Status.Conditions, workspacesv1alpha1.ConditionStorageReady)
		require.NotNil(t, storage)
		assert.Equal(t, metav1.ConditionFalse, storage.Status)
		assert.Equal(t, "VolumeSnapshotFallback", storage.Reason)
		assert.Equal(t, ready.Message, storage.Message, "StorageReady publishes the same wait as Ready")
	})
}

func TestStoragePhase(t *testing.T) {
	t.Parallel()

	t.Run("needs an archiver and admission retries", func(t *testing.T) {
		t.Parallel()

		archiver, _, retries := newPhaseTestCollaborators(t)

		_, err := NewStoragePhase()(NewStoragePhaseParams{AdmissionRetries: retries})
		require.ErrorContains(t, err, "needs Archiver")

		_, err = NewStoragePhase()(NewStoragePhaseParams{Archiver: archiver})
		require.ErrorContains(t, err, "needs AdmissionRetries")
	})

	t.Run("reports the reason of the need that blocks it", func(t *testing.T) {
		t.Parallel()

		archiver, _, retries := newPhaseTestCollaborators(t)
		phase, err := NewStoragePhase()(NewStoragePhaseParams{Archiver: archiver, AdmissionRetries: retries})
		require.NoError(t, err)

		need := metav1.Condition{
			Type:    workspacesv1alpha1.WorkspaceConditionRuntimeResolved,
			Status:  metav1.ConditionFalse,
			Reason:  "EnvironmentNotFound",
			Message: "Environment base does not exist",
		}

		observed := phase.Blocked(newPhaseTestState(t, newPhaseTestWorkspace()), need)
		assert.False(t, observed.IsHealthy())
		assert.Equal(t, need.Reason, observed.Reason())
		assert.Equal(t, need.Message, observed.Message())
	})

	t.Run("reports a Home PVC conflict before the blocking need", func(t *testing.T) {
		t.Parallel()

		archiver, _, retries := newPhaseTestCollaborators(t)
		phase, err := NewStoragePhase()(NewStoragePhaseParams{Archiver: archiver, AdmissionRetries: retries})
		require.NoError(t, err)

		state := newPhaseTestState(t, newPhaseTestWorkspace())
		state.homeErr = errors.New("home PVC belongs to another Workspace")

		observed := phase.Blocked(state, metav1.Condition{Type: workspacesv1alpha1.WorkspaceConditionRuntimeResolved})
		assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimConflict, observed.Reason())
	})
}
