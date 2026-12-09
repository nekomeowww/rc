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
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

const (
	testResizeWorkspaceName  = "resize-ws"
	testResizeHomeClaimName  = "resize-ws-home"
	testResizeRunnerImageRef = "resize-runner:latest"
)

func TestWorkspaceTopologyHashInPlaceResources(t *testing.T) {
	t.Parallel()

	runtimePlatform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
	require.NoError(t, err)

	resolved := &resolvedWorkspace{
		runtime: runtimePlatform,
		image:   testResizeRunnerImageRef,
	}

	base := &workspacesv1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: testResizeWorkspaceName, Namespace: testNamespace},
		Spec: workspacesv1alpha1.WorkspaceSpec{
			OS: corev1.Linux,
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("500m"),
					corev1.ResourceMemory: resource.MustParse("512Mi"),
				},
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("1"),
					corev1.ResourceMemory: resource.MustParse("1Gi"),
				},
			},
		},
	}

	baseHash, err := workspaceTopologyHash(base, resolved)
	require.NoError(t, err)

	t.Run("keeps topology hash unchanged when cpu and memory scale within Burstable QoS", func(t *testing.T) {
		t.Parallel()

		scaled := base.DeepCopy()
		scaled.Spec.Resources.Requests[corev1.ResourceCPU] = resource.MustParse("1")
		scaled.Spec.Resources.Requests[corev1.ResourceMemory] = resource.MustParse("1Gi")
		scaled.Spec.Resources.Limits[corev1.ResourceCPU] = resource.MustParse("4")
		scaled.Spec.Resources.Limits[corev1.ResourceMemory] = resource.MustParse("8Gi")

		scaledHash, err := workspaceTopologyHash(scaled, resolved)
		require.NoError(t, err)
		assert.Equal(t, baseHash, scaledHash)
	})

	t.Run("changes topology hash when QoS class changes from Burstable to Guaranteed", func(t *testing.T) {
		t.Parallel()

		guaranteed := base.DeepCopy()
		guaranteed.Spec.Resources.Requests[corev1.ResourceCPU] = resource.MustParse("2")
		guaranteed.Spec.Resources.Requests[corev1.ResourceMemory] = resource.MustParse("4Gi")
		guaranteed.Spec.Resources.Limits[corev1.ResourceCPU] = resource.MustParse("2")
		guaranteed.Spec.Resources.Limits[corev1.ResourceMemory] = resource.MustParse("4Gi")

		guaranteedHash, err := workspaceTopologyHash(guaranteed, resolved)
		require.NoError(t, err)
		assert.NotEqual(t, baseHash, guaranteedHash)
	})

	t.Run("changes topology hash when resizePolicy changes", func(t *testing.T) {
		t.Parallel()

		withPolicy := base.DeepCopy()
		withPolicy.Spec.ResizePolicy = []corev1.ContainerResizePolicy{
			{
				ResourceName:  corev1.ResourceMemory,
				RestartPolicy: corev1.RestartContainer,
			},
		}

		policyHash, err := workspaceTopologyHash(withPolicy, resolved)
		require.NoError(t, err)
		assert.NotEqual(t, baseHash, policyHash)
	})
}

