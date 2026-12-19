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
	"strings"
	"testing"

	"github.com/samber/lo"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/storagearchive"
)

func TestWorkspaceDocker(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		runtimeClass *string
		docker       workspaceobj.DockerConfig
	}{
		{name: "rejects Docker without a compatible runtime"},
		{name: "rejects unsupported runtime before provisioning", runtimeClass: new("gvisor"), docker: workspaceobj.DockerConfig{RuntimeClass: testKataRuntimeClass}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ws := &workspacesv1alpha1.Workspace{
				Name:      "unsupported",
				Namespace: testNamespace,
				UID:       testWorkspaceUID,
				Spec: workspacesv1alpha1.WorkspaceSpec{
					RuntimeClassName: tc.runtimeClass,
					Image:            testRuntimeImage,
					Docker:           &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
				},
			}
			ws.Spec.Storage = &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")}
			f := newEnvironmentsFixture(t, ws)
			f.reconciler.Docker = tc.docker
			f.reconcile()
			assert.Equal(t, workspaceobj.ReasonIncompatibleRuntimeCapabilities, f.ready().Reason, f.ready().Message)

			claims := new(corev1.PersistentVolumeClaimList)
			require.NoError(t, f.client.List(t.Context(), claims))
			assert.Empty(t, claims.Items)
		})
	}

	t.Run("waits for the persistent Docker volume before creating a Pod with runtime placement", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "persistent",
			Namespace: testNamespace,
			UID:       testWorkspaceUID,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image: testRuntimeImage,
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{
					Enabled: true,
					Volume:  &workspacesv1alpha1.PersistentStorageSpec{StorageClassName: "gp3", Size: resource.MustParse("30Gi")},
				},
			},
		}
		home := &corev1.PersistentVolumeClaim{
			Name:            ws.Name,
			Namespace:       ws.Namespace,
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ws, workspacesv1alpha1.GroupVersion.WithKind(testArchiveKind))},
			Status:          corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		ws.Spec.Storage = &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")}
		f := newEnvironmentsFixture(t, ws, home)

		const testKVMKey = "example.com/kvm"

		f.reconciler.Docker = workspaceobj.DockerConfig{
			RuntimeClass: testKataRuntimeClass,
			NodeSelector: labels.Set{testKVMKey: testTrueValue},
			Tolerations:  []corev1.Toleration{{Key: testKVMKey, Operator: corev1.TolerationOpEqual, Value: testTrueValue, Effect: corev1.TaintEffectNoSchedule}},
		}
		f.reconciler.LXCFSDir = "/var/lib/lxcfs"
		store, ok := f.client.(client.WithWatch)
		require.True(t, ok)

		creates := 0
		f.reconciler.Client = interceptor.NewClient(store, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*corev1.PersistentVolumeClaim); ok {
					creates++
					err := c.Create(ctx, obj, opts...)
					if err != nil {
						return err
					}

					return context.DeadlineExceeded
				}

				return c.Create(ctx, obj, opts...)
			},
		})
		_, err := f.reconciler.Reconcile(t.Context(), reconcile.Request{NamespacedName: f.key})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.True(t, apierrors.IsNotFound(f.client.Get(t.Context(), f.key, new(corev1.Pod))))
		result := f.reconcileResult()

		assert.Equal(t, 1, creates, "recover the accepted PVC after losing its create response")
		require.Equal(t, reasonDockerVolumeProvisioning, f.ready().Reason, f.ready().Message)
		assert.Positive(t, result.RequeueAfter)
		assert.True(t, apierrors.IsNotFound(f.client.Get(t.Context(), f.key, new(corev1.Pod))))
		pvc := f.claim("persistent-docker")
		assert.True(t, metav1.IsControlledBy(pvc, ws))
		pvc.Status.Phase = corev1.ClaimBound
		require.NoError(t, f.client.Status().Update(t.Context(), pvc))
		f.reconcile()

		pod := new(corev1.Pod)
		require.NoError(t, f.client.Get(t.Context(), f.key, pod), f.ready().Message)
		assert.Equal(t, pvc.Name, f.workspace().Status.DockerVolumeClaimName)
		assert.Equal(t, testTrueValue, pod.Spec.NodeSelector[testKVMKey])
		assert.Contains(t, pod.Spec.Tolerations, f.reconciler.Docker.Tolerations[0])

		for _, volume := range pod.Spec.Volumes {
			assert.False(t, strings.HasPrefix(volume.Name, rcplatform.LXCFSVolumePrefix))
		}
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
		cfg := workspaceobj.DockerConfig{
			RuntimeClass: "kata-clh-runtime-rs",
			NodeSelector: labels.Set{"example.com/pool": "kvm"},
			Tolerations: []corev1.Toleration{
				{
					Key:      testKVMKey,
					Operator: corev1.TolerationOpEqual,
					Value:    testTrueValue,
					Effect:   corev1.TaintEffectNoSchedule,
				},
			},
		}

		mgrCfg := (&WorkspaceReconciler{Docker: cfg}).staticManagerConfig(ws)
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
		}, hold.Spec.Tolerations)
		assert.Nil(t, hold.Spec.RuntimeClassName, "Hold Pod stays on default container runtime")
	})
}

