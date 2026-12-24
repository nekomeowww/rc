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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	warmpoolctrl "github.com/nekomeowww/rc/internal/controllers/workspaces/warmpool"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	blockOnlyClass         = "custom-block-only"
	sandboxClass           = "gvisor"
	testKataRuntimeClass   = "kata-clh-runtime-rs"
	testSysboxRuntimeClass = "sysbox-runc"
	testSysboxGlob         = "sysbox-*"
)

func TestWorkspaceRuntimeDefinition(t *testing.T) {
	t.Parallel()

	t.Run("rejects a block home", func(t *testing.T) {
		t.Parallel()

		// ROOT CAUSE:
		//
		// workspaceRuntimeDefinitionInput previously passed resolved.homeBlockVolume
		// (which is only populated after fetching an existing Home PVC), so a new
		// Sysbox Workspace requesting volumeMode=Block created the PVC before
		// rejecting, and a pre-existing Block Home PVC switched to Sysbox bypassed
		// validation completely.
		//
		// Checking resolved.storage.VolumeModeOrDefault() up front rejects new
		// Workspaces before PVC creation, and re-validating after fetching an
		// existing Home PVC rejects pre-existing Block PVCs switched to Sysbox.
		t.Run("rejects new Sysbox Workspace with Block home storage before PVC creation", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			ws := &workspacesv1alpha1.Workspace{
				Name:       "ws-sysbox-new-block",
				Namespace:  testNamespace,
				UID:        "uid-sysbox-new-block",
				Generation: 1,
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image:            testRunnerImage,
					RuntimeClassName: ptr.To(testSysboxRuntimeClass),
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size:       resource.MustParse("1Gi"),
						VolumeMode: ptr.To(corev1.PersistentVolumeBlock),
					},
				},
			}

			kube := k8stest.NewFakeClientBuilder(t, ws).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				WithStatusSubresource(ws).
				Build()

			r := &WorkspaceReconciler{
				Client:    kube,
				APIReader: kube,
				Scheme:    kube.Scheme(),
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.Runtime.RCKubeImage = testRCKubeImage
				}),
			}

			_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
			require.NoError(t, err)

			updated := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(ws), updated))
			ready := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			require.NotNil(t, ready)
			assert.Equal(t, metav1.ConditionFalse, ready.Status)
			assert.Equal(t, workspaceobj.ReasonIncompatibleRuntimeCapabilities, ready.Reason)
			assert.Contains(t, ready.Message, "volumeMode=Block")

			pvcs := new(corev1.PersistentVolumeClaimList)
			require.NoError(t, kube.List(ctx, pvcs, client.InNamespace(testNamespace)))
			assert.Empty(t, pvcs.Items, "must reject before creating a Block home PVC")
		})

		t.Run("rejects pre-existing Block home PVC switched to Sysbox", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			ws := &workspacesv1alpha1.Workspace{
				Name:       "ws-sysbox-existing-block",
				Namespace:  testNamespace,
				UID:        "uid-sysbox-existing-block",
				Generation: 2,
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image:            testRunnerImage,
					RuntimeClassName: ptr.To(testSysboxRuntimeClass),
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("1Gi"),
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: volumeclaim.Name(volumeclaim.WorkspaceHome, "ws-sysbox-existing-block", 0),
				},
			}
			homePVC := &corev1.PersistentVolumeClaim{
				Name:      ws.Status.HomeVolumeClaimName,
				Namespace: testNamespace,
				Spec: corev1.PersistentVolumeClaimSpec{
					AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
					VolumeMode:  ptr.To(corev1.PersistentVolumeBlock),
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")},
					},
				},
				Status: corev1.PersistentVolumeClaimStatus{
					Phase: corev1.ClaimBound,
				},
			}

			scheme := newTestScheme(t)
			require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

			kube := k8stest.NewFakeClientBuilder(t, ws, homePVC).
				WithStatusSubresource(ws, homePVC).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				Build()

			r := &WorkspaceReconciler{
				Client:    kube,
				APIReader: kube,
				Scheme:    kube.Scheme(),
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.Runtime.RCKubeImage = testRCKubeImage
				}),
			}

			_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
			require.NoError(t, err)

			updated := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(ws), updated))
			ready := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			require.NotNil(t, ready)
			assert.Equal(t, metav1.ConditionFalse, ready.Status)
			assert.Equal(t, workspaceobj.ReasonIncompatibleRuntimeCapabilities, ready.Reason)
			assert.Contains(t, ready.Message, "volumeMode=Block")

			pods := new(corev1.PodList)
			require.NoError(t, kube.List(ctx, pods, client.InNamespace(testNamespace)))
			assert.Empty(t, pods.Items, "must not create a Sysbox runtime Pod mounting a Block home PVC")
		})

		t.Run("allows existing Filesystem home PVC on Sysbox when manager default homeVolumeMode is Block", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			ws := &workspacesv1alpha1.Workspace{
				Name:       "ws-sysbox-existing-fs",
				Namespace:  testNamespace,
				UID:        "uid-sysbox-existing-fs",
				Generation: 2,
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image:            testRunnerImage,
					RuntimeClassName: ptr.To(testSysboxRuntimeClass),
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("1Gi"),
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: volumeclaim.Name(volumeclaim.WorkspaceHome, "ws-sysbox-existing-fs", 0),
				},
			}
			homePVC := &corev1.PersistentVolumeClaim{
				Name:      ws.Status.HomeVolumeClaimName,
				Namespace: testNamespace,
				Spec: corev1.PersistentVolumeClaimSpec{
					AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
					VolumeMode:  ptr.To(corev1.PersistentVolumeFilesystem),
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")},
					},
				},
				Status: corev1.PersistentVolumeClaimStatus{
					Phase: corev1.ClaimBound,
				},
			}

			scheme := newTestScheme(t)
			require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

			store, err := managerconfig.NewStore(
				managerconfig.ManagerConfig{
					Runtime: managerconfig.RuntimeConfig{
						RunnerImage: testRunnerImage,
						RCKubeImage: testRCKubeImage,
					},
				},
				[]byte("rollouts:\n  homeVolumeMode:\n    default: Block\n"),
				"rv-1",
			)
			require.NoError(t, err)

			kube := k8stest.NewFakeClientBuilder(t, ws, homePVC).
				WithStatusSubresource(ws, homePVC).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				Build()

			r := &WorkspaceReconciler{
				Client:    kube,
				APIReader: kube,
				Scheme:    kube.Scheme(),
				Config:    store,
			}

			_, err = r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
			require.NoError(t, err)

			updated := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(ws), updated))
			ready := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			require.NotNil(t, ready)
			assert.NotEqual(t, workspaceobj.ReasonIncompatibleRuntimeCapabilities, ready.Reason)

			pods := new(corev1.PodList)
			require.NoError(t, kube.List(ctx, pods, client.InNamespace(testNamespace)))
			assert.Len(t, pods.Items, 1)
		})

		t.Run("allows custom privileged Docker RuntimeDefinition when --docker-runtime-class is empty", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			customRC := "custom-vm"
			rd := k8stest.AcceptRuntimeDefinition(&configsv1alpha1.RuntimeDefinition{
				Name: "custom-vm-dind",
				Spec: configsv1alpha1.RuntimeDefinitionSpec{
					Match: configsv1alpha1.RuntimeDefinitionMatch{
						RuntimeClasses: []string{customRC},
					},
					Capabilities: &runtimedef.Capabilities{
						Docker: &runtimedef.DockerCapability{
							Privileged: &runtimedef.DockerCapabilityPrivileged{},
						},
					},
				},
			})
			ws := &workspacesv1alpha1.Workspace{
				Name:       "ws-custom-dind",
				Namespace:  testNamespace,
				UID:        "uid-custom-dind",
				Generation: 1,
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image:            testRunnerImage,
					RuntimeClassName: ptr.To(customRC),
					Docker:           &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("1Gi"),
					},
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: volumeclaim.Name(volumeclaim.WorkspaceHome, "ws-custom-dind", 0),
				},
			}
			homePVC := &corev1.PersistentVolumeClaim{
				Name:      ws.Status.HomeVolumeClaimName,
				Namespace: testNamespace,
				Spec: corev1.PersistentVolumeClaimSpec{
					AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")},
					},
				},
				Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
			}

			scheme := newTestScheme(t)
			require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

			kube := k8stest.NewFakeClientBuilder(t, rd, ws, homePVC).
				WithStatusSubresource(ws, homePVC).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				Build()

			r := &WorkspaceReconciler{
				Client:    kube,
				APIReader: kube,
				Scheme:    kube.Scheme(),
				Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
					cfg.Runtime.RCKubeImage = testRCKubeImage
				}),
			}

			_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
			require.NoError(t, err)

			pod := new(corev1.Pod)
			require.NoError(t, kube.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: ws.Name}, pod))
			require.NotNil(t, pod.Spec.RuntimeClassName)
			assert.Equal(t, customRC, *pod.Spec.RuntimeClassName)
		})
	})

	// ROOT CAUSE:
	//
	// WorkspaceReconciler.prepareWorkspace previously called applyHomeStorageDefaults
	// before planRuntimeDefinition, stamping cluster-default storage.volumeMode=Block
	// onto resolved.storage.VolumeMode. planRuntimeDefinition could no longer tell
	// whether Block came from an explicit spec.storage.volumeMode or from cluster
	// defaults, so new Workspaces and WorkspaceWarmPools using a Filesystem-only
	// RuntimeClass (such as sysbox-runc or a Filesystem-only RuntimeDefinition) were
	// rejected with IncompatibleRuntimeCapabilities even though the user never
	// requested Block.
	//
	// Deferring default volumeMode resolution into planRuntimeDefinition lets unset
	// spec.storage.volumeMode fall back to a RuntimeDefinition-supported mode
	// (preferring Filesystem) while still rejecting explicit incompatible requests.
	t.Run("falls back to the runtime default volume mode", func(t *testing.T) {
		t.Parallel()

		newBlockDefaultStore := func(t *testing.T) *managerconfig.Store {
			t.Helper()

			store, err := managerconfig.NewStore(
				managerconfig.ManagerConfig{
					Runtime: managerconfig.RuntimeConfig{
						RunnerImage: testRunnerImage,
						RCKubeImage: testRCKubeImage,
					},
				},
				[]byte("defaults:\n  workspace:\n    storage:\n      volumeMode: Block\n"),
				"rv-block-default",
			)
			require.NoError(t, err)

			return store
		}

		t.Run("falls back to Filesystem when volumeMode is unset, cluster default is Block, and RuntimeClass is sysbox-runc", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			ws := &workspacesv1alpha1.Workspace{
				Name:       "ws-sysbox-default-fallback",
				Namespace:  testNamespace,
				UID:        "uid-sysbox-default-fallback",
				Generation: 1,
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image:            testRunnerImage,
					RuntimeClassName: ptr.To(testSysboxRuntimeClass),
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("1Gi"),
					},
				},
			}

			kube := k8stest.NewFakeClientBuilder(t, ws).
				WithStatusSubresource(ws).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				Build()

			r := &WorkspaceReconciler{
				Client:    kube,
				APIReader: kube,
				Scheme:    kube.Scheme(),
				Config:    newBlockDefaultStore(t),
			}

			_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
			require.NoError(t, err)

			updated := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(ws), updated))
			ready := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			require.NotNil(t, ready)
			assert.NotEqual(t, workspaceobj.ReasonIncompatibleRuntimeCapabilities, ready.Reason)

			pvcs := new(corev1.PersistentVolumeClaimList)
			require.NoError(t, kube.List(ctx, pvcs, client.InNamespace(testNamespace)))
			require.Len(t, pvcs.Items, 1)
			require.NotNil(t, pvcs.Items[0].Spec.VolumeMode)
			assert.Equal(t, corev1.PersistentVolumeFilesystem, *pvcs.Items[0].Spec.VolumeMode)
		})

		t.Run("falls back to Filesystem for custom Filesystem-only RuntimeDefinition when volumeMode is unset", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			customRC := "gvisor-fs-only"
			rd := k8stest.AcceptRuntimeDefinition(&configsv1alpha1.RuntimeDefinition{
				Name: "gvisor-fs-only",
				Spec: configsv1alpha1.RuntimeDefinitionSpec{
					Match: configsv1alpha1.RuntimeDefinitionMatch{
						RuntimeClasses: []string{customRC},
					},
					Capabilities: &runtimedef.Capabilities{
						Storage: &runtimedef.StorageCapability{
							Volume: runtimedef.NewStorageVolumeCapability(corev1.PersistentVolumeFilesystem),
						},
					},
				},
			})
			ws := &workspacesv1alpha1.Workspace{
				Name:       "ws-gvisor-default-fallback",
				Namespace:  testNamespace,
				UID:        "uid-gvisor-default-fallback",
				Generation: 1,
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image:            testRunnerImage,
					RuntimeClassName: ptr.To(customRC),
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("1Gi"),
					},
				},
			}

			kube := k8stest.NewFakeClientBuilder(t, rd, ws).
				WithStatusSubresource(ws).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				Build()

			r := &WorkspaceReconciler{
				Client:    kube,
				APIReader: kube,
				Scheme:    kube.Scheme(),
				Config:    newBlockDefaultStore(t),
			}

			_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
			require.NoError(t, err)

			pvcs := new(corev1.PersistentVolumeClaimList)
			require.NoError(t, kube.List(ctx, pvcs, client.InNamespace(testNamespace)))
			require.Len(t, pvcs.Items, 1)
			require.NotNil(t, pvcs.Items[0].Spec.VolumeMode)
			assert.Equal(t, corev1.PersistentVolumeFilesystem, *pvcs.Items[0].Spec.VolumeMode)
		})

		t.Run("still rejects explicit volumeMode=Block on Filesystem-only RuntimeDefinition even with Block default", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			ws := &workspacesv1alpha1.Workspace{
				Name:       "ws-sysbox-explicit-block",
				Namespace:  testNamespace,
				UID:        "uid-sysbox-explicit-block",
				Generation: 1,
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image:            testRunnerImage,
					RuntimeClassName: ptr.To(testSysboxRuntimeClass),
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size:       resource.MustParse("1Gi"),
						VolumeMode: ptr.To(corev1.PersistentVolumeBlock),
					},
				},
			}

			kube := k8stest.NewFakeClientBuilder(t, ws).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				WithStatusSubresource(ws).
				Build()

			r := &WorkspaceReconciler{
				Client:    kube,
				APIReader: kube,
				Scheme:    kube.Scheme(),
				Config:    newBlockDefaultStore(t),
			}

			_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
			require.NoError(t, err)

			updated := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(ws), updated))
			ready := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			require.NotNil(t, ready)
			assert.Equal(t, metav1.ConditionFalse, ready.Status)
			assert.Equal(t, workspaceobj.ReasonIncompatibleRuntimeCapabilities, ready.Reason)
			assert.Contains(t, ready.Message, "volumeMode=Block")

			pvcs := new(corev1.PersistentVolumeClaimList)
			require.NoError(t, kube.List(ctx, pvcs, client.InNamespace(testNamespace)))
			assert.Empty(t, pvcs.Items)
		})

		t.Run("keeps Block when volumeMode is unset, cluster default is Block, and RuntimeClass supports Block", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			ws := &workspacesv1alpha1.Workspace{
				Name:       "ws-kata-default-block",
				Namespace:  testNamespace,
				UID:        "uid-kata-default-block",
				Generation: 1,
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					Image:            testRunnerImage,
					RuntimeClassName: ptr.To(testKataRuntimeClass),
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("1Gi"),
					},
				},
			}

			kube := k8stest.NewFakeClientBuilder(t, ws).
				WithStatusSubresource(ws).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				Build()

			r := &WorkspaceReconciler{
				Client:    kube,
				APIReader: kube,
				Scheme:    kube.Scheme(),
				Config:    newBlockDefaultStore(t),
			}

			_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
			require.NoError(t, err)

			pvcs := new(corev1.PersistentVolumeClaimList)
			require.NoError(t, kube.List(ctx, pvcs, client.InNamespace(testNamespace)))
			require.Len(t, pvcs.Items, 1)
			require.NotNil(t, pvcs.Items[0].Spec.VolumeMode)
			assert.Equal(t, corev1.PersistentVolumeBlock, *pvcs.Items[0].Spec.VolumeMode)
		})

		t.Run("falls back to Filesystem for WorkspaceWarmPool when volumeMode is unset and cluster default is Block", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			pool := &workspacesv1alpha1.WorkspaceWarmPool{
				Name:       "pool-sysbox-default-fallback",
				Namespace:  testNamespace,
				UID:        "uid-pool-sysbox-default-fallback",
				Generation: 1,
				Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
					Replicas:         1,
					Image:            testRunnerImage,
					RuntimeClassName: ptr.To(testSysboxRuntimeClass),
					Storage: workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("1Gi"),
					},
				},
			}

			kube := k8stest.NewFakeClientBuilder(t, pool).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				WithStatusSubresource(pool).
				Build()

			r := &warmpoolctrl.WorkspaceWarmPoolReconciler{
				Client:    kube,
				APIReader: kube,
				Scheme:    kube.Scheme(),
				Config:    newBlockDefaultStore(t),
			}

			_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(pool)})
			require.NoError(t, err)

			updated := new(workspacesv1alpha1.WorkspaceWarmPool)
			require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(pool), updated))
			ready := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			require.NotNil(t, ready)
			assert.NotEqual(t, workspaceobj.ReasonIncompatibleRuntimeCapabilities, ready.Reason)

			pvcs := new(corev1.PersistentVolumeClaimList)
			require.NoError(t, kube.List(ctx, pvcs, client.InNamespace(testNamespace)))
			require.Len(t, pvcs.Items, 1)
			require.NotNil(t, pvcs.Items[0].Spec.VolumeMode)
			assert.Equal(t, corev1.PersistentVolumeFilesystem, *pvcs.Items[0].Spec.VolumeMode)
		})
	})
}

