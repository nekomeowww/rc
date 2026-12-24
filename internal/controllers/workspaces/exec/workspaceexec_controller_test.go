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

package execctrl

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/executionretention"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
)

const (
	testNamespace           = "development"
	testWorkspaceName       = "coding"
	testStorageClass        = "clone-capable"
	testRuntimeRunningPhase = "Running"
	testTrueValue           = "true"
	testRuntimeImage        = "workspace:test"
	testProcessEnvSecret    = "process-env"
)

type recordingProcessRuntime struct {
	startedTarget  processruntime.Target
	startedRequest processruntime.StartRequest
	stoppedTarget  processruntime.Target
	stoppedID      string
	startState     processruntime.State
	inspectState   processruntime.State
	stopState      processruntime.State
}

func (processRuntime *recordingProcessRuntime) Start(
	_ context.Context,
	target processruntime.Target,
	request processruntime.StartRequest,
) (processruntime.State, error) {
	processRuntime.startedTarget = target
	processRuntime.startedRequest = request

	return processRuntime.startState, nil
}

func (processRuntime *recordingProcessRuntime) Inspect(
	context.Context,
	processruntime.Target,
	string,
) (processruntime.State, error) {
	return processRuntime.inspectState, nil
}

func (processRuntime *recordingProcessRuntime) Stop(
	_ context.Context,
	target processruntime.Target,
	id string,
) (processruntime.State, error) {
	processRuntime.stoppedTarget = target
	processRuntime.stoppedID = id

	return processRuntime.stopState, nil
}

