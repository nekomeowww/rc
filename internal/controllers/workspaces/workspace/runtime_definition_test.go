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
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/internal/common/lifecycle"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	warmpoolctrl "github.com/nekomeowww/rc/internal/controllers/workspaces/warmpool"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/cliargs"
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
				OS: podspec.Darwin,
				Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{
					{Name: "py"},
				},
			},
			wantReason: "UnsupportedDarwinEnvironment",
		},
		{
			name: "rejects darwin mounts",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: podspec.Darwin,
				Mounts: []workspacesv1alpha1.WorkspaceMount{
					{Name: testPlannerMountName, Path: testPlannerMountName},
				},
			},
			wantReason: "UnsupportedDarwinMount",
		},
		{
			name: "rejects darwin configmap projection",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: podspec.Darwin,
				ConfigMapRefs: []workspacesv1alpha1.LocalReference{
					{Name: "cfg"},
				},
			},
			wantReason: "UnsupportedDarwinProjection",
		},
		{
			name: "rejects darwin secret projection",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: podspec.Darwin,
				SecretRefs: []workspacesv1alpha1.LocalReference{
					{Name: "sec"},
				},
			},
			wantReason: "UnsupportedDarwinProjection",
		},
		{
			name: "rejects darwin services",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: podspec.Darwin,
				Services: []workspacesv1alpha1.WorkspaceService{
					{Name: "web"},
				},
			},
			wantReason: "UnsupportedDarwinServices",
		},
		{
			name: "rejects darwin without workspace root",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: podspec.Darwin,
			},
			policyOverride: func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.DarwinWorkspaceRoot = ""
			},
			wantReason: "DarwinWorkspaceRootRequired",
		},
		{
			name: "rejects darwin without image",
			spec: workspacesv1alpha1.WorkspaceSpec{
				OS: podspec.Darwin,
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
				OS: podspec.Darwin,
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
			Key:      podspec.VirtualKubeletProviderKey,
			Value:    podspec.HyperVVirtualKubeletProvider,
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

		winPlatform, err := podspec.Resolve(podspec.Target{OS: corev1.Windows})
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

	// ROOT CAUSE:
	//
	// Decision R1 of the Pod Modules design added docker.lazy, a manager
	// config setting of the Pod Manifest, to the Pod plan fingerprint
	// (ComputePlanFingerprint) only. The Resolved Runtime fingerprint that
	// decides the update policy did not cover it, so a lazy-only change
	// resolved to Keep while the Pod plan fingerprint changed, and
	// replaceOutdatedPod replaced the idle Pod although its RuntimeDefinition
	// says Pin.
	//
	// The Resolved Runtime fingerprint now covers the manager config settings
	// the Pod Manifest carries, so the change is Outdated and Pin keeps the
	// Pod.
	t.Run("keeps a pinned Pod when a manager config setting of the Pod Manifest changes", func(t *testing.T) {
		t.Parallel()

		docker := func(lazy bool) func(*managerconfig.ManagerConfig) {
			return func(cfg *managerconfig.ManagerConfig) {
				cfg.Docker.RuntimeClass = "sysbox-runc"
				cfg.Docker.Lazy = new(lazy)
				cfg.Defaults.Workspace.Docker = &managerconfig.DockerDefaults{Enabled: new(true)}
			}
		}

		fixture := newRuntimeRecoveryFixture(t, docker(false))
		require.NoError(t, fixture.client.Create(fixture.ctx, k8stest.AcceptRuntimeDefinition(&configsv1alpha1.RuntimeDefinition{
			Name:       "pinned",
			Generation: 1,
			Spec: configsv1alpha1.RuntimeDefinitionSpec{
				UpdatePolicy: configsv1alpha1.RuntimeDefinitionUpdatePolicyPin,
			},
		})))
		fixture.setPodReady(t, "pinned-runtime")
		fixture.reconcile(t)

		require.NotNil(t, fixture.workspace.Status.Runtime)
		require.NotNil(t, fixture.workspace.Status.Runtime.Definition, "the pinned definition is recorded")
		require.Equal(t, "pinned", fixture.workspace.Status.Runtime.Definition.Name)
		require.Equal(t, metav1.ConditionFalse, condition(t, fixture, workspacesv1alpha1.WorkspaceConditionOutdated).Status)
		require.True(t, slices.ContainsFunc(fixture.pod.Spec.InitContainers, func(c corev1.Container) bool {
			return c.Name == podspec.DockerContainerName
		}), "the Pod runs the Docker sidecar")

		recorded := fixture.workspace.Status.Runtime.DeepCopy()
		fixture.reconciler.Config = newTestManagerConfigStore(t, docker(true))
		fixture.restart()

		for range 2 {
			fixture.reconcile(t)
		}

		pod, found := currentPod(t, fixture)
		require.True(t, found, "a pinned Pod keeps running")
		assert.Equal(t, fixture.pod.UID, pod.UID)
		assert.Equal(t, recorded, fixture.workspace.Status.Runtime, "a pinned Pod keeps its recorded runtime")

		outdated := condition(t, fixture, workspacesv1alpha1.WorkspaceConditionOutdated)
		assert.Equal(t, metav1.ConditionTrue, outdated.Status)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonRuntimeDefinitionAdvanced, outdated.Reason)
		assert.Contains(t, outdated.Message, "keeps running")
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

func TestValidateWorkspacePodMetadata(t *testing.T) {
	t.Parallel()

	for _, scenario := range []struct {
		name     string
		metadata *workspacesv1alpha1.WorkspacePodMetadata
		reason   string
	}{
		{
			name: "omitted",
		},
		{
			name: "valid labels and annotations",
			metadata: &workspacesv1alpha1.WorkspacePodMetadata{
				Labels:      map[string]string{testTenantLabel: testTenantA},
				Annotations: map[string]string{testDoNotDisrupt: testTrueValue},
			},
		},
		{
			name: "label managed by rc",
			metadata: &workspacesv1alpha1.WorkspacePodMetadata{
				Labels: map[string]string{archiveobj.WorkspaceManagedByLabel: testForgedValue},
			},
			reason: workspaceobj.ReasonReservedPodMetadataKey,
		},
		{
			name: "annotation managed by rc",
			metadata: &workspacesv1alpha1.WorkspacePodMetadata{
				Annotations: map[string]string{workspaceobj.WorkspacePlanFingerprintAnnotation: testForgedValue},
			},
			reason: workspaceobj.ReasonReservedPodMetadataKey,
		},
		{
			name: "bare rc domain",
			metadata: &workspacesv1alpha1.WorkspacePodMetadata{
				Labels: map[string]string{"rc.ayaka.io/repository": testForgedValue},
			},
			reason: workspaceobj.ReasonReservedPodMetadataKey,
		},
		{
			name: "invalid label value",
			metadata: &workspacesv1alpha1.WorkspacePodMetadata{
				Labels: map[string]string{testTenantLabel: "team a"},
			},
			reason: workspaceobj.ReasonInvalidPodMetadata,
		},
		{
			name: "invalid annotation key",
			metadata: &workspacesv1alpha1.WorkspacePodMetadata{
				Annotations: map[string]string{"not a key": "value"},
			},
			reason: workspaceobj.ReasonInvalidPodMetadata,
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()

			reason, message := workspaceobj.ValidateWorkspacePodMetadata(scenario.metadata)
			assert.Equal(t, scenario.reason, reason, message)
		})
	}
}

// environmentsFixture reconciles one Workspace against a fake API server.
type environmentsFixture struct {
	t          *testing.T
	client     client.Client
	reconciler *WorkspaceReconciler
	key        types.NamespacedName
}

func (f *environmentsFixture) reconcile() {
	f.t.Helper()
	_, err := f.reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: f.key})
	require.NoError(f.t, err)
}

func (f *environmentsFixture) reconcileResult() reconcile.Result {
	f.t.Helper()
	result, err := f.reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: f.key})
	require.NoError(f.t, err)

	return result
}

func (f *environmentsFixture) markPodReady() {
	f.t.Helper()

	pod := new(corev1.Pod)
	require.NoError(f.t, f.client.Get(context.Background(), f.key, pod))
	pod.Status.Phase = corev1.PodRunning
	pod.Status.Conditions = []corev1.PodCondition{
		{
			Type:   corev1.PodReady,
			Status: corev1.ConditionTrue,
		},
	}
	require.NoError(f.t, f.client.Status().Update(context.Background(), pod))
}

func (f *environmentsFixture) workspace() *workspacesv1alpha1.Workspace {
	f.t.Helper()

	workspace := new(workspacesv1alpha1.Workspace)
	require.NoError(f.t, f.client.Get(context.Background(), f.key, workspace))

	return workspace
}

