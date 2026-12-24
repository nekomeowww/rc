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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	environmentctrl "github.com/nekomeowww/rc/internal/controllers/workspaces/environment"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/podresize"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	testResizeWorkspaceName       = "resize-ws"
	testResizeHomeClaimName       = "resize-ws-home"
	testResizeRunnerImageRef      = "resize-runner:latest"
	testResizeDockerImageRef      = "resize-docker:latest"
	testResizeKataRuntimeClass    = "kata-clh-test"
	testResizeNonKataRuntimeClass = "runc"
)

func TestWorkspacePodResize(t *testing.T) {
	t.Parallel()

	t.Run("keeps in-place resources out of the plan fingerprint", func(t *testing.T) {
		t.Parallel()

		runtimePlatform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
		require.NoError(t, err)

		resolved := &workspaceobj.ResolvedWorkspace{
			Runtime: runtimePlatform,
			Image:   testResizeRunnerImageRef,
		}

		base := &workspacesv1alpha1.Workspace{
			Name: testResizeWorkspaceName, Namespace: testNamespace,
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

		baseHash, err := workspaceobj.ComputePlanFingerprint(base, resolved)
		require.NoError(t, err)

		t.Run("keeps plan fingerprint unchanged when cpu and memory scale within Burstable QoS", func(t *testing.T) {
			t.Parallel()

			scaled := base.DeepCopy()
			scaled.Spec.Resources.Requests[corev1.ResourceCPU] = resource.MustParse("1")
			scaled.Spec.Resources.Requests[corev1.ResourceMemory] = resource.MustParse("1Gi")
			scaled.Spec.Resources.Limits[corev1.ResourceCPU] = resource.MustParse("4")
			scaled.Spec.Resources.Limits[corev1.ResourceMemory] = resource.MustParse("8Gi")

			scaledHash, err := workspaceobj.ComputePlanFingerprint(scaled, resolved)
			require.NoError(t, err)
			assert.Equal(t, baseHash, scaledHash)
		})

		t.Run("changes plan fingerprint when QoS class changes from Burstable to Guaranteed", func(t *testing.T) {
			t.Parallel()

			guaranteed := base.DeepCopy()
			guaranteed.Spec.Resources.Requests[corev1.ResourceCPU] = resource.MustParse("2")
			guaranteed.Spec.Resources.Requests[corev1.ResourceMemory] = resource.MustParse("4Gi")
			guaranteed.Spec.Resources.Limits[corev1.ResourceCPU] = resource.MustParse("2")
			guaranteed.Spec.Resources.Limits[corev1.ResourceMemory] = resource.MustParse("4Gi")

			guaranteedHash, err := workspaceobj.ComputePlanFingerprint(guaranteed, resolved)
			require.NoError(t, err)
			assert.NotEqual(t, baseHash, guaranteedHash)
		})

		t.Run("changes plan fingerprint when resizePolicy changes", func(t *testing.T) {
			t.Parallel()

			withPolicy := base.DeepCopy()
			withPolicy.Spec.ResizePolicy = []corev1.ContainerResizePolicy{
				{
					ResourceName:  corev1.ResourceMemory,
					RestartPolicy: corev1.RestartContainer,
				},
			}

			policyHash, err := workspaceobj.ComputePlanFingerprint(withPolicy, resolved)
			require.NoError(t, err)
			assert.NotEqual(t, baseHash, policyHash)
		})
	})

	t.Run("resizes the runtime Pod in place", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newTestScheme(t)

		workspace := &workspacesv1alpha1.Workspace{
			Name:       testResizeWorkspaceName,
			Namespace:  testNamespace,
			UID:        types.UID("workspace-uid"),
			Generation: 2,
			Finalizers: []string{workspaceFinalizer},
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
				PodName:             testResizeWorkspaceName,
				RuntimeImage:        testResizeRunnerImageRef,
			},
		}

		home := &corev1.PersistentVolumeClaim{
			Name:      testResizeHomeClaimName,
			Namespace: testNamespace,
			Labels:    map[string]string{workspaceobj.WorkspaceManagedByLabel: workspace.Name},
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

		resolved := &workspaceobj.ResolvedWorkspace{
			Runtime:          runtimePlatform,
			Image:            testResizeRunnerImageRef,
			HomeClaimName:    testResizeHomeClaimName,
			ServiceAccount:   workspaceobj.DefaultWorkspaceServiceAccount,
			AutomountSAToken: true,
			RCKubeImage:      testRCKubeImage,
		}
		topology, err := workspaceobj.ComputePlanFingerprint(workspace, resolved)
		require.NoError(t, err)

		pod := &corev1.Pod{
			Name:      testResizeWorkspaceName,
			Namespace: testNamespace,
			UID:       types.UID("pod-uid"),
			Annotations: map[string]string{
				workspaceobj.WorkspacePlanFingerprintAnnotation: topology,
			},
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{
						Name:  workspaceobj.RuntimeContainerName,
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
						Name:  workspaceobj.RuntimeContainerName,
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
			Name: "exec-1", Namespace: testNamespace,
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
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			WithStatusSubresource(workspace, pod, home, activeExec).
			WithObjects(workspace, home, pod, activeExec).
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
	})

	t.Run("resizes the environment editor in place", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newTestScheme(t)

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       "py-env",
			Namespace:  testNamespace,
			UID:        types.UID("env-uid"),
			Generation: 2,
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
		editor, err := environmentEditorPod(previous, "py-env-draft-1")
		require.NoError(t, err)

		editor.UID = types.UID("editor-uid")
		editor.Status.ContainerStatuses = []corev1.ContainerStatus{
			{
				Name:      workspaceobj.RuntimeContainerName,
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
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, environmentctrl.ReferenceIndexField, func(object client.Object) []string {
				ws, _ := object.(*workspacesv1alpha1.Workspace)
				return environmentctrl.ExtractWorkspaceReferences(ws)
			}).
			WithStatusSubresource(environment, editor, claim).
			WithObjects(environment, editor, claim).
			Build()

		reconciler := &environmentctrl.WorkspaceEnvironmentReconciler{
			Client: kubeClient,
			Scheme: scheme,
			Config: newTestManagerConfigStore(t),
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
	})

	t.Run("replaces a Kata Pod", func(t *testing.T) {
		t.Parallel()

		kataClass := testResizeKataRuntimeClass

		buildFixture := func(
			t *testing.T,
			desiredResources corev1.ResourceRequirements,
			podResources corev1.ResourceRequirements,
			extraObjects ...client.Object,
		) (client.Client, *WorkspaceReconciler, *workspacesv1alpha1.Workspace, *corev1.Pod) {
			t.Helper()

			scheme := newTestScheme(t)

			workspace := &workspacesv1alpha1.Workspace{
				Name:       testResizeWorkspaceName,
				Namespace:  testNamespace,
				UID:        types.UID("workspace-uid"),
				Generation: 2,
				Finalizers: []string{workspaceFinalizer},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					OS:               corev1.Linux,
					DesiredState:     workspacesv1alpha1.WorkspaceDesiredStateRunning,
					Image:            testResizeRunnerImageRef,
					RuntimeClassName: &kataClass,
					Storage: &workspacesv1alpha1.PersistentStorageSpec{
						Size: resource.MustParse("20Gi"),
					},
					Resources: desiredResources,
				},
				Status: workspacesv1alpha1.WorkspaceStatus{
					HomeVolumeClaimName: testResizeHomeClaimName,
					PodName:             testResizeWorkspaceName,
					RuntimeImage:        testResizeRunnerImageRef,
				},
			}

			home := &corev1.PersistentVolumeClaim{
				Name:      testResizeHomeClaimName,
				Namespace: testNamespace,
				Labels:    map[string]string{workspaceobj.WorkspaceManagedByLabel: workspace.Name},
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

			resolved := &workspaceobj.ResolvedWorkspace{
				Runtime:          runtimePlatform,
				Image:            testResizeRunnerImageRef,
				HomeClaimName:    testResizeHomeClaimName,
				ServiceAccount:   workspaceobj.DefaultWorkspaceServiceAccount,
				AutomountSAToken: true,
				RCKubeImage:      testRCKubeImage,
			}
			topology, err := workspaceobj.ComputePlanFingerprint(workspace, resolved)
			require.NoError(t, err)

			podRuntime, podDocker := rcplatform.SplitDockerResources(podResources)
			restartAlways := corev1.ContainerRestartPolicyAlways

			pod := &corev1.Pod{
				Name:      testResizeWorkspaceName,
				Namespace: testNamespace,
				UID:       types.UID("kata-pod-uid"),
				Annotations: map[string]string{
					workspaceobj.WorkspacePlanFingerprintAnnotation: topology,
				},
				Spec: corev1.PodSpec{
					RuntimeClassName: &kataClass,
					InitContainers: []corev1.Container{
						{
							Name:          rcplatform.DockerContainerName,
							Image:         testResizeDockerImageRef,
							RestartPolicy: &restartAlways,
							Resources:     podDocker,
						},
					},
					Containers: []corev1.Container{
						{
							Name:      workspaceobj.RuntimeContainerName,
							Image:     testResizeRunnerImageRef,
							Resources: podRuntime,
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
					},
					InitContainerStatuses: []corev1.ContainerStatus{
						{
							Name:      rcplatform.DockerContainerName,
							Ready:     true,
							Resources: podDocker.DeepCopy(),
						},
					},
					ContainerStatuses: []corev1.ContainerStatus{
						{
							Name:      workspaceobj.RuntimeContainerName,
							Ready:     true,
							Resources: podRuntime.DeepCopy(),
						},
					},
				},
			}
			require.NoError(t, controllerutil.SetControllerReference(workspace, pod, scheme))

			objects := append([]client.Object{workspace, home, pod}, extraObjects...)
			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
				WithStatusSubresource(objects...).
				WithObjects(objects...).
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

			return kubeClient, reconciler, workspace, pod
		}

		smallResources := corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("500m"),
				corev1.ResourceMemory: resource.MustParse("1Gi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("2"),
				corev1.ResourceMemory: resource.MustParse("2Gi"),
			},
		}
		largeResources := corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("500m"),
				corev1.ResourceMemory: resource.MustParse("4Gi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("4"),
				corev1.ResourceMemory: resource.MustParse("8Gi"),
			},
		}

		t.Run("ReplacesPodWhenResourcesChange", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			kubeClient, reconciler, workspace, pod := buildFixture(t, largeResources, smallResources)
			key := types.NamespacedName{Name: workspace.Name, Namespace: workspace.Namespace}

			_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			require.NoError(t, err)

			err = kubeClient.Get(ctx, client.ObjectKeyFromObject(pod), new(corev1.Pod))
			assert.True(t, apierrors.IsNotFound(err), "Kata Pod must be deleted and recreated when resources change")

			updatedWorkspace := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kubeClient.Get(ctx, key, updatedWorkspace))

			ready := meta.FindStatusCondition(updatedWorkspace.Status.Conditions, workspacesv1alpha1.ConditionReady)
			require.NotNil(t, ready)
			assert.Equal(t, metav1.ConditionFalse, ready.Status)
			assert.Equal(t, "Replacing", ready.Reason)
			assert.Equal(t, "Workspace runtime Pod resources changed", ready.Message)
		})

		t.Run("KeepsPodWhenResourcesUnchanged", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			kubeClient, reconciler, workspace, pod := buildFixture(t, largeResources, largeResources)
			key := types.NamespacedName{Name: workspace.Name, Namespace: workspace.Namespace}

			_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			require.NoError(t, err)

			existingPod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(pod), existingPod))
			assert.Equal(t, types.UID("kata-pod-uid"), existingPod.UID, "Kata Pod must not be replaced when resources already match")
		})

		t.Run("BlocksReplacementWhenExecutionIsActive", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			activeExec := &workspacesv1alpha1.WorkspaceExec{
				Name:      "active-exec",
				Namespace: testNamespace,
				Spec: workspacesv1alpha1.WorkspaceExecSpec{
					TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
						Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
						Name: testResizeWorkspaceName,
					},
				},
				Status: workspacesv1alpha1.WorkspaceExecStatus{
					Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning,
				},
			}

			kubeClient, reconciler, workspace, pod := buildFixture(t, largeResources, smallResources, activeExec)
			key := types.NamespacedName{Name: workspace.Name, Namespace: workspace.Namespace}

			_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			require.NoError(t, err)

			existingPod := new(corev1.Pod)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(pod), existingPod))
			assert.Equal(t, types.UID("kata-pod-uid"), existingPod.UID, "Kata Pod must not be deleted while an execution is active")
			assert.True(t, podresize.InPlaceResourcesEqual(pod.Spec.Containers[0].Resources, existingPod.Spec.Containers[0].Resources), "Kata Pod resources must not be patched in place while replacement is blocked")

			updatedWorkspace := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kubeClient.Get(ctx, key, updatedWorkspace))

			// The healthy Pod stays Ready; the replacement that waits for idle
			// is reported on Outdated.
			ready := meta.FindStatusCondition(updatedWorkspace.Status.Conditions, workspacesv1alpha1.ConditionReady)
			require.NotNil(t, ready)
			assert.Equal(t, metav1.ConditionTrue, ready.Status)

			outdated := meta.FindStatusCondition(updatedWorkspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionOutdated)
			require.NotNil(t, outdated)
			assert.Equal(t, metav1.ConditionTrue, outdated.Status)
			assert.Equal(t, workspacesv1alpha1.WorkspaceReasonPlanChangePending, outdated.Reason)
			assert.Equal(t, "Workspace resources changed; the runtime Pod is replaced when no process is active", outdated.Message)
		})
	})
}