func TestReconcileWorkspaceExec(t *testing.T) {
	t.Parallel()

	t.Run("starts the command at a ready Workspace", func(t *testing.T) {
		t.Parallel()

		assertions := assert.New(t)
		requirements := require.New(t)
		ctx := t.Context()

		scheme := workspacetest.NewScheme(t)

		workspace := &workspacesv1alpha1.Workspace{
			Name:      testWorkspaceName,
			Namespace: testNamespace,
			UID:       types.UID("workspace-uid"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DefaultWorkingDirectory: "/workspace/rc",
				Env: []corev1.EnvVar{
					{
						Name:  "CI",
						Value: "workspace-default",
					},
					{
						Name:  "WORKSPACE_ONLY",
						Value: testTrueValue,
					},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				PodName: testWorkspaceName,
				Conditions: []metav1.Condition{
					{
						Type:   workspacesv1alpha1.WorkspaceConditionReady,
						Status: metav1.ConditionTrue,
						Reason: workspaceobj.ReasonWorkspaceReady,
					},
				},
			},
		}
		pod := &corev1.Pod{
			Name:            testWorkspaceName,
			Namespace:       testNamespace,
			UID:             types.UID("runtime-pod-uid"),
			OwnerReferences: controlledByWorkspace(workspace),
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
			},
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:      "codex-01k2example",
			Namespace: testNamespace,
			UID:       types.UID("process-uid"),
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
					Name: workspace.Name,
				},
				Command: []string{
					string(configsv1alpha1.AgentTypeCodex),
					"implement the task",
				},
				TTY:          true,
				DesiredState: workspacesv1alpha1.WorkspaceExecDesiredStateRunning,
				AgentType:    string(configsv1alpha1.AgentTypeCodex),
				EnvSecretRef: &workspacesv1alpha1.LocalReference{
					Name: testProcessEnvSecret,
				},
				Env: []workspacesv1alpha1.ProcessEnvironmentVariable{
					{
						Name: "CI",
						Key:  "CI",
					},
				},
			},
		}
		processEnvironment := &corev1.Secret{
			Name:      testProcessEnvSecret,
			Namespace: testNamespace,
			Data: map[string][]byte{
				"CI": []byte(testTrueValue),
			},
		}
		requirements.NoError(controllerutil.SetControllerReference(process, processEnvironment, scheme), "own environment Secret")

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithStatusSubresource(workspace, pod, process).
			WithObjects(workspace, pod, process, processEnvironment).
			Build()
		runningState := processruntime.State{
			ID:    process.Name,
			UID:   string(process.UID),
			Phase: testRuntimeRunningPhase,
			PID:   42,
		}
		runtimeClient := &recordingProcessRuntime{
			startState:   runningState,
			inspectState: runningState,
		}
		reconciler := &WorkspaceExecReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Runtime:   runtimeClient,
		}
		key := types.NamespacedName{
			Name:      process.Name,
			Namespace: process.Namespace,
		}

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "install WorkspaceExec finalizer")
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "start process")
		assertions.Equal(process.Name, runtimeClient.startedRequest.ID, "use rc process ID")
		assertions.Equal(string(process.UID), runtimeClient.startedRequest.UID, "use UID as at-most-once key")
		assertions.Equal(process.Spec.Command, runtimeClient.startedRequest.Command, "preserve exact argv")
		assertions.Equal(workspace.Spec.DefaultWorkingDirectory, runtimeClient.startedRequest.WorkingDirectory, "use Workspace cwd")
		assertions.Equal(testTrueValue, runtimeClient.startedRequest.Environment["CI"], "WorkspaceExec environment overrides the Workspace default")
		assertions.Equal(testTrueValue, runtimeClient.startedRequest.Environment["WORKSPACE_ONLY"], "inherit Workspace environment without a process override")
		assertions.Equal(workspace.Namespace, runtimeClient.startedTarget.Namespace, "target same namespace")
		assertions.Equal(workspace.Status.PodName, runtimeClient.startedTarget.Pod, "target original runtime Pod")

		persisted := new(workspacesv1alpha1.WorkspaceExec)
		requirements.NoError(kubeClient.Get(ctx, key, persisted), "get reconciled process")
		assertions.Equal(workspacesv1alpha1.WorkspaceExecPhaseRunning, persisted.Status.Phase, "publish Running")
		assertions.Equal(string(pod.UID), persisted.Status.RuntimePodUID, "bind process to original Pod UID")
		assertions.Equal(testWorkspaceName, persisted.Status.RuntimePodName, "publish runtime Pod name")
		assertions.NotNil(persisted.Status.StartedAt, "record start time")
		assertions.Equal(".rc/processes/codex-01k2example/transcript.log", persisted.Status.TranscriptPath, "publish transcript index")

		err = kubeClient.Get(ctx, types.NamespacedName{
			Name:      processEnvironment.Name,
			Namespace: testNamespace,
		}, new(corev1.Secret))
		assertions.True(apierrors.IsNotFound(err), "delete caller environment values once rc-kube owns the process")

		persistedWorkspace := new(workspacesv1alpha1.Workspace)
		requirements.NoError(kubeClient.Get(ctx, types.NamespacedName{
			Name:      workspace.Name,
			Namespace: workspace.Namespace,
		}, persistedWorkspace), "get unchanged Workspace")
		assertions.Equal("workspace-default", persistedWorkspace.Spec.Env[0].Value, "process override does not mutate Workspace defaults")
	})

	t.Run("does not start when the claimed runtime terminates", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)

		workspace := &workspacesv1alpha1.Workspace{
			Name:      testWorkspaceName,
			Namespace: testNamespace,
			UID:       types.UID("workspace-uid"),
			Status: workspacesv1alpha1.WorkspaceStatus{
				PodName: testWorkspaceName,
				Conditions: []metav1.Condition{
					{
						Type:   workspacesv1alpha1.WorkspaceConditionReady,
						Status: metav1.ConditionTrue,
						Reason: workspaceobj.ReasonWorkspaceReady,
					},
				},
			},
		}
		pod := &corev1.Pod{
			Name:            testWorkspaceName,
			Namespace:       testNamespace,
			UID:             types.UID("claimed-runtime"),
			OwnerReferences: controlledByWorkspace(workspace),
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{
					{
						Type:   corev1.PodReady,
						Status: corev1.ConditionTrue,
					},
				},
			},
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:       "claim-race",
			Namespace:  testNamespace,
			UID:        types.UID("exec-uid"),
			Finalizers: []string{Finalizer},
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
					Name: workspace.Name,
				},
				Command: []string{"cat"},
			},
		}

		baseClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(workspace, pod, process).
			WithObjects(workspace, pod, process).
			Build()
		claimClient := interceptor.NewClient(baseClient, interceptor.Funcs{
			SubResourcePatch: func(
				ctx context.Context,
				c client.Client,
				subresource string,
				obj client.Object,
				patch client.Patch,
				opts ...client.SubResourcePatchOption,
			) error {
				err := c.SubResource(subresource).Patch(ctx, obj, patch, opts...)
				if err != nil {
					return err
				}

				if execution, ok := obj.(*workspacesv1alpha1.WorkspaceExec); ok && execution.Status.Phase == workspacesv1alpha1.WorkspaceExecPhaseStarting {
					currentPod := new(corev1.Pod)

					err = c.Get(ctx, client.ObjectKeyFromObject(pod), currentPod)
					if err != nil {
						return err
					}

					currentPod.Status.Phase = corev1.PodSucceeded

					return c.Status().Update(ctx, currentPod)
				}

				return nil
			},
		})
		processRuntime := &recordingProcessRuntime{}
		reconciler := &WorkspaceExecReconciler{
			Client:    claimClient,
			APIReader: baseClient,
			Scheme:    scheme,
			Runtime:   processRuntime,
		}

		_, err := reconciler.Reconcile(ctx, reconcile.Request{
			NamespacedName: client.ObjectKeyFromObject(process),
		})
		require.NoError(t, err)
		require.NoError(t, baseClient.Get(ctx, client.ObjectKeyFromObject(process), process))
		require.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseLost, process.Status.Phase)
		require.Empty(t, processRuntime.startedRequest.ID, "detect terminal UID after claiming and before starting")
	})

	t.Run("releases only its own environment Secret when terminal", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name  string
			owned bool
		}{
			{
				name:  "Owned",
				owned: true,
			},
			{
				name:  "External",
				owned: false,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				requirements := require.New(t)
				scheme := workspacetest.NewScheme(t)

				now := metav1.Now()
				process := &workspacesv1alpha1.WorkspaceExec{
					Name:       "codex-done",
					Namespace:  testNamespace,
					UID:        types.UID("process-uid"),
					Finalizers: []string{Finalizer},
					Spec: workspacesv1alpha1.WorkspaceExecSpec{
						TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
							Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
							Name: testWorkspaceName,
						},
						Command: []string{string(configsv1alpha1.AgentTypeCodex)},
						EnvSecretRef: &workspacesv1alpha1.LocalReference{
							Name: testProcessEnvSecret,
						},
					},
					Status: workspacesv1alpha1.WorkspaceExecStatus{
						Phase:       workspacesv1alpha1.WorkspaceExecPhaseSucceeded,
						CompletedAt: &now,
					},
				}

				secret := &corev1.Secret{
					Name:      testProcessEnvSecret,
					Namespace: testNamespace,
				}
				if tc.owned {
					requirements.NoError(controllerutil.SetControllerReference(process, secret, scheme), "own environment Secret")
				}

				kubeClient := fake.NewClientBuilder().
					WithScheme(scheme).
					WithStatusSubresource(process).
					WithObjects(process, secret).
					Build()
				reconciler := &WorkspaceExecReconciler{
					Client:    kubeClient,
					APIReader: kubeClient,
					Scheme:    scheme,
					Runtime:   &recordingProcessRuntime{},
				}

				_, err := reconciler.Reconcile(t.Context(), reconcile.Request{
					NamespacedName: client.ObjectKeyFromObject(process),
				})
				requirements.NoError(err, "reconcile terminal process")

				err = kubeClient.Get(t.Context(), client.ObjectKeyFromObject(secret), new(corev1.Secret))
				if tc.owned {
					requirements.True(apierrors.IsNotFound(err), "delete the Secret rcctl created for this execution")
				} else {
					requirements.NoError(err, "keep a Secret the execution does not control")
				}
			})
		}
	})

	t.Run("becomes lost when the original Pod disappears", func(t *testing.T) {
		t.Parallel()

		requirements := require.New(t)
		scheme := workspacetest.NewScheme(t)

		process := &workspacesv1alpha1.WorkspaceExec{
			Name:      "codex-lost",
			Namespace: testNamespace,
			UID:       types.UID("process-uid"),
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
					Name: testWorkspaceName,
				},
				Command:      []string{string(configsv1alpha1.AgentTypeCodex)},
				DesiredState: workspacesv1alpha1.WorkspaceExecDesiredStateRunning,
			},
			Status: workspacesv1alpha1.WorkspaceExecStatus{
				Phase:          workspacesv1alpha1.WorkspaceExecPhaseRunning,
				RuntimePodName: testWorkspaceName,
				RuntimePodUID:  "original-uid",
			},
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(process).
			WithObjects(process).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			Build()
		reconciler := &WorkspaceExecReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Runtime:   &recordingProcessRuntime{},
		}
		key := types.NamespacedName{
			Name:      process.Name,
			Namespace: process.Namespace,
		}

		_, err := reconciler.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "install WorkspaceExec finalizer")
		_, err = reconciler.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "reconcile missing original runtime")

		persisted := new(workspacesv1alpha1.WorkspaceExec)
		requirements.NoError(kubeClient.Get(t.Context(), key, persisted), "get lost process")
		requirements.Equal(workspacesv1alpha1.WorkspaceExecPhaseLost, persisted.Status.Phase, "never attach a replacement runtime")
	})

	t.Run("becomes lost when its Pod terminates", func(t *testing.T) {
		t.Parallel()

		for _, phase := range []workspacesv1alpha1.WorkspaceExecPhase{
			workspacesv1alpha1.WorkspaceExecPhasePending,
			workspacesv1alpha1.WorkspaceExecPhaseStarting,
			workspacesv1alpha1.WorkspaceExecPhaseRunning,
		} {
			t.Run(string(phase), func(t *testing.T) {
				t.Parallel()

				ctx := t.Context()
				scheme := workspacetest.NewScheme(t)

				pod := &corev1.Pod{
					Name:      "dead",
					Namespace: testNamespace,
					UID:       "dead-uid",
					Status: corev1.PodStatus{
						Phase: corev1.PodSucceeded,
					},
				}
				process := &workspacesv1alpha1.WorkspaceExec{
					Name:       "bound",
					Namespace:  testNamespace,
					UID:        "process-uid",
					Finalizers: []string{Finalizer},
					Spec: workspacesv1alpha1.WorkspaceExecSpec{
						TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
							Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
							Name: "unready-workspace",
						},
					},
					Status: workspacesv1alpha1.WorkspaceExecStatus{
						Phase:          phase,
						RuntimePodName: pod.Name,
						RuntimePodUID:  string(pod.UID),
					},
				}
				kubeClient := fake.NewClientBuilder().
					WithScheme(scheme).
					WithStatusSubresource(process, pod).
					WithObjects(process, pod).
					WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
					Build()
				processRuntime := &recordingProcessRuntime{}
				reconciler := &WorkspaceExecReconciler{
					Client:    kubeClient,
					APIReader: kubeClient,
					Runtime:   processRuntime,
				}
				request := reconcile.Request{
					NamespacedName: client.ObjectKeyFromObject(process),
				}

				_, err := reconciler.Reconcile(ctx, request)
				require.NoError(t, err)
				require.NoError(t, kubeClient.Get(ctx, request.NamespacedName, process))
				require.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseLost, process.Status.Phase)
				require.Empty(t, processRuntime.startedRequest.ID)
				require.Nil(t, process.Status.ExitCode, "runtime exit is not a known child exit")

				// An RPC that completed after the loss observation cannot resurrect it.
				workspaceobj.ApplyRuntimeState(process, &Target{}, processruntime.State{
					Phase: testRuntimeRunningPhase,
				}, time.Now())
				require.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseLost, process.Status.Phase)
			})
		}
	})

	t.Run("stops the original runtime before removing the finalizer", func(t *testing.T) {
		t.Parallel()

		for _, phase := range []workspacesv1alpha1.WorkspaceExecPhase{
			workspacesv1alpha1.WorkspaceExecPhaseStarting,
			workspacesv1alpha1.WorkspaceExecPhaseRunning,
		} {
			t.Run(string(phase), func(t *testing.T) {
				t.Parallel()

				requirements := require.New(t)
				ctx := t.Context()
				scheme := workspacetest.NewScheme(t)

				pod := &corev1.Pod{
					Name:      testWorkspaceName,
					Namespace: testNamespace,
					UID:       types.UID("runtime-pod-uid"),
				}
				workspace := &workspacesv1alpha1.Workspace{
					Name:      testWorkspaceName,
					Namespace: testNamespace,
					UID:       "deleting-workspace-uid",
				}
				process := &workspacesv1alpha1.WorkspaceExec{
					Name:       "codex-delete-" + strings.ToLower(string(phase)),
					Namespace:  testNamespace,
					UID:        types.UID("process-uid"),
					Finalizers: []string{Finalizer},
					Spec: workspacesv1alpha1.WorkspaceExecSpec{
						TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
							Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
							Name: testWorkspaceName,
						},
						Command: []string{string(configsv1alpha1.AgentTypeCodex)},
					},
					Status: workspacesv1alpha1.WorkspaceExecStatus{
						Phase:          phase,
						RuntimePodName: pod.Name,
						RuntimePodUID:  string(pod.UID),
					},
				}
				requirements.NoError(controllerutil.SetControllerReference(workspace, process, scheme))

				kubeClient := fake.NewClientBuilder().
					WithScheme(scheme).
					WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
					WithStatusSubresource(process, pod, workspace).
					WithObjects(process, pod, workspace).
					Build()
				runtimeClient := &recordingProcessRuntime{
					stopState: processruntime.State{
						ID:    process.Name,
						UID:   string(process.UID),
						Phase: "Stopped",
					},
				}
				reconciler := &WorkspaceExecReconciler{
					Client:    kubeClient,
					APIReader: kubeClient,
					Scheme:    scheme,
					Runtime:   runtimeClient,
				}
				key := client.ObjectKeyFromObject(process)

				requirements.NoError(kubeClient.Delete(ctx, process), "request direct WorkspaceExec deletion")
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				requirements.NoError(err, "stop runtime while finalizing WorkspaceExec")
				requirements.Equal(process.Name, runtimeClient.stoppedID, "stop the UID-bound process")
				requirements.Equal(pod.Name, runtimeClient.stoppedTarget.Pod, "stop the original runtime Pod")

				// The stop is recorded; the Workspace controller then records
				// its completion as the idle clock.
				requirements.NoError(kubeClient.Get(ctx, key, process))
				requirements.NotNil(process.Status.CompletedAt)
				storeIdleClock(t, kubeClient, workspace, process.Status.CompletedAt)

				_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				requirements.NoError(err)
				requirements.True(apierrors.IsNotFound(kubeClient.Get(ctx, key, process)), "deletion waits for the stop and the idle clock, not for transcript cleanup")
			})
		}
	})

	t.Run("enqueues bound active executions on a runtime Pod event", func(t *testing.T) {
		t.Parallel()

		assertions := assert.New(t)
		scheme := workspacetest.NewScheme(t)

		pod := &corev1.Pod{
			Name:      "environment-editor",
			Namespace: testNamespace,
			UID:       types.UID("replacement-pod-uid"),
			Labels: map[string]string{
				workspacesv1alpha1.EnvironmentLabel: "environment",
			},
		}
		running := &workspacesv1alpha1.WorkspaceExec{
			Name:      "running-on-replaced-pod",
			Namespace: testNamespace,
			Status: workspacesv1alpha1.WorkspaceExecStatus{
				Phase:          workspacesv1alpha1.WorkspaceExecPhaseRunning,
				RuntimePodName: pod.Name,
				RuntimePodUID:  "original-pod-uid",
			},
		}
		starting := &workspacesv1alpha1.WorkspaceExec{
			Name:      "starting-on-runtime-pod",
			Namespace: testNamespace,
			Status: workspacesv1alpha1.WorkspaceExecStatus{
				Phase:          workspacesv1alpha1.WorkspaceExecPhaseStarting,
				RuntimePodName: pod.Name,
				RuntimePodUID:  string(pod.UID),
			},
		}
		terminal := &workspacesv1alpha1.WorkspaceExec{
			Name:      "completed-on-runtime-pod",
			Namespace: testNamespace,
			Status: workspacesv1alpha1.WorkspaceExecStatus{
				Phase:          workspacesv1alpha1.WorkspaceExecPhaseSucceeded,
				RuntimePodName: pod.Name,
				RuntimePodUID:  string(pod.UID),
			},
		}
		unrelated := &workspacesv1alpha1.WorkspaceExec{
			Name:      "running-elsewhere",
			Namespace: testNamespace,
			Status: workspacesv1alpha1.WorkspaceExecStatus{
				Phase:          workspacesv1alpha1.WorkspaceExecPhaseRunning,
				RuntimePodName: "another-runtime",
				RuntimePodUID:  "another-pod-uid",
			},
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.PodIndex, workspaceexecs.ExtractPodNames).
			WithObjects(running, starting, terminal, unrelated).
			Build()
		reconciler := &WorkspaceExecReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
		}

		requests := reconciler.executionsForRuntimePod(t.Context(), pod)

		assertions.ElementsMatch([]reconcile.Request{
			{
				NamespacedName: client.ObjectKeyFromObject(running),
			},
			{
				NamespacedName: client.ObjectKeyFromObject(starting),
			},
		}, requests, "enqueue every active process bound to the changed runtime Pod name")
	})

	t.Run("stops before start when desiredState is Stopped", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)

		process := &workspacesv1alpha1.WorkspaceExec{
			Name:       "stop-early",
			Namespace:  testNamespace,
			UID:        "stop-early-uid",
			Finalizers: []string{Finalizer},
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
					Name: testWorkspaceName,
				},
				Command:      []string{"sleep", "10"},
				DesiredState: workspacesv1alpha1.WorkspaceExecDesiredStateStopped,
			},
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(process).
			WithObjects(process).
			Build()
		reconciler := &WorkspaceExecReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Runtime:   &recordingProcessRuntime{},
		}

		_, err := reconciler.Reconcile(ctx, reconcile.Request{
			NamespacedName: client.ObjectKeyFromObject(process),
		})
		require.NoError(t, err)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(process), process))
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseStopped, process.Status.Phase)
		assert.Equal(t, "StoppedBeforeStart", process.Status.TerminationReason)
	})
}