func TestWorkspaceInPlacePodResize(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, coordinationv1.AddToScheme(scheme))
	require.NoError(t, rbacv1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

	workspace := &workspacesv1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{
			Name:       testResizeWorkspaceName,
			Namespace:  testNamespace,
			UID:        types.UID("workspace-uid"),
			Generation: 2,
			Finalizers: []string{workspaceFinalizer},
		},
		Spec: workspacesv1alpha1.WorkspaceSpec{
			OS:           corev1.Linux,
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			Image:        testResizeRunnerImageRef,
			Storage: &workspacesv1alpha1.PersistentStorageSpec{
				Size: resource.MustParse("20Gi"),
			},
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("1"),
					corev1.ResourceMemory: resource.MustParse("1Gi"),
				},
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("4"),
					corev1.ResourceMemory: resource.MustParse("8Gi"),
				},
			},
		},
		Status: workspacesv1alpha1.WorkspaceStatus{
			HomeVolumeClaimName: testResizeHomeClaimName,
			RuntimePodName:      testResizeWorkspaceName,
			RuntimeImage:        testResizeRunnerImageRef,
		},
	}

	home := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      testResizeHomeClaimName,
			Namespace: testNamespace,
			Labels:    map[string]string{workspaceManagedByLabel: workspace.Name},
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
	require.NoError(t, controllerutil.SetControllerReference(workspace, home, scheme))

	runtimePlatform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
	require.NoError(t, err)

	resolved := &resolvedWorkspace{
		runtime:          runtimePlatform,
		image:            testResizeRunnerImageRef,
		homeClaimName:    testResizeHomeClaimName,
		serviceAccount:   defaultWorkspaceServiceAccount,
		automountSAToken: true,
		rcKubeImage:      testRCKubeImage,
	}
	topology, err := workspaceTopologyHash(workspace, resolved)
	require.NoError(t, err)

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      testResizeWorkspaceName,
			Namespace: testNamespace,
			UID:       types.UID("pod-uid"),
			Annotations: map[string]string{
				workspaceTopologyAnnotation:      topology,
				workspaceRuntimePolicyAnnotation: workspaceRuntimePolicyVersion,
			},
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{
					Name:  runtimeContainerName,
					Image: testResizeRunnerImageRef,
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("500m"),
							corev1.ResourceMemory: resource.MustParse("512Mi"),
						},
						Limits: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("2"),
							corev1.ResourceMemory: resource.MustParse("4Gi"),
						},
					},
				},
			},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			Conditions: []corev1.PodCondition{
				{
					Type:   corev1.PodReady,
					Status: corev1.ConditionTrue,
				},
				{
					Type:    corev1.PodResizePending,
					Status:  corev1.ConditionTrue,
					Reason:  corev1.PodReasonInfeasible,
					Message: "Node didn't have enough resource: cpu",
				},
			},
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name:  runtimeContainerName,
					Ready: true,
					Resources: &corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("500m"),
							corev1.ResourceMemory: resource.MustParse("512Mi"),
						},
						Limits: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("2"),
							corev1.ResourceMemory: resource.MustParse("4Gi"),
						},
					},
				},
			},
		},
	}
	require.NoError(t, controllerutil.SetControllerReference(workspace, pod, scheme))

	activeExec := &workspacesv1alpha1.WorkspaceExec{
		ObjectMeta: metav1.ObjectMeta{Name: "exec-1", Namespace: testNamespace},
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
				Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
				Name: workspace.Name,
			},
		},
		Status: workspacesv1alpha1.WorkspaceExecStatus{
			Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning,
		},
	}

	kubeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		WithStatusSubresource(workspace, pod, home, activeExec).
		WithObjects(workspace, home, pod, activeExec).
		Build()

	reconciler := &WorkspaceReconciler{
		Client:      kubeClient,
		APIReader:   kubeClient,
		Scheme:      scheme,
		RunnerImage: testResizeRunnerImageRef,
		RCKubeImage: testRCKubeImage,
	}
	key := types.NamespacedName{Name: workspace.Name, Namespace: workspace.Namespace}

	_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
	require.NoError(t, err)

	updatedPod := new(corev1.Pod)
	require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(pod), updatedPod))
	assert.Equal(t, types.UID("pod-uid"), updatedPod.UID, "keep the running Pod alive while resizing")
	assert.Equal(t, resource.MustParse("4"), updatedPod.Spec.Containers[0].Resources.Limits[corev1.ResourceCPU])
	assert.Equal(t, resource.MustParse("8Gi"), updatedPod.Spec.Containers[0].Resources.Limits[corev1.ResourceMemory])

	updatedWorkspace := new(workspacesv1alpha1.Workspace)
	require.NoError(t, kubeClient.Get(ctx, key, updatedWorkspace))
	require.NotNil(t, updatedWorkspace.Status.AllocatedResources)
	assert.Equal(t, resource.MustParse("2"), updatedWorkspace.Status.AllocatedResources.Limits[corev1.ResourceCPU])
	resizeCond := meta.FindStatusCondition(updatedWorkspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionResourcesResizing)
	require.NotNil(t, resizeCond)
	assert.Equal(t, metav1.ConditionFalse, resizeCond.Status)
	assert.Equal(t, workspacesv1alpha1.ReasonResizeInfeasible, resizeCond.Reason)
}

