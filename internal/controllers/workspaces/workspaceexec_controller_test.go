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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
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
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1/executionretention"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	testNamespace            = "development"
	testWorkspaceName        = "coding"
	testStorageClass         = "clone-capable"
	testRuntimeRunningPhase  = "Running"
	testTrueValue            = "true"
	testAPINamespace         = "default"
	testRuntimeImage         = "workspace:test"
	testWorkspaceReadyReason = "WorkspaceReady"
	testProcessEnvSecret     = "process-env"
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

func (processRuntime *recordingProcessRuntime) Start(_ context.Context, target processruntime.Target, request processruntime.StartRequest) (processruntime.State, error) {
	processRuntime.startedTarget = target
	processRuntime.startedRequest = request

	return processRuntime.startState, nil
}

func (processRuntime *recordingProcessRuntime) Inspect(context.Context, processruntime.Target, string) (processruntime.State, error) {
	return processRuntime.inspectState, nil
}

func (processRuntime *recordingProcessRuntime) Stop(_ context.Context, target processruntime.Target, id string) (processruntime.State, error) {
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
		ctx := context.Background()

		scheme := runtime.NewScheme()
		requirements.NoError(corev1.AddToScheme(scheme), "register core API types")
		requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

		workspace := &workspacesv1alpha1.Workspace{
			Name: testWorkspaceName, Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DefaultWorkingDirectory: "/workspace/rc",
				Env: []corev1.EnvVar{
					{Name: "CI", Value: "workspace-default"},
					{Name: "WORKSPACE_ONLY", Value: testTrueValue},
				},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				RuntimePodName: testWorkspaceName,
				Conditions: []metav1.Condition{{
					Type: workspacesv1alpha1.WorkspaceConditionReady, Status: metav1.ConditionTrue, Reason: testWorkspaceReadyReason,
				}},
			},
		}
		pod := &corev1.Pod{
			Name: testWorkspaceName, Namespace: testNamespace, UID: types.UID("runtime-pod-uid"),
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name: "codex-01k2example", Namespace: testNamespace, UID: types.UID("process-uid"),
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef:    workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name},
				Command:      []string{workspaceobj.AgentTypeCodex, "implement the task"},
				TTY:          true,
				DesiredState: workspacesv1alpha1.WorkspaceExecDesiredStateRunning,
				AgentType:    workspaceobj.AgentTypeCodex,
				EnvSecretRef: &workspacesv1alpha1.LocalReference{Name: testProcessEnvSecret},
				Env:          []workspacesv1alpha1.ProcessEnvironmentVariable{{Name: "CI", Key: "CI"}},
			},
		}
		processEnvironment := &corev1.Secret{
			Name: testProcessEnvSecret, Namespace: testNamespace,
			Data: map[string][]byte{"CI": []byte(testTrueValue)},
		}
		requirements.NoError(controllerutil.SetControllerReference(process, processEnvironment, scheme), "own environment Secret")
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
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
		reconciler := &WorkspaceExecReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Runtime: runtimeClient}
		key := types.NamespacedName{Name: process.Name, Namespace: process.Namespace}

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
		assertions.Equal(workspace.Status.RuntimePodName, runtimeClient.startedTarget.Pod, "target original runtime Pod")

		persisted := new(workspacesv1alpha1.WorkspaceExec)
		requirements.NoError(kubeClient.Get(ctx, key, persisted), "get reconciled process")
		assertions.Equal(workspacesv1alpha1.WorkspaceExecPhaseRunning, persisted.Status.Phase, "publish Running")
		assertions.Equal(string(pod.UID), persisted.Status.RuntimePodUID, "bind process to original Pod UID")
		assertions.Equal(testWorkspaceName, persisted.Status.RuntimePodName, "publish runtime Pod name")
		assertions.NotNil(persisted.Status.StartedAt, "record start time")
		assertions.Equal(".rc/processes/codex-01k2example/transcript.log", persisted.Status.TranscriptPath, "publish transcript index")

		err = kubeClient.Get(ctx, types.NamespacedName{Name: processEnvironment.Name, Namespace: testNamespace}, new(corev1.Secret))
		assertions.True(apierrors.IsNotFound(err), "delete caller environment values once rc-kube owns the process")

		persistedWorkspace := new(workspacesv1alpha1.Workspace)
		requirements.NoError(kubeClient.Get(ctx, types.NamespacedName{Name: workspace.Name, Namespace: workspace.Namespace}, persistedWorkspace), "get unchanged Workspace")
		assertions.Equal("workspace-default", persistedWorkspace.Spec.Env[0].Value, "process override does not mutate Workspace defaults")
	})

	t.Run("does not start when the claimed runtime terminates", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		fixture.setPodReady(t, "claimed-runtime")
		fixture.reconcile(t)
		process := &workspacesv1alpha1.WorkspaceExec{
			Name: "claim-race", Namespace: fixture.workspace.Namespace, UID: "exec-uid", Finalizers: []string{executionFinalizer},
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: fixture.workspace.Name},
				Command:   []string{"cat"},
			},
		}
		require.NoError(t, fixture.client.Create(fixture.ctx, process))
		claimClient := interceptor.NewClient(fixture.client, interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, c client.Client, subresource string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				err := c.SubResource(subresource).Patch(ctx, obj, patch, opts...)
				if err != nil {
					return err
				}

				if execution, ok := obj.(*workspacesv1alpha1.WorkspaceExec); ok && execution.Status.Phase == workspacesv1alpha1.WorkspaceExecPhaseStarting {
					currentPod := new(corev1.Pod)

					err := c.Get(ctx, client.ObjectKeyFromObject(fixture.pod), currentPod)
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
		reconciler := &WorkspaceExecReconciler{Client: claimClient, APIReader: fixture.client, Scheme: fixture.reconciler.Scheme, Runtime: processRuntime}
		_, err := reconciler.Reconcile(fixture.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(process)})
		require.NoError(t, err)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(process), process))
		require.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseLost, process.Status.Phase)
		require.Empty(t, processRuntime.startedRequest.ID, "detect terminal UID after claiming and before starting")
	})

	t.Run("releases only its own environment Secret when terminal", func(t *testing.T) {
		t.Parallel()

		for _, test := range []struct {
			name  string
			owned bool
		}{{"Owned", true}, {"External", false}} {
			t.Run(test.name, func(t *testing.T) {
				t.Parallel()
				requirements := require.New(t)
				scheme := runtime.NewScheme()
				requirements.NoError(corev1.AddToScheme(scheme), "register core API types")
				requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

				now := metav1.Now()
				process := &workspacesv1alpha1.WorkspaceExec{
					Name: "codex-done", Namespace: testNamespace, UID: types.UID("process-uid"), Finalizers: []string{executionFinalizer},
					Spec: workspacesv1alpha1.WorkspaceExecSpec{
						TargetRef:    workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: testWorkspaceName},
						Command:      []string{workspaceobj.AgentTypeCodex},
						EnvSecretRef: &workspacesv1alpha1.LocalReference{Name: testProcessEnvSecret},
					},
					Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseSucceeded, CompletedAt: &now},
				}

				secret := &corev1.Secret{Name: testProcessEnvSecret, Namespace: testNamespace}
				if test.owned {
					requirements.NoError(controllerutil.SetControllerReference(process, secret, scheme), "own environment Secret")
				}

				kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(process).WithObjects(process, secret).Build()
				reconciler := &WorkspaceExecReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Runtime: &recordingProcessRuntime{}}

				_, err := reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(process)})
				requirements.NoError(err, "reconcile terminal process")

				err = kubeClient.Get(context.Background(), client.ObjectKeyFromObject(secret), new(corev1.Secret))
				if test.owned {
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
		scheme := runtime.NewScheme()
		requirements.NoError(corev1.AddToScheme(scheme), "register core API types")
		requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

		process := &workspacesv1alpha1.WorkspaceExec{
			Name: "codex-lost", Namespace: testNamespace, UID: types.UID("process-uid"),
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: testWorkspaceName},
				Command:   []string{workspaceobj.AgentTypeCodex}, DesiredState: workspacesv1alpha1.WorkspaceExecDesiredStateRunning,
			},
			Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning, RuntimePodName: testWorkspaceName, RuntimePodUID: "original-uid"},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(process).WithObjects(process).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
		reconciler := &WorkspaceExecReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Runtime: &recordingProcessRuntime{}}
		key := types.NamespacedName{Name: process.Name, Namespace: process.Namespace}
		_, err := reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "install WorkspaceExec finalizer")
		_, err = reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: key})
		requirements.NoError(err, "reconcile missing original runtime")

		persisted := new(workspacesv1alpha1.WorkspaceExec)
		requirements.NoError(kubeClient.Get(context.Background(), key, persisted), "get lost process")
		requirements.Equal(workspacesv1alpha1.WorkspaceExecPhaseLost, persisted.Status.Phase, "never attach a replacement runtime")
	})

	t.Run("becomes lost when its Pod terminates", func(t *testing.T) {
		t.Parallel()

		for _, phase := range []workspacesv1alpha1.WorkspaceExecPhase{workspacesv1alpha1.WorkspaceExecPhasePending, workspacesv1alpha1.WorkspaceExecPhaseStarting, workspacesv1alpha1.WorkspaceExecPhaseRunning} {
			t.Run(string(phase), func(t *testing.T) {
				t.Parallel()

				ctx := context.Background()
				scheme := runtime.NewScheme()
				require.NoError(t, corev1.AddToScheme(scheme))
				require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

				pod := &corev1.Pod{Name: "dead", Namespace: testNamespace, UID: "dead-uid", Status: corev1.PodStatus{Phase: corev1.PodSucceeded}}
				process := &workspacesv1alpha1.WorkspaceExec{
					Name: "bound", Namespace: testNamespace, UID: "process-uid", Finalizers: []string{executionFinalizer},
					Spec:   workspacesv1alpha1.WorkspaceExecSpec{TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: "unready-workspace"}},
					Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: phase, RuntimePodName: pod.Name, RuntimePodUID: string(pod.UID)},
				}
				kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(process, pod).WithObjects(process, pod).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
				processRuntime := &recordingProcessRuntime{}
				reconciler := &WorkspaceExecReconciler{Client: kubeClient, APIReader: kubeClient, Runtime: processRuntime}
				request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(process)}
				_, err := reconciler.Reconcile(ctx, request)
				require.NoError(t, err)
				require.NoError(t, kubeClient.Get(ctx, request.NamespacedName, process))
				require.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseLost, process.Status.Phase)
				require.Empty(t, processRuntime.startedRequest.ID)
				require.Nil(t, process.Status.ExitCode, "runtime exit is not a known child exit")
				// An RPC that completed after the loss observation cannot resurrect it.
				scope, scopeErr := reconcilex.NewScope(process.DeepCopy(), reconciler.kube())
				require.NoError(t, scopeErr)
				require.NoError(t, applyRuntimeState(ctx, scope, &workspaceobj.ResolvedProcessTarget{}, processruntime.State{Phase: testRuntimeRunningPhase}))
				require.NoError(t, scope.Flush(ctx))
				require.NoError(t, kubeClient.Get(ctx, request.NamespacedName, process))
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
				ctx := context.Background()
				scheme := runtime.NewScheme()
				requirements.NoError(corev1.AddToScheme(scheme), "register core API types")
				requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

				pod := &corev1.Pod{
					Name: testWorkspaceName, Namespace: testNamespace, UID: types.UID("runtime-pod-uid")}
				workspace := &workspacesv1alpha1.Workspace{Name: testWorkspaceName, Namespace: testNamespace, UID: "deleting-workspace-uid"}
				process := &workspacesv1alpha1.WorkspaceExec{
					Name: "codex-delete-" + strings.ToLower(string(phase)), Namespace: testNamespace,
					UID: types.UID("process-uid"), Finalizers: []string{executionFinalizer},
					Spec: workspacesv1alpha1.WorkspaceExecSpec{
						TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
							Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: testWorkspaceName,
						},
						Command: []string{workspaceobj.AgentTypeCodex},
					},
					Status: workspacesv1alpha1.WorkspaceExecStatus{
						Phase: phase, RuntimePodName: pod.Name, RuntimePodUID: string(pod.UID),
					},
				}
				requirements.NoError(controllerutil.SetControllerReference(workspace, process, scheme))
				kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
					WithStatusSubresource(process, pod, workspace).
					WithObjects(process, pod, workspace).
					Build()
				runtimeClient := &recordingProcessRuntime{stopState: processruntime.State{
					ID: process.Name, UID: string(process.UID), Phase: "Stopped",
				}}
				reconciler := &WorkspaceExecReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Runtime: runtimeClient}
				key := client.ObjectKeyFromObject(process)

				requirements.NoError(kubeClient.Delete(ctx, process), "request direct WorkspaceExec deletion")
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				requirements.NoError(err, "stop runtime while finalizing WorkspaceExec")
				requirements.Equal(process.Name, runtimeClient.stoppedID, "stop the UID-bound process")
				requirements.Equal(pod.Name, runtimeClient.stoppedTarget.Pod, "stop the original runtime Pod")
				requirements.True(apierrors.IsNotFound(kubeClient.Get(ctx, key, process)), "deletion waits for the stop, not for transcript cleanup")
				requirements.NoError(kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), workspace))
				requirements.NotNil(workspace.Status.LastExecutionCompletedAt)
			})
		}
	})

	t.Run("enqueues bound active executions on a runtime Pod event", func(t *testing.T) {
		t.Parallel()
		assertions := assert.New(t)
		requirements := require.New(t)
		scheme := runtime.NewScheme()
		requirements.NoError(corev1.AddToScheme(scheme), "register core API types")
		requirements.NoError(workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

		pod := &corev1.Pod{
			Name: "environment-editor", Namespace: testNamespace, UID: types.UID("replacement-pod-uid"),
			Labels: map[string]string{workspaceobj.EnvironmentManagedByLabel: "environment"}}
		running := &workspacesv1alpha1.WorkspaceExec{
			Name: "running-on-replaced-pod", Namespace: testNamespace,
			Status: workspacesv1alpha1.WorkspaceExecStatus{
				Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning, RuntimePodName: pod.Name, RuntimePodUID: "original-pod-uid",
			},
		}
		starting := &workspacesv1alpha1.WorkspaceExec{
			Name: "starting-on-runtime-pod", Namespace: testNamespace,
			Status: workspacesv1alpha1.WorkspaceExecStatus{
				Phase: workspacesv1alpha1.WorkspaceExecPhaseStarting, RuntimePodName: pod.Name, RuntimePodUID: string(pod.UID),
			},
		}
		terminal := &workspacesv1alpha1.WorkspaceExec{
			Name: "completed-on-runtime-pod", Namespace: testNamespace,
			Status: workspacesv1alpha1.WorkspaceExecStatus{
				Phase: workspacesv1alpha1.WorkspaceExecPhaseSucceeded, RuntimePodName: pod.Name, RuntimePodUID: string(pod.UID),
			},
		}
		unrelated := &workspacesv1alpha1.WorkspaceExec{
			Name: "running-elsewhere", Namespace: testNamespace,
			Status: workspacesv1alpha1.WorkspaceExecStatus{
				Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning, RuntimePodName: "another-runtime", RuntimePodUID: "another-pod-uid",
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			WithObjects(running, starting, terminal, unrelated).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionPodIndex, executionPodNames).
			Build()
		reconciler := &WorkspaceExecReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme}

		requests := reconciler.executionsForRuntimePod(context.Background(), pod)

		assertions.ElementsMatch([]reconcile.Request{
			{NamespacedName: client.ObjectKeyFromObject(running)},
			{NamespacedName: client.ObjectKeyFromObject(starting)},
		}, requests, "enqueue every active process bound to the changed runtime Pod name")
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

		ctx := context.Background()
		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme), "register core API types")
		require.NoError(t, configsv1alpha1.AddToScheme(scheme), "register config API types")
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

		workspace := &workspacesv1alpha1.Workspace{
			Name: testWorkspaceName, Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{CredentialRefs: []workspacesv1alpha1.LocalReference{{Name: credentialName}}},
		}
		credential := &configsv1alpha1.Credential{
			Name: credentialName, Namespace: testNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeProcess,
				Process: &configsv1alpha1.ProcessCredential{
					Files: []configsv1alpha1.CredentialFile{{
						DataRef: configsv1alpha1.SecretKeyReference{Name: "tool-auth-file", Key: "data"}, MountPath: mountPath,
					}},
					Envs: []configsv1alpha1.CredentialEnv{{Name: "TOOL_HOME", Value: "/home/agent/.tool"}},
				},
			},
		}
		secret := &corev1.Secret{
			Name: "tool-auth-file", Namespace: testNamespace,
			Data: map[string][]byte{"data": []byte("raw\x00credential")},
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name: "tool-process", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{CredentialRefs: []workspacesv1alpha1.LocalReference{{Name: credentialName}}},
		}
		kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace, credential, secret).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
		reconciler := &WorkspaceExecReconciler{
			Client:    kube,
			APIReader: kube,
			Scheme:    scheme,
		}

		agentHome, files, err := reconciler.resolveProcessCredentials(ctx, workspace, process)
		require.NoError(t, err)
		assert.Empty(t, agentHome)
		assert.Equal(t, []byte("raw\x00credential"), files["credentials/"+credentialName+"/files/0"])

		projection, err := reconciler.resolveCredentialProjections(ctx, testNamespace, process.Spec.CredentialRefs)
		require.NoError(t, err)
		assert.Equal(t, []processruntime.CredentialMount{{Source: "credentials/" + credentialName + "/files/0", Target: mountPath}}, projection.Mounts)
		assert.Equal(t, map[string]string{"TOOL_HOME": "/home/agent/.tool"}, projection.Environment)
		assert.Empty(t, projection.SSHConfigFragments)

		request, err := processStartRequest(ctx, process, &workspaceobj.ResolvedProcessTarget{
			Platform:              testRCPlatform(t),
			Credentials:           files,
			Mounts:                projection.Mounts,
			CredentialEnvironment: projection.Environment,
		})
		require.NoError(t, err)
		assert.Equal(t, "/home/agent/.tool", request.Environment["TOOL_HOME"])
		assert.Equal(t, projection.Mounts, request.CredentialMounts)
	})

	t.Run("projects native SSH configuration", func(t *testing.T) {
		t.Parallel()

		const credentialName = "github-ssh"

		ctx := context.Background()
		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme), "register core API types")
		require.NoError(t, configsv1alpha1.AddToScheme(scheme), "register config API types")
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme), "register Workspace API types")

		credential := &configsv1alpha1.Credential{
			Name: credentialName, Namespace: testNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeSSHPrivateKey,
				SSHPrivateKey: &configsv1alpha1.SSHPrivateKeyCredential{
					PrivateKeyRef: configsv1alpha1.SecretKeyReference{Name: credentialName, Key: "ssh-privatekey"},
					KnownHostsRef: configsv1alpha1.SecretKeyReference{Name: credentialName, Key: "known_hosts"},
					Config:        "Host github.com\n  User git\n  IdentityFile ${identityFile}\n  UserKnownHostsFile ${knownHostsFile}\n  IdentitiesOnly yes\n",
				},
			},
		}
		secret := &corev1.Secret{
			Name: credentialName, Namespace: testNamespace,
			Data: map[string][]byte{
				"ssh-privatekey": []byte("private-key"),
				"known_hosts":    []byte("github.com ssh-ed25519 host-key"),
			},
		}
		workspace := &workspacesv1alpha1.Workspace{
			Name: testWorkspaceName, Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{CredentialRefs: []workspacesv1alpha1.LocalReference{{Name: credentialName}}},
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name: "ssh-process", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{CredentialRefs: []workspacesv1alpha1.LocalReference{{Name: credentialName}}},
		}
		kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(credential, secret).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
		reconciler := &WorkspaceExecReconciler{
			Client:    kube,
			APIReader: kube,
			Scheme:    scheme,
		}

		_, files, err := reconciler.resolveProcessCredentials(ctx, workspace, process)
		require.NoError(t, err)
		assert.Equal(t, []byte("private-key"), files["credentials/"+credentialName+"/id"])
		assert.Equal(t, []byte("github.com ssh-ed25519 host-key"), files["credentials/"+credentialName+"/known_hosts"])

		projection, err := reconciler.resolveCredentialProjections(ctx, testNamespace, process.Spec.CredentialRefs)
		require.NoError(t, err)
		assert.Empty(t, projection.Mounts)
		assert.Empty(t, projection.Environment)
		assert.Equal(t, credential.Spec.SSHPrivateKey.Config, projection.SSHConfigFragments[credentialName])

		request, err := processStartRequest(ctx, process, &workspaceobj.ResolvedProcessTarget{
			Platform:    testRCPlatform(t),
			Credentials: files, SSHConfigFragments: projection.SSHConfigFragments,
		})
		require.NoError(t, err)
		assert.Equal(t, projection.SSHConfigFragments, request.SSHConfigFragments)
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
		scheme := runtime.NewScheme()
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))
		require.NoError(t, corev1.AddToScheme(scheme))

		completed := time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC)
		workspace := &workspacesv1alpha1.Workspace{Name: "result-window", Namespace: testNamespace, UID: "result-window-uid"}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name: "result-window-exec", Namespace: testNamespace, UID: "result-window-exec-uid", Finalizers: []string{executionFinalizer},
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name},
				Command:   []string{"true"},
			},
			Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseSucceeded, CompletedAt: &metav1.Time{Time: completed}},
		}
		require.NoError(t, controllerutil.SetControllerReference(workspace, process, scheme))
		kube := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace, process).WithObjects(workspace, process).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
		fakeClock := clocktesting.NewFakeClock(completed.Add(4 * time.Minute))
		r := &WorkspaceExecReconciler{Client: kube, APIReader: kube, Scheme: scheme, Clock: fakeClock}
		key := client.ObjectKeyFromObject(process)

		result, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.Equal(t, 6*time.Minute, result.RequeueAfter, "wait for the rest of the result window")
		require.NoError(t, kube.Get(ctx, key, process), "keep the record while its caller may read the result")

		fakeClock.SetTime(completed.Add(executionResultWindow))

		for range 2 {
			_, err = r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
		}

		require.True(t, apierrors.IsNotFound(kube.Get(ctx, key, new(workspacesv1alpha1.WorkspaceExec))), "delete the record once the window ends")
		require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(workspace), workspace))
		require.NotNil(t, workspace.Status.LastExecutionCompletedAt, "the finalizer keeps the idle clock")
	})

	t.Run("prunes a running supervisor hourly", func(t *testing.T) {
		t.Parallel()

		scheme := runtime.NewScheme()
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))
		require.NoError(t, corev1.AddToScheme(scheme))

		running := &corev1.Pod{
			Name: "runtime", Namespace: testNamespace, UID: "history-runtime-uid",
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		}
		pending := &corev1.Pod{
			Name: "pending", Namespace: testNamespace,
			Status: corev1.PodStatus{Phase: corev1.PodPending},
		}
		kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(running, pending).Build()
		fakeClock := clocktesting.NewFakeClock(time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC))
		pruner := &recordingHistoryPruner{}
		retention := newHistoryRetention(kube, pruner, fakeClock)
		workspace := &workspacesv1alpha1.Workspace{Name: "ws", Namespace: testNamespace, UID: "ws-uid"}

		require.Equal(t, historyPruneInterval, retention.reconcile(t.Context(), workspace, running.Name, nil))
		require.Equal(t, 1, pruner.calls)
		require.Equal(t, executionretention.Policy(nil), pruner.policies[0], "retention is on by default")

		fakeClock.Step(20 * time.Minute)
		require.Equal(t, 40*time.Minute, retention.reconcile(t.Context(), workspace, running.Name, nil))
		require.Equal(t, 1, pruner.calls, "prune at most once per interval")

		fakeClock.Step(time.Hour)

		maxEntries := int32(10)
		retention.reconcile(t.Context(), workspace, running.Name, &workspacesv1alpha1.ExecutionRetentionPolicy{MaxEntries: maxEntries})
		require.Equal(t, 2, pruner.calls)
		require.Equal(t, 10, pruner.policies[1].MaxEntries, "send the current spec")

		replacement := &corev1.Pod{
			Name: "replacement", Namespace: testNamespace, UID: "replacement-uid",
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		}
		require.NoError(t, kube.Create(t.Context(), replacement))
		retention.reconcile(t.Context(), workspace, replacement.Name, nil)
		require.Equal(t, 3, pruner.calls, "prune a replaced runtime at once")

		stopped := &workspacesv1alpha1.Workspace{Name: "stopped", Namespace: testNamespace, UID: "stopped-uid"}
		require.Zero(t, retention.reconcile(t.Context(), stopped, "", nil), "a stopped machine has nothing to prune")
		require.Zero(t, retention.reconcile(t.Context(), stopped, pending.Name, nil))
		require.Equal(t, 3, pruner.calls)
	})

	// Execution history is not the idle clock: removing the last CR must not
	// disable idle suspension for a retained Workspace.
	t.Run("keeps the Workspace idle clock when the last execution is deleted", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		scheme := runtime.NewScheme()
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))
		require.NoError(t, corev1.AddToScheme(scheme))

		completed := metav1.NewTime(time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC))
		workspace := &workspacesv1alpha1.Workspace{Name: "idle-clock", Namespace: testNamespace, UID: "idle-clock-uid"}
		process := &workspacesv1alpha1.WorkspaceExec{Name: "last-result", Namespace: testNamespace, Finalizers: []string{executionFinalizer}, Spec: workspacesv1alpha1.WorkspaceExecSpec{TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name}}, Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseSucceeded, CompletedAt: &completed}}
		require.NoError(t, controllerutil.SetControllerReference(workspace, process, scheme))
		kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace, process).WithStatusSubresource(workspace, process).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
		require.NoError(t, kube.Delete(ctx, process))
		_, err := (&WorkspaceExecReconciler{Client: kube, APIReader: kube, Scheme: scheme}).Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(process)})
		require.NoError(t, err)
		require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(workspace), workspace))
		active, hadProcesses, last, err := workspaceProcessState(ctx, kube, workspace)
		require.NoError(t, err)
		require.False(t, active)
		require.True(t, hadProcesses, "history GC must not turn a previously active target into a never-used target")
		require.NotNil(t, last, "idle clock survives execution deletion")
		require.True(t, last.Equal(&completed))
	})

	t.Run("reads WorkspaceEnvironment editor Pod read-only and starts once DraftReady is True", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))
		require.NoError(t, rbacv1.AddToScheme(scheme))
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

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
		current := environmentVolumeClaim(environment, environment.Status.CurrentVolumeClaimName, "")
		require.NoError(t, controllerutil.SetControllerReference(environment, current, scheme))
		current.Status.Phase = corev1.ClaimBound

		process := &workspacesv1alpha1.WorkspaceExec{
			Name:      "env-edit-cmd",
			Namespace: testNamespace,
			UID:       "exec-handoff-uid",
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
					Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
					Name: environment.Name,
				},
				Command:      []string{"echo", "hi"},
				DesiredState: workspacesv1alpha1.WorkspaceExecDesiredStateRunning,
			},
		}

		baseClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
			WithIndex(&workspacesv1alpha1.Workspace{}, environmentReferenceIndex, environmentReferenceNames).
			WithStatusSubresource(environment, current, process, &corev1.PersistentVolumeClaim{}, &corev1.Pod{}).
			WithObjects(environment, current, process).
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
			Config:    newTestManagerConfigStore(t),
		}
		envReconciler := &WorkspaceEnvironmentReconciler{
			Client:    baseClient,
			APIReader: baseClient,
			Scheme:    scheme,
			Config:    newTestManagerConfigStore(t),
		}
		execKey := client.ObjectKeyFromObject(process)
		envKey := client.ObjectKeyFromObject(environment)

		// Install finalizer and reconcile before DraftReady: must remain Pending/TargetNotReady without creating resources.
		_, err := execReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: execKey})
		require.NoError(t, err)
		res, err := execReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: execKey})
		require.NoError(t, err)
		assert.Equal(t, processTargetRequeueDelay, res.RequeueAfter)

		require.NoError(t, baseClient.Get(ctx, execKey, process))
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhasePending, process.Status.Phase)
		readyCond := meta.FindStatusCondition(process.Status.Conditions, workspacesv1alpha1.WorkspaceExecConditionReady)
		require.NotNil(t, readyCond)
		assert.Equal(t, reasonTargetNotReady, readyCond.Reason)
		assert.Empty(t, runtimeClient.startedRequest.ID)

		// Environment controller provisions draft PVC -> binds -> creates editor Pod -> becomes Ready.
		_, err = envReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: envKey})
		require.NoError(t, err)
		require.NoError(t, baseClient.Get(ctx, envKey, environment))
		require.NotEmpty(t, environment.Status.DraftVolumeClaimName)

		draft := new(corev1.PersistentVolumeClaim)
		require.NoError(t, baseClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: environment.Status.DraftVolumeClaimName}, draft))
		draft.Status.Phase = corev1.ClaimBound
		require.NoError(t, baseClient.Status().Update(ctx, draft))

		_, err = envReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: envKey})
		require.NoError(t, err)
		require.NoError(t, baseClient.Get(ctx, envKey, environment))
		require.NotEmpty(t, environment.Status.EditorPodName)

		// Before editor Pod is Ready, executionsForEnvironment does not enqueue.
		assert.Empty(t, execReconciler.executionsForEnvironment(ctx, environment))

		editor := new(corev1.Pod)
		require.NoError(t, baseClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: environment.Status.EditorPodName}, editor))
		editor.UID = "editor-pod-uid"
		require.NoError(t, baseClient.Update(ctx, editor))
		editor.Status.Phase = corev1.PodRunning
		editor.Status.Conditions = []corev1.PodCondition{
			{
				Type:   corev1.PodReady,
				Status: corev1.ConditionTrue,
			},
		}
		require.NoError(t, baseClient.Status().Update(ctx, editor))

		_, err = envReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: envKey})
		require.NoError(t, err)
		require.NoError(t, baseClient.Get(ctx, envKey, environment))
		require.True(t, meta.IsStatusConditionTrue(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady))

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