func (f *environmentsFixture) ready() *metav1.Condition {
	f.t.Helper()
	ready := meta.FindStatusCondition(f.workspace().Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
	require.NotNil(f.t, ready)

	return ready
}

func (f *environmentsFixture) claim(name string) *corev1.PersistentVolumeClaim {
	f.t.Helper()

	claim := new(corev1.PersistentVolumeClaim)
	require.NoError(f.t, f.client.Get(context.Background(), types.NamespacedName{Name: name, Namespace: f.key.Namespace}, claim))

	return claim
}

// start creates the home, binds it as a provisioner would, and creates
// the runtime Pod.
func (f *environmentsFixture) start() *corev1.Pod {
	f.t.Helper()
	f.reconcile()
	home := f.claim(f.workspace().Status.HomeVolumeClaimName)
	home.Status.Phase = corev1.ClaimBound
	require.NoError(f.t, f.client.Status().Update(context.Background(), home))
	f.reconcile()

	pod := new(corev1.Pod)
	require.NoError(f.t, f.client.Get(context.Background(), f.key, pod), "create the runtime Pod")

	return pod
}

func (f *environmentsFixture) configMap() *corev1.ConfigMap {
	f.t.Helper()

	configMap := new(corev1.ConfigMap)
	require.NoError(f.t, f.client.Get(context.Background(), types.NamespacedName{Name: f.key.Name + "-environments", Namespace: f.key.Namespace}, configMap))

	return configMap
}

func newEnvironmentsFixture(t *testing.T, workspace *workspacesv1alpha1.Workspace, objects ...client.Object) *environmentsFixture {
	t.Helper()

	scheme := newTestScheme(t)

	for _, obj := range objects {
		env, ok := obj.(*workspacesv1alpha1.WorkspaceEnvironment)
		if !ok {
			continue
		}

		for _, rev := range env.Status.Revisions {
			if rev.VolumeClaimName != "" {
				objects = append(objects, revisionPVC(t, scheme, env, rev.VolumeClaimName))
			}
		}
	}

	objects = append(objects, workspace)
	kubeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
		WithStatusSubresource(objects...).
		WithStatusSubresource(&corev1.PersistentVolumeClaim{}, &corev1.Pod{}).
		WithObjects(objects...).
		Build()

	return &environmentsFixture{
		t:      t,
		client: kubeClient,
		reconciler: &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Config: newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
				cfg.Runtime.RCKubeImage = testRCKubeImage
				cfg.Runtime.EnvToolsImage = testEnvToolsImage
			}),
		},
		key: client.ObjectKeyFromObject(workspace),
	}
}

func environmentsWorkspace(entries ...workspacesv1alpha1.WorkspaceEnvironmentReference) *workspacesv1alpha1.Workspace {
	return &workspacesv1alpha1.Workspace{
		Name: testWorkspaceName, Namespace: testNamespace, UID: types.UID("workspace-uid"),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			Environments: entries,
			Storage:      &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
		},
	}
}

func testPrefixEnvironment(name string, revision workspacesv1alpha1.EnvironmentRevision) *workspacesv1alpha1.WorkspaceEnvironment {
	return &workspacesv1alpha1.WorkspaceEnvironment{
		Name: name, Namespace: testNamespace,
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			Scope:   workspacesv1alpha1.EnvironmentScopePrefix,
			Image:   testLinuxImage,
			Storage: workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("2Gi")},
		},
		Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
			CurrentRevision: revision.Revision,
			Revisions:       []workspacesv1alpha1.EnvironmentRevision{revision},
		},
	}
}

func testHomeEnvironmentWith(revision workspacesv1alpha1.EnvironmentRevision) *workspacesv1alpha1.WorkspaceEnvironment {
	environment := testPrefixEnvironment(testHomeEnvironment, revision)
	environment.Spec.Scope = workspacesv1alpha1.EnvironmentScopeHome
	environment.Status.CurrentImage = testLinuxImage
	environment.Status.Conditions = []metav1.Condition{{
		Type:   workspacesv1alpha1.WorkspaceEnvironmentConditionReady,
		Status: metav1.ConditionTrue,
		Reason: testEnvironmentReadyReason,
	}}

	return environment
}

func envSpecConfigMap(name, spec string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		Name: name, Namespace: testNamespace,
		Data: map[string]string{workspacesv1alpha1.EnvironmentEnvSpecKey: spec},
	}
}

func findPodVolume(pod *corev1.Pod, name string) *corev1.Volume {
	for index := range pod.Spec.Volumes {
		if pod.Spec.Volumes[index].Name == name {
			return &pod.Spec.Volumes[index]
		}
	}

	return nil
}

