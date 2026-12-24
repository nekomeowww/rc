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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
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
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
)

func withWorkspaceNotReady() execFixtureOption {
	return func(f *execFixture) {
		f.workspace.Status.Conditions[0].Status = metav1.ConditionFalse
		f.workspace.Status.Conditions[0].Reason = "PodPending"
	}
}

func withProcessStatus(status workspacesv1alpha1.WorkspaceExecStatus) execFixtureOption {
	return func(f *execFixture) {
		f.process.Status = status
	}
}

func TestWorkspaceExecConditions(t *testing.T) {
	t.Parallel()

	t.Run("waits for a Workspace that is not ready without a requeue", func(t *testing.T) {
		t.Parallel()

		f := newExecFixture(t, nil, withWorkspaceNotReady())

		res := f.reconcile(t)
		assert.Zero(t, res.RequeueAfter, "a Workspace watch wakes the execution")

		got := f.get(t)
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhasePending, got.Status.Phase)
		requireCondition(t, got, ConditionTargetReady, metav1.ConditionFalse, ReasonTargetNotReady)
		requireCondition(t, got, ConditionProcessRunning, metav1.ConditionFalse, ReasonTargetNotReady)
		requireCondition(t, got, workspacesv1alpha1.WorkspaceExecConditionReady, metav1.ConditionFalse, ReasonTargetNotReady)
		assert.Zero(t, f.runtime.starts)
	})

	t.Run("reports a missing target Workspace", func(t *testing.T) {
		t.Parallel()

		f := newExecFixture(t, nil)
		f.process.Spec.TargetRef.Name = "missing"
		require.NoError(t, f.base.Update(f.ctx, f.process))

		f.reconcile(t)

		got := f.get(t)
		requireCondition(t, got, ConditionTargetReady, metav1.ConditionFalse, reasonTargetNotFound)
		requireCondition(t, got, workspacesv1alpha1.WorkspaceExecConditionReady, metav1.ConditionFalse, reasonTargetNotFound)
	})

	t.Run("is Ready while rc-kube runs the command", func(t *testing.T) {
		t.Parallel()

		f := newExecFixture(t, nil)

		res := f.reconcile(t)
		assert.Equal(t, processInspectInterval, res.RequeueAfter, "rc-kube cannot be watched")

		got := f.get(t)
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseRunning, got.Status.Phase)
		requireCondition(t, got, ConditionTargetReady, metav1.ConditionTrue, reasonTargetReady)
		requireCondition(t, got, ConditionProcessRunning, metav1.ConditionTrue, reasonProcessRunning)
		requireCondition(t, got, workspacesv1alpha1.WorkspaceExecConditionReady, metav1.ConditionTrue, reasonProcessRunning)
		assert.Equal(t, 1, f.runtime.starts)
		assert.Equal(t, got.Generation, got.Status.ObservedGeneration)
	})

	t.Run("copies the terminal phase into Ready", func(t *testing.T) {
		t.Parallel()

		f := newExecFixture(t, nil)
		exit := int32(0)
		f.runtime.inspectState = processruntime.State{
			Phase:    "Exited",
			ExitCode: &exit,
		}

		f.reconcile(t)
		f.reconcile(t)

		got := f.get(t)
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseSucceeded, got.Status.Phase)
		requireCondition(t, got, ConditionProcessRunning, metav1.ConditionFalse, string(workspacesv1alpha1.WorkspaceExecPhaseSucceeded))
		requireCondition(t, got, workspacesv1alpha1.WorkspaceExecConditionReady, metav1.ConditionFalse, string(workspacesv1alpha1.WorkspaceExecPhaseSucceeded))
		assert.NotNil(t, got.Status.CompletedAt)
	})

	t.Run("reports a start request it cannot build and backs off", func(t *testing.T) {
		t.Parallel()

		f := newExecFixture(t, nil)
		f.process.Spec.CredentialRefs = []workspacesv1alpha1.LocalReference{
			{
				Name: "not-on-the-workspace",
			},
		}
		require.NoError(t, f.base.Update(f.ctx, f.process))

		_, err := f.reconciler.Reconcile(f.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.process)})
		require.Error(t, err, "an error keeps the backoff")

		got := f.get(t)
		requireCondition(t, got, ConditionProcessRunning, metav1.ConditionFalse, reasonInvalidStartRequest)
		requireCondition(t, got, workspacesv1alpha1.WorkspaceExecConditionReady, metav1.ConditionFalse, reasonInvalidStartRequest)
		assert.Empty(t, got.Status.RuntimePodUID, "no claim before the request is valid")
		assert.Zero(t, f.runtime.starts)
	})

	t.Run("reports the replaced runtime of a claimed execution", func(t *testing.T) {
		t.Parallel()

		f := newExecFixture(t, nil, withProcessStatus(workspacesv1alpha1.WorkspaceExecStatus{
			Phase:          workspacesv1alpha1.WorkspaceExecPhaseRunning,
			RuntimePodName: testWorkspaceName,
			RuntimePodUID:  "an-older-pod",
		}))

		f.reconcile(t)

		got := f.get(t)
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseLost, got.Status.Phase)
		assert.Equal(t, reasonRuntimeReplaced, got.Status.TerminationReason)
		requireCondition(t, got, ConditionTargetReady, metav1.ConditionFalse, reasonRuntimeReplaced)
		requireCondition(t, got, workspacesv1alpha1.WorkspaceExecConditionReady, metav1.ConditionFalse, string(workspacesv1alpha1.WorkspaceExecPhaseLost))
	})
}