func TestProcessCredential(t *testing.T) {
	t.Parallel()

	t.Run("projects files and environment variables independently", func(t *testing.T) {
		t.Parallel()

		const (
			credentialName = "tool-auth"
			mountPath      = "/home/agent/.tool/credentials.json"
		)

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)

		workspace := &workspacesv1alpha1.Workspace{
			Name:      testWorkspaceName,
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				CredentialRefs: []workspacesv1alpha1.LocalReference{
					{
						Name: credentialName,
					},
				},
			},
		}
		credential := &configsv1alpha1.Credential{
			Name:      credentialName,
			Namespace: testNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Files: []configsv1alpha1.CredentialFile{
						{
							DataRef: configsv1alpha1.SecretKeyReference{
								Name: "tool-auth-file",
								Key:  "data",
							},
							MountPath: mountPath,
						},
					},
					Envs: []configsv1alpha1.CredentialEnv{
						{
							Name:  "TOOL_HOME",
							Value: "/home/agent/.tool",
						},
					},
				},
			},
		}
		secret := &corev1.Secret{
			Name:      "tool-auth-file",
			Namespace: testNamespace,
			Data: map[string][]byte{
				"data": []byte("raw\x00credential"),
			},
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:      "tool-process",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				CredentialRefs: []workspacesv1alpha1.LocalReference{
					{
						Name: credentialName,
					},
				},
			},
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(workspace, credential, secret).
			Build()
		creds, err := resolveCredentials(ctx, startReaders{objects: kubeClient, secrets: kubeClient}, testNamespace, process, workspace)
		require.NoError(t, err)
		assert.Nil(t, creds.agentProfile)
		assert.Equal(t, []byte("raw\x00credential"), creds.files["credentials/"+credentialName+"/files/0"])
		assert.Equal(t, []processruntime.CredentialMount{
			{
				Source: "credentials/" + credentialName + "/files/0",
				Target: mountPath,
			},
		}, creds.mounts)
		assert.Equal(t, map[string]string{
			"TOOL_HOME": "/home/agent/.tool",
		}, creds.environment)
		assert.Empty(t, creds.sshConfigFragments)

		request, err := BuildStartRequest(ctx, process, &Target{
			Platform:              testRCPlatform(t),
			Credentials:           creds.files,
			Mounts:                creds.mounts,
			CredentialEnvironment: creds.environment,
		})
		require.NoError(t, err)
		assert.Equal(t, "/home/agent/.tool", request.Environment["TOOL_HOME"])
		assert.Equal(t, creds.mounts, request.CredentialMounts)
	})

	t.Run("projects native SSH configuration", func(t *testing.T) {
		t.Parallel()

		const credentialName = "github-ssh"

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)

		credential := &configsv1alpha1.Credential{
			Name:      credentialName,
			Namespace: testNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeSSHPrivateKey,
				SSHPrivateKey: &configsv1alpha1.SSHPrivateKeyCredential{
					PrivateKeyRef: configsv1alpha1.SecretKeyReference{
						Name: credentialName,
						Key:  "ssh-privatekey",
					},
					KnownHostsRef: configsv1alpha1.SecretKeyReference{
						Name: credentialName,
						Key:  "known_hosts",
					},
					Config: "Host github.com\n  User git\n  IdentityFile ${identityFile}\n  UserKnownHostsFile ${knownHostsFile}\n  IdentitiesOnly yes\n",
				},
			},
		}
		secret := &corev1.Secret{
			Name:      credentialName,
			Namespace: testNamespace,
			Data: map[string][]byte{
				"ssh-privatekey": []byte("private-key"),
				"known_hosts":    []byte("github.com ssh-ed25519 host-key"),
			},
		}
		workspace := &workspacesv1alpha1.Workspace{
			Name:      testWorkspaceName,
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				CredentialRefs: []workspacesv1alpha1.LocalReference{
					{
						Name: credentialName,
					},
				},
			},
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:      "ssh-process",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				CredentialRefs: []workspacesv1alpha1.LocalReference{
					{
						Name: credentialName,
					},
				},
			},
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(credential, secret).
			Build()
		creds, err := resolveCredentials(ctx, startReaders{objects: kubeClient, secrets: kubeClient}, testNamespace, process, workspace)
		require.NoError(t, err)
		assert.Equal(t, []byte("private-key"), creds.files["credentials/"+credentialName+"/id"])
		assert.Equal(t, []byte("github.com ssh-ed25519 host-key"), creds.files["credentials/"+credentialName+"/known_hosts"])
		assert.Empty(t, creds.mounts)
		assert.Empty(t, creds.environment)
		assert.Equal(t, credential.Spec.SSHPrivateKey.Config, creds.sshConfigFragments[credentialName])

		request, err := BuildStartRequest(ctx, process, &Target{
			Platform:           testRCPlatform(t),
			Credentials:        creds.files,
			SSHConfigFragments: creds.sshConfigFragments,
		})
		require.NoError(t, err)
		assert.Equal(t, creds.sshConfigFragments, request.SSHConfigFragments)
	})
}