func TestWorkspaceEnvironments(t *testing.T) {
	t.Parallel()

	t.Run("mounts Prefix environments by materialization", func(t *testing.T) {
		t.Parallel()

		cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
			Revision:        3,
			VolumeClaimName: testPrefixRevision,
			Activation: &workspacesv1alpha1.EnvironmentActivation{
				PathPrepend: []string{"/opt/rc/envs/py/bin"},
			},
		})
		captured := testPrefixEnvironment(testEnvironmentNode, workspacesv1alpha1.EnvironmentRevision{
			Revision: 2,
			Image:    testCapturedImage,
		})
		replayed := testPrefixEnvironment(testEnvironmentTools, workspacesv1alpha1.EnvironmentRevision{
			Revision:   1,
			EnvSpecRef: &workspacesv1alpha1.LocalReference{Name: testToolsRevision},
		})
		fixture := newEnvironmentsFixture(t,
			environmentsWorkspace(
				workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name, Default: true},
				workspacesv1alpha1.WorkspaceEnvironmentReference{Name: captured.Name},
				workspacesv1alpha1.WorkspaceEnvironmentReference{Name: replayed.Name},
			),
			cloned,
			captured,
			replayed,
			envSpecConfigMap(testToolsRevision, testReplayEnvSpec),
		)

		pod := fixture.start()

		container := pod.Spec.Containers[0]
		assert.Contains(t, container.VolumeMounts, corev1.VolumeMount{
			Name:      testEnvironmentVolume,
			MountPath: "/opt/rc/envs/py",
			ReadOnly:  true,
		})
		assert.Contains(t, container.VolumeMounts, corev1.VolumeMount{
			Name:      "rc-env-1",
			MountPath: "/opt/rc/envs/node",
			ReadOnly:  true,
			SubPath:   "opt/rc/envs/node",
		}, "the captured image holds the environment at its own path")
		assert.Contains(t, container.VolumeMounts, corev1.VolumeMount{
			Name:      "rc-env-2",
			MountPath: "/opt/rc/envs/tools",
		}, "the replay initializer writes the volume")
		assert.Contains(t, container.VolumeMounts, corev1.VolumeMount{
			Name:      workspaceobj.EnvironmentConfigVolumeName,
			MountPath: "/run/rc/environments",
			ReadOnly:  true,
		})

		clonedClaimName := volumeclaim.WorkspaceEnvironmentName(testWorkspaceName, "py")
		replayClaimName := volumeclaim.WorkspaceEnvironmentName(testWorkspaceName, "tools")

		assert.Equal(t, &corev1.PersistentVolumeClaimVolumeSource{ClaimName: clonedClaimName, ReadOnly: false}, findPodVolume(pod, testEnvironmentVolume).PersistentVolumeClaim)
		assert.Equal(t, &corev1.ImageVolumeSource{Reference: testCapturedImage, PullPolicy: corev1.PullIfNotPresent}, findPodVolume(pod, "rc-env-1").Image)
		assert.Equal(t, &corev1.PersistentVolumeClaimVolumeSource{ClaimName: replayClaimName}, findPodVolume(pod, "rc-env-2").PersistentVolumeClaim)
		assert.Equal(t, fixture.key.Name+"-environments", findPodVolume(pod, workspaceobj.EnvironmentConfigVolumeName).ConfigMap.Name)

		clone := fixture.claim(clonedClaimName)
		assert.Equal(t, []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, clone.Spec.AccessModes, "a clone belongs to one Workspace, which mounts it read-only; block CSI drivers cannot provision ReadOnlyMany file systems")
		require.NotNil(t, clone.Spec.DataSource)
		assert.Equal(t, testPrefixRevision, clone.Spec.DataSource.Name)
		assert.Equal(t, resource.MustParse("2Gi"), clone.Spec.Resources.Requests[corev1.ResourceStorage])

		replay := fixture.claim(replayClaimName)
		assert.Nil(t, replay.Spec.DataSource, "a replay starts from an empty volume")
		assert.Equal(t, "1", replay.Annotations[workspaceobj.WorkspaceRevisionAnnotation])

		initializer := findInitContainer(pod, "rc-env-replay-2")
		require.NotNil(t, initializer, "replay the environment before the runtime starts")
		assert.Equal(t, testRunnerImage, initializer.Image, "replay in the runtime image")
		actions := decodeLifecycleActions(t, initializer.Command)
		assert.Equal(t, []lifecycle.Action{{Command: []string{
			podspec.RCKubeExecutable,
			"env",
			"apply",
			"--config=/run/rc/environments/replay-tools.json",
			"--result=/opt/rc/envs/tools/.rc/apply-result.json",
			"--marker=/opt/rc/envs/tools/.rc/applied",
			"--prefix=/opt/rc/envs/tools",
		}}}, actions, "the replay's steps find the prefix in RC_ENV_PREFIX")
		assert.Nil(t, findInitContainer(pod, podspec.SeedHomeContainerName), "a blank home needs no seed")
		assert.Equal(t, &corev1.ImageVolumeSource{Reference: testEnvToolsImage, PullPolicy: corev1.PullIfNotPresent}, findPodVolume(pod, workspaceobj.EnvironmentToolsVolumeName).Image)
		assert.Contains(t, container.VolumeMounts, corev1.VolumeMount{
			Name:      workspaceobj.EnvironmentToolsVolumeName,
			MountPath: podspec.EnvToolsDirectory,
			SubPath:   "opt/rc/env-tools",
			ReadOnly:  true,
		}, "replay with the overlay tools of the env-tools image")

		activationFile, ok := cliargs.Lookup(container.Args, processwire.ActivationFileFlag)
		require.True(t, ok)
		assert.Equal(t, "/run/rc/environments/activation.json", activationFile)

		configMap := fixture.configMap()

		var activation processwire.RuntimeActivation

		require.NoError(t, json.Unmarshal([]byte(configMap.Data[workspaceobj.EnvironmentActivationKey]), &activation))
		assert.Equal(t, "py", activation.Default)
		require.Len(t, activation.Environments, 3)
		assert.Equal(t, []string{"/opt/rc/envs/py/bin"}, activation.Environments[0].Activation.PathPrepend, "activate the pinned revision")
		assert.Equal(t, "/opt/rc/envs/py", activation.Environments[0].Prefix, "activating exports where the environment is mounted")

		var config builder.Config

		require.NoError(t, json.Unmarshal([]byte(configMap.Data["replay-tools.json"]), &config))
		assert.Equal(t, builder.ApplyPartUser, config.Only, "a Workspace user cannot replay system")
		assert.Equal(t, envspec.OSLinux, config.Platform.OS)
		assert.Equal(t, envspec.ArchAMD64, config.Platform.Arch)
		assert.Equal(t, "/tmp/rc-env/tools", config.HomeDir)
		assert.Equal(t, "/opt/rc/envs/tools/.tools", config.ToolDataDir, "replay installs the tools into the prefix")
		require.NotNil(t, config.EnvSpec)
		require.NoError(t, config.Validate())
		assert.Equal(t, "/opt/rc/envs/tools/tools", config.EnvSpec.Overlays[0].MountPath, "replay the overlay where the build placed it")

		assert.Equal(t, []workspacesv1alpha1.PinnedEnvironment{
			{
				Name:            "py",
				Revision:        3,
				VolumeClaimName: clonedClaimName,
				Materialization: workspacesv1alpha1.EnvironmentMaterializationClone,
			},
			{
				Name:            testEnvironmentNode,
				Revision:        2,
				Image:           testCapturedImage,
				Materialization: workspacesv1alpha1.EnvironmentMaterializationImage,
			},
			{
				Name:            testEnvironmentTools,
				Revision:        1,
				VolumeClaimName: replayClaimName,
				Materialization: workspacesv1alpha1.EnvironmentMaterializationReplay,
			},
		}, fixture.workspace().Status.Environments)
	})

	t.Run("reports environment volumes that do not bind", func(t *testing.T) {
		t.Parallel()

		cloned := func() *workspacesv1alpha1.WorkspaceEnvironment {
			return testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
				Revision:        3,
				VolumeClaimName: testPrefixRevision,
			})
		}
		claimName := volumeclaim.WorkspaceEnvironmentName(testWorkspaceName, "py")

		t.Run("a provisioning failure", func(t *testing.T) {
			t.Parallel()
			fixture := newEnvironmentsFixture(t, environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: "py"}), cloned())
			fixture.start()
			assert.Equal(t, workspaceobj.ReasonStarting, fixture.ready().Reason)
			require.NoError(t, fixture.client.Create(context.Background(), &corev1.Event{
				Name: claimName + ".provisioning", Namespace: testNamespace,
				InvolvedObject: corev1.ObjectReference{
					Kind:      workspaceobj.PersistentVolumeClaimKind,
					Name:      claimName,
					Namespace: testNamespace,
				},
				Type:    corev1.EventTypeWarning,
				Reason:  "ProvisioningFailed",
				Message: "multi-node access mode is not supported",
			}))

			fixture.reconcile()

			ready := fixture.ready()
			assert.Equal(t, metav1.ConditionFalse, ready.Status)
			assert.Equal(t, "StorageProvisioningFailed", ready.Reason)
			assert.Equal(t, "Volume "+claimName+" of WorkspaceEnvironment py: PersistentVolumeClaim provisioning failed: ProvisioningFailed: multi-node access mode is not supported", ready.Message)
		})

		t.Run("a volume Pending for too long", func(t *testing.T) {
			t.Parallel()

			workspace := environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: "py"})
			controller := true
			stale := &corev1.PersistentVolumeClaim{
				Name:              claimName,
				Namespace:         testNamespace,
				CreationTimestamp: metav1.NewTime(time.Now().Add(-environmentClaimPendingTimeout - time.Minute)),
				Annotations:       map[string]string{workspaceobj.WorkspaceRevisionAnnotation: "3"},
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       testArchiveKind,
					Name:       workspace.Name,
					UID:        workspace.UID,
					Controller: &controller,
				}},
				Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
			}
			fixture := newEnvironmentsFixture(t, workspace, cloned(), stale)
			fixture.start()

			fixture.reconcile()

			ready := fixture.ready()
			assert.Equal(t, metav1.ConditionFalse, ready.Status)
			assert.Equal(t, reasonEnvironmentVolumePending, ready.Reason)
			assert.Contains(t, ready.Message, "Volume "+claimName+" of WorkspaceEnvironment py has been Pending for more than 5m0s")
		})
	})

	t.Run("mounts no tools without a replay", func(t *testing.T) {
		t.Parallel()

		cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
			Revision:        3,
			VolumeClaimName: testPrefixRevision,
		})
		fixture := newEnvironmentsFixture(t, environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name}), cloned)

		pod := fixture.start()

		assert.Nil(t, findPodVolume(pod, workspaceobj.EnvironmentToolsVolumeName))
	})

	t.Run("keeps the pinned Prefix revision", func(t *testing.T) {
		t.Parallel()

		cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
			Revision:        3,
			VolumeClaimName: testPrefixRevision,
		})
		fixture := newEnvironmentsFixture(t, environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name}), cloned)
		fixture.start()

		require.NoError(t, fixture.client.Get(context.Background(), client.ObjectKeyFromObject(cloned), cloned))
		cloned.Status.CurrentRevision = 4
		cloned.Status.Revisions = append([]workspacesv1alpha1.EnvironmentRevision{{
			Revision:        4,
			VolumeClaimName: "py-rev-4",
		}}, cloned.Status.Revisions...)
		require.NoError(t, fixture.client.Status().Update(context.Background(), cloned))
		fixture.reconcile()

		pins := fixture.workspace().Status.Environments
		require.Len(t, pins, 1)
		assert.Equal(t, int64(3), pins[0].Revision, "a later revision does not change the pin")
		assert.Equal(t, testPrefixRevision, fixture.claim(pins[0].VolumeClaimName).Spec.DataSource.Name)
	})

	t.Run("seeds the home from the Home environment image", func(t *testing.T) {
		t.Parallel()

		home := testHomeEnvironmentWith(workspacesv1alpha1.EnvironmentRevision{
			Revision: 5,
			Image:    testCapturedImage,
		})
		fixture := newEnvironmentsFixture(t, environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: home.Name}), home)

		pod := fixture.start()

		workspace := fixture.workspace()
		assert.Nil(t, fixture.claim(workspace.Status.HomeVolumeClaimName).Spec.DataSource, "the home is seeded, not cloned")
		assert.Equal(t, testCapturedImage, pod.Spec.Containers[0].Image, "run the captured image, which carries the system changes")
		seed := findInitContainer(pod, podspec.SeedHomeContainerName)
		require.NotNil(t, seed)
		assert.Equal(t, testCapturedImage, seed.Image)
		assert.Equal(t, []workspacesv1alpha1.PinnedEnvironment{{
			Name:            home.Name,
			Revision:        5,
			Image:           testCapturedImage,
			VolumeClaimName: workspace.Status.HomeVolumeClaimName,
			Materialization: workspacesv1alpha1.EnvironmentMaterializationImage,
		}}, workspace.Status.Environments)
	})

	t.Run("clones the home and runs its captured image", func(t *testing.T) {
		t.Parallel()

		home := testHomeEnvironmentWith(workspacesv1alpha1.EnvironmentRevision{
			Revision:        5,
			VolumeClaimName: "ubuntu-dev-rev-5",
			Image:           testCapturedImage,
		})
		fixture := newEnvironmentsFixture(t, environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: home.Name}), home)

		pod := fixture.start()

		workspace := fixture.workspace()
		assert.Equal(t, "ubuntu-dev-rev-5", fixture.claim(workspace.Status.HomeVolumeClaimName).Spec.DataSource.Name)
		assert.Equal(t, testCapturedImage, pod.Spec.Containers[0].Image)
		assert.Nil(t, findInitContainer(pod, podspec.SeedHomeContainerName), "a cloned home is not seeded")
		require.Len(t, workspace.Status.Environments, 1)
		assert.Equal(t, workspacesv1alpha1.EnvironmentMaterializationClone, workspace.Status.Environments[0].Materialization)
		outdated := meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionOutdated)
		require.NotNil(t, outdated)
		assert.Equal(t, metav1.ConditionFalse, outdated.Status, "the captured image is the revision's own")
	})

	t.Run("reports invalid environments", func(t *testing.T) {
		t.Parallel()

		home := func(name string) *workspacesv1alpha1.WorkspaceEnvironment {
			environment := testHomeEnvironmentWith(workspacesv1alpha1.EnvironmentRevision{
				Revision:        1,
				VolumeClaimName: name + "-rev-1",
			})
			environment.Name = name

			return environment
		}
		windows := testPrefixEnvironment("winget", workspacesv1alpha1.EnvironmentRevision{
			Revision:        1,
			VolumeClaimName: "winget-rev-1",
		})
		windows.Spec.OS = corev1.Windows
		escaping := testPrefixEnvironment("ml", workspacesv1alpha1.EnvironmentRevision{
			Revision:   1,
			EnvSpecRef: &workspacesv1alpha1.LocalReference{Name: "ml-rev-1"},
		})

		tests := []struct {
			name    string
			entries []workspacesv1alpha1.WorkspaceEnvironmentReference
			reason  string
		}{
			{
				name: "more than one Home environment",
				entries: []workspacesv1alpha1.WorkspaceEnvironmentReference{
					{Name: testHomeEnvironment},
					{Name: testEnvironmentFedora},
				},
				reason: workspaceobj.ReasonMultipleHomeEnvironments,
			},
			{
				name: "a default naming the Home environment",
				entries: []workspacesv1alpha1.WorkspaceEnvironmentReference{
					{Name: testHomeEnvironment, Default: true},
				},
				reason: workspaceobj.ReasonDefaultHomeEnvironment,
			},
			{
				name: "an environment for another OS",
				entries: []workspacesv1alpha1.WorkspaceEnvironmentReference{
					{Name: windows.Name},
				},
				reason: workspaceobj.ReasonEnvironmentOSMismatch,
			},
			{
				name: "an overlay outside its Prefix directory",
				entries: []workspacesv1alpha1.WorkspaceEnvironmentReference{
					{Name: escaping.Name},
				},
				reason: reasonEnvironmentMountPathConflict,
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				fixture := newEnvironmentsFixture(t, environmentsWorkspace(tt.entries...),
					home(testHomeEnvironment),
					home(testEnvironmentFedora),
					windows.DeepCopy(),
					escaping.DeepCopy(),
					envSpecConfigMap("ml-rev-1", testEscapingEnvSpec),
				)

				fixture.reconcile()
				fixture.reconcile()

				ready := fixture.ready()
				assert.Equal(t, metav1.ConditionFalse, ready.Status)
				assert.Equal(t, tt.reason, ready.Reason)
				assert.NotEmpty(t, ready.Message)
				assert.Empty(t, fixture.workspace().Status.HomeVolumeClaimName, "do not create the home")
				assert.Error(t, fixture.client.Get(context.Background(), fixture.key, new(corev1.Pod)), "do not start the runtime")
			})
		}
	})

	t.Run("reports an unavailable system replay", func(t *testing.T) {
		t.Parallel()

		withSystem := func(revision workspacesv1alpha1.EnvironmentRevision) *workspacesv1alpha1.WorkspaceEnvironment {
			revision.Revision = 1
			revision.VolumeClaimName = testHomeRevision
			revision.EnvSpecRef = &workspacesv1alpha1.LocalReference{Name: testHomeRevision}

			return testHomeEnvironmentWith(revision)
		}
		legacy := testHomeEnvironmentWith(workspacesv1alpha1.EnvironmentRevision{
			Revision:        1,
			VolumeClaimName: testHomeRevision,
		})
		meta.SetStatusCondition(&legacy.Status.Conditions, metav1.Condition{
			Type:   workspacesv1alpha1.WorkspaceEnvironmentConditionSystemChangesNeedImage,
			Status: metav1.ConditionTrue,
			Reason: "SystemWithoutImage",
		})

		tests := []struct {
			name        string
			environment *workspacesv1alpha1.WorkspaceEnvironment
			unavailable bool
		}{
			{
				name:        "a revision whose EnvSpec changes the system without a captured image",
				environment: withSystem(workspacesv1alpha1.EnvironmentRevision{}),
				unavailable: true,
			},
			{
				name:        "a revision whose captured image carries the system changes",
				environment: withSystem(workspacesv1alpha1.EnvironmentRevision{Image: testCapturedImage}),
			},
			{
				name:        "a revision without an EnvSpec whose Environment reports SystemChangesNeedImage",
				environment: legacy,
				unavailable: true,
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				fixture := newEnvironmentsFixture(t,
					environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: testHomeEnvironment}),
					tt.environment.DeepCopy(),
					envSpecConfigMap(testHomeRevision, testAptEnvSpec),
				)

				fixture.reconcile()

				ready := fixture.ready()
				if !tt.unavailable {
					assert.NotEqual(t, reasonSystemReplayUnavailable, ready.Reason)
					assert.NotEmpty(t, fixture.workspace().Status.HomeVolumeClaimName)

					return
				}

				assert.Equal(t, metav1.ConditionFalse, ready.Status)
				assert.Equal(t, reasonSystemReplayUnavailable, ready.Reason)
				assert.Contains(t, ready.Message, "distribution.image")
				assert.Empty(t, fixture.workspace().Status.HomeVolumeClaimName, "do not create the home")
			})
		}
	})

	// ROOT CAUSE:
	//
	// workspaceTopologyHash omitted spec.environments and resolved Prefix
	// environments, so changing spec.environments on a running Workspace left the
	// Pod topology annotation unchanged and never recreated the Pod or updated its
	// mounts and activation.
	//
	// Including spec.environments and resolved Prefix pins in workspaceTopologyHash
	// triggers Pod replacement and re-materializes the environments ConfigMap.
	t.Run("converges the topology", func(t *testing.T) {
		t.Parallel()

		t.Run("adding a Prefix environment replaces the running Pod and mounts it", func(t *testing.T) {
			t.Parallel()

			cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
				Revision:        3,
				VolumeClaimName: testPrefixRevision,
			})
			captured := testPrefixEnvironment(testEnvironmentNode, workspacesv1alpha1.EnvironmentRevision{
				Revision: 2,
				Image:    testCapturedImage,
			})
			fixture := newEnvironmentsFixture(
				t,
				environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name}),
				cloned,
				captured,
			)
			fixture.start()
			fixture.markPodReady()
			fixture.reconcile()
			assert.Equal(t, metav1.ConditionTrue, fixture.ready().Status)

			ws := fixture.workspace()
			ws.Spec.Environments = append(ws.Spec.Environments, workspacesv1alpha1.WorkspaceEnvironmentReference{Name: captured.Name})
			require.NoError(t, fixture.client.Update(context.Background(), ws))

			fixture.reconcile()
			assert.Equal(t, "Replacing", fixture.ready().Reason)
			assert.True(t, apierrors.IsNotFound(fixture.client.Get(context.Background(), fixture.key, new(corev1.Pod))))

			fixture.reconcile()

			pod := new(corev1.Pod)
			require.NoError(t, fixture.client.Get(context.Background(), fixture.key, pod))
			assert.Contains(t, pod.Spec.Containers[0].VolumeMounts, corev1.VolumeMount{
				Name:      "rc-env-1",
				MountPath: testEnvironmentNodeMount,
				ReadOnly:  true,
				SubPath:   testEnvironmentNodeSub,
			})
		})

		t.Run("changing the default environment replaces the running Pod and updates activation", func(t *testing.T) {
			t.Parallel()

			cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
				Revision:        3,
				VolumeClaimName: testPrefixRevision,
			})
			captured := testPrefixEnvironment(testEnvironmentNode, workspacesv1alpha1.EnvironmentRevision{
				Revision: 2,
				Image:    testCapturedImage,
			})
			fixture := newEnvironmentsFixture(
				t,
				environmentsWorkspace(
					workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name},
					workspacesv1alpha1.WorkspaceEnvironmentReference{Name: captured.Name},
				),
				cloned,
				captured,
			)
			fixture.start()
			fixture.markPodReady()
			fixture.reconcile()

			ws := fixture.workspace()
			ws.Spec.Environments[0].Default = true
			require.NoError(t, fixture.client.Update(context.Background(), ws))

			fixture.reconcile()
			assert.Equal(t, "Replacing", fixture.ready().Reason)

			fixture.reconcile()

			var activation processwire.RuntimeActivation

			require.NoError(t, json.Unmarshal([]byte(fixture.configMap().Data[workspaceobj.EnvironmentActivationKey]), &activation))
			assert.Equal(t, "py", activation.Default)
		})

		t.Run("removing all environments replaces the running Pod and drops activation", func(t *testing.T) {
			t.Parallel()

			cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
				Revision:        3,
				VolumeClaimName: testPrefixRevision,
			})
			fixture := newEnvironmentsFixture(
				t,
				environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name}),
				cloned,
			)
			fixture.start()
			fixture.markPodReady()
			fixture.reconcile()

			ws := fixture.workspace()
			ws.Spec.Environments = nil
			require.NoError(t, fixture.client.Update(context.Background(), ws))

			fixture.reconcile()
			assert.Equal(t, "Replacing", fixture.ready().Reason)

			fixture.reconcile()

			pod := new(corev1.Pod)
			require.NoError(t, fixture.client.Get(context.Background(), fixture.key, pod))
			assert.Nil(t, findPodVolume(pod, workspaceobj.EnvironmentConfigVolumeName))
			_, hasActivationFile := cliargs.Lookup(pod.Spec.Containers[0].Args, processwire.ActivationFileFlag)
			assert.False(t, hasActivationFile)
		})
	})

	// ROOT CAUSE:
	//
	// checkEnvironmentClaims treated a NotFound Prefix environment PVC as merely
	// pending without recreating it or reporting loss, causing an infinite 2s
	// requeue loop while the Pod waited for the deleted PVC.
	//
	// checkEnvironmentClaims now recreates a missing Prefix PVC when its source
	// is still available, or reports VolumeClaimLost without requeuing when a
	// cloned revision source PVC is gone.
	t.Run("handles a deleted environment claim", func(t *testing.T) {
		t.Parallel()

		t.Run("recreates an out-of-band deleted Prefix environment PVC while Pod is starting", func(t *testing.T) {
			t.Parallel()

			cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
				Revision:        3,
				VolumeClaimName: testPrefixRevision,
			})
			claimName := volumeclaim.WorkspaceEnvironmentName(testWorkspaceName, "py")
			fixture := newEnvironmentsFixture(
				t,
				environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name}),
				cloned,
			)
			fixture.start()

			claim := fixture.claim(claimName)
			require.NoError(t, fixture.client.Delete(context.Background(), claim))

			result := fixture.reconcileResult()
			assert.Zero(t, result.RequeueAfter, "the PVC watch starts the next pass")

			recreated := fixture.claim(claimName)
			require.NotNil(t, recreated.Spec.DataSource)
			assert.Equal(t, testPrefixRevision, recreated.Spec.DataSource.Name)
			assert.Equal(t, "3", recreated.Annotations[workspaceobj.WorkspaceRevisionAnnotation])

			recreated.Status.Phase = corev1.ClaimBound
			require.NoError(t, fixture.client.Status().Update(context.Background(), recreated))
			result = fixture.reconcileResult()
			assert.Zero(t, result.RequeueAfter, "stop polling once the recreated PVC binds")
		})

		t.Run("reports VolumeClaimLost without spinning when a cloned Prefix source revision PVC is gone", func(t *testing.T) {
			t.Parallel()

			cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
				Revision:        3,
				VolumeClaimName: testPrefixRevision,
			})
			claimName := volumeclaim.WorkspaceEnvironmentName(testWorkspaceName, "py")
			fixture := newEnvironmentsFixture(
				t,
				environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name}),
				cloned,
			)
			fixture.start()

			// Remove the source revision PVC reference and delete the Workspace's PVC.
			require.NoError(t, fixture.client.Get(context.Background(), client.ObjectKeyFromObject(cloned), cloned))
			cloned.Status.Revisions[0].VolumeClaimName = ""
			require.NoError(t, fixture.client.Status().Update(context.Background(), cloned))
			require.NoError(t, fixture.client.Delete(context.Background(), fixture.claim(claimName)))

			result := fixture.reconcileResult()
			assert.Zero(t, result.RequeueAfter, "do not spin on an unrecoverable missing PVC")

			ready := fixture.ready()
			assert.Equal(t, metav1.ConditionFalse, ready.Status)
			assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimLost, ready.Reason)
			assert.Contains(t, ready.Message, claimName)
		})
	})

	// ROOT CAUSE:
	//
	// WorkspaceReconciler only rendered <ws>-environments ConfigMap when creating
	// a new Pod and did not watch owned ConfigMaps, so deleting or drifting the
	// ConfigMap while the Pod existed was never reconciled.
	//
	// Reconcile now ensures <ws>-environments ConfigMap matches desired data even
	// while the Pod exists, and SetupWithManager owns ConfigMaps.
	t.Run("repairs environment ConfigMap drift", func(t *testing.T) {
		t.Parallel()

		t.Run("recreates a deleted environments ConfigMap while the Pod is running", func(t *testing.T) {
			t.Parallel()

			cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
				Revision:        3,
				VolumeClaimName: testPrefixRevision,
				Activation: &workspacesv1alpha1.EnvironmentActivation{
					PathPrepend: []string{testEnvironmentPyBin},
				},
			})
			fixture := newEnvironmentsFixture(
				t,
				environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name, Default: true}),
				cloned,
			)
			fixture.start()
			fixture.markPodReady()
			fixture.reconcile()

			require.NoError(t, fixture.client.Delete(context.Background(), fixture.configMap()))

			fixture.reconcile()
			recreated := fixture.configMap()

			var activation processwire.RuntimeActivation

			require.NoError(t, json.Unmarshal([]byte(recreated.Data[workspaceobj.EnvironmentActivationKey]), &activation))
			assert.Equal(t, "py", activation.Default)
			assert.True(t, metav1.IsControlledBy(recreated, fixture.workspace()))
		})

		t.Run("restores drifted environments ConfigMap data while the Pod is running", func(t *testing.T) {
			t.Parallel()

			cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
				Revision:        3,
				VolumeClaimName: testPrefixRevision,
				Activation: &workspacesv1alpha1.EnvironmentActivation{
					PathPrepend: []string{testEnvironmentPyBin},
				},
			})
			fixture := newEnvironmentsFixture(
				t,
				environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name, Default: true}),
				cloned,
			)
			fixture.start()
			fixture.markPodReady()
			fixture.reconcile()

			cm := fixture.configMap()
			cm.Data[workspaceobj.EnvironmentActivationKey] = "corrupted"
			require.NoError(t, fixture.client.Update(context.Background(), cm))

			fixture.reconcile()
			restored := fixture.configMap()

			var activation processwire.RuntimeActivation

			require.NoError(t, json.Unmarshal([]byte(restored.Data[workspaceobj.EnvironmentActivationKey]), &activation))
			assert.Equal(t, "py", activation.Default)
		})

		// ROOT CAUSE:
		//
		// SyncEnvironmentConfigMap ran controllerutil.CreateOrPatch on the raw
		// client, which reads the cache and records no expectation. The pass
		// after the one that created the ConfigMap can run before the cache
		// shows it; it created the ConfigMap again, got AlreadyExists, and
		// failed, so Ready went Unknown with ReconcileError and the Workspace
		// backed off.
		//
		// The ConfigMap is now read and created through the pass, which reads
		// its own creates before the cache does.
		t.Run("creates the Environment ConfigMap once while the cache lags its create", func(t *testing.T) {
			t.Parallel()

			cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
				Revision:        3,
				VolumeClaimName: testPrefixRevision,
				Activation: &workspacesv1alpha1.EnvironmentActivation{
					PathPrepend: []string{testEnvironmentPyBin},
				},
			})
			fixture := newEnvironmentsFixture(
				t,
				environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name, Default: true}),
				cloned,
			)

			// The cache never shows a ConfigMap created in this test.
			var (
				mutex   sync.Mutex
				creates int
			)

			watching, ok := fixture.client.(client.WithWatch)
			require.True(t, ok, "the fixture client is a fake client")

			created := make(map[client.ObjectKey]bool)
			lagging := interceptor.NewClient(watching, interceptor.Funcs{
				Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
					if _, isConfigMap := obj.(*corev1.ConfigMap); isConfigMap {
						mutex.Lock()
						creates++
						created[client.ObjectKeyFromObject(obj)] = true
						mutex.Unlock()
					}

					return c.Create(ctx, obj, opts...)
				},
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					mutex.Lock()
					hidden := created[key]
					mutex.Unlock()

					if _, isConfigMap := obj.(*corev1.ConfigMap); isConfigMap && hidden {
						return apierrors.NewNotFound(corev1.Resource("configmaps"), key.Name)
					}

					return c.Get(ctx, key, obj, opts...)
				},
			})
			fixture.reconciler = withClients(fixture.reconciler, lagging, fixture.client)

			fixture.start()
			fixture.markPodReady()
			// start creates the ConfigMap; this pass reads it while the cache
			// still lacks it.
			_, err := fixture.reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: fixture.key})
			require.NoError(t, err)

			assert.Equal(t, 1, creates, "a lagging cache does not create the ConfigMap twice")
			assert.NotEqual(t, reconcilex.ReasonReconcileError, fixture.ready().Reason)

			var activation processwire.RuntimeActivation

			configMap := fixture.configMap()
			require.NoError(t, json.Unmarshal([]byte(configMap.Data[workspaceobj.EnvironmentActivationKey]), &activation))
			assert.Equal(t, "py", activation.Default)
			assert.True(t, metav1.IsControlledBy(configMap, fixture.workspace()))
		})
	})
}