func TestRuntimeDefinitionWatchMapperUpdateUnion(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// EnqueueRequestsFromMapFunc only receives the new RuntimeDefinition object
	// on Update events. When spec.match.namespaces narrowed from ["team-a", "team-b"]
	// to ["team-a"], Workspaces and WarmPools in team-b were never re-enqueued
	// and remained stuck on the previous definition.
	//
	// Using runtimeDefinitionWatchHandler unions old and new match namespaces on
	// Update events so previously matched namespaces are re-enqueued.
	const (
		nsAlpha = "ns-alpha"
		nsBeta  = "ns-beta"
		nsGamma = "ns-gamma"
	)

	wsA := &workspacesv1alpha1.Workspace{Name: "ws-a", Namespace: nsAlpha}
	wsB := &workspacesv1alpha1.Workspace{Name: "ws-b", Namespace: nsBeta}
	wsC := &workspacesv1alpha1.Workspace{Name: "ws-c", Namespace: nsGamma}

	kube := k8stest.NewFakeClientBuilder(t, wsA, wsB, wsC).Build()

	oldDef := &configsv1alpha1.RuntimeDefinition{
		Name: "sysbox-override",
		Spec: configsv1alpha1.RuntimeDefinitionSpec{
			Match: configsv1alpha1.RuntimeDefinitionMatch{
				Namespaces: []string{nsAlpha, nsBeta},
			},
		},
	}
	newDef := &configsv1alpha1.RuntimeDefinition{
		Name: "sysbox-override",
		Spec: configsv1alpha1.RuntimeDefinitionSpec{
			Match: configsv1alpha1.RuntimeDefinitionMatch{
				Namespaces: []string{nsAlpha},
			},
		},
	}

	drainQueue := func(q workqueue.TypedRateLimitingInterface[reconcile.Request]) []reconcile.Request {
		var out []reconcile.Request

		for q.Len() > 0 {
			item, shutdown := q.Get()
			if shutdown {
				break
			}

			out = append(out, item)
			q.Done(item)
		}

		return out
	}

	t.Run("workspace watch enqueues previously matched namespace when namespaces narrow", func(t *testing.T) {
		t.Parallel()

		r := &WorkspaceReconciler{Client: kube}

		q := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
		defer q.ShutDown()

		h := reconcilex.NewWatchHandler[*configsv1alpha1.RuntimeDefinition](r.workspacesForRuntimeDefinition)
		h.Update(context.Background(), event.UpdateEvent{ObjectOld: oldDef, ObjectNew: newDef}, q)

		reqs := drainQueue(q)
		assert.ElementsMatch(t, []reconcile.Request{
			{NamespacedName: client.ObjectKeyFromObject(wsA)},
			{NamespacedName: client.ObjectKeyFromObject(wsB)},
		}, reqs)
	})
}

