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
	stderrors "errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	testingclock "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/dockerclaims"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

func TestReconcileWorkspaceDocker(t *testing.T) {
	t.Parallel()

	scheme := newTestScheme(t)

	newBaseResolved := func(t *testing.T, r *WorkspaceReconciler, ws *workspacesv1alpha1.Workspace) *workspaceobj.ResolvedWorkspace {
		t.Helper()

		cfg := resolveTestWorkspaceConfig(t, r, context.Background(), ws)
		resolved, err := workspaceobj.PlanPlatform(ws, cfg)
		require.NoError(t, err)

		resolved.LXCFSDir = "/var/lib/lxcfs"

		return resolved
	}

	t.Run("rejects when controller has no Docker RuntimeClass", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name: "ws-1", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
			},
		}
		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws).Build()
		r := &WorkspaceReconciler{
			Client:    fakeClient,
			APIReader: fakeClient,
			Scheme:    scheme,
			Config:    newTestManagerConfigStore(t),
		}

		resolved := newBaseResolved(t, r, ws)
		resolved.RuntimeDef = new(workspaceobj.PlannedRuntimeDefinition)

		err := (&workspace.Workspace{
			Raw:  ws,
			Plan: resolved,
		}).SyncDocker(newTestSession(context.Background(), r))
		rej, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, workspaceobj.ReasonDockerUnavailable, rej.Reason)
		assert.Contains(t, rej.Message, "--docker-runtime-class")
	})

	t.Run("rejects incompatible spec.runtimeClassName", func(t *testing.T) {
		t.Parallel()

		gvisor := "gvisor"
		ws := &workspacesv1alpha1.Workspace{
			Name: "ws-2", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				RuntimeClassName: &gvisor,
				Docker:           &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
			},
		}
		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws).Build()
		r := &WorkspaceReconciler{
			Client:    fakeClient,
			APIReader: fakeClient,
			Scheme:    scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.Docker.RuntimeClass = "kata-runtime"
			}),
		}

		resolved := newBaseResolved(t, r, ws)
		err := resolved.ResolveRuntime(ws, nil, nil)
		rej, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, workspaceobj.ReasonIncompatibleRuntimeCapabilities, rej.Reason)
	})

	t.Run("merges placement, skips LXCFS, and provisions persistent Docker PVC", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name: "ws-3", Namespace: testNamespace, UID: types.UID("uid-3"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
					Enabled: true,
					Volume: &workspacesv1alpha1.PersistentStorageSpec{
						StorageClassName: "gp3",
						Size:             resource.MustParse("30Gi"),
					},
				},
			},
		}
		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws).Build()

		const testKVMKey = "example.com/kvm"

		r := &WorkspaceReconciler{
			Client:    fakeClient,
			APIReader: fakeClient,
			Scheme:    scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.Docker.RuntimeClass = "kata-runtime"
				cfg.Docker.NodeSelector = map[string]string{testKVMKey: testTrueValue}
				cfg.Docker.Tolerations = []corev1.Toleration{
					{
						Key:      testKVMKey,
						Operator: corev1.TolerationOpEqual,
						Value:    testTrueValue,
						Effect:   corev1.TaintEffectNoSchedule,
					},
				}
			}),
		}

		resolved := newBaseResolved(t, r, ws)
		require.NoError(t, resolved.ResolveRuntime(ws, nil, nil))
		err := (&workspace.Workspace{
			Raw:  ws,
			Plan: resolved,
		}).SyncDocker(newTestSession(context.Background(), r))
		rej, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, reasonDockerVolumeProvisioning, rej.Reason)
		assert.Empty(t, resolved.LXCFSDir, "skips LXCFS on Kata/KVM nodes")

		// Bind the PVC and reconcile again.
		pvc := new(corev1.PersistentVolumeClaim)
		require.NoError(t, fakeClient.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: "ws-3-docker"}, pvc))
		assert.True(t, metav1.IsControlledBy(pvc, ws))
		pvc.Status.Phase = corev1.ClaimBound
		require.NoError(t, fakeClient.Status().Update(context.Background(), pvc))

		resolved = newBaseResolved(t, r, ws)
		require.NoError(t, resolved.ResolveRuntime(ws, nil, nil))
		require.NoError(t, (&workspace.Workspace{
			Raw:  ws,
			Plan: resolved,
		}).SyncDocker(newTestSession(context.Background(), r)))
		require.NotNil(t, resolved.Docker)
		assert.Equal(t, "ws-3-docker", resolved.Docker.DataClaimName)
		assert.Equal(t, "ws-3-docker", resolved.DockerClaimName)
		assert.Empty(t, resolved.LXCFSDir)
	})

	t.Run("ControllerNodeSelectorOverridesWorkspaceAndPropagatesToArchive", func(t *testing.T) {
		t.Parallel()

		const testKVMKey = "example.com/kvm"

		ws := &workspacesv1alpha1.Workspace{
			Name:      "ws-4",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				NodeSelector: map[string]string{
					"example.com/pool": "standard",
					"example.com/zone": "zone-a",
				},
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
			},
		}

		mgrCfg := newTestWorkspaceManagerConfig(t, ws, func(cfg *managerconfig.ManagerConfig) {
			cfg.Docker.RuntimeClass = "kata-clh-runtime-rs"
			cfg.Docker.NodeSelector = map[string]string{"example.com/pool": "kvm"}
			cfg.Docker.Tolerations = []corev1.Toleration{
				{
					Key:      testKVMKey,
					Operator: corev1.TolerationOpEqual,
					Value:    testTrueValue,
					Effect:   corev1.TaintEffectNoSchedule,
				},
			}
		})
		placement := mgrCfg.ArchivePlacement(ws, nil)
		assert.Nil(t, placement.RuntimeClassName)
		assert.Equal(t, "kvm", placement.NodeSelector["example.com/pool"])
		assert.Equal(t, "zone-a", placement.NodeSelector["example.com/zone"])
		require.Len(t, placement.Tolerations, 1)
		assert.Equal(t, testKVMKey, placement.Tolerations[0].Key)

		hold := storagearchive.BuildHoldPod(ws, "ws-4-home", false, storagearchive.Config{}, placement)
		assert.Equal(t, "kvm", hold.Spec.NodeSelector["example.com/pool"])
		assert.Equal(t, []corev1.Toleration{
			placement.Tolerations[0],
			{
				Key:      corev1.TaintNodeUnschedulable,
				Operator: corev1.TolerationOpExists,
				Effect:   corev1.TaintEffectNoSchedule,
			},
			{
				Key:      storagearchive.KarpenterDisruptedKey,
				Operator: corev1.TolerationOpExists,
				Effect:   corev1.TaintEffectNoSchedule,
			},
		}, hold.Spec.Tolerations)
		assert.Nil(t, hold.Spec.RuntimeClassName, "Hold Pod stays on default container runtime")
	})
}