// ROOT CAUSE:
//
// A clone could allocate its destination from cluster defaults without
// establishing the mode and ownership of the revision it was copying.
// Planning must reject conflicting sources before creating the home.
func TestHomeCloneConstraints(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		missing  bool
		lost     bool
		foreign  bool
		explicit *corev1.PersistentVolumeMode
		reason   string
	}{
		{
			name:    "waits for a missing source",
			missing: true,
			reason:  workspaceobj.ReasonEnvironmentNotReady,
		},
		{
			name:   "rejects a lost source",
			lost:   true,
			reason: workspacesv1alpha1.ReasonVolumeClaimLost,
		}, {
			name:    "rejects a foreign source",
			foreign: true,
			reason:  workspacesv1alpha1.ReasonVolumeClaimConflict,
		},
		{
			name:     "rejects explicit Block when the source is Filesystem",
			explicit: new(corev1.PersistentVolumeBlock),
			reason:   workspaceobj.ReasonIncompatibleRuntimeCapabilities,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := testHomeEnvironmentWith(workspacesv1alpha1.EnvironmentRevision{
				Revision:        1,
				VolumeClaimName: testHomeRevision,
			})
			ws := environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: env.Name})
			ws.Spec.Storage.VolumeMode = tc.explicit
			fixture := newEnvironmentsFixture(t, ws, env)
			source := fixture.claim(testHomeRevision)
			if tc.missing {
				require.NoError(t, fixture.client.Delete(t.Context(), source))
			}
			if tc.lost {
				source.Status.Phase = corev1.ClaimLost
				require.NoError(t, fixture.client.Status().Update(t.Context(), source))
			}
			if tc.foreign {
				source.OwnerReferences = nil
				require.NoError(t, fixture.client.Update(t.Context(), source))
			}

			fixture.reconcile()
			assert.Equal(t, tc.reason, fixture.ready().Reason)

			claims := new(corev1.PersistentVolumeClaimList)
			require.NoError(t, fixture.client.List(t.Context(), claims))

			for _, claim := range claims.Items {
				assert.Equal(t, testHomeRevision, claim.Name)
			}
		})
	}
}

