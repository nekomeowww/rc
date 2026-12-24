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
	"strings"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	warmpoolctrl "github.com/nekomeowww/rc/internal/controllers/workspaces/warmpool"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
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

func TestRuntimeOSValidationAndDefaultImage(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	scheme := newTestScheme(t)
	kube := fake.NewClientBuilder().WithScheme(scheme).Build()
	reconciler := &WorkspaceReconciler{
		Client:    kube,
		APIReader: kube,
		Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
			cfg.Runtime.RunnerImage = testLinuxImage
			cfg.Runtime.WindowsRunnerImage = "example/windows"
		}),
	}
	ws := &workspacesv1alpha1.Workspace{Spec: workspacesv1alpha1.WorkspaceSpec{OS: corev1.Windows, Storage: &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")}}}
	resolved, err := resolveWorkspaceBase(context.Background(), reconciler, ws)
	requirements.NoError(err)
	assert.Equal(t, "example/windows", resolved.Image)

	ws.Spec.NodeSelector = map[string]string{corev1.LabelOSStable: "linux"}
	_, err = resolveWorkspaceBase(context.Background(), reconciler, ws)
	rej, ok := asRejection(err)
	requirements.True(ok)
	assert.Equal(t, "OSPlacementConflict", rej.Reason)

	ws.Spec.NodeSelector = nil
	ws.Spec.Mounts = []workspacesv1alpha1.WorkspaceMount{{Name: "source", Path: "source"}}
	_, err = resolveWorkspaceBase(context.Background(), reconciler, ws)
	requirements.NoError(err, "Windows mounts are resolved against their source PVCs")
}

const (
	testPlannerNamespace = "team"
	testPlannerMountName = "repo"
	testPlannerEnvA      = "env-a"
)

func TestPlanWorkspacePlatform(t *testing.T) {
	t.Parallel()

	baseMutate := func(cfg *managerconfig.ManagerConfig) {
		cfg.Runtime.DarwinRunnerImage = "example.com/runner:darwin"
		cfg.Runtime.DarwinWorkspaceRoot = "/var/lib/rc/darwin"
		cfg.Runtime.LXCFSDir = "/var/lib/lxcfs"
		cfg.Runtime.RCKubeImage = "example.com/rc-kube:latest"
		cfg.Runtime.EnvToolsImage = "example.com/envtools:latest"
	}

	t.Run("resolves linux platform with lxcfs and helper images", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "planner-dev",
			Namespace: testPlannerNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: corev1.Linux,
			},
		}

		resolved, err := workspaceobj.PlanPlatform(ws, newTestWorkspaceManagerConfig(t, ws, baseMutate))
		require.NoError(t, err)
		assert.Equal(t, corev1.Linux, resolved.Runtime.OS())
		assert.Equal(t, "/var/lib/lxcfs", resolved.LXCFSDir)
		assert.Equal(t, "example.com/rc-kube:latest", resolved.RCKubeImage)
		assert.Equal(t, "example.com/envtools:latest", resolved.EnvToolsImage)
	})

	t.Run("rejects unsupported OS", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: "plan9",
			},
		}

		_, err := workspaceobj.PlanPlatform(ws, newTestWorkspaceManagerConfig(t, ws, baseMutate))
		rej, ok := asRejection(err)
		require.True(t, ok)
		assert.Equal(t, "UnsupportedOS", rej.Reason)
		assert.Zero(t, rej.RetryAfter)
	})

	t.Run("rejects OS placement conflict", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: corev1.Linux,
				NodeSelector: map[string]string{
					corev1.LabelOSStable: string(corev1.Windows),
				},
			},
		}

		_, err := workspaceobj.PlanPlatform(ws, newTestWorkspaceManagerConfig(t, ws, baseMutate))
		rej, ok := asRejection(err)
		require.True(t, ok)
		assert.Equal(t, "OSPlacementConflict", rej.Reason)
		assert.Zero(t, rej.RetryAfter)
	})

	darwinCases := []struct {
		name           string
		spec           workspacesv1alpha1.WorkspaceSpec
		policyOverride func(*managerconfig.ManagerConfig)
		wantReason     string
	}{
		{
			name: "rejects darwin environments",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: rcplatform.Darwin,
				Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{
					{Name: "py"},
				},
			},
			wantReason: "UnsupportedDarwinEnvironment",
		},
		{
			name: "rejects darwin mounts",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: rcplatform.Darwin,
				Mounts: []workspacesv1alpha1.WorkspaceMount{
					{Name: testPlannerMountName, Path: testPlannerMountName},
				},
			},
			wantReason: "UnsupportedDarwinMount",
		},
		{
			name: "rejects darwin configmap projection",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: rcplatform.Darwin,
				ConfigMapRefs: []workspacesv1alpha1.LocalReference{
					{Name: "cfg"},
				},
			},
			wantReason: "UnsupportedDarwinProjection",
		},
		{
			name: "rejects darwin secret projection",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: rcplatform.Darwin,
				SecretRefs: []workspacesv1alpha1.LocalReference{
					{Name: "sec"},
				},
			},
			wantReason: "UnsupportedDarwinProjection",
		},
		{
			name: "rejects darwin services",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: rcplatform.Darwin,
				Services: []workspacesv1alpha1.WorkspaceService{
					{Name: "web"},
				},
			},
			wantReason: "UnsupportedDarwinServices",
		},
		{
			name: "rejects darwin without workspace root",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: rcplatform.Darwin,
			},
			policyOverride: func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.DarwinWorkspaceRoot = ""
			},
			wantReason: "DarwinWorkspaceRootRequired",
		},
		{
			name: "rejects darwin without image",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: rcplatform.Darwin,
			},
			policyOverride: func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.DarwinRunnerImage = ""
			},
			wantReason: workspaceobj.ReasonImageRequired,
		},
	}

	for _, tc := range darwinCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ws := &workspacesv1alpha1.Workspace{
				Name:      "planner-mac",
				Namespace: testPlannerNamespace,
				Spec:      tc.spec,
			}

			cfg := newTestWorkspaceManagerConfig(t, ws, baseMutate, tc.policyOverride)
			_, err := workspaceobj.PlanPlatform(ws, cfg)
			rej, ok := asRejection(err)
			require.True(t, ok)
			assert.Equal(t, tc.wantReason, rej.Reason)
			assert.Zero(t, rej.RetryAfter)
		})
	}

	t.Run("resolves valid darwin workspace with host path and default image", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "mac",
			Namespace: testPlannerNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS: rcplatform.Darwin,
			},
		}

		resolved, err := workspaceobj.PlanPlatform(ws, newTestWorkspaceManagerConfig(t, ws, baseMutate))
		require.NoError(t, err)
		assert.Equal(t, "/var/lib/rc/darwin/team/mac", resolved.HomeHostPath)
		assert.Equal(t, "example.com/runner:darwin", resolved.Image)
		assert.Equal(t, "example.com/runner:darwin", resolved.DesiredImage)
	})

	hypervTolerations := []corev1.Toleration{
		{
			Key:      rcplatform.VirtualKubeletProviderKey,
			Value:    rcplatform.HyperVVirtualKubeletProvider,
			Operator: corev1.TolerationOpEqual,
			Effect:   corev1.TaintEffectNoSchedule,
		},
	}

	hypervCases := []struct {
		name           string
		spec           workspacesv1alpha1.WorkspaceSpec
		policyOverride func(*managerconfig.ManagerConfig)
		wantReason     string
	}{
		{
			name: "rejects hyper-v environment",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS:          corev1.Windows,
				Tolerations: hypervTolerations,
				Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{
					{Name: "env"},
				},
			},
			wantReason: "UnsupportedHyperVEnvironment",
		},
		{
			name: "rejects hyper-v mounts",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS:          corev1.Windows,
				Tolerations: hypervTolerations,
				Mounts: []workspacesv1alpha1.WorkspaceMount{
					{Name: testPlannerMountName, Path: testPlannerMountName},
				},
			},
			wantReason: "UnsupportedHyperVMount",
		},
		{
			name: "rejects hyper-v configmap projection",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS:          corev1.Windows,
				Tolerations: hypervTolerations,
				ConfigMapRefs: []workspacesv1alpha1.LocalReference{
					{Name: "cm"},
				},
			},
			wantReason: "UnsupportedHyperVProjection",
		},
		{
			name: "rejects hyper-v secret projection",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS:          corev1.Windows,
				Tolerations: hypervTolerations,
				SecretRefs: []workspacesv1alpha1.LocalReference{
					{Name: "sec"},
				},
			},
			wantReason: "UnsupportedHyperVProjection",
		},
		{
			name: "rejects hyper-v without image",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS:          corev1.Windows,
				Tolerations: hypervTolerations,
			},
			policyOverride: func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.WindowsRunnerImage = ""
			},
			wantReason: workspaceobj.ReasonImageRequired,
		},
	}

	for _, tc := range hypervCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ws := &workspacesv1alpha1.Workspace{
				Name:      "planner-hyperv",
				Namespace: testPlannerNamespace,
				Spec:      tc.spec,
			}

			cfg := newTestWorkspaceManagerConfig(t, ws, baseMutate, tc.policyOverride)
			_, err := workspaceobj.PlanPlatform(ws, cfg)
			rej, ok := asRejection(err)
			require.True(t, ok)
			assert.Equal(t, tc.wantReason, rej.Reason)
			assert.Zero(t, rej.RetryAfter)
		})
	}

	t.Run("resolves valid hyper-v vm workspace without storage and allows services", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "win-desktop",
			Namespace: testPlannerNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS:          corev1.Windows,
				Image:       "hyperv/win11:base",
				Tolerations: hypervTolerations,
				Services: []workspacesv1alpha1.WorkspaceService{
					{Name: "agent"},
				},
			},
		}

		resolved, err := workspaceobj.PlanPlatform(ws, newTestWorkspaceManagerConfig(t, ws, baseMutate))
		require.NoError(t, err)
		assert.True(t, resolved.Runtime.IsHyperVVM())
		assert.Equal(t, "hyperv/win11:base", resolved.Image)
		assert.Equal(t, "hyperv/win11:base", resolved.DesiredImage)
		assert.Empty(t, resolved.HomeClaimName)
	})
}