func testRCPlatform(t *testing.T) rcplatform.Runtime {
	t.Helper()

	platform, err := rcplatform.Resolve(rcplatform.Target{})
	require.NoError(t, err)

	return platform
}

func TestWorkspaceExecRetention(t *testing.T) {
	t.Parallel()

	t.Run("expires a terminal execution after the result window", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)

		completed := time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC)
		workspace := &workspacesv1alpha1.Workspace{
			Name:      "result-window",
			Namespace: testNamespace,
			UID:       "result-window-uid",
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:       "result-window-exec",
			Namespace:  testNamespace,
			UID:        "result-window-exec-uid",
			Finalizers: []string{Finalizer},
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
					Name: workspace.Name,
				},
				Command: []string{"true"},
			},
			Status: workspacesv1alpha1.WorkspaceExecStatus{
				Phase:       workspacesv1alpha1.WorkspaceExecPhaseSucceeded,
				CompletedAt: &metav1.Time{Time: completed},
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(workspace, process, scheme))

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(workspace, process).
			WithObjects(workspace, process).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			Build()
		fakeClock := clocktesting.NewFakeClock(completed.Add(4 * time.Minute))
		reconciler := &WorkspaceExecReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
			Clock:     fakeClock,
		}
		key := client.ObjectKeyFromObject(process)

		result, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.Equal(t, 6*time.Minute, result.RequeueAfter, "wait for the rest of the result window")
		require.NoError(t, kubeClient.Get(ctx, key, process), "keep the record while its caller may read the result")

		fakeClock.SetTime(completed.Add(resultWindow))

		for range 2 {
			_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
		}

		require.NoError(t, kubeClient.Get(ctx, key, process), "the finalizer waits for the Workspace idle clock")
		require.False(t, process.DeletionTimestamp.IsZero(), "delete the record once the window ends")
		storeIdleClock(t, kubeClient, workspace, process.Status.CompletedAt)

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, key, new(workspacesv1alpha1.WorkspaceExec))))
	})

	t.Run("prunes a running supervisor hourly", func(t *testing.T) {
		t.Parallel()

		supervisorPodSpec := corev1.PodSpec{Containers: []corev1.Container{{Name: workspaceobj.RuntimeContainerName}}}

		scheme := workspacetest.NewScheme(t)

		running := &corev1.Pod{
			Name:      "runtime",
			Namespace: testNamespace,
			UID:       "history-runtime-uid",
			Spec:      supervisorPodSpec,
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
			},
		}
		pending := &corev1.Pod{
			Name:      "pending",
			Namespace: testNamespace,
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
			},
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(running, pending).
			Build()
		fakeClock := clocktesting.NewFakeClock(time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC))
		pruner := &recordingHistoryPruner{}
		retention := workspaceobj.NewHistoryRetention(kubeClient, pruner, fakeClock)
		workspace := &workspacesv1alpha1.Workspace{
			Name:      "ws",
			Namespace: testNamespace,
			UID:       "ws-uid",
		}

		require.Equal(t, workspaceobj.HistoryPruneInterval, retention.Sync(t.Context(), workspace, running.Name, nil))
		require.Equal(t, 1, pruner.calls)
		require.Equal(t, executionretention.Policy(nil), pruner.policies[0], "retention is on by default")

		fakeClock.Step(20 * time.Minute)
		require.Equal(t, 40*time.Minute, retention.Sync(t.Context(), workspace, running.Name, nil))
		require.Equal(t, 1, pruner.calls, "prune at most once per interval")

		fakeClock.Step(time.Hour)

		maxEntries := int32(10)
		retention.Sync(t.Context(), workspace, running.Name, &workspacesv1alpha1.ExecutionRetentionPolicy{
			MaxEntries: maxEntries,
		})
		require.Equal(t, 2, pruner.calls)
		require.Equal(t, 10, pruner.policies[1].MaxEntries, "send the current spec")

		replacement := &corev1.Pod{
			Name:      "replacement",
			Namespace: testNamespace,
			UID:       "replacement-uid",
			Spec:      supervisorPodSpec,
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
			},
		}
		require.NoError(t, kubeClient.Create(t.Context(), replacement))
		retention.Sync(t.Context(), workspace, replacement.Name, nil)
		require.Equal(t, 3, pruner.calls, "prune a replaced runtime at once")

		stopped := &workspacesv1alpha1.Workspace{
			Name:      "stopped",
			Namespace: testNamespace,
			UID:       "stopped-uid",
		}
		require.Zero(t, retention.Sync(t.Context(), stopped, "", nil), "a stopped machine has nothing to prune")
		require.Zero(t, retention.Sync(t.Context(), stopped, pending.Name, nil))
		require.Equal(t, 3, pruner.calls)
	})

	// ROOT CAUSE:
	//
	// The WorkspaceExec finalizer wrote status.lastExecutionCompletedAt on the
	// Workspace with an optimistic lock. The Workspace controller writes that
	// status too, so the patch lost the lock again and again and logged
	// "update target idle clock: ... the object has been modified".
	//
	// The Workspace controller now records the idle clock from the
	// executions it observes, including deleting ones. The finalizer only
	// waits until the target records this execution's completion, and its
	// status event wakes the finalizer again. Execution history is still
	// not the idle clock: removing the last WorkspaceExec keeps it.
	t.Run("waits for the Workspace to record its idle clock before releasing a deleted execution", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)

		completed := metav1.NewTime(time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC))
		workspace := &workspacesv1alpha1.Workspace{
			Name:      "idle-clock",
			Namespace: testNamespace,
			UID:       "idle-clock-uid",
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:       "last-result",
			Namespace:  testNamespace,
			Finalizers: []string{Finalizer},
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
					Name: workspace.Name,
				},
			},
			Status: workspacesv1alpha1.WorkspaceExecStatus{
				Phase:       workspacesv1alpha1.WorkspaceExecPhaseSucceeded,
				CompletedAt: &completed,
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(workspace, process, scheme))

		workspaceWrites := 0
		countWorkspaceWrite := func(object client.Object) {
			if _, ok := object.(*workspacesv1alpha1.Workspace); ok {
				workspaceWrites++
			}
		}
		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(workspace, process).
			WithStatusSubresource(workspace, process).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithInterceptorFuncs(interceptor.Funcs{
				Update: func(ctx context.Context, c client.WithWatch, object client.Object, opts ...client.UpdateOption) error {
					countWorkspaceWrite(object)
					return c.Update(ctx, object, opts...)
				},
				Patch: func(ctx context.Context, c client.WithWatch, object client.Object, patch client.Patch, opts ...client.PatchOption) error {
					countWorkspaceWrite(object)
					return c.Patch(ctx, object, patch, opts...)
				},
				SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, object client.Object, opts ...client.SubResourceUpdateOption) error {
					countWorkspaceWrite(object)
					return c.SubResource(sub).Update(ctx, object, opts...)
				},
				SubResourcePatch: func(ctx context.Context, c client.Client, sub string, object client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
					countWorkspaceWrite(object)
					return c.SubResource(sub).Patch(ctx, object, patch, opts...)
				},
			}).
			Build()
		require.NoError(t, kubeClient.Delete(ctx, process))

		reconciler := &WorkspaceExecReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Scheme:    scheme,
		}
		request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(process)}

		_, err := reconciler.Reconcile(ctx, request)
		require.NoError(t, err)
		require.NoError(t, kubeClient.Get(ctx, request.NamespacedName, new(workspacesv1alpha1.WorkspaceExec)), "the finalizer waits for the idle clock")
		assert.Empty(t, reconciler.executionsForWorkspace(ctx, storeIdleClock(t, kubeClient, workspace, nil)), "a Workspace without the clock wakes nothing")

		// The Workspace controller records the completion it observes.
		recorded := storeIdleClock(t, kubeClient, workspace, &completed)
		assert.Equal(t, []reconcile.Request{request}, reconciler.executionsForWorkspace(ctx, recorded), "the recorded clock wakes the deleting execution")

		_, err = reconciler.Reconcile(ctx, request)
		require.NoError(t, err)
		assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, request.NamespacedName, new(workspacesv1alpha1.WorkspaceExec))))
		assert.Equal(t, 1, workspaceWrites, "only the write that stands in for the Workspace controller")

		summary, err := workspaceexecs.SummarizeForWorkspace(ctx, kubeClient, recorded)
		require.NoError(t, err)
		require.Zero(t, summary.Active)
		require.True(t, summary.Any, "history GC must not turn a previously active target into a never-used target")
		require.NotNil(t, summary.LastCompletion, "idle clock survives execution deletion")
		require.True(t, summary.LastCompletion.Equal(&completed))
	})

	t.Run("reads WorkspaceEnvironment editor Pod read-only and starts once DraftReady is True", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := workspacetest.NewScheme(t)

		environment := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       "edit-handoff",
			Namespace:  testNamespace,
			UID:        "env-handoff-uid",
			Generation: 1,
			Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
				Image: testRuntimeImage,
				Storage: workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass,
					Size:             resource.MustParse("10Gi"),
				},
			},
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				ObservedGeneration:     1,
				CurrentRevision:        1,
				CurrentImage:           testRuntimeImage,
				CurrentVolumeClaimName: "environment-edit-handoff-current-1",
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceEnvironmentConditionReady,
						Status:             metav1.ConditionTrue,
						ObservedGeneration: 1,
						Reason:             "EnvironmentReady",
					},
				},
			},
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:      "env-edit-cmd",
			Namespace: testNamespace,
			UID:       "exec-handoff-uid",
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
					Name: environment.Name,
				},
				Command: []string{
					"echo",
					"hi",
				},
				DesiredState: workspacesv1alpha1.WorkspaceExecDesiredStateRunning,
			},
		}

		baseClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
			WithStatusSubresource(environment, process, &corev1.Pod{}).
			WithObjects(environment, process).
			Build()

		// Guard that WorkspaceExecReconciler never mutates PVCs, Pods, RBAC, or WorkspaceEnvironment.Status.
		execClient := interceptor.NewClient(baseClient, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				t.Errorf("WorkspaceExecReconciler unexpectedly created %T/%s", obj, obj.GetName())
				return c.Create(ctx, obj, opts...)
			},
			SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				if _, isEnv := obj.(*workspacesv1alpha1.WorkspaceEnvironment); isEnv {
					t.Errorf("WorkspaceExecReconciler unexpectedly updated WorkspaceEnvironment/%s status", obj.GetName())
				}

				return c.SubResource(sub).Update(ctx, obj, opts...)
			},
			SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				if _, isEnv := obj.(*workspacesv1alpha1.WorkspaceEnvironment); isEnv {
					t.Errorf("WorkspaceExecReconciler unexpectedly patched WorkspaceEnvironment/%s status", obj.GetName())
				}

				return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
			},
		})

		runningState := processruntime.State{
			ID:    process.Name,
			UID:   string(process.UID),
			Phase: testRuntimeRunningPhase,
			PID:   99,
		}
		runtimeClient := &recordingProcessRuntime{
			startState:   runningState,
			inspectState: runningState,
		}
		execReconciler := &WorkspaceExecReconciler{
			Client:    execClient,
			APIReader: baseClient,
			Scheme:    scheme,
			Runtime:   runtimeClient,
			Config:    workspacetest.NewManagerConfigStore(t),
		}
		execKey := client.ObjectKeyFromObject(process)

		// Install finalizer and reconcile before DraftReady: must remain Pending/TargetNotReady without creating resources.
		_, err := execReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: execKey})
		require.NoError(t, err)
		res, err := execReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: execKey})
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter, "the WorkspaceEnvironment watch wakes the execution")

		require.NoError(t, baseClient.Get(ctx, execKey, process))
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhasePending, process.Status.Phase)
		readyCond := meta.FindStatusCondition(process.Status.Conditions, workspacesv1alpha1.WorkspaceExecConditionReady)
		require.NotNil(t, readyCond)
		assert.Equal(t, ReasonTargetNotReady, readyCond.Reason)
		assert.Empty(t, runtimeClient.startedRequest.ID)

		// Simulate the WorkspaceEnvironment controller provisioning a non-ready editor Pod.
		editor := &corev1.Pod{
			Name:      "environment-edit-handoff-editor",
			Namespace: testNamespace,
			UID:       "editor-pod-uid",
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(environment, editor, scheme))
		require.NoError(t, baseClient.Create(ctx, editor))

		environment.Status.EditorPodName = editor.Name
		require.NoError(t, baseClient.Status().Update(ctx, environment))

		// Before DraftReady is True, executionsForEnvironment does not enqueue.
		assert.Empty(t, execReconciler.executionsForEnvironment(ctx, environment))

		// Mark editor Pod Ready and publish DraftReady=True on the Environment.
		editor.Status.Phase = corev1.PodRunning
		editor.Status.Conditions = []corev1.PodCondition{
			{
				Type:   corev1.PodReady,
				Status: corev1.ConditionTrue,
			},
		}
		require.NoError(t, baseClient.Status().Update(ctx, editor))

		meta.SetStatusCondition(&environment.Status.Conditions, metav1.Condition{
			Type:               workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady,
			Status:             metav1.ConditionTrue,
			ObservedGeneration: environment.Generation,
			Reason:             "DraftReady",
		})
		require.NoError(t, baseClient.Status().Update(ctx, environment))

		// Once DraftReady is True, executionsForEnvironment wakes the pending exec.
		enqueued := execReconciler.executionsForEnvironment(ctx, environment)
		require.Equal(t, []reconcile.Request{{NamespacedName: execKey}}, enqueued)

		// Now WorkspaceExecReconciler starts the process on the ready editor Pod.
		_, err = execReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: execKey})
		require.NoError(t, err)
		assert.Equal(t, process.Name, runtimeClient.startedRequest.ID)
		assert.Equal(t, editor.Name, runtimeClient.startedTarget.Pod)

		require.NoError(t, baseClient.Get(ctx, execKey, process))
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseRunning, process.Status.Phase)
		assert.Equal(t, editor.Name, process.Status.RuntimePodName)
		assert.Equal(t, string(editor.UID), process.Status.RuntimePodUID)
	})
}