func TestIsPodRebuildRequiredForResourcesChanges(t *testing.T) {
	t.Parallel()

	kataClass := testResizeKataRuntimeClass
	nonKataClass := testResizeNonKataRuntimeClass
	rebuild := runtimedef.ResolveDefault(kataClass)
	inPlace := runtimedef.ResolveDefault("")

	small := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("500m"),
			corev1.ResourceMemory: resource.MustParse("1Gi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("2"),
			corev1.ResourceMemory: resource.MustParse("2Gi"),
		},
	}
	large := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("500m"),
			corev1.ResourceMemory: resource.MustParse("4Gi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("4"),
			corev1.ResourceMemory: resource.MustParse("8Gi"),
		},
	}

	t.Run("resizes in place when the Capabilities support it", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Spec: corev1.PodSpec{
				RuntimeClassName: &nonKataClass,
				Containers: []corev1.Container{
					{
						Name:      workspaceobj.RuntimeContainerName,
						Resources: small,
					},
				},
			},
		}
		assert.False(t, workspaceobj.IsPodRebuildRequiredForResourcesChanges(pod, large, &inPlace))
	})

	t.Run("does not rebuild a Pod without the runtime container", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Spec: corev1.PodSpec{
				RuntimeClassName: &kataClass,
			},
		}
		assert.False(t, workspaceobj.IsPodRebuildRequiredForResourcesChanges(pod, large, &rebuild))
	})

	t.Run("rebuilds when the Capabilities need a rebuild and memory changes", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Spec: corev1.PodSpec{
				RuntimeClassName: &kataClass,
				Containers: []corev1.Container{
					{
						Name:      workspaceobj.RuntimeContainerName,
						Resources: small,
					},
				},
			},
		}
		assert.True(t, workspaceobj.IsPodRebuildRequiredForResourcesChanges(pod, large, &rebuild))
	})

	t.Run("does not rebuild when only non-resizable resources differ", func(t *testing.T) {
		t.Parallel()

		withEphemeral := small.DeepCopy()
		withEphemeral.Limits[corev1.ResourceEphemeralStorage] = resource.MustParse("20Gi")

		pod := &corev1.Pod{
			Spec: corev1.PodSpec{
				RuntimeClassName: &kataClass,
				Containers: []corev1.Container{
					{
						Name:      workspaceobj.RuntimeContainerName,
						Resources: small,
					},
				},
			},
		}
		assert.False(t, workspaceobj.IsPodRebuildRequiredForResourcesChanges(pod, *withEphemeral, &rebuild))
	})
}