const testDockerStorageClass = "fast-ssd"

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
func TestEphemeralDockerPVCTracking(t *testing.T) {
	t.Parallel()

	const (
		roleLabel = "workspaces.rc.ayaka.io/volume-role"
		roleValue = "ephemeral-docker"
	)

	t.Run("deletes adopted warm docker PVC after suspend clears RuntimePodName", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()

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

		ws.Spec.Image = testRuntimeImage
		ws.Spec.Storage = &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")}
		ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
		home := &corev1.PersistentVolumeClaim{
			Name:            ws.Name,
			Namespace:       ws.Namespace,
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ws, workspacesv1alpha1.GroupVersion.WithKind(testArchiveKind))},
			Status:          corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		f := newEnvironmentsFixture(t, ws, home, warmDockerPVC)
		f.reconcile()
		err := f.client.Get(ctx, client.ObjectKeyFromObject(warmDockerPVC), new(corev1.PersistentVolumeClaim))
		assert.True(t, apierrors.IsNotFound(err), f.ready().Message)
	})

	t.Run("reuses adopted warm docker PVC on warm wake when RuntimePodName is empty", func(t *testing.T) {
		t.Parallel()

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

		ws.Spec.Image = testRuntimeImage
		ws.Spec.Storage = &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")}
		f := newEnvironmentsFixture(t, ws, warmDockerPVC)
		f.reconciler.Docker = workspaceobj.DockerConfig{
			RuntimeClass: testKataRuntimeClass,
			StorageClass: testDockerStorageClass,
		}
		pod := f.start()
		volume, ok := lo.Find(pod.Spec.Volumes, func(v corev1.Volume) bool { return v.Name == rcplatform.DockerDataVolumeName })
		require.True(t, ok)
		require.NotNil(t, volume.PersistentVolumeClaim)
		assert.Equal(t, warmDockerPVC.Name, volume.PersistentVolumeClaim.ClaimName)

		_, formatted := lo.Find(pod.Spec.InitContainers, func(c corev1.Container) bool { return c.Name == rcplatform.DockerFormatContainerName })
		assert.False(t, formatted)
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
				StorageClass: testDockerStorageClass,
			},
			true,
			&workspaceobj.PlannedRuntimeDefinition{},
		)
		require.NotNil(t, pvc)
		assert.Equal(t, roleValue, pvc.Labels[roleLabel])
	})
}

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
func TestWorkspaceDockerVolumeMode(t *testing.T) {
	t.Parallel()

	t.Run("uses actual VolumeMode of reused ephemeral docker PVC instead of desired config", func(t *testing.T) {
		t.Parallel()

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
				VolumeMode: new(corev1.PersistentVolumeFilesystem),
			},
			Status: corev1.PersistentVolumeClaimStatus{
				Phase: corev1.ClaimBound,
			},
		}

		ws.Spec.Image = testRuntimeImage
		ws.Spec.Storage = &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")}
		f := newEnvironmentsFixture(t, ws, ephemeralPVC)
		f.reconciler.Docker = workspaceobj.DockerConfig{
			RuntimeClass:      testKataRuntimeClass,
			StorageClass:      testDockerStorageClass,
			StorageVolumeMode: workspaceobj.DockerStorageVolumeModeBlock,
		}
		pod := f.start()
		volume, ok := lo.Find(pod.Spec.Volumes, func(v corev1.Volume) bool { return v.Name == rcplatform.DockerDataVolumeName })
		require.True(t, ok)
		require.NotNil(t, volume.PersistentVolumeClaim)
		assert.Equal(t, ephemeralPVC.Name, volume.PersistentVolumeClaim.ClaimName)

		_, formatted := lo.Find(pod.Spec.InitContainers, func(c corev1.Container) bool { return c.Name == rcplatform.DockerFormatContainerName })
		assert.False(t, formatted)
	})

	t.Run("uses actual VolumeMode of adopted warm docker PVC instead of desired config", func(t *testing.T) {
		t.Parallel()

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
				VolumeMode: new(corev1.PersistentVolumeBlock),
			},
			Status: corev1.PersistentVolumeClaimStatus{
				Phase: corev1.ClaimBound,
			},
		}

		ws.Spec.Image = testRuntimeImage
		ws.Spec.Storage = &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")}
		f := newEnvironmentsFixture(t, ws, warmPVC)
		f.reconciler.Docker = workspaceobj.DockerConfig{
			RuntimeClass: testKataRuntimeClass,
			StorageClass: testDockerStorageClass,
		}
		pod := f.start()
		volume, ok := lo.Find(pod.Spec.Volumes, func(v corev1.Volume) bool { return v.Name == rcplatform.DockerDataVolumeName })
		require.True(t, ok)
		require.NotNil(t, volume.PersistentVolumeClaim)
		assert.Equal(t, warmPVC.Name, volume.PersistentVolumeClaim.ClaimName)

		_, formatted := lo.Find(pod.Spec.InitContainers, func(c corev1.Container) bool { return c.Name == rcplatform.DockerFormatContainerName })
		assert.True(t, formatted)
	})
}