type recordingHistoryPruner struct {
	calls    int
	policies []processruntime.HistoryPolicy
}

func (pruner *recordingHistoryPruner) PruneHistory(_ context.Context, _ processruntime.Target, policy processruntime.HistoryPolicy) error {
	pruner.calls++
	pruner.policies = append(pruner.policies, policy)

	return nil
}

func TestResolveTarget(t *testing.T) {
	t.Parallel()

	t.Run("reports TargetNotFound when the target Workspace does not exist", func(t *testing.T) {
		t.Parallel()

		scheme := workspacetest.NewScheme(t)
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).Build()

		process := &workspacesv1alpha1.WorkspaceExec{
			Name:      "exec-missing",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
					Name: "missing-ws",
				},
			},
		}

		readiness, err := ObserveTarget(t.Context(), kubeClient, process)
		require.NoError(t, err)
		assert.False(t, readiness.Ready)
		assert.Equal(t, reasonTargetNotFound, readiness.Reason)
	})

	t.Run("resolves Environment target with agent and generic credentials without workspace allowlist", func(t *testing.T) {
		t.Parallel()

		scheme := workspacetest.NewScheme(t)
		env := &workspacesv1alpha1.WorkspaceEnvironment{
			Name:       "my-env",
			Namespace:  testNamespace,
			UID:        "env-uid",
			Generation: 1,
			Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
				ObservedGeneration:     1,
				CurrentVolumeClaimName: "my-env-current-1",
				EditorPodName:          "my-env-editor",
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceEnvironmentConditionReady,
						Status:             metav1.ConditionTrue,
						ObservedGeneration: 1,
					},
					{
						Type:               workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady,
						Status:             metav1.ConditionTrue,
						ObservedGeneration: 1,
					},
				},
			},
		}
		editor := &corev1.Pod{
			Name:      "my-env-editor",
			Namespace: testNamespace,
			UID:       "editor-uid",
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{
					{
						Type:   corev1.PodReady,
						Status: corev1.ConditionTrue,
					},
				},
			},
		}
		require.NoError(t, controllerutil.SetControllerReference(env, editor, scheme))

		agentCred := &configsv1alpha1.AgentCredential{
			Name:      "codex-auth",
			Namespace: testNamespace,
			Spec: configsv1alpha1.AgentCredentialSpec{
				Agent: "codex",
				SecretKeyRef: configsv1alpha1.SecretKeyReference{
					Name: "codex-secret",
					Key:  "auth.json",
				},
			},
		}
		secret := &corev1.Secret{
			Name:      "codex-secret",
			Namespace: testNamespace,
			Data: map[string][]byte{
				"auth.json": []byte(`{"token":"abc"}`),
			},
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:      "env-exec",
			Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
					Name: env.Name,
				},
				AgentType: "codex",
				AgentCredentialRef: &workspacesv1alpha1.LocalReference{
					Name: agentCred.Name,
				},
			},
		}

		kubeClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(env, editor, agentCred, secret).
			Build()
		readiness, err := ObserveTarget(t.Context(), kubeClient, process)
		require.NoError(t, err)
		require.True(t, readiness.Ready, readiness.Message)

		target, err := resolveStartTarget(t.Context(), startReaders{objects: kubeClient, secrets: kubeClient}, process, &readiness)
		require.NoError(t, err)
		assert.Nil(t, target.Workspace)
		assert.Equal(t, "editor-uid", target.PodUID)
		require.NotNil(t, target.AgentProfile)
		assert.Equal(t, "codex-auth", target.AgentProfile.Credential)
		assert.JSONEq(t, `{"token":"abc"}`, string(target.Credentials["agent/auth.json"]))
	})
}