func TestPlanBlankWorkspace(t *testing.T) {
	t.Parallel()

	storage := &workspacesv1alpha1.PersistentStorageSpec{
		Size: resource.MustParse("10Gi"),
	}

	t.Run("rejects blank workspace without storage", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{}
		resolved := &workspaceobj.ResolvedWorkspace{}

		err := workspaceobj.PlanBlankWorkspace(ws, resolved)
		rej, ok := asRejection(err)
		require.True(t, ok)
		assert.Equal(t, "StorageRequired", rej.Reason)
		assert.Zero(t, rej.RetryAfter)
	})

	t.Run("preserves existing runtime image alongside the desired image", func(t *testing.T) {
		t.Parallel()

		winPlatform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Windows})
		require.NoError(t, err)

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				OS:      corev1.Windows,
				Storage: storage,
			},
		}
		resolved := &workspaceobj.ResolvedWorkspace{
			Runtime: winPlatform,
			ManagerConfig: newTestWorkspaceManagerConfig(t, ws, func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.WindowsRunnerImage = "example.com/runner:windows"
			}),
			Image: "example.com/runner:pinned",
		}

		require.NoError(t, workspaceobj.PlanBlankWorkspace(ws, resolved))
		assert.Equal(t, "example.com/runner:windows", resolved.DesiredImage)
		assert.Equal(t, "example.com/runner:pinned", resolved.Image)
	})
}