func TestMaterializedHome(t *testing.T) {
	t.Parallel()

	env := testHomeEnvironmentWith(workspacesv1alpha1.EnvironmentRevision{
		Revision:        1,
		VolumeClaimName: testHomeRevision,
	})
	ws := environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: env.Name})
	fixture := newEnvironmentsFixture(t, ws, env)
	fixture.start()
	fixture.markPodReady()
	home := fixture.workspace().Status.HomeVolumeClaimName
	require.NoError(t, fixture.client.Delete(t.Context(), fixture.claim(testHomeRevision)))
	fixture.reconcile()
	assert.Equal(t, home, fixture.workspace().Status.HomeVolumeClaimName)
	assert.Equal(t, metav1.ConditionTrue, fixture.ready().Status)

	// Once the destination has been recorded, losing it must not trigger
	// another attempt to clone a possibly different Environment revision.
	t.Logf("DBG home=%q ready=%+v", home, fixture.ready())
	require.NoError(t, fixture.client.Delete(t.Context(), fixture.claim(home)))
	fixture.reconcile()
	t.Logf("DBG2 %q %+v", fixture.workspace().Status.HomeVolumeClaimName, fixture.workspace().Status.Conditions)
	assert.Equal(t, workspacesv1alpha1.ReasonVolumeClaimLost, fixture.ready().Reason)
}

