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
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/cfval"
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

func TestPlanRuntimeDefinition(t *testing.T) {
	t.Parallel()

	t.Run("plans sysbox unprivileged DinD with hostUsers=false and Filesystem Docker fallback", func(t *testing.T) {
		t.Parallel()

		plan, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:          corev1.Linux,
			EvalContext: managerconfig.EvalContext{RuntimeClass: "sysbox-runc"},
			Docker: &DockerConfig{
				RuntimeClass:      testKataRuntimeClass,
				StorageVolumeMode: DockerStorageVolumeModeBlock,
			},
		})
		require.Nil(t, rej)
		assert.Equal(t, "sysbox-runc", plan.RuntimeClassName)
		require.NotNil(t, plan.HostUsers)
		assert.False(t, *plan.HostUsers)
		assert.True(t, plan.DockerUnprivileged)
		assert.False(t, plan.UseBlockDocker, "sysbox must fall back to Filesystem Docker volume even when global mode is block")
		assert.False(t, plan.UseLXCFS)
	})

	t.Run("rejects sysbox when actual home PVC is Block", func(t *testing.T) {
		t.Parallel()

		plan, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:          corev1.Linux,
			EvalContext: managerconfig.EvalContext{RuntimeClass: "sysbox-runc"},
			HomeVolume:  homeVolumeInput{Existing: cfval.Of(corev1.PersistentVolumeBlock, cfval.SourceObserved)},
		})
		assert.Nil(t, plan)
		require.NotNil(t, rej)
		assert.Equal(t, reasonIncompatibleRuntimeCapabilities, rej.Reason)
		assert.Contains(t, rej.Message, "volumeMode=Block")
	})

	t.Run("falls back to first supported mode when RuntimeDefinition only supports Block", func(t *testing.T) {
		t.Parallel()

		blockOnlyDef := configsv1alpha1.RuntimeDefinition{
			Name: blockOnlyClass,
			Spec: configsv1alpha1.RuntimeDefinitionSpec{
				Match: configsv1alpha1.RuntimeDefinitionMatch{
					RuntimeClasses: []string{blockOnlyClass},
				},
				Capabilities: &runtimedef.Capabilities{
					Storage: &runtimedef.StorageCapability{
						Volume: runtimedef.NewStorageVolumeCapability(corev1.PersistentVolumeBlock),
					},
				},
			},
		}

		plan, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:                 corev1.Linux,
			EvalContext:        managerconfig.EvalContext{RuntimeClass: blockOnlyClass},
			RuntimeDefinitions: []configsv1alpha1.RuntimeDefinition{blockOnlyDef},
			HomeVolume:         homeVolumeInput{Requested: cfval.Of(corev1.PersistentVolumeFilesystem, cfval.SourceDefault)},
		})
		require.Nil(t, rej)
		require.NotNil(t, plan)
		assert.Equal(t, corev1.PersistentVolumeBlock, plan.HomeVolume.Effective)
		assert.Equal(t, corev1.PersistentVolumeFilesystem, plan.HomeVolume.Requested.ToValue())

		_, rej = planRuntimeDefinition(runtimeDefinitionInput{
			OS:                 corev1.Linux,
			EvalContext:        managerconfig.EvalContext{RuntimeClass: blockOnlyClass},
			HomeVolume:         homeVolumeInput{Requested: cfval.Of(corev1.PersistentVolumeFilesystem, cfval.SourceExplicit)},
			RuntimeDefinitions: []configsv1alpha1.RuntimeDefinition{blockOnlyDef},
		})
		require.NotNil(t, rej)
		assert.Equal(t, reasonIncompatibleRuntimeCapabilities, rej.Reason)
		assert.Contains(t, rej.Message, "volumeMode=Filesystem")
		assert.Contains(t, rej.Message, "use Block")
	})

	t.Run("rejects gvisor with DinD and accepts gvisor nvproxy with host-device DRA GPU", func(t *testing.T) {
		t.Parallel()

		gpu := managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: "gpu.example.com",
				DriverType:      managerconfig.DRADriverTypeHostDevice,
			},
		}

		_, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:          corev1.Linux,
			EvalContext: managerconfig.EvalContext{RuntimeClass: sandboxClass},
			Docker:      new(DockerConfig),
			GPU:         gpu,
		})
		require.NotNil(t, rej)
		assert.Equal(t, reasonIncompatibleRuntimeCapabilities, rej.Reason)

		plan, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:          corev1.Linux,
			EvalContext: managerconfig.EvalContext{RuntimeClass: sandboxClass, HasGPU: true},
			GPU:         gpu,
		})
		require.Nil(t, rej)
		assert.NotNil(t, plan.Definition.Capabilities.Resources.GPU.NVProxy)
	})

	t.Run("rejects kata with host-device DRA GPU", func(t *testing.T) {
		t.Parallel()

		gpu := managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: "gpu.example.com",
				DriverType:      managerconfig.DRADriverTypeHostDevice,
			},
		}

		_, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:          corev1.Linux,
			EvalContext: managerconfig.EvalContext{RuntimeClass: testKataRuntimeClass, HasGPU: true},
			GPU:         gpu,
		})
		require.NotNil(t, rej)
		assert.Equal(t, reasonIncompatibleRuntimeCapabilities, rej.Reason)
		assert.Contains(t, rej.Message, "VFIO")
	})

	t.Run("rejects unsafe default runtime DinD unless explicitly allowed", func(t *testing.T) {
		t.Parallel()

		_, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:     corev1.Linux,
			Docker: new(DockerConfig),
		})
		require.NotNil(t, rej)
		assert.Equal(t, reasonIncompatibleRuntimeCapabilities, rej.Reason)

		_, rej = planRuntimeDefinition(runtimeDefinitionInput{
			OS: corev1.Linux,
			Docker: &DockerConfig{
				AllowUnsafeDefaultRuntime: true,
			},
		})
		require.Nil(t, rej)
	})

	t.Run("applies CEL when rule and Pod affinity overlay on matching GPU workspace", func(t *testing.T) {
		t.Parallel()

		affinity := &corev1.Affinity{
			NodeAffinity: &corev1.NodeAffinity{
				RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
					NodeSelectorTerms: []corev1.NodeSelectorTerm{
						{
							MatchExpressions: []corev1.NodeSelectorRequirement{
								{
									Key:      "gpu.example.com/pool",
									Operator: corev1.NodeSelectorOpIn,
									Values:   []string{"sysbox"},
								},
							},
						},
					},
				},
			},
		}

		runtimeDefs := []configsv1alpha1.RuntimeDefinition{
			{
				Name: "sysbox-gpu-affinity",
				Spec: configsv1alpha1.RuntimeDefinitionSpec{
					Priority: 10,
					Match: configsv1alpha1.RuntimeDefinitionMatch{
						RuntimeClasses: []string{testSysboxGlob},
						When:           "hasGPU",
					},
					Pod: &runtimedef.PodRequirements{
						Affinity: affinity,
					},
					Capabilities: &runtimedef.Capabilities{
						Resources: &runtimedef.ResourcesCapability{
							CPU: &runtimedef.ResourceResizeCapability{
								ResizeBehavior: &runtimedef.ResourceResizeBehavior{InPlace: &runtimedef.ResourceResizeBehaviorInPlace{}},
							},
							Memory: &runtimedef.ResourceResizeCapability{
								ResizeBehavior: &runtimedef.ResourceResizeBehavior{InPlace: &runtimedef.ResourceResizeBehaviorInPlace{}},
							},
						},
					},
				},
			},
		}

		withGPU, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:                 corev1.Linux,
			EvalContext:        managerconfig.EvalContext{RuntimeClass: testSysboxRuntimeClass, HasGPU: true},
			RuntimeDefinitions: runtimeDefs,
		})
		require.Nil(t, rej)
		assert.Equal(t, affinity, withGPU.Placement.Affinity)
		assert.True(t, withGPU.Definition.SupportsInPlaceResize())

		withoutGPU, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:                 corev1.Linux,
			EvalContext:        managerconfig.EvalContext{RuntimeClass: testSysboxRuntimeClass},
			RuntimeDefinitions: runtimeDefs,
		})
		require.Nil(t, rej)
		assert.Nil(t, withoutGPU.Placement.Affinity)
		assert.False(t, withoutGPU.Definition.SupportsInPlaceResize())
	})
	t.Run("preserves docker tolerations when RuntimeDefinition only sets nodeSelector", func(t *testing.T) {
		t.Parallel()

		defs := []configsv1alpha1.RuntimeDefinition{
			{
				Name: "sysbox-node-only",
				Spec: configsv1alpha1.RuntimeDefinitionSpec{
					Match: configsv1alpha1.RuntimeDefinitionMatch{
						RuntimeClasses: []string{testSysboxGlob},
					},
					Pod: &runtimedef.PodRequirements{
						NodeSelector: map[string]string{"sysbox-runtime": "running"},
					},
				},
			},
		}

		plan, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:                 corev1.Linux,
			EvalContext:        managerconfig.EvalContext{RuntimeClass: testSysboxRuntimeClass},
			RuntimeDefinitions: defs,
			Docker: &DockerConfig{
				RuntimeClass: testSysboxRuntimeClass,
				Tolerations:  []corev1.Toleration{{Key: "dind", Operator: corev1.TolerationOpExists}},
			},
		})
		require.Nil(t, rej)
		assert.Equal(t, map[string]string{"sysbox-runtime": "running"}, plan.Placement.NodeSelector)
		require.Len(t, plan.Placement.Tolerations, 1)
		assert.Equal(t, "dind", plan.Placement.Tolerations[0].Key)
	})

	t.Run("rejects DataPlane on Kata without podCertificateSigner", func(t *testing.T) {
		t.Parallel()

		_, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:               corev1.Linux,
			EvalContext:      managerconfig.EvalContext{RuntimeClass: testKataRuntimeClass},
			DataPlaneEnabled: true,
		})
		require.NotNil(t, rej)
		assert.Equal(t, reasonIncompatibleRuntimeCapabilities, rej.Reason)
		assert.Contains(t, rej.Message, "podCertificateSigner")
	})

	t.Run("filters RuntimeDefinition watch namespaces via glob patterns", func(t *testing.T) {
		t.Parallel()

		def := &configsv1alpha1.RuntimeDefinition{
			Spec: configsv1alpha1.RuntimeDefinitionSpec{
				Match: configsv1alpha1.RuntimeDefinitionMatch{
					Namespaces: []string{"team-*"},
				},
			},
		}
		assert.True(t, runtimeDefinitionMatchesNamespace(def, "team-ai"))
		assert.False(t, runtimeDefinitionMatchesNamespace(def, "default"))
		assert.True(t, runtimeDefinitionMatchesNamespace(nil, "default"))
	})

	// ROOT CAUSE:
	//
	// planRuntimeDefinition previously resolved Linux RuntimeDefinitions and
	// copied def.Pod.HostUsers before checking in.OS != corev1.Linux.
	// A non-Linux Workspace (Windows or Darwin) with a Linux defaultRuntimeClassName
	// such as sysbox-runc inherited HostUsers=false onto its Pod spec.
	//
	// Returning early for non-Linux OS preserves only explicit placement fields
	// and leaves HostUsers nil.
	t.Run("non-Linux workspace does not inherit HostUsers from Linux RuntimeDefinition", func(t *testing.T) {
		t.Parallel()

		plan, rej := planRuntimeDefinition(runtimeDefinitionInput{
			OS:           corev1.Windows,
			NodeSelector: map[string]string{"node-pool": "win"},
			Tolerations:  []corev1.Toleration{{Key: "os", Value: string(corev1.Windows), Operator: corev1.TolerationOpEqual}},
		})
		require.Nil(t, rej)
		require.NotNil(t, plan)
		assert.Nil(t, plan.HostUsers)
		assert.Empty(t, plan.RuntimeClassName)
		assert.Nil(t, plan.Placement.RuntimeClassName)
		assert.Equal(t, map[string]string{"node-pool": "win"}, plan.Placement.NodeSelector)
		require.Len(t, plan.Placement.Tolerations, 1)
	})
}