const testPoolKey = "pool.example.com/name"

// newPoolDefinition returns an accepted RuntimeDefinition that selects every
// Workspace and places its Pod on a node pool.
func newPoolDefinition(name, pool string, policy configsv1alpha1.RuntimeDefinitionUpdatePolicy) *configsv1alpha1.RuntimeDefinition {
	return k8stest.AcceptRuntimeDefinition(&configsv1alpha1.RuntimeDefinition{
		Name:       name,
		Generation: 1,
		Spec: configsv1alpha1.RuntimeDefinitionSpec{
			UpdatePolicy: policy,
			Pod: &runtimedef.PodRequirements{
				NodeSelector: map[string]string{testPoolKey: pool},
			},
		},
	})
}

// drainEvents returns the Events recorded so far as "Type Reason Note".
func drainEvents(recorder *events.FakeRecorder) []string {
	var recorded []string

	for {
		select {
		case event := <-recorder.Events:
			recorded = append(recorded, event)
		default:
			return recorded
		}
	}
}

func hasEvent(recorded []string, eventType, reason string) bool {
	return lo.ContainsBy(recorded, func(event string) bool {
		return strings.HasPrefix(event, eventType+" "+reason+" ")
	})
}

func TestRuntimeDecision(t *testing.T) {
	t.Parallel()

	start := func(t *testing.T) (*runtimeRecoveryFixture, *events.FakeRecorder) {
		t.Helper()

		fixture := newRuntimeRecoveryFixture(t)
		fixture.setPodReady(t, "decision-runtime")
		fixture.reconcile(t)
		require.NotNil(t, fixture.workspace.Status.Runtime, "the created Pod records the preset runtime")

		// The runner takes the recorder when it is built, so the reconciler
		// restarts with one.
		recorder := events.NewFakeRecorder(32)

		fixture.restart()
		fixture.reconciler.EventRecorder = recorder

		return fixture, recorder
	}

	condition := func(t *testing.T, fixture *runtimeRecoveryFixture, condType string) *metav1.Condition {
		t.Helper()

		cond := meta.FindStatusCondition(fixture.workspace.Status.Conditions, condType)
		require.NotNil(t, cond, condType)

		return cond
	}

	currentPod := func(t *testing.T, fixture *runtimeRecoveryFixture) (*corev1.Pod, bool) {
		t.Helper()

		pod := new(corev1.Pod)
		err := fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), pod)
		if apierrors.IsNotFound(err) {
			return nil, false
		}

		require.NoError(t, err)

		return pod, true
	}

	t.Run("keeps a Pod that runs the current plan", func(t *testing.T) {
		t.Parallel()

		fixture, recorder := start(t)
		recorded := fixture.workspace.Status.Runtime.DeepCopy()

		result := fixture.reconcile(t)
		assert.Zero(t, result.RequeueAfter)

		pod, found := currentPod(t, fixture)
		require.True(t, found)
		assert.Equal(t, fixture.pod.UID, pod.UID)
		assert.Equal(t, recorded, fixture.workspace.Status.Runtime)
		assert.Equal(t, metav1.ConditionFalse, condition(t, fixture, workspacesv1alpha1.WorkspaceConditionOutdated).Status)
		assert.Empty(t, drainEvents(recorder))
	})

	t.Run("adopts a running Pod without a recorded runtime", func(t *testing.T) {
		t.Parallel()

		fixture, recorder := start(t)
		fixture.workspace.Status.Runtime = nil
		require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.workspace))

		fixture.reconcile(t)

		pod, found := currentPod(t, fixture)
		require.True(t, found)
		assert.Equal(t, fixture.pod.UID, pod.UID, "adoption keeps the Pod")
		require.NotNil(t, fixture.workspace.Status.Runtime)
		assert.NotEmpty(t, fixture.workspace.Status.Runtime.Fingerprint)
		assert.Equal(t, metav1.ConditionFalse, condition(t, fixture, workspacesv1alpha1.WorkspaceConditionOutdated).Status)
		assert.True(t, hasEvent(drainEvents(recorder), corev1.EventTypeNormal, eventReasonRuntimeDefinitionApplied))
	})

	t.Run("replaces an idle Pod when its RuntimeDefinition advances", func(t *testing.T) {
		t.Parallel()

		fixture, recorder := start(t)
		previous := fixture.workspace.Status.Runtime.Fingerprint
		require.NoError(t, fixture.client.Create(fixture.ctx, newPoolDefinition("pool", "a", configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle)))

		fixture.reconcile(t)

		outdated := condition(t, fixture, workspacesv1alpha1.WorkspaceConditionOutdated)
		assert.Equal(t, metav1.ConditionTrue, outdated.Status)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonRuntimeDefinitionAdvanced, outdated.Reason)
		assert.Equal(t, previous, fixture.workspace.Status.Runtime.Fingerprint, "the old runtime stays recorded until the replacement Pod exists")

		for range 3 {
			fixture.reconcile(t)
		}

		pod, found := currentPod(t, fixture)
		require.True(t, found, "the replacement Pod is created")
		assert.NotEqual(t, fixture.pod.UID, pod.UID)
		assert.Equal(t, "a", pod.Spec.NodeSelector[testPoolKey])
		require.NotNil(t, fixture.workspace.Status.Runtime.Definition)
		assert.Equal(t, "pool", fixture.workspace.Status.Runtime.Definition.Name)
		assert.NotEqual(t, previous, fixture.workspace.Status.Runtime.Fingerprint)
		assert.True(t, hasEvent(drainEvents(recorder), corev1.EventTypeNormal, eventReasonRuntimeDefinitionApplied))
	})

	t.Run("keeps a pinned Pod when its RuntimeDefinition advances", func(t *testing.T) {
		t.Parallel()

		fixture, recorder := start(t)
		recorded := fixture.workspace.Status.Runtime.DeepCopy()
		require.NoError(t, fixture.client.Create(fixture.ctx, newPoolDefinition("pool", "a", configsv1alpha1.RuntimeDefinitionUpdatePolicyPin)))

		for range 2 {
			result := fixture.reconcile(t)
			assert.Zero(t, result.RequeueAfter)
		}

		pod, found := currentPod(t, fixture)
		require.True(t, found)
		assert.Equal(t, fixture.pod.UID, pod.UID, "a pinned Pod keeps running")
		assert.Empty(t, pod.Spec.NodeSelector[testPoolKey])
		assert.Equal(t, recorded, fixture.workspace.Status.Runtime, "a pinned Pod keeps its recorded runtime")

		outdated := condition(t, fixture, workspacesv1alpha1.WorkspaceConditionOutdated)
		assert.Equal(t, metav1.ConditionTrue, outdated.Status)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonRuntimeDefinitionAdvanced, outdated.Reason)
		assert.Contains(t, outdated.Message, "keeps running")
		assert.Empty(t, drainEvents(recorder))
	})

	t.Run("holds a running Pod when resolution fails", func(t *testing.T) {
		t.Parallel()

		fixture, _ := start(t)
		recorded := fixture.workspace.Status.Runtime.DeepCopy()
		require.NoError(t, fixture.client.Create(fixture.ctx, newPoolDefinition("left", "a", configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle)))
		require.NoError(t, fixture.client.Create(fixture.ctx, newPoolDefinition("right", "b", configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle)))

		for range 2 {
			fixture.reconcile(t)
		}

		resolved := condition(t, fixture, workspacesv1alpha1.WorkspaceConditionRuntimeResolved)
		assert.Equal(t, metav1.ConditionFalse, resolved.Status)
		assert.Equal(t, runtimedefinition.ReasonDefinitionTie, resolved.Reason)

		pod, found := currentPod(t, fixture)
		require.True(t, found, "Hold keeps the running Pod")
		assert.Equal(t, fixture.pod.UID, pod.UID)
		assert.Equal(t, recorded, fixture.workspace.Status.Runtime, "Hold keeps the recorded runtime")
	})

	// ROOT CAUSE:
	//
	// When a spec change altered the Workspace Plan fingerprint while
	// processes were active, replaceRunningPod reported RuntimeReady=False
	// TopologyChangeBlocked, although the Pod kept running and stayed healthy.
	// Ready then went False for a pending replacement, against ADR 0016: a
	// healthy Pod keeps RuntimeReady=True, and a pending change is reported on
	// Outdated.
	//
	// The fix keeps the observed RuntimeReady and reports Outdated=True
	// PlanChangePending until the idle Pod is replaced.
	t.Run("keeps a busy Pod Ready while a spec change waits for idle", func(t *testing.T) {
		t.Parallel()

		fixture, _ := start(t)
		process := fixture.startExecution(t)

		fixture.workspace.Spec.PriorityClassName = "example-priority"
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))
		fixture.reconcile(t)

		pod, found := currentPod(t, fixture)
		require.True(t, found)
		assert.Equal(t, fixture.pod.UID, pod.UID, "a Pod with active processes keeps running")

		for _, condType := range []string{
			workspacesv1alpha1.WorkspaceConditionRuntimeReady,
			workspacesv1alpha1.WorkspaceConditionReady,
		} {
			cond := condition(t, fixture, condType)
			assert.Equal(t, metav1.ConditionTrue, cond.Status, "%s: %s %s", condType, cond.Reason, cond.Message)
		}

		outdated := condition(t, fixture, workspacesv1alpha1.WorkspaceConditionOutdated)
		assert.Equal(t, metav1.ConditionTrue, outdated.Status)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonPlanChangePending, outdated.Reason)

		fixture.endExecution(t, process)
		fixture.reconcile(t)

		_, found = currentPod(t, fixture)
		assert.False(t, found, "the idle Pod is replaced")
	})

	// ROOT CAUSE:
	//
	// recordSkippedDefinitions compared the skipped set of each pass with
	// status.runtime.skipped and emitted a Warning when they differed, but
	// only Adopt, Keep, and Create recorded status.runtime. A pinned Pod
	// kept its old runtime record, so a new unaccepted definition was never
	// listed as skipped and every later pass emitted the same Warning.
	//
	// The fix records the skipped set on the kept runtime record.
	t.Run("records a skipped definition once while a pinned Pod keeps running", func(t *testing.T) {
		t.Parallel()

		fixture, recorder := start(t)
		require.NoError(t, fixture.client.Create(fixture.ctx, newPoolDefinition("pool", "a", configsv1alpha1.RuntimeDefinitionUpdatePolicyPin)))
		fixture.reconcile(t)
		require.Equal(t, metav1.ConditionTrue, condition(t, fixture, workspacesv1alpha1.WorkspaceConditionOutdated).Status)
		drainEvents(recorder)

		invalid := newPoolDefinition("invalid", "b", configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle)
		invalid.Status.Conditions = nil
		require.NoError(t, fixture.client.Create(fixture.ctx, k8stest.RejectRuntimeDefinition(invalid, "when does not compile")))

		for range 3 {
			fixture.reconcile(t)
		}

		skipped := lo.Filter(drainEvents(recorder), func(event string, _ int) bool {
			return strings.HasPrefix(event, corev1.EventTypeWarning+" "+eventReasonRuntimeDefinitionSkipped+" ")
		})
		assert.Len(t, skipped, 1, "the skipped definition is reported once")
		require.NotNil(t, fixture.workspace.Status.Runtime)
		assert.Equal(t, []string{"invalid"}, lo.Map(fixture.workspace.Status.Runtime.Skipped, func(skipped runtimedef.SkippedDefinition, _ int) string {
			return skipped.Name
		}))

		pod, found := currentPod(t, fixture)
		require.True(t, found)
		assert.Equal(t, fixture.pod.UID, pod.UID, "a pinned Pod keeps running")
	})

	// ROOT CAUSE:
	//
	// On Hold, RuntimeResolved left state.planned false, and the StorageReady
	// and MountsReady observe steps returned Unknown "Waiting for the
	// Workspace plan" without looking at the bound Home PVC or the hot
	// mounts. Both count toward Ready, so a held Workspace with a healthy
	// running Pod became unready, against ADR 0016 Hold.
	//
	// The fix observes the Home PVC and the mounts from the Workspace that
	// RuntimeResolved loaded, so only RuntimeResolved reports the failure.
	t.Run("keeps a held Pod Ready", func(t *testing.T) {
		t.Parallel()

		fixture, _ := start(t)
		require.NoError(t, fixture.client.Create(fixture.ctx, newPoolDefinition("left", "a", configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle)))
		require.NoError(t, fixture.client.Create(fixture.ctx, newPoolDefinition("right", "b", configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle)))

		for range 2 {
			fixture.reconcile(t)
		}

		require.Equal(t, metav1.ConditionFalse, condition(t, fixture, workspacesv1alpha1.WorkspaceConditionRuntimeResolved).Status)

		for _, condType := range []string{
			workspacesv1alpha1.WorkspaceConditionStorageReady,
			workspacesv1alpha1.WorkspaceConditionRuntimeReady,
			workspacesv1alpha1.WorkspaceConditionMountsReady,
			workspacesv1alpha1.WorkspaceConditionReady,
		} {
			cond := condition(t, fixture, condType)
			assert.Equal(t, metav1.ConditionTrue, cond.Status, "%s: %s %s", condType, cond.Reason, cond.Message)
		}
	})

	t.Run("blocks a Workspace without a Pod when resolution fails", func(t *testing.T) {
		t.Parallel()

		fixture, _ := start(t)
		require.NoError(t, fixture.client.Create(fixture.ctx, newPoolDefinition("left", "a", configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle)))
		require.NoError(t, fixture.client.Create(fixture.ctx, newPoolDefinition("right", "b", configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle)))
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))

		for range 3 {
			result := fixture.reconcile(t)
			assert.Zero(t, result.RequeueAfter, "a blocked Workspace waits for a RuntimeDefinition event")
		}

		resolved := condition(t, fixture, workspacesv1alpha1.WorkspaceConditionRuntimeResolved)
		assert.Equal(t, metav1.ConditionFalse, resolved.Status)
		assert.Equal(t, runtimedefinition.ReasonDefinitionTie, resolved.Reason)

		_, found := currentPod(t, fixture)
		assert.False(t, found, "Block does not start a Pod")
	})

	t.Run("resolves again with an Event after the applied RuntimeDefinition is deleted while stopped", func(t *testing.T) {
		t.Parallel()

		fixture, recorder := start(t)
		pool := newPoolDefinition("pool", "a", configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle)
		require.NoError(t, fixture.client.Create(fixture.ctx, pool))

		for range 4 {
			fixture.reconcile(t)
		}

		require.NotNil(t, fixture.workspace.Status.Runtime.Definition)
		require.Equal(t, "pool", fixture.workspace.Status.Runtime.Definition.Name)
		drainEvents(recorder)

		pod, found := currentPod(t, fixture)
		require.True(t, found)
		require.NoError(t, fixture.client.Delete(fixture.ctx, pool))
		require.NoError(t, fixture.client.Delete(fixture.ctx, pod))

		fixture.reconcile(t)

		recorded := drainEvents(recorder)
		assert.True(t, hasEvent(recorded, corev1.EventTypeWarning, eventReasonRuntimeDefinitionReplaced), recorded)
		assert.Equal(t, metav1.ConditionTrue, condition(t, fixture, workspacesv1alpha1.WorkspaceConditionRuntimeResolved).Status)

		replacement, found := currentPod(t, fixture)
		require.True(t, found, "the Workspace starts on the preset")
		assert.Empty(t, replacement.Spec.NodeSelector[testPoolKey])
		assert.Nil(t, fixture.workspace.Status.Runtime.Definition)
	})

	t.Run("records an Event for skipped RuntimeDefinitions once", func(t *testing.T) {
		t.Parallel()

		fixture, recorder := start(t)
		invalid := k8stest.RejectRuntimeDefinition(
			newPoolDefinition("invalid", "a", configsv1alpha1.RuntimeDefinitionUpdatePolicyPin),
			"spec.match.when: Invalid value: \"this is not valid CEL !!!\"",
		)
		invalid.Spec.Match.When = "this is not valid CEL !!!"
		require.NoError(t, fixture.client.Create(fixture.ctx, invalid))

		fixture.reconcile(t)
		assert.True(t, hasEvent(drainEvents(recorder), corev1.EventTypeWarning, eventReasonRuntimeDefinitionSkipped))

		fixture.reconcile(t)
		assert.False(t, hasEvent(drainEvents(recorder), corev1.EventTypeWarning, eventReasonRuntimeDefinitionSkipped),
			"an unchanged skipped set records no new Event")
	})
}