// ROOT CAUSE:
//
// ResolvedWorkspace.MountEnvironments previously attached every cloned or
// replayed Prefix environment PVC as a direct filesystem VolumeMount even when
// the PVC used volumeMode=Block, causing kubelet FailedMount on Kata/Block
// clusters.
//
// MountEnvironments must attach Block-mode Prefix PVCs via blockmount.BlockMount
// (wired into WorkspacePodIntent.AdditionalBlockMounts) and reject multiple
// Block-mode Prefix environments that would collide on the /opt/rc/envs parent
// bridge mount.
func TestPrefixEnvironmentBlockMount(t *testing.T) {
	t.Parallel()

	t.Run("mounts a Block-mode cloned Prefix environment via a read-only mount sidecar", func(t *testing.T) {
		t.Parallel()

		blockMode := corev1.PersistentVolumeBlock
		cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
			Revision:        3,
			VolumeClaimName: testPrefixRevision,
		})
		cloned.Spec.Storage.VolumeMode = &blockMode

		fixture := newEnvironmentsFixture(
			t,
			environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name}),
			cloned,
		)

		pod := fixture.start()

		pvcVol := findPodVolume(pod, testEnvironmentVolume)
		require.NotNil(t, pvcVol)
		require.NotNil(t, pvcVol.PersistentVolumeClaim)
		assert.False(t, pvcVol.PersistentVolumeClaim.ReadOnly, "raw block PVC volume source must not set ReadOnly=true")

		mountSidecar := findInitContainer(pod, "mount-env-0")
		require.NotNil(t, mountSidecar, "Block Prefix environment must wire mount-env-0 Native Sidecar")
		assert.Contains(t, mountSidecar.Args, "--mount-path=/opt/rc/envs/py")
		assert.Contains(t, mountSidecar.Args, "--read-only")
		require.Len(t, mountSidecar.VolumeDevices, 1)
		assert.Equal(t, testEnvironmentVolume, mountSidecar.VolumeDevices[0].Name)

		container := pod.Spec.Containers[0]
		for _, m := range container.VolumeMounts {
			assert.NotEqual(t, testEnvironmentVolume, m.Name, "Block Prefix PVC must not be mounted directly as a filesystem VolumeMount")
		}

		propagation := corev1.MountPropagationHostToContainer
		assert.Contains(t, container.VolumeMounts, corev1.VolumeMount{
			Name:             testBlockEnvBridge,
			MountPath:        podspec.EnvironmentRoot,
			ReadOnly:         true,
			MountPropagation: &propagation,
		})
	})

	t.Run("mounts a Block-mode replayed Prefix environment via a writable mount sidecar", func(t *testing.T) {
		t.Parallel()

		blockMode := corev1.PersistentVolumeBlock
		replayed := testPrefixEnvironment(testEnvironmentTools, workspacesv1alpha1.EnvironmentRevision{
			Revision:   1,
			EnvSpecRef: &workspacesv1alpha1.LocalReference{Name: testToolsRevision},
		})
		replayed.Spec.Storage.VolumeMode = &blockMode

		fixture := newEnvironmentsFixture(
			t,
			environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: replayed.Name}),
			replayed,
			envSpecConfigMap(testToolsRevision, testReplayEnvSpec),
		)

		pod := fixture.start()

		mountSidecar := findInitContainer(pod, "mount-env-0")
		require.NotNil(t, mountSidecar, "Block replayed Prefix environment must wire mount-env-0 Native Sidecar")
		assert.Contains(t, mountSidecar.Args, "--mount-path=/opt/rc/envs/tools")
		assert.NotContains(t, mountSidecar.Args, "--read-only", "replayed Block Prefix environment must be writable")

		propagation := corev1.MountPropagationHostToContainer
		assert.Contains(t, pod.Spec.Containers[0].VolumeMounts, corev1.VolumeMount{
			Name:             testBlockEnvBridge,
			MountPath:        podspec.EnvironmentRoot,
			ReadOnly:         false,
			MountPropagation: &propagation,
		})

		initializer := findInitContainer(pod, "rc-env-replay-0")
		require.NotNil(t, initializer)
		assert.Contains(t, initializer.VolumeMounts, corev1.VolumeMount{
			Name:             testBlockEnvBridge,
			MountPath:        podspec.EnvironmentRoot,
			ReadOnly:         false,
			MountPropagation: &propagation,
		})
	})

	// ROOT CAUSE:
	//
	// resolvePrefixEnvironment only inspected the existing Workspace-owned PVC's
	// immutable volumeMode for EnvironmentMaterializationClone and fell back to
	// environment.Spec.Storage.VolumeMode for EnvironmentMaterializationReplay.
	// If a WorkspaceEnvironment later switched spec.storage.volumeMode from Block
	// to Filesystem, Pod planning rebuilt or started the Pod with a direct
	// Filesystem VolumeMount against the existing Block PVC, causing kubelet
	// FailedMount.
	//
	// Preserving the existing Replay Prefix PVC's immutable volumeMode in
	// resolvePrefixEnvironment keeps the mount-env-0 sidecar and VolumeDevices
	// wiring intact after spec.storage.volumeMode changes.
	t.Run("preserves existing Block volumeMode on a replayed Prefix PVC after environment switches to Filesystem", func(t *testing.T) {
		t.Parallel()

		blockMode := corev1.PersistentVolumeBlock
		fsMode := corev1.PersistentVolumeFilesystem
		replayed := testPrefixEnvironment(testEnvironmentTools, workspacesv1alpha1.EnvironmentRevision{
			Revision:   1,
			EnvSpecRef: &workspacesv1alpha1.LocalReference{Name: testToolsRevision},
		})
		replayed.Spec.Storage.VolumeMode = &blockMode

		fixture := newEnvironmentsFixture(
			t,
			environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: replayed.Name}),
			replayed,
			envSpecConfigMap(testToolsRevision, testReplayEnvSpec),
		)

		initialPod := fixture.start()
		require.NotNil(t, findInitContainer(initialPod, "mount-env-0"))

		ws := fixture.workspace()
		require.Len(t, ws.Status.Environments, 1)
		prefixClaim := fixture.claim(ws.Status.Environments[0].VolumeClaimName)
		require.NotNil(t, prefixClaim.Spec.VolumeMode)
		require.Equal(t, corev1.PersistentVolumeBlock, *prefixClaim.Spec.VolumeMode)
		prefixClaim.Status.Phase = corev1.ClaimBound
		require.NoError(t, fixture.client.Status().Update(t.Context(), prefixClaim))

		// Change the WorkspaceEnvironment's storage.volumeMode to Filesystem
		// after the Workspace already owns a Bound Block-mode Replay PVC.
		currentEnv := new(workspacesv1alpha1.WorkspaceEnvironment)
		require.NoError(t, fixture.client.Get(t.Context(), client.ObjectKeyFromObject(replayed), currentEnv))
		currentEnv.Spec.Storage.VolumeMode = &fsMode
		require.NoError(t, fixture.client.Update(t.Context(), currentEnv))

		// Replace the runtime Pod so Pod planning runs from scratch against
		// the updated WorkspaceEnvironment and existing Bound Block PVC.
		require.NoError(t, fixture.client.Delete(t.Context(), initialPod))
		fixture.reconcile()

		rebuiltPod := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(t.Context(), client.ObjectKeyFromObject(ws), rebuiltPod))
		mountSidecar := findInitContainer(rebuiltPod, "mount-env-0")
		require.NotNil(t, mountSidecar, "existing Block Replay Prefix PVC must keep mount-env-0 sidecar after env switches to Filesystem")
		assert.Contains(t, mountSidecar.Args, "--mount-path=/opt/rc/envs/tools")
		require.Len(t, mountSidecar.VolumeDevices, 1)
		assert.Equal(t, testEnvironmentVolume, mountSidecar.VolumeDevices[0].Name)

		for _, m := range rebuiltPod.Spec.Containers[0].VolumeMounts {
			assert.NotEqual(t, testEnvironmentVolume, m.Name, "existing Block Replay Prefix PVC must not be mounted directly as a Filesystem VolumeMount")
		}
	})

	t.Run("rejects multiple Block-mode Prefix environments sharing the same parent bridge", func(t *testing.T) {
		t.Parallel()

		blockMode := corev1.PersistentVolumeBlock
		py := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
			Revision:        1,
			VolumeClaimName: "py-rev-1",
		})
		py.Spec.Storage.VolumeMode = &blockMode

		node := testPrefixEnvironment(testEnvironmentNode, workspacesv1alpha1.EnvironmentRevision{
			Revision:        1,
			VolumeClaimName: "node-rev-1",
		})
		node.Spec.Storage.VolumeMode = &blockMode

		fixture := newEnvironmentsFixture(
			t,
			environmentsWorkspace(
				workspacesv1alpha1.WorkspaceEnvironmentReference{Name: py.Name},
				workspacesv1alpha1.WorkspaceEnvironmentReference{Name: node.Name},
			),
			py,
			node,
		)

		// First reconcile provisions the home PVC; bind it so ResolveDependencies runs.
		fixture.reconcile()
		home := fixture.claim(fixture.workspace().Status.HomeVolumeClaimName)
		home.Status.Phase = corev1.ClaimBound
		require.NoError(t, fixture.client.Status().Update(t.Context(), home))

		fixture.reconcile()
		ready := fixture.ready()
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, workspaceobj.ReasonEnvironmentMountPathConflict, ready.Reason)
		assert.Contains(t, ready.Message, "Block")
	})
}

