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
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/storagearchive"
)

func TestReconcileWorkspaceDocker(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	newBaseResolved := func(t *testing.T, ws *workspacesv1alpha1.Workspace) *resolvedWorkspace {
		t.Helper()

		rt, err := rcplatform.Resolve(rcplatform.Target{
			OS: corev1.Linux,
			Placement: rcplatform.Placement{
				NodeSelector:     ws.Spec.NodeSelector,
				Tolerations:      ws.Spec.Tolerations,
				Affinity:         ws.Spec.Affinity,
				RuntimeClassName: ws.Spec.RuntimeClassName,
			},
		})
		require.NoError(t, err)

		return &resolvedWorkspace{
			runtime:  rt,
			lxcfsDir: "/var/lib/lxcfs",
		}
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
		r := &WorkspaceReconciler{Client: fakeClient, APIReader: fakeClient, Scheme: scheme}

		reason, msg, err := r.reconcileWorkspaceDocker(context.Background(), ws, newBaseResolved(t, ws))
		require.NoError(t, err)
		assert.Equal(t, reasonDockerUnavailable, reason)
		assert.Contains(t, msg, "--docker-runtime-class")
	})

	t.Run("rejects conflicting spec.runtimeClassName", func(t *testing.T) {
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
			Docker:    DockerConfig{RuntimeClass: "kata-runtime"},
		}

		reason, _, err := r.reconcileWorkspaceDocker(context.Background(), ws, newBaseResolved(t, ws))
		require.NoError(t, err)
		assert.Equal(t, reasonInvalidDockerRuntimeClass, reason)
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
			Docker: DockerConfig{
				RuntimeClass: "kata-runtime",
				NodeSelector: labels.Set{testKVMKey: testTrueValue},
				Tolerations: []corev1.Toleration{
					{
						Key:      testKVMKey,
						Operator: corev1.TolerationOpEqual,
						Value:    testTrueValue,
						Effect:   corev1.TaintEffectNoSchedule,
					},
				},
			},
		}

		resolved := newBaseResolved(t, ws)
		reason, _, err := r.reconcileWorkspaceDocker(context.Background(), ws, resolved)
		require.NoError(t, err)
		assert.Equal(t, reasonDockerVolumeProvisioning, reason)
		assert.Empty(t, resolved.lxcfsDir, "skips LXCFS on Kata/KVM nodes")

		// Bind the PVC and reconcile again.
		pvc := new(corev1.PersistentVolumeClaim)
		require.NoError(t, fakeClient.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: "ws-3-docker"}, pvc))
		assert.True(t, metav1.IsControlledBy(pvc, ws))
		pvc.Status.Phase = corev1.ClaimBound
		require.NoError(t, fakeClient.Status().Update(context.Background(), pvc))

		resolved = newBaseResolved(t, ws)
		reason, _, err = r.reconcileWorkspaceDocker(context.Background(), ws, resolved)
		require.NoError(t, err)
		assert.Empty(t, reason)
		require.NotNil(t, resolved.docker)
		assert.Equal(t, "ws-3-docker", resolved.docker.DataClaimName)
		assert.Equal(t, "ws-3-docker", resolved.dockerClaimName)
		assert.Empty(t, resolved.lxcfsDir)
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
		cfg := DockerConfig{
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
		placement := mgrCfg.archivePlacement(ws, nil)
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

func TestObservedAllocatedResourcesWithDocker(t *testing.T) {
	t.Parallel()

	pod := &corev1.Pod{
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name: runtimeContainerName,
					Resources: &corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("3"),
							corev1.ResourceMemory: resource.MustParse("6Gi"),
						},
						Limits: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("3"),
							corev1.ResourceMemory: resource.MustParse("6Gi"),
						},
					},
				},
			},
			InitContainerStatuses: []corev1.ContainerStatus{
				{
					Name: rcplatform.DockerContainerName,
					Resources: &corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("1"),
							corev1.ResourceMemory: resource.MustParse("2Gi"),
						},
						Limits: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("1"),
							corev1.ResourceMemory: resource.MustParse("2Gi"),
						},
					},
				},
			},
		},
	}

	got := observedAllocatedResources(pod)
	require.NotNil(t, got)
	assert.Equal(t, int64(4000), got.Requests.Cpu().MilliValue())
	assert.Equal(t, int64(8<<30), got.Requests.Memory().Value())
	assert.Equal(t, int64(4000), got.Limits.Cpu().MilliValue())
	assert.Equal(t, int64(8<<30), got.Limits.Memory().Value())
}
