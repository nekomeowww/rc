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
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestWarmPodMatchesWorkspaceRuntimeParity(t *testing.T) {
	t.Parallel()

	baseResources := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("2"),
			corev1.ResourceMemory: resource.MustParse("4Gi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("2"),
			corev1.ResourceMemory: resource.MustParse("4Gi"),
		},
	}

	biggerResources := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("4"),
			corev1.ResourceMemory: resource.MustParse("8Gi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("4"),
			corev1.ResourceMemory: resource.MustParse("8Gi"),
		},
	}

	newResolved := func(t *testing.T, ws *workspacesv1alpha1.Workspace, cfg reconciledManagerConfig) *resolvedWorkspace {
		t.Helper()

		rt, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
		require.NoError(t, err)

		res := &resolvedWorkspace{
			runtime: rt,
			image:   testRunnerImage,
		}
		plan, rej := planRuntimeDefinition(workspaceRuntimeDefinitionInput(ws, res, cfg.docker, nil), cfg)
		require.Nil(t, rej)
		require.NotNil(t, plan)

		res.runtimeDef = *plan
		res.runtimeDefPlanned = true

		return res
	}

	newWarmPod := func(rcName string, hostUsers *bool, withDocker bool, dockerPrivileged bool, res corev1.ResourceRequirements) *corev1.Pod {
		pod := &corev1.Pod{
			Spec: corev1.PodSpec{
				HostUsers: hostUsers,
				Containers: []corev1.Container{
					{
						Name:      runtimeContainerName,
						Image:     testRunnerImage,
						Resources: res,
					},
				},
			},
		}
		if rcName != "" {
			pod.Spec.RuntimeClassName = ptr.To(rcName)
		}

		if withDocker {
			sc := &corev1.SecurityContext{
				RunAsNonRoot: ptr.To(false),
			}
			if dockerPrivileged {
				sc.Privileged = ptr.To(true)
			}

			runtimeRes, dockerRes := rcplatform.SplitDockerResources(res)
			pod.Spec.Containers[0].Resources = runtimeRes
			pod.Spec.InitContainers = []corev1.Container{
				{
					Name:            rcplatform.DockerContainerName,
					SecurityContext: sc,
					Resources:       dockerRes,
				},
			}
		}

		return pod
	}

	// ROOT CAUSE:
	//
	// warmPodMatchesWorkspace previously gated its RuntimeClass check on
	// workspace.Spec.RuntimeClassName != nil || mgrCfg.defaultRuntimeClassName != ""
	// and skipped checks when wantRC == "". As a result, Docker-supplied
	// RuntimeClasses bypassed the check and default-runtime Workspaces could
	// adopt Kata or Sysbox warm Pods. It also omitted HostUsers and DinD
	// Privileged parity checks and hardcoded the Kata resize heuristic instead
	// of reading RuntimeDefinition.SupportsInPlaceResize().
	//
	// Unconditionally comparing RuntimeClassName, HostUsers, DinD Privileged,
	// and RuntimeDefinition.SupportsInPlaceResize() rejects all mismatches.
	t.Run("rejects Docker-supplied RuntimeClass mismatch", func(t *testing.T) {
		t.Parallel()

		cfg := reconciledManagerConfig{
			docker: DockerConfig{RuntimeClass: testKataRuntimeClass},
		}
		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image:  testRunnerImage,
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
			},
		}
		resolved := newResolved(t, ws, cfg)
		candidate := newWarmPod("", nil, true, true, baseResources)

		assert.False(t, warmPodMatchesWorkspace(candidate, ws, resolved, baseResources, cfg))
	})

	t.Run("treats omitted HostUsers and explicit hostUsers=true as compatible", func(t *testing.T) {
		t.Parallel()

		cfg := reconciledManagerConfig{}
		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image: testRunnerImage,
			},
		}
		resolved := newResolved(t, ws, cfg)
		candidate := newWarmPod("", ptr.To(true), false, false, baseResources)

		assert.True(t, warmPodMatchesWorkspace(candidate, ws, resolved, baseResources, cfg))
	})

	t.Run("rejects default-runtime Workspace adopting Sysbox or Kata warm Pod", func(t *testing.T) {
		t.Parallel()

		cfg := reconciledManagerConfig{}
		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image: testRunnerImage,
			},
		}
		resolved := newResolved(t, ws, cfg)

		kataCandidate := newWarmPod(testKataRuntimeClass, nil, false, false, baseResources)
		assert.False(t, warmPodMatchesWorkspace(kataCandidate, ws, resolved, baseResources, cfg))

		sysboxCandidate := newWarmPod(testSysboxRuntimeClass, ptr.To(false), false, false, baseResources)
		assert.False(t, warmPodMatchesWorkspace(sysboxCandidate, ws, resolved, baseResources, cfg))
	})

	t.Run("rejects mismatched HostUsers", func(t *testing.T) {
		t.Parallel()

		cfg := reconciledManagerConfig{}
		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image:            testRunnerImage,
				RuntimeClassName: ptr.To(testSysboxRuntimeClass),
			},
		}
		resolved := newResolved(t, ws, cfg)

		// Sysbox expects hostUsers=false; a Pod with hostUsers=nil must not match.
		candidate := newWarmPod(testSysboxRuntimeClass, nil, false, false, baseResources)
		assert.False(t, warmPodMatchesWorkspace(candidate, ws, resolved, baseResources, cfg))
	})

	t.Run("rejects mismatched DinD Privileged", func(t *testing.T) {
		t.Parallel()

		cfg := reconciledManagerConfig{}
		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image:            testRunnerImage,
				RuntimeClassName: ptr.To(testSysboxRuntimeClass),
				Docker:           &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
			},
		}
		resolved := newResolved(t, ws, cfg)

		// Sysbox requires unprivileged DinD; a privileged docker sidecar must not match.
		privilegedCandidate := newWarmPod(testSysboxRuntimeClass, ptr.To(false), true, true, baseResources)
		assert.False(t, warmPodMatchesWorkspace(privilegedCandidate, ws, resolved, baseResources, cfg))
	})

	t.Run("rejects mismatched CPU and memory on Sysbox whose resize behavior is Rebuild", func(t *testing.T) {
		t.Parallel()

		cfg := reconciledManagerConfig{}
		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image:            testRunnerImage,
				RuntimeClassName: ptr.To(testSysboxRuntimeClass),
				Docker:           &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
			},
		}
		resolved := newResolved(t, ws, cfg)

		candidate := newWarmPod(testSysboxRuntimeClass, ptr.To(false), true, false, baseResources)
		assert.True(t, warmPodMatchesWorkspace(candidate, ws, resolved, baseResources, cfg))
		assert.False(t, warmPodMatchesWorkspace(candidate, ws, resolved, biggerResources, cfg))
	})
}