// ROOT CAUSE:
//
// On node-local WaitForFirstConsumer CSI drivers (such as TopoLVM), a bound
// WorkspaceEnvironment revision PVC records its node in the standard
// volume.kubernetes.io/selected-node annotation. When a Workspace clones that
// PVC alongside an unbound WaitForFirstConsumer home PVC without pinning to
// that node, kube-scheduler can pick a different node and deadlock in
// FailedScheduling because the local CSI clone can only be provisioned on the
// source PVC's node.
//
// Workspace environment resolution must detect node-local WaitForFirstConsumer
// clone sources, pin the runtime Pod via required NodeAffinity intersected with
// any existing affinity without mutating workspace.Spec.Affinity, and reject
// Workspaces that clone two node-local environments bound to different nodes.
func TestNodeLocalCloneAffinityPinning(t *testing.T) {
	t.Parallel()

	const (
		topoLVMClass   = "topolvm-thin"
		ebsClass       = "gp3-wffc"
		selectedNode   = "volume.kubernetes.io/selected-node"
		nodeA          = "ip-10-0-1-10.ec2.internal"
		nodeB          = "ip-10-0-1-20.ec2.internal"
		zoneLabelKey   = "topology.kubernetes.io/zone"
		zoneLabelValue = "us-east-1a"
	)

	wffc := storagev1.VolumeBindingWaitForFirstConsumer
	newTopoLVM := func() *storagev1.StorageClass {
		return &storagev1.StorageClass{
			Name:              topoLVMClass,
			Provisioner:       "topolvm.io",
			VolumeBindingMode: &wffc,
		}
	}
	newEBSSC := func() *storagev1.StorageClass {
		return &storagev1.StorageClass{
			Name:              ebsClass,
			Provisioner:       "ebs.csi.aws.com",
			VolumeBindingMode: &wffc,
		}
	}

	markSourceBoundOnNode := func(t *testing.T, fixture *environmentsFixture, claimName, node string) {
		t.Helper()

		claim := fixture.claim(claimName)
		if claim.Annotations == nil {
			claim.Annotations = map[string]string{}
		}

		claim.Annotations[selectedNode] = node
		require.NoError(t, fixture.client.Update(t.Context(), claim))
		claim.Status.Phase = corev1.ClaimBound
		require.NoError(t, fixture.client.Status().Update(t.Context(), claim))
	}

	t.Run("pins Workspace Pod to source PVC selected-node for TopoLVM WaitForFirstConsumer Prefix clone and intersects existing Affinity", func(t *testing.T) {
		t.Parallel()

		cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
			Revision:        3,
			VolumeClaimName: testPrefixRevision,
		})
		cloned.Spec.Storage.StorageClassName = topoLVMClass

		ws := environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name})
		ws.Spec.Storage.StorageClassName = topoLVMClass
		ws.Spec.Affinity = &corev1.Affinity{
			NodeAffinity: &corev1.NodeAffinity{
				RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
					NodeSelectorTerms: []corev1.NodeSelectorTerm{
						{
							MatchExpressions: []corev1.NodeSelectorRequirement{
								{
									Key:      zoneLabelKey,
									Operator: corev1.NodeSelectorOpIn,
									Values:   []string{zoneLabelValue},
								},
							},
						},
					},
				},
			},
		}
		originalAffinity := ws.Spec.Affinity.DeepCopy()

		fixture := newEnvironmentsFixture(t, ws, cloned, newTopoLVM())
		markSourceBoundOnNode(t, fixture, testPrefixRevision, nodeA)

		// First reconcile creates Pending WaitForFirstConsumer home + prefix PVCs.
		fixture.reconcile()
		home := fixture.claim(fixture.workspace().Status.HomeVolumeClaimName)
		home.Status.Phase = corev1.ClaimPending
		require.NoError(t, fixture.client.Status().Update(t.Context(), home))

		// Second reconcile creates the runtime Pod while home PVC is still WaitForFirstConsumer Pending.
		fixture.reconcile()

		pod := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(t.Context(), fixture.key, pod))
		require.NotNil(t, pod.Spec.Affinity)
		require.NotNil(t, pod.Spec.Affinity.NodeAffinity)
		require.NotNil(t, pod.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution)

		terms := pod.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
		require.Len(t, terms, 1)
		assert.Contains(t, terms[0].MatchExpressions, corev1.NodeSelectorRequirement{
			Key:      zoneLabelKey,
			Operator: corev1.NodeSelectorOpIn,
			Values:   []string{zoneLabelValue},
		}, "existing required NodeAffinity expression must be preserved")
		assert.Contains(t, terms[0].MatchExpressions, corev1.NodeSelectorRequirement{
			Key:      corev1.LabelHostname,
			Operator: corev1.NodeSelectorOpIn,
			Values:   []string{nodeA},
		}, "runtime Pod must be pinned to the node-local clone source node")

		assert.Equal(t, originalAffinity, fixture.workspace().Spec.Affinity, "workspace.Spec.Affinity must not be mutated")
	})

	t.Run("pins Workspace Pod to source PVC selected-node for TopoLVM WaitForFirstConsumer Home clone", func(t *testing.T) {
		t.Parallel()

		homeEnv := testHomeEnvironmentWith(workspacesv1alpha1.EnvironmentRevision{
			Revision:        1,
			VolumeClaimName: testHomeRevision,
		})
		homeEnv.Spec.Storage.StorageClassName = topoLVMClass

		ws := environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: homeEnv.Name})

		fixture := newEnvironmentsFixture(t, ws, homeEnv, newTopoLVM())
		markSourceBoundOnNode(t, fixture, testHomeRevision, nodeA)

		// First reconcile creates Pending WaitForFirstConsumer home PVC.
		fixture.reconcile()
		home := fixture.claim(fixture.workspace().Status.HomeVolumeClaimName)
		home.Status.Phase = corev1.ClaimPending
		require.NoError(t, fixture.client.Status().Update(t.Context(), home))

		// Second reconcile creates the runtime Pod while WaitForFirstConsumer home PVC is Pending.
		fixture.reconcile()

		pod := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(t.Context(), fixture.key, pod))
		require.NotNil(t, pod.Spec.Affinity)
		require.NotNil(t, pod.Spec.Affinity.NodeAffinity)
		require.NotNil(t, pod.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution)
		assert.Equal(t, []corev1.NodeSelectorTerm{
			{
				MatchExpressions: []corev1.NodeSelectorRequirement{
					{
						Key:      corev1.LabelHostname,
						Operator: corev1.NodeSelectorOpIn,
						Values:   []string{nodeA},
					},
				},
			},
		}, pod.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms)
	})

	t.Run("does not pin Workspace Pod for non-local WaitForFirstConsumer StorageClass", func(t *testing.T) {
		t.Parallel()

		cloned := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
			Revision:        3,
			VolumeClaimName: testPrefixRevision,
		})
		cloned.Spec.Storage.StorageClassName = ebsClass

		ws := environmentsWorkspace(workspacesv1alpha1.WorkspaceEnvironmentReference{Name: cloned.Name})
		ws.Spec.Storage.StorageClassName = ebsClass

		fixture := newEnvironmentsFixture(t, ws, cloned, newEBSSC())
		markSourceBoundOnNode(t, fixture, testPrefixRevision, nodeA)

		pod := fixture.start()
		assert.Nil(t, pod.Spec.Affinity, "network-attached WaitForFirstConsumer CSI drivers must not pin to one node")
	})

	t.Run("rejects Workspace cloning two node-local environments bound to different nodes", func(t *testing.T) {
		t.Parallel()

		py := testPrefixEnvironment("py", workspacesv1alpha1.EnvironmentRevision{
			Revision:        1,
			VolumeClaimName: "py-rev-1",
		})
		py.Spec.Storage.StorageClassName = topoLVMClass

		node := testPrefixEnvironment(testEnvironmentNode, workspacesv1alpha1.EnvironmentRevision{
			Revision:        1,
			VolumeClaimName: "node-rev-1",
		})
		node.Spec.Storage.StorageClassName = topoLVMClass

		ws := environmentsWorkspace(
			workspacesv1alpha1.WorkspaceEnvironmentReference{Name: py.Name},
			workspacesv1alpha1.WorkspaceEnvironmentReference{Name: node.Name},
		)

		fixture := newEnvironmentsFixture(t, ws, py, node, newTopoLVM())
		markSourceBoundOnNode(t, fixture, "py-rev-1", nodeA)
		markSourceBoundOnNode(t, fixture, "node-rev-1", nodeB)

		fixture.reconcile()

		ready := fixture.ready()
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, workspaceobj.ReasonEnvironmentNodeConflict, ready.Reason)
		assert.Contains(t, ready.Message, nodeA)
		assert.Contains(t, ready.Message, nodeB)
	})
}