func TestWorkspaceEnvironmentInPlaceEditorResize(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, coordinationv1.AddToScheme(scheme))
	require.NoError(t, rbacv1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	environment := &workspacesv1alpha1.WorkspaceEnvironment{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "py-env",
			Namespace:  testNamespace,
			UID:        types.UID("env-uid"),
			Generation: 2,
		},
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			OS:    corev1.Linux,
			Image: testResizeRunnerImageRef,
			Storage: workspacesv1alpha1.PersistentStorageSpec{
				Size: resource.MustParse("10Gi"),
			},
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("1"),
					corev1.ResourceMemory: resource.MustParse("1Gi"),
				},
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("2"),
					corev1.ResourceMemory: resource.MustParse("4Gi"),
				},
			},
		},
		Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
			ObservedGeneration:     1,
			CurrentRevision:        1,
			CurrentVolumeClaimName: "py-env-current",
			EditorPodName:          "py-env-editor",
		},
	}

	previous := environment.DeepCopy()
	previous.Spec.Resources = corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("500m"),
			corev1.ResourceMemory: resource.MustParse("512Mi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("1"),
			corev1.ResourceMemory: resource.MustParse("2Gi"),
		},
	}
	editor, err := environmentEditorPod(previous, "py-env-draft-1", testRCKubeImage)
	require.NoError(t, err)

	editor.UID = types.UID("editor-uid")
	editor.Status.ContainerStatuses = []corev1.ContainerStatus{
		{
			Name:      runtimeContainerName,
			Ready:     true,
			Resources: environment.Spec.Resources.DeepCopy(),
		},
	}
	require.NoError(t, controllerutil.SetControllerReference(environment, editor, scheme))

	claim := environmentVolumeClaim(environment, "py-env-current", "")
	claim.Status.Phase = corev1.ClaimBound
	claim.Status.Capacity = corev1.ResourceList{
		corev1.ResourceStorage: resource.MustParse("10Gi"),
	}
	require.NoError(t, controllerutil.SetControllerReference(environment, claim, scheme))

	kubeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		WithIndex(&workspacesv1alpha1.Workspace{}, environmentReferenceIndex, environmentReferenceNames).
		WithStatusSubresource(environment, editor, claim).
		WithObjects(environment, editor, claim).
		Build()

	reconciler := &WorkspaceEnvironmentReconciler{
		Client: kubeClient,
		Scheme: scheme,
	}
	key := types.NamespacedName{Name: environment.Name, Namespace: environment.Namespace}

	_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
	require.NoError(t, err)

	updatedEditor := new(corev1.Pod)
	require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(editor), updatedEditor))
	assert.Equal(t, types.UID("editor-uid"), updatedEditor.UID, "keep the editor Pod alive during in-place resource resize")
	assert.Equal(t, resource.MustParse("2"), updatedEditor.Spec.Containers[0].Resources.Limits[corev1.ResourceCPU])
	assert.Equal(t, resource.MustParse("4Gi"), updatedEditor.Spec.Containers[0].Resources.Limits[corev1.ResourceMemory])

	updatedEnv := new(workspacesv1alpha1.WorkspaceEnvironment)
	require.NoError(t, kubeClient.Get(ctx, key, updatedEnv))
	require.NotNil(t, updatedEnv.Status.AllocatedResources)
	assert.Equal(t, resource.MustParse("2"), updatedEnv.Status.AllocatedResources.Limits[corev1.ResourceCPU])
}