func TestWorkspaceExecCallBudget(t *testing.T) {
	t.Parallel()

	t.Run("a running execution makes no writes and no uncached reads", func(t *testing.T) {
		t.Parallel()

		f := newExecFixture(t, nil)
		f.reconcile(t)
		f.resetCounters()

		res := f.reconcile(t)

		cached := f.cached.Snapshot()
		assert.Zero(t, cached.ObjectWrites(), "object writes")
		assert.Zero(t, cached.StatusWrites(), "status writes")
		assert.Zero(t, f.live.Snapshot().Reads(), "uncached reads")
		assert.Equal(t, processInspectInterval, res.RequeueAfter, "only the rc-kube inspection interval")
		assert.Equal(t, 1, f.runtime.starts, "start at most once")
		t.Logf("running steady state: cached gets=%d lists=%d", cached.Gets, cached.Lists)
	})

	t.Run("a pending execution makes no writes, no uncached reads, and no requeue", func(t *testing.T) {
		t.Parallel()

		f := newExecFixture(t, nil, withWorkspaceNotReady())
		f.reconcile(t)
		f.resetCounters()

		res := f.reconcile(t)

		cached := f.cached.Snapshot()
		assert.Zero(t, cached.ObjectWrites(), "object writes")
		assert.Zero(t, cached.StatusWrites(), "status writes")
		assert.Zero(t, f.live.Snapshot().Reads(), "uncached reads")
		assert.Zero(t, res.RequeueAfter)
		t.Logf("pending steady state: cached gets=%d lists=%d", cached.Gets, cached.Lists)
	})

	t.Run("a finished execution waits for its result window without writes", func(t *testing.T) {
		t.Parallel()

		f := newExecFixture(t, nil)
		exit := int32(0)
		f.runtime.inspectState = processruntime.State{
			Phase:    "Exited",
			ExitCode: &exit,
		}
		f.reconcile(t)
		f.reconcile(t)
		f.clock.Step(time.Minute)
		f.resetCounters()

		res := f.reconcile(t)

		cached := f.cached.Snapshot()
		assert.Zero(t, cached.ObjectWrites(), "object writes")
		assert.Zero(t, cached.StatusWrites(), "status writes")
		assert.Zero(t, f.live.Snapshot().Reads(), "uncached reads")
		assert.Equal(t, resultWindow-time.Minute, res.RequeueAfter, "only the result window deadline")
		t.Logf("finished steady state: cached gets=%d lists=%d", cached.Gets, cached.Lists)
	})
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