// ROOT CAUSE:
//
// reconcileDockerPVC previously stamped workspaceVolumeRoleEphemeralDocker on
// explicit persistent spec.docker.volume PVCs. Because deleteEphemeralDockerPVC
// deletes every Workspace-owned PVC with that label on suspend/archive,
// suspending a Workspace destroyed persistent Docker data.
//
// Only ephemeral and WarmPool Docker PVCs carry the ephemeral-docker role
// label, so persistent spec.docker.volume PVCs survive suspension.
func TestPersistentDockerPVCRetention(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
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

	ws.Spec.Image = testRuntimeImage
	ws.Spec.Storage = &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")}
	f := newEnvironmentsFixture(t, ws)
	f.reconciler.Docker = workspaceobj.DockerConfig{RuntimeClass: testKataRuntimeClass}
	f.reconcile()
	home := f.claim(f.workspace().Status.HomeVolumeClaimName)
	home.Status.Phase = corev1.ClaimBound
	require.NoError(t, f.client.Status().Update(ctx, home))
	f.reconcile()
	require.Equal(t, reasonDockerVolumeProvisioning, f.ready().Reason)
	ws = f.workspace()
	ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
	require.NoError(t, f.client.Update(ctx, ws))
	f.reconcile()
	claim := f.claim(workspaceobj.WorkspaceDockerClaimName(ws.Name))
	assert.NotEqual(t, workspaceobj.WorkspaceVolumeRoleEphemeralDocker, claim.Labels[workspaceobj.WorkspaceVolumeRoleLabel])
}