func TestWorkspaceRuntimeDefinitionBlockHomeRejection(t *testing.T) {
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

		kube := k8stest.NewFakeClientBuilder(t, ws).
			WithStatusSubresource(ws).
			Build()

		r := &WorkspaceReconciler{
			Client:      kube,
			APIReader:   kube,
			Scheme:      kube.Scheme(),
			RunnerImage: testRunnerImage,
			RCKubeImage: testRCKubeImage,
		}

		_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
		require.NoError(t, err)

		updated := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(ws), updated))
		ready := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, reasonIncompatibleRuntimeCapabilities, ready.Reason)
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

		scheme := k8stest.NewScheme(t)
		require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

		kube := k8stest.NewFakeClientBuilder(t, ws, homePVC).
			WithStatusSubresource(ws, homePVC).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		r := &WorkspaceReconciler{
			Client:      kube,
			APIReader:   kube,
			Scheme:      kube.Scheme(),
			RunnerImage: testRunnerImage,
			RCKubeImage: testRCKubeImage,
		}

		_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
		require.NoError(t, err)

		updated := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(ws), updated))
		ready := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, reasonIncompatibleRuntimeCapabilities, ready.Reason)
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

		scheme := k8stest.NewScheme(t)
		require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

		store, err := managerconfig.NewStore(
			managerconfig.ManagerConfig{},
			[]byte("rollouts:\n  homeVolumeMode:\n    default: Block\n"),
			"rv-1",
		)
		require.NoError(t, err)

		kube := k8stest.NewFakeClientBuilder(t, ws, homePVC).
			WithStatusSubresource(ws, homePVC).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		r := &WorkspaceReconciler{
			Client:      kube,
			APIReader:   kube,
			Scheme:      kube.Scheme(),
			Config:      store,
			RunnerImage: testRunnerImage,
			RCKubeImage: testRCKubeImage,
		}

		_, err = r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
		require.NoError(t, err)

		updated := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(ws), updated))
		ready := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.NotEqual(t, reasonIncompatibleRuntimeCapabilities, ready.Reason)

		pods := new(corev1.PodList)
		require.NoError(t, kube.List(ctx, pods, client.InNamespace(testNamespace)))
		assert.Len(t, pods.Items, 1)
	})

	t.Run("allows custom privileged Docker RuntimeDefinition when --docker-runtime-class is empty", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		customRC := "custom-vm"
		rd := &configsv1alpha1.RuntimeDefinition{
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
		}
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

		scheme := k8stest.NewScheme(t)
		require.NoError(t, controllerutil.SetControllerReference(ws, homePVC, scheme))

		kube := k8stest.NewFakeClientBuilder(t, rd, ws, homePVC).
			WithStatusSubresource(ws, homePVC).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		r := &WorkspaceReconciler{
			Client:      kube,
			APIReader:   kube,
			Scheme:      kube.Scheme(),
			RunnerImage: testRunnerImage,
			RCKubeImage: testRCKubeImage,
		}

		_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
		require.NoError(t, err)

		pod := new(corev1.Pod)
		require.NoError(t, kube.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: ws.Name}, pod))
		require.NotNil(t, pod.Spec.RuntimeClassName)
		assert.Equal(t, customRC, *pod.Spec.RuntimeClassName)
	})
}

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
func TestWorkspaceDefaultVolumeModeRuntimeFallback(t *testing.T) {
	t.Parallel()

	newBlockDefaultStore := func(t *testing.T) *managerconfig.Store {
		t.Helper()

		store, err := managerconfig.NewStore(
			managerconfig.ManagerConfig{},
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
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		r := &WorkspaceReconciler{
			Client:      kube,
			APIReader:   kube,
			Scheme:      kube.Scheme(),
			Config:      newBlockDefaultStore(t),
			RunnerImage: testRunnerImage,
			RCKubeImage: testRCKubeImage,
		}

		_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
		require.NoError(t, err)

		updated := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(ws), updated))
		ready := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.NotEqual(t, reasonIncompatibleRuntimeCapabilities, ready.Reason)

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
		rd := &configsv1alpha1.RuntimeDefinition{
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
		}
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
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		r := &WorkspaceReconciler{
			Client:      kube,
			APIReader:   kube,
			Scheme:      kube.Scheme(),
			Config:      newBlockDefaultStore(t),
			RunnerImage: testRunnerImage,
			RCKubeImage: testRCKubeImage,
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

		kube := k8stest.NewFakeClientBuilder(t, ws).
			WithStatusSubresource(ws).
			Build()

		r := &WorkspaceReconciler{
			Client:      kube,
			APIReader:   kube,
			Scheme:      kube.Scheme(),
			Config:      newBlockDefaultStore(t),
			RunnerImage: testRunnerImage,
			RCKubeImage: testRCKubeImage,
		}

		_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ws)})
		require.NoError(t, err)

		updated := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(ws), updated))
		ready := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, reasonIncompatibleRuntimeCapabilities, ready.Reason)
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
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			Build()

		r := &WorkspaceReconciler{
			Client:      kube,
			APIReader:   kube,
			Scheme:      kube.Scheme(),
			Config:      newBlockDefaultStore(t),
			RunnerImage: testRunnerImage,
			RCKubeImage: testRCKubeImage,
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

		kube := k8stest.NewFakeClientBuilder(t, pool).
			WithStatusSubresource(pool).
			Build()

		r := &WorkspaceWarmPoolReconciler{
			Client:      kube,
			APIReader:   kube,
			Scheme:      kube.Scheme(),
			Config:      newBlockDefaultStore(t),
			RunnerImage: testRunnerImage,
			RCKubeImage: testRCKubeImage,
		}

		_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(pool)})
		require.NoError(t, err)

		updated := new(workspacesv1alpha1.WorkspaceWarmPool)
		require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(pool), updated))
		ready := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.NotEqual(t, reasonIncompatibleRuntimeCapabilities, ready.Reason)

		pvcs := new(corev1.PersistentVolumeClaimList)
		require.NoError(t, kube.List(ctx, pvcs, client.InNamespace(testNamespace)))
		require.Len(t, pvcs.Items, 1)
		require.NotNil(t, pvcs.Items[0].Spec.VolumeMode)
		assert.Equal(t, corev1.PersistentVolumeFilesystem, *pvcs.Items[0].Spec.VolumeMode)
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
	poolA := &workspacesv1alpha1.WorkspaceWarmPool{Name: "pool-a", Namespace: nsAlpha}
	poolB := &workspacesv1alpha1.WorkspaceWarmPool{Name: "pool-b", Namespace: nsBeta}
	poolC := &workspacesv1alpha1.WorkspaceWarmPool{Name: "pool-c", Namespace: nsGamma}

	kube := k8stest.NewFakeClientBuilder(t, wsA, wsB, wsC, poolA, poolB, poolC).Build()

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

		h := runtimeDefinitionWatchHandler(r.workspacesForRuntimeDefinition)
		h.Update(context.Background(), event.UpdateEvent{ObjectOld: oldDef, ObjectNew: newDef}, q)

		reqs := drainQueue(q)
		assert.ElementsMatch(t, []reconcile.Request{
			{NamespacedName: client.ObjectKeyFromObject(wsA)},
			{NamespacedName: client.ObjectKeyFromObject(wsB)},
		}, reqs)
	})

	t.Run("warmpool watch enqueues previously matched namespace when namespaces narrow", func(t *testing.T) {
		t.Parallel()

		r := &WorkspaceWarmPoolReconciler{Client: kube}

		q := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
		defer q.ShutDown()

		h := runtimeDefinitionWatchHandler(r.warmPoolsForRuntimeDefinition)
		h.Update(context.Background(), event.UpdateEvent{ObjectOld: oldDef, ObjectNew: newDef}, q)

		reqs := drainQueue(q)
		assert.ElementsMatch(t, []reconcile.Request{
			{NamespacedName: client.ObjectKeyFromObject(poolA)},
			{NamespacedName: client.ObjectKeyFromObject(poolB)},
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

	r := new(WorkspaceWarmPoolReconciler)

	var err error

	r.Config, err = managerconfig.NewStore(managerconfig.ManagerConfig{
		Defaults: managerconfig.DefaultsConfig{Workspace: managerconfig.WorkspaceDefaults{RuntimeClassName: testKataRuntimeClass}},
	}, nil, "")
	require.NoError(t, err)
	cfg1 := r.resolveManagerConfig(t.Context(), pool)
	plan1, rej := planRuntimeDefinition(cfg1.runtimeInput(nil))
	require.Nil(t, rej)

	h1, err := warmPoolTemplateHash(pool, cfg1, plan1)
	require.NoError(t, err)

	explicit := pool.DeepCopy()
	explicit.Spec.Storage.VolumeMode = new(plan1.HomeVolume.Effective)
	explicit.Spec.RuntimeClassName = new(plan1.RuntimeClassName)
	explicitCfg := r.resolveManagerConfig(t.Context(), explicit)
	explicitPlan, rej := planRuntimeDefinition(explicitCfg.runtimeInput(nil))
	require.Nil(t, rej)

	explicitHash, err := warmPoolTemplateHash(explicit, explicitCfg, explicitPlan)
	require.NoError(t, err)
	assert.Equal(t, h1, explicitHash)

	r.Config, err = managerconfig.NewStore(managerconfig.ManagerConfig{
		Defaults: managerconfig.DefaultsConfig{Workspace: managerconfig.WorkspaceDefaults{RuntimeClassName: testSysboxRuntimeClass}},
	}, nil, "")
	require.NoError(t, err)
	cfg2 := r.resolveManagerConfig(t.Context(), pool)
	plan2, rej := planRuntimeDefinition(cfg2.runtimeInput(nil))
	require.Nil(t, rej)

	h2, err := warmPoolTemplateHash(pool, cfg2, plan2)
	require.NoError(t, err)

	assert.NotEqual(t, h1, h2, "changing defaultRuntimeClassName must invalidate warm pool template hash")

	plan3, rej := planRuntimeDefinition(cfg2.runtimeInput([]configsv1alpha1.RuntimeDefinition{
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
	}))
	require.Nil(t, rej)

	h3, err := warmPoolTemplateHash(pool, cfg2, plan3)
	require.NoError(t, err)

	assert.NotEqual(t, h2, h3, "changing effective RuntimeDefinition must invalidate warm pool template hash")
}

func TestPlanHomeVolume(t *testing.T) {
	t.Parallel()

	volume := runtimedef.NewStorageVolumeCapability(corev1.PersistentVolumeBlock)
	def := &runtimedef.Definition{
		Capabilities: &runtimedef.Capabilities{
			Storage: &runtimedef.StorageCapability{Volume: volume},
		},
	}
	plan, rejection := planHomeVolume(homeVolumeInput{}, "block-only", def)
	require.Nil(t, rejection)
	assert.Equal(t, corev1.PersistentVolumeFilesystem, plan.Requested.ToValue())
	assert.Equal(t, corev1.PersistentVolumeBlock, plan.Effective)

	volume.Modes = nil
	_, rejection = planHomeVolume(homeVolumeInput{}, "no-volumes", def)
	require.NotNil(t, rejection)
	assert.Equal(t, reasonIncompatibleRuntimeCapabilities, rejection.Reason)
}

func TestRuntimePlacement(t *testing.T) {
	t.Parallel()

	const poolKey = "example.com/pool"

	docker := corev1.Toleration{Key: "docker"}
	user := corev1.Toleration{Key: "user"}
	in := runtimeDefinitionInput{
		EvalContext:  managerconfig.EvalContext{RuntimeClass: "isolated"},
		NodeSelector: map[string]string{poolKey: "requested"},
		Tolerations:  []corev1.Toleration{user, docker},
		Docker: &DockerConfig{
			RuntimeClass: "isolated",
			NodeSelector: map[string]string{poolKey: "docker"},
			Tolerations:  []corev1.Toleration{docker},
		},
	}

	t.Run("uses Docker tolerations when only the selector is defined", func(t *testing.T) {
		t.Parallel()

		pod := runtimedef.PodRequirements{
			NodeSelector: map[string]string{poolKey: "runtime"},
		}
		placement := in.resolvePlacement(pod)
		assert.Equal(t, "runtime", placement.NodeSelector[poolKey])
		assert.Equal(t, []corev1.Toleration{docker, user}, placement.Tolerations)
		placement.NodeSelector[poolKey] = "changed"
		assert.Equal(t, "requested", in.NodeSelector[poolKey])
		assert.Equal(t, "runtime", pod.NodeSelector[poolKey])
	})

	t.Run("uses the Docker selector when only tolerations are defined", func(t *testing.T) {
		t.Parallel()

		pod := runtimedef.PodRequirements{
			Tolerations: []corev1.Toleration{user},
		}
		placement := in.resolvePlacement(pod)
		assert.Equal(t, "docker", placement.NodeSelector[poolKey])
		assert.Equal(t, []corev1.Toleration{user, docker}, placement.Tolerations)
	})

	t.Run("ignores Docker settings for a different runtime class", func(t *testing.T) {
		t.Parallel()

		other := in
		other.EvalContext.RuntimeClass = "unrelated-runtime"
		placement := other.resolvePlacement(runtimedef.PodRequirements{})
		assert.Equal(t, in.NodeSelector, placement.NodeSelector)
		assert.Equal(t, in.Tolerations, placement.Tolerations)
	})
}