func TestWarmPoolTemplateHashIncludesRuntimeDefaults(t *testing.T) {
	t.Parallel()

	pool := &workspacesv1alpha1.WorkspaceWarmPool{
		Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
			Image: "registry.example.com/runner:v1",
			Storage: workspacesv1alpha1.PersistentStorageSpec{
				Size: resource.MustParse("10Gi"),
			},
		},
	}

	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{
		Defaults: managerconfig.DefaultsConfig{Workspace: managerconfig.WorkspaceDefaults{RuntimeClassName: testKataRuntimeClass}},
	}, nil, "")
	require.NoError(t, err)
	cfg1 := resolveTestWarmPoolConfig(t, store, pool)
	plan1, err := workspaceobj.PlanRuntimeDefinition(cfg1.RuntimeInput(nil))
	require.NoError(t, err)

	h1, err := workspaceobj.WarmPoolTemplateHash(pool, cfg1, plan1)
	require.NoError(t, err)

	explicit := pool.DeepCopy()
	explicit.Spec.Storage.VolumeMode = new(plan1.HomeVolume.Effective)
	explicit.Spec.RuntimeClassName = new(plan1.RuntimeClassName)
	explicitCfg := resolveTestWarmPoolConfig(t, store, explicit)
	explicitPlan, err := workspaceobj.PlanRuntimeDefinition(explicitCfg.RuntimeInput(nil))
	require.NoError(t, err)

	explicitHash, err := workspaceobj.WarmPoolTemplateHash(explicit, explicitCfg, explicitPlan)
	require.NoError(t, err)
	assert.Equal(t, h1, explicitHash)

	store, err = managerconfig.NewStore(managerconfig.ManagerConfig{
		Defaults: managerconfig.DefaultsConfig{Workspace: managerconfig.WorkspaceDefaults{RuntimeClassName: testSysboxRuntimeClass}},
	}, nil, "")
	require.NoError(t, err)
	cfg2 := resolveTestWarmPoolConfig(t, store, pool)
	plan2, err := workspaceobj.PlanRuntimeDefinition(cfg2.RuntimeInput(nil))
	require.NoError(t, err)

	h2, err := workspaceobj.WarmPoolTemplateHash(pool, cfg2, plan2)
	require.NoError(t, err)

	assert.NotEqual(t, h1, h2, "changing defaultRuntimeClassName must invalidate warm pool template hash")

	plan3, err := workspaceobj.PlanRuntimeDefinition(cfg2.RuntimeInput(k8stest.AcceptRuntimeDefinitions([]configsv1alpha1.RuntimeDefinition{
		{
			Name: "sysbox-lxcfs",
			Spec: configsv1alpha1.RuntimeDefinitionSpec{
				Match: configsv1alpha1.RuntimeDefinitionMatch{
					RuntimeClasses: []string{testSysboxGlob},
				},
				Capabilities: &runtimedef.Capabilities{
					Storage: &runtimedef.StorageCapability{
						LXCFS: &runtimedef.ToggleCapability{Supported: ptr.To(true)},
					},
				},
			},
		},
	}...)))
	require.NoError(t, err)

	h3, err := workspaceobj.WarmPoolTemplateHash(pool, cfg2, plan3)
	require.NoError(t, err)

	assert.NotEqual(t, h2, h3, "changing effective RuntimeDefinition must invalidate warm pool template hash")
}