func TestRuntimeResolvedPhase(t *testing.T) {
	t.Parallel()

	t.Run("plans a Workspace from the cache", func(t *testing.T) {
		t.Parallel()

		phase, err := NewRuntimeResolvedPhase()(NewRuntimeResolvedPhaseParams{})
		require.NoError(t, err)

		state := newPhaseTestState(t, newPhaseTestWorkspace())

		observed, err := phase.Observe(state)
		require.NoError(t, err)
		assert.True(t, observed.IsHealthy(), observed.Message())
		assert.Equal(t, reasonRuntimeResolved, observed.Reason())
		assert.True(t, state.planned, "later phases read the plan from the state")
		require.NotNil(t, state.ws.Plan)
	})

	t.Run("reports invalid pod metadata without failing the pass", func(t *testing.T) {
		t.Parallel()

		phase, err := NewRuntimeResolvedPhase()(NewRuntimeResolvedPhaseParams{})
		require.NoError(t, err)

		ws := newPhaseTestWorkspace()
		ws.Spec.PodMetadata = &workspacesv1alpha1.WorkspacePodMetadata{Labels: map[string]string{"bad key!": "value"}}
		state := newPhaseTestState(t, ws)

		observed, err := phase.Observe(state)
		require.NoError(t, err)
		assert.False(t, observed.IsHealthy())
		assert.False(t, state.planned)
		require.Error(t, state.planErr)
	})
}