func TestCheckOriginalPod(t *testing.T) {
	t.Parallel()

	t.Run("reports RuntimeReplaced when Pod UID changes", func(t *testing.T) {
		t.Parallel()

		pod := &corev1.Pod{
			Name:      "ws-pod",
			Namespace: testNamespace,
			UID:       types.UID("new-uid"),
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
			},
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name:      "exec-1",
			Namespace: testNamespace,
			Status: workspacesv1alpha1.WorkspaceExecStatus{
				RuntimePodName: "ws-pod",
				RuntimePodUID:  "old-uid",
			},
		}

		loss := checkOriginalPod(process, pod)
		require.NotNil(t, loss)
		assert.Equal(t, reasonRuntimeReplaced, loss.reason)
	})
}

// storeIdleClock sets status.lastExecutionCompletedAt of workspace as the
// Workspace controller records it, and returns the stored Workspace. A nil
// completedAt only reads it.
func storeIdleClock(t *testing.T, kubeClient client.Client, workspace *workspacesv1alpha1.Workspace, completedAt *metav1.Time) *workspacesv1alpha1.Workspace {
	t.Helper()

	current := new(workspacesv1alpha1.Workspace)
	require.NoError(t, kubeClient.Get(t.Context(), client.ObjectKeyFromObject(workspace), current))

	if completedAt != nil {
		current.Status.LastExecutionCompletedAt = completedAt.DeepCopy()
		require.NoError(t, kubeClient.Status().Update(t.Context(), current))
	}

	return current
}

// controlledByWorkspace marks a test runtime Pod as the Workspace's own, as
// the Workspace controller does.
func controlledByWorkspace(workspace *workspacesv1alpha1.Workspace) []metav1.OwnerReference {
	return []metav1.OwnerReference{
		*metav1.NewControllerRef(workspace, workspacesv1alpha1.GroupVersion.WithKind("Workspace")),
	}
}
