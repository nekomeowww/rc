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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

const (
	testNamespace            = "development"
	testWorkspaceUID         = "workspace"
	testDraftExecName        = "draft-exec"
	testReplacementUID       = "replacement"
	testPreviousName         = "previous"
	testMissingName          = "missing"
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
	startErr       error
	starts         int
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

	processRuntime.starts++

	return processRuntime.startState, processRuntime.startErr
}

func (processRuntime *recordingProcessRuntime) Inspect(context.Context, processruntime.Target, string) (processruntime.State, error) {
	return processRuntime.inspectState, nil
}

func (processRuntime *recordingProcessRuntime) Stop(_ context.Context, target processruntime.Target, id string) (processruntime.State, error) {
	processRuntime.stoppedTarget = target
	processRuntime.stoppedID = id

	return processRuntime.stopState, nil
}

func TestWorkspaceExecReconcileStartsCommandAtReadyWorkspace(t *testing.T) {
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
}

func TestProcessCredentialProjectsFilesAndEnvsIndependently(t *testing.T) {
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
}

func TestSSHCredentialProjectsNativeConfiguration(t *testing.T) {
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
}

func testRCPlatform(t *testing.T) rcplatform.Runtime {
	t.Helper()

	platform, err := rcplatform.Resolve(rcplatform.Target{})
	require.NoError(t, err)

	return platform
}

func TestTerminalWorkspaceExecReleasesOnlyItsOwnEnvironmentSecret(t *testing.T) {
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
}

func TestRunningWorkspaceExecBecomesLostWhenOriginalPodDisappears(t *testing.T) {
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
}

func TestRuntimePodEventEnqueuesBoundActiveWorkspaceExecs(t *testing.T) {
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
}

func TestDeletingActiveWorkspaceExecStopsOriginalRuntimeBeforeRemovingFinalizer(t *testing.T) {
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
}

func TestWorkspaceExecStartRecovery(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		replace bool
		remove  bool
		phase   workspacesv1alpha1.WorkspaceExecPhase
	}{
		{name: "retries the same execution identity on the original runtime", phase: workspacesv1alpha1.WorkspaceExecPhaseRunning},
		{name: "rejects a replacement with the same Pod name", replace: true, phase: workspacesv1alpha1.WorkspaceExecPhaseLost},
		{name: "waits without replay when the target disappears", remove: true, phase: workspacesv1alpha1.WorkspaceExecPhasePending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			require := require.New(t)
			assert := assert.New(t)
			workspace, pod := runningWorkspace("claimed", time.Now())
			workspace.UID = "owner"
			pod.UID = "original"
			process := &workspacesv1alpha1.WorkspaceExec{
				Name:       "execute",
				Namespace:  workspace.Namespace,
				UID:        "command",
				Finalizers: []string{executionFinalizer},
				Spec: workspacesv1alpha1.WorkspaceExecSpec{
					TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name},
					Command:   []string{testTrueValue},
				},
			}
			kube := newRetentionTestClient(t, workspace, pod, process)
			runtimeClient := &recordingProcessRuntime{
				startErr:   context.DeadlineExceeded,
				startState: processruntime.State{Phase: testRuntimeRunningPhase},
			}
			r := &WorkspaceExecReconciler{Client: kube, APIReader: kube, Scheme: kube.Scheme(), Runtime: runtimeClient}
			req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(process)}
			_, err := r.Reconcile(ctx, req)
			require.ErrorIs(err, context.DeadlineExceeded)
			require.NoError(kube.Get(ctx, req.NamespacedName, process))
			require.Equal(string(pod.UID), process.Status.RuntimePodUID)
			require.Equal(workspacesv1alpha1.WorkspaceExecPhaseStarting, process.Status.Phase)
			require.Equal(string(process.UID), runtimeClient.startedRequest.UID)
			runtimeClient.startErr = nil

			switch {
			case tc.replace:
				require.NoError(kube.Delete(ctx, pod))
				pod.ResourceVersion = ""
				pod.UID = testReplacementUID
				require.NoError(kube.Create(ctx, pod))
			case tc.remove:
				require.NoError(kube.Get(ctx, client.ObjectKeyFromObject(workspace), workspace))
				workspace.Finalizers = nil
				require.NoError(kube.Update(ctx, workspace))
				require.NoError(kube.Delete(ctx, workspace))
			}

			result, err := r.Reconcile(ctx, req)
			require.NoError(err)
			require.NoError(kube.Get(ctx, req.NamespacedName, process))
			assert.Equal(tc.phase, process.Status.Phase)
			assert.Equal("original", process.Status.RuntimePodUID)
			if tc.replace || tc.remove {
				assert.Equal(1, runtimeClient.starts)
			} else {
				assert.Equal(2, runtimeClient.starts)
				assert.Equal(string(process.UID), runtimeClient.startedRequest.UID)
			}
			if tc.remove {
				assert.Positive(result.RequeueAfter)
			}
		})
	}
}