func TestWorkspaceWarmPoolReconcilerRuntimeDefinitionRejection(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// WorkspaceWarmPoolReconciler.Reconcile previously called planRuntimeDefinition
	// inside createWarmPod per replica and returned an error on capability
	// rejections, leaving pool.Status stuck with stale Ready=True while
	// error-looping.
	//
	// Planning once at the top of Reconcile publishes Ready=False with the
	// rejection reason and returns nil error.
	t.Run("publishes Ready=False on RuntimeDefinition rejection without error-looping", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		pool := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:       "pool-sysbox-block",
			Namespace:  testNamespace,
			UID:        "pool-sysbox-block-uid",
			Generation: 2,
			Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
				Replicas:         2,
				Image:            testRunnerImage,
				RuntimeClassName: ptr.To(testSysboxRuntimeClass),
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					Size:       resource.MustParse("1Gi"),
					VolumeMode: ptr.To(corev1.PersistentVolumeBlock),
				},
			},
			Status: workspacesv1alpha1.WorkspaceWarmPoolStatus{
				ObservedGeneration: 1,
				TotalReplicas:      2,
				ReadyReplicas:      2,
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceConditionReady,
						Status:             metav1.ConditionTrue,
						Reason:             workspacesv1alpha1.WorkspaceConditionReady,
						Message:            "2/2 warm Pods ready",
						ObservedGeneration: 1,
					},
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
			RunnerImage: testRunnerImage,
			RCKubeImage: testRCKubeImage,
		}

		res, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pool)})
		require.NoError(t, err)
		assert.Equal(t, ctrl.Result{}, res)

		updated := new(workspacesv1alpha1.WorkspaceWarmPool)
		require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(pool), updated))
		assert.Equal(t, int64(2), updated.Status.ObservedGeneration)
		assert.Equal(t, int32(0), updated.Status.TotalReplicas)
		assert.Equal(t, int32(0), updated.Status.ReadyReplicas)

		ready := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, reasonIncompatibleRuntimeCapabilities, ready.Reason)
		assert.Contains(t, ready.Message, "volumeMode=Block")

		pods := new(corev1.PodList)
		require.NoError(t, kube.List(ctx, pods, client.InNamespace(testNamespace)))
		assert.Empty(t, pods.Items)
	})

	t.Run("scales down existing idle Pods and PVCs even when planning is rejected", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		pool := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:       "pool-rejected-scaledown",
			Namespace:  testNamespace,
			UID:        "pool-rejected-scaledown-uid",
			Generation: 3,
			Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
				Replicas:         0,
				Image:            testRunnerImage,
				RuntimeClassName: ptr.To(testSysboxRuntimeClass),
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					Size:       resource.MustParse("1Gi"),
					VolumeMode: ptr.To(corev1.PersistentVolumeBlock),
				},
			},
		}
		idlePVC := &corev1.PersistentVolumeClaim{
			Name:      "pool-rejected-scaledown-home-1",
			Namespace: testNamespace,
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       "WorkspaceWarmPool",
					Name:       pool.Name,
					UID:        pool.UID,
					Controller: ptr.To(true),
				},
			},
		}
		idlePod := &corev1.Pod{
			Name:      "pool-rejected-scaledown-pod-1",
			Namespace: testNamespace,
			Labels: map[string]string{
				warmPoolNameLabel:  pool.Name,
				warmPoolStateLabel: warmPoolStateAvailable,
			},
			Spec: corev1.PodSpec{
				Volumes: []corev1.Volume{
					{
						Name: rcplatform.HomeVolumeName,
						PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
							ClaimName: idlePVC.Name,
						},
					},
				},
				Containers: []corev1.Container{
					{
						Name:  runtimeContainerName,
						Image: testRunnerImage,
					},
				},
			},
		}

		kube := k8stest.NewFakeClientBuilder(t, pool, idlePod, idlePVC).
			WithStatusSubresource(pool).
			Build()

		r := &WorkspaceWarmPoolReconciler{
			Client:      kube,
			APIReader:   kube,
			Scheme:      kube.Scheme(),
			RunnerImage: testRunnerImage,
			RCKubeImage: testRCKubeImage,
		}

		res, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pool)})
		require.NoError(t, err)
		assert.Equal(t, ctrl.Result{}, res)

		pods := new(corev1.PodList)
		require.NoError(t, kube.List(ctx, pods, client.InNamespace(testNamespace)))
		assert.Empty(t, pods.Items, "scale-down must still delete idle Pods on planning rejection")

		pvcs := new(corev1.PersistentVolumeClaimList)
		require.NoError(t, kube.List(ctx, pvcs, client.InNamespace(testNamespace)))
		assert.Empty(t, pvcs.Items, "scale-down must still delete idle PVCs on planning rejection")

		updated := new(workspacesv1alpha1.WorkspaceWarmPool)
		require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(pool), updated))
		ready := meta.FindStatusCondition(updated.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, reasonIncompatibleRuntimeCapabilities, ready.Reason)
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
		pool := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:       "pool-custom-dind",
			Namespace:  testNamespace,
			UID:        "pool-custom-dind-uid",
			Generation: 1,
			Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
				Replicas:         1,
				Image:            testRunnerImage,
				RuntimeClassName: ptr.To(customRC),
				Docker:           &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					Size: resource.MustParse("1Gi"),
				},
			},
		}

		kube := k8stest.NewFakeClientBuilder(t, rd, pool).
			WithStatusSubresource(pool).
			Build()

		r := &WorkspaceWarmPoolReconciler{
			Client:      kube,
			APIReader:   kube,
			Scheme:      kube.Scheme(),
			RunnerImage: testRunnerImage,
			RCKubeImage: testRCKubeImage,
		}

		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pool)})
		require.NoError(t, err)

		pods := new(corev1.PodList)
		require.NoError(t, kube.List(ctx, pods, client.InNamespace(testNamespace)))
		require.Len(t, pods.Items, 1)
		require.NotNil(t, pods.Items[0].Spec.RuntimeClassName)
		assert.Equal(t, customRC, *pods.Items[0].Spec.RuntimeClassName)
	})
}