func TestDockerVolumeClaim(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// adoptedWarmDockerClaimName and deleteEphemeralDockerPVC derived the adopted
	// warm Docker PVC name from workspace.Status.RuntimePodName + "-docker". When
	// a Workspace suspended, setWorkspaceStatus cleared Status.RuntimePodName, so
	// deleteEphemeralDockerPVC missed the adopted PVC (leaking it permanently) and
	// a warm wake could not rediscover or reuse it.
	//
	// Label ephemeral/warm Docker PVCs with workspaceManagedByLabel and a
	// dedicated ephemeral-docker role label on creation and WarmPool claim, and
	// discover/delete them via label selector rather than Status.RuntimePodName.
	t.Run("tracks the ephemeral docker PVC", func(t *testing.T) {
		t.Parallel()

		const (
			roleLabel = "workspaces.rc.ayaka.io/volume-role"
			roleValue = "ephemeral-docker"
		)

		t.Run("deletes adopted warm docker PVC after suspend clears RuntimePodName", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := newArchiveTestScheme(t)

			ws := &workspacesv1alpha1.Workspace{
				Name:      "docker-leak-ws",
				Namespace: testNamespace,
				UID:       "docker-leak-ws-uid",
				Status: workspacesv1alpha1.WorkspaceStatus{
					// Cleared by suspend.
					RuntimePodName: "",
				},
			}

			warmDockerPVC := &corev1.PersistentVolumeClaim{
				Name:      "warmpool-xyz-docker",
				Namespace: testNamespace,
				Labels: map[string]string{
					workspaceobj.WorkspaceManagedByLabel: ws.Name,
					roleLabel:                            roleValue,
				},
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testArchiveKind,
						Name:       ws.Name,
						UID:        ws.UID,
						Controller: new(true),
					},
				},
			}

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(ws, warmDockerPVC).
				Build()

			reconciler := &WorkspaceReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
			}

			require.NoError(t, dockerclaims.DeleteEphemeralOf(reconcilex.NewSession(ctx, reconciler.kube()), ws))

			err := kubeClient.Get(ctx, client.ObjectKeyFromObject(warmDockerPVC), new(corev1.PersistentVolumeClaim))
			assert.True(t, apierrors.IsNotFound(err), "adopted warm docker PVC must be deleted even after RuntimePodName is cleared")
		})

		t.Run("reuses adopted warm docker PVC on warm wake when RuntimePodName is empty", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := newArchiveTestScheme(t)

			ws := &workspacesv1alpha1.Workspace{
				Name:      "docker-wake-ws",
				Namespace: testNamespace,
				UID:       "docker-wake-ws-uid",
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
						Enabled: true,
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					RuntimePodName: "",
				},
			}

			warmDockerPVC := &corev1.PersistentVolumeClaim{
				Name:      "warmpool-abc-docker",
				Namespace: testNamespace,
				Labels: map[string]string{
					workspaceobj.WorkspaceManagedByLabel: ws.Name,
					roleLabel:                            roleValue,
				},
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testArchiveKind,
						Name:       ws.Name,
						UID:        ws.UID,
						Controller: new(true),
					},
				},
				Status: corev1.PersistentVolumeClaimStatus{
					Phase: corev1.ClaimBound,
				},
			}

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(ws, warmDockerPVC).
				Build()

			reconciler := &WorkspaceReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.Docker.RuntimeClass = testResizeNonKataRuntimeClass
					cfg.Docker.StorageClass = auditTestStorageClass
				}),
			}

			linuxRuntime, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
			require.NoError(t, err)

			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime:       linuxRuntime,
				RuntimeDef:    new(workspaceobj.PlannedRuntimeDefinition),
				ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
			}
			require.NoError(t, (&workspace.Workspace{
				Raw:  ws,
				Plan: resolved,
			}).SyncDocker(newTestSession(ctx, reconciler)))
			require.NotNil(t, resolved.Docker)
			assert.Equal(t, warmDockerPVC.Name, resolved.Docker.DataClaimName, "warm wake must reuse adopted warm docker PVC by label")
		})

		t.Run("labels warm pool docker PVC with ephemeral-docker role on creation", func(t *testing.T) {
			t.Parallel()

			pool := &workspacesv1alpha1.WorkspaceWarmPool{
				Name:      "pool-a",
				Namespace: testNamespace,
			}
			_, pvc := workspaceobj.BuildWarmPoolDockerResources(
				pool,
				"pool-a-001",
				workspaceobj.DockerConfig{
					RuntimeClass: testResizeNonKataRuntimeClass,
					StorageClass: auditTestStorageClass,
				},
				true,
				&workspaceobj.PlannedRuntimeDefinition{},
			)
			require.NotNil(t, pvc)
			assert.Equal(t, roleValue, pvc.Labels[roleLabel])
		})
	})

	// ROOT CAUSE:
	//
	// reconcileWorkspaceDocker set podCfg.BlockVolume from the desired
	// useBlockVolume flag even when reusing an existing ephemeral or adopted warm
	// Docker PVC whose immutable Spec.VolumeMode differed (for example after a
	// cluster config change from Filesystem to Block or vice versa). Mounting a
	// Filesystem PVC as a raw block device (or vice versa) fails Pod startup.
	//
	// Return the actual blockVolume boolean from reconciled/adopted Docker PVCs
	// based on claim.Spec.VolumeMode and assign it to podCfg.BlockVolume.
	t.Run("follows the docker volume mode", func(t *testing.T) {
		t.Parallel()

		t.Run("uses actual VolumeMode of reused ephemeral docker PVC instead of desired config", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := newArchiveTestScheme(t)
			fsMode := corev1.PersistentVolumeFilesystem

			ws := &workspacesv1alpha1.Workspace{
				Name:      "docker-mode-ephemeral-ws",
				Namespace: testNamespace,
				UID:       "docker-mode-ephemeral-ws-uid",
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
						Enabled: true,
					},
				},
			}

			ephemeralPVC := &corev1.PersistentVolumeClaim{
				Name:      workspaceobj.WorkspaceDockerEphemeralClaimName(ws.Name),
				Namespace: testNamespace,
				Labels: map[string]string{
					workspaceobj.WorkspaceManagedByLabel:  ws.Name,
					workspaceobj.WorkspaceVolumeRoleLabel: workspaceobj.WorkspaceVolumeRoleEphemeralDocker,
				},
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testArchiveKind,
						Name:       ws.Name,
						UID:        ws.UID,
						Controller: new(true),
					},
				},
				Spec: corev1.PersistentVolumeClaimSpec{
					VolumeMode: &fsMode,
				},
				Status: corev1.PersistentVolumeClaimStatus{
					Phase: corev1.ClaimBound,
				},
			}

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(ws, ephemeralPVC).
				Build()

			reconciler := &WorkspaceReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.Docker.RuntimeClass = testResizeNonKataRuntimeClass
					cfg.Docker.StorageClass = auditTestStorageClass
				}),
			}

			linuxRuntime, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
			require.NoError(t, err)

			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime: linuxRuntime,
				RuntimeDef: &workspaceobj.PlannedRuntimeDefinition{
					UseBlockDocker: true,
				},
				ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
			}

			require.NoError(t, (&workspace.Workspace{
				Raw:  ws,
				Plan: resolved,
			}).SyncDocker(newTestSession(ctx, reconciler)))
			require.NotNil(t, resolved.Docker)
			assert.False(t, resolved.Docker.BlockVolume, "must match existing Filesystem PVC instead of desired Block mode")
		})

		t.Run("uses actual VolumeMode of adopted warm docker PVC instead of desired config", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := newArchiveTestScheme(t)
			blockMode := corev1.PersistentVolumeBlock

			ws := &workspacesv1alpha1.Workspace{
				Name:      "docker-mode-warm-ws",
				Namespace: testNamespace,
				UID:       "docker-mode-warm-ws-uid",
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
						Enabled: true,
					},
				},
			}

			warmPVC := &corev1.PersistentVolumeClaim{
				Name:      "warmpool-block-docker",
				Namespace: testNamespace,
				Labels: map[string]string{
					workspaceobj.WorkspaceManagedByLabel:  ws.Name,
					workspaceobj.WorkspaceVolumeRoleLabel: workspaceobj.WorkspaceVolumeRoleEphemeralDocker,
				},
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: workspacesv1alpha1.GroupVersion.String(),
						Kind:       testArchiveKind,
						Name:       ws.Name,
						UID:        ws.UID,
						Controller: new(true),
					},
				},
				Spec: corev1.PersistentVolumeClaimSpec{
					VolumeMode: &blockMode,
				},
				Status: corev1.PersistentVolumeClaimStatus{
					Phase: corev1.ClaimBound,
				},
			}

			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(ws, warmPVC).
				Build()

			reconciler := &WorkspaceReconciler{
				Client:    kubeClient,
				APIReader: kubeClient,
				Scheme:    scheme,
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.Docker.RuntimeClass = testResizeNonKataRuntimeClass
					cfg.Docker.StorageClass = auditTestStorageClass
				}),
			}

			linuxRuntime, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
			require.NoError(t, err)

			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime: linuxRuntime,
				RuntimeDef: &workspaceobj.PlannedRuntimeDefinition{
					UseBlockDocker: false,
				},
				ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
			}

			require.NoError(t, (&workspace.Workspace{
				Raw:  ws,
				Plan: resolved,
			}).SyncDocker(newTestSession(ctx, reconciler)))
			require.NotNil(t, resolved.Docker)
			assert.True(t, resolved.Docker.BlockVolume, "must match existing Block PVC instead of desired Filesystem mode")
		})
	})

	// ROOT CAUSE:
	//
	// reconcileDockerPVC previously stamped workspaceVolumeRoleEphemeralDocker on
	// explicit persistent spec.docker.volume PVCs. Because deleteEphemeralDockerPVC
	// deletes every Workspace-owned PVC with that label on suspend/archive,
	// suspending a Workspace destroyed persistent Docker data.
	//
	// Only ephemeral and WarmPool Docker PVCs carry the ephemeral-docker role
	// label, so persistent spec.docker.volume PVCs survive suspension.
	t.Run("keeps a persistent docker PVC across suspension", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newArchiveTestScheme(t)

		ws := &workspacesv1alpha1.Workspace{
			Name:      "ws-persist-docker",
			Namespace: testNamespace,
			UID:       "ws-persist-docker-uid",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
					Enabled: true,
					Volume: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("5Gi"),
					},
				},
			},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(ws).
			Build()

		reconciler := &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.Docker.AllowUnsafeDefaultRuntime = new(true)
			}),
		}

		session := reconcilex.NewSession(ctx, reconciler.kube())

		resolved := &workspaceobj.ResolvedWorkspace{
			Runtime:       testRCPlatform(t),
			ManagerConfig: resolveTestWorkspaceConfig(t, reconciler, ctx, ws),
			RuntimeDef:    &workspaceobj.PlannedRuntimeDefinition{},
		}

		err := (&workspace.Workspace{
			Raw:  ws,
			Plan: resolved,
		}).SyncDocker(session)
		rej, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, reasonDockerVolumeProvisioning, rej.Reason)
		assert.Zero(t, rej.RequeueAfter, "provisioning Docker PVC waits on Owned PVC watch without polling")
		assert.NotEmpty(t, rej.Message)

		claimName := workspaceobj.WorkspaceDockerClaimName(ws.Name)

		require.NoError(t, dockerclaims.DeleteEphemeralOf(session, ws))

		claim := new(corev1.PersistentVolumeClaim)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{
			Namespace: ws.Namespace,
			Name:      claimName,
		}, claim))
		assert.NotEqual(t, workspaceobj.WorkspaceVolumeRoleEphemeralDocker, claim.Labels[workspaceobj.WorkspaceVolumeRoleLabel])
	})

	t.Run("keeps an ephemeral docker PVC during warm suspend and deletes it otherwise", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)

		t.Run("RetainedOnWarmSuspendAndDeletedOnArchiveComplete", func(t *testing.T) {
			t.Parallel()

			scheme := newWarmWakeTestScheme(t)
			ws := &workspacesv1alpha1.Workspace{
				Name:       "ws-warm",
				Namespace:  testNamespace,
				UID:        types.UID("uid-ws-warm"),
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
					Docker:       &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Archive: &workspacesv1alpha1.StorageArchiveSpec{
							Enabled:        true,
							AfterSuspended: &metav1.Duration{Duration: time.Hour},
						},
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: "ws-warm-home",
					SuspendedAt:         ptr.To(metav1.NewTime(now)),
				},
			}

			homePVC := &corev1.PersistentVolumeClaim{
				Name:      "ws-warm-home",
				UID:       "warm-home-uid",
				Namespace: testNamespace,
				Status:    corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
			}
			require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

			dockerPVC := &corev1.PersistentVolumeClaim{
				Name:      workspaceobj.WorkspaceDockerEphemeralClaimName(ws.Name),
				Namespace: testNamespace,
				Status:    corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
			}
			require.NoError(t, controllerutil.SetControllerReference(ws, dockerPVC, scheme))

			fc := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(ws, homePVC, dockerPVC).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
				WithObjects(ws, homePVC, dockerPVC).
				Build()

			r := &WorkspaceReconciler{
				Client:    fc,
				APIReader: fc,
				Scheme:    scheme,
				Clock:     testingclock.NewFakeClock(now),
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.Runtime.RunnerImage = testWarmWakeRunnerImage
					cfg.Runtime.RCKubeImage = testWarmWakeRCKubeImage
					cfg.Docker.RuntimeClass = "kata-clh"
					cfg.Docker.StorageClass = "local-lvm"
					cfg.StorageArchive.Bucket = "archive-bucket"
					cfg.StorageArchive.Region = "us-east-1"
				}),
				StorageArchive: storagearchive.Config{
					RepoPasswordSecret: "test-secret",
				},
			}

			// 1. Warm suspend retains <ws>-docker-ephemeral.
			res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
			require.NoError(t, err)
			assert.Equal(t, time.Hour, res.RequeueAfter)

			gotDockerPVC := new(corev1.PersistentVolumeClaim)
			require.NoError(t, fc.Get(context.Background(), client.ObjectKeyFromObject(dockerPVC), gotDockerPVC), "ephemeral docker PVC must be retained during WarmSuspended")

			// 2. Completing archive Job deletes both home PVC and <ws>-docker-ephemeral.
			job := &batchv1.Job{
				Name:      storagearchive.PushJobName(ws),
				Namespace: testNamespace,
				UID:       "archive-push-job-uid",
				OwnerReferences: []metav1.OwnerReference{
					*metav1.NewControllerRef(ws, workspacesv1alpha1.GroupVersion.WithKind(testArchiveKind)),
				},
				Status: batchv1.JobStatus{
					Succeeded: 1,
					Conditions: []batchv1.JobCondition{
						{Type: batchv1.JobComplete, Status: corev1.ConditionTrue},
					},
				},
			}
			require.NoError(t, fc.Create(context.Background(), job))

			wsLatest := new(workspacesv1alpha1.Workspace)
			require.NoError(t, fc.Get(context.Background(), client.ObjectKeyFromObject(ws), wsLatest))
			wsLatest.Status.StorageArchive = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
				State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
			}
			require.NoError(t, fc.Status().Update(context.Background(), wsLatest))

			// Remove hold pod so reconcileArchiveJob reaches completeArchiveJob.
			holdPod := &corev1.Pod{Name: storagearchive.HoldPodName(ws), Namespace: testNamespace}
			require.NoError(t, fc.Delete(context.Background(), holdPod))

			r.Clock = testingclock.NewFakeClock(now.Add(2 * time.Hour))
			_, err = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
			require.NoError(t, err)

			err = fc.Get(context.Background(), client.ObjectKeyFromObject(dockerPVC), new(corev1.PersistentVolumeClaim))
			assert.True(t, apierrors.IsNotFound(err), "ephemeral docker PVC must be deleted when archiving completes")
		})

		t.Run("DeletedOnSuspendWhenArchiveDisabled", func(t *testing.T) {
			t.Parallel()

			scheme := newWarmWakeTestScheme(t)
			ws := &workspacesv1alpha1.Workspace{
				Name:       "ws-noarchive",
				Namespace:  testNamespace,
				UID:        types.UID("uid-ws-noarchive"),
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
					Docker:       &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("10Gi"),
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: "ws-noarchive-home",
				},
			}

			homePVC := &corev1.PersistentVolumeClaim{
				Name:      "ws-noarchive-home",
				Namespace: testNamespace,
				Status:    corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
			}
			require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

			dockerPVC := &corev1.PersistentVolumeClaim{
				Name:      workspaceobj.WorkspaceDockerEphemeralClaimName(ws.Name),
				Namespace: testNamespace,
				Status:    corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
			}
			require.NoError(t, controllerutil.SetControllerReference(ws, dockerPVC, scheme))

			fc := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(ws, homePVC, dockerPVC).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
				WithObjects(ws, homePVC, dockerPVC).
				Build()

			r := &WorkspaceReconciler{
				Client:    fc,
				APIReader: fc,
				Scheme:    scheme,
				Clock:     testingclock.NewFakeClock(now),
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.Runtime.RunnerImage = testWarmWakeRunnerImage
					cfg.Runtime.RCKubeImage = testWarmWakeRCKubeImage
					cfg.Docker.RuntimeClass = "kata-clh"
					cfg.Docker.StorageClass = "local-lvm"
				}),
			}

			_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
			require.NoError(t, err)

			err = fc.Get(context.Background(), client.ObjectKeyFromObject(dockerPVC), new(corev1.PersistentVolumeClaim))
			assert.True(t, apierrors.IsNotFound(err), "ephemeral docker PVC must be deleted on suspend when archive is disabled")
		})
	})
}
