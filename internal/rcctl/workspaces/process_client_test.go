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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/k8s/podexec"
	workspacesmodel "github.com/nekomeowww/rc/internal/models/workspaces"
)

func TestResultErrorRejectsEveryNonSuccessTerminalPhase(t *testing.T) {
	t.Parallel()

	for _, phase := range []workspacesv1alpha1.WorkspaceExecPhase{
		workspacesv1alpha1.WorkspaceExecPhaseFailed,
		workspacesv1alpha1.WorkspaceExecPhaseStopped,
		workspacesv1alpha1.WorkspaceExecPhaseLost,
	} {
		process := &workspacesv1alpha1.WorkspaceExec{Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: phase}}
		require.Error(t, ResultError(process), "phase %s must fail a foreground command", phase)
	}

	require.NoError(t, ResultError(&workspacesv1alpha1.WorkspaceExec{Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseSucceeded}}))
}

func TestProcessClientRejectsDeletingOrFencedOwnerBeforeCreatingResources(t *testing.T) {
	t.Parallel()

	for _, deleting := range []bool{false, true} {
		t.Run(strconv.FormatBool(deleting), func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

			workspace := &workspacesv1alpha1.Workspace{Name: "owner", Namespace: "development", UID: "owner-uid"}

			if deleting {
				stamp := metav1.Now()
				workspace.DeletionTimestamp = &stamp
				workspace.Finalizers = []string{"test-delete-protection"}
			} else {
				workspace.Status.ExecutionAdmissionClosed = true
			}

			kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace).Build()
			processClient := &ProcessClient{Kube: kubeClient}
			_, err := processClient.Start(ctx, ProcessStartRequest{Namespace: workspace.Namespace, Target: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name}, Command: []string{"true"}, Environment: map[string]string{"ADMISSION_TEST": "fixture"}})
			require.ErrorIs(t, err, workspacesmodel.ErrAdmissionClosed)

			processes := new(workspacesv1alpha1.WorkspaceExecList)
			require.NoError(t, kubeClient.List(ctx, processes))
			require.Empty(t, processes.Items)

			secrets := new(corev1.SecretList)
			require.NoError(t, kubeClient.List(ctx, secrets))
			require.Empty(t, secrets.Items)
		})
	}
}

func TestProcessClientStart(t *testing.T) {
	t.Parallel()

	t.Run("labels the environment Secret for the manager Secret cache", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

		workspace := &workspacesv1alpha1.Workspace{Name: "owner", Namespace: "development", UID: "owner-uid"}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(workspace).Build()
		processClient := &ProcessClient{Kube: kubeClient}

		_, err := processClient.Start(ctx, ProcessStartRequest{
			Namespace: workspace.Namespace,
			Target: workspacesv1alpha1.WorkspaceExecTargetReference{
				Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
				Name: workspace.Name,
			},
			Command: []string{
				"env",
			},
			Environment: map[string]string{
				"EXAMPLE_VARIABLE": "value",
			},
		})
		require.NoError(t, err)

		secrets := new(corev1.SecretList)
		require.NoError(t, kubeClient.List(ctx, secrets))
		require.Len(t, secrets.Items, 1)
		require.Equal(t, "workspaceexec", secrets.Items[0].Labels[metadata.LabelSecretConsumer])
	})
}

type partialLogExecutor struct{}

func (partialLogExecutor) Exec(_ context.Context, _ processruntime.Target, _ []string, _ io.Reader, output io.Writer, errorOutput io.Writer, _ bool) error {
	_, _ = io.WriteString(output, "partial")
	_, _ = io.WriteString(errorOutput, "rc-kube: error: truncated")

	return errors.New("command terminated with exit code 2")
}

func TestLogsNeverFallBackAfterALiveRead(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	pod := &corev1.Pod{Name: "runtime", Namespace: testInventoryNamespace, UID: "runtime-uid"}
	process := &workspacesv1alpha1.WorkspaceExec{
		Name: "flood", Namespace: testInventoryNamespace,
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: testInventoryWorkspace},
		},
		Status: workspacesv1alpha1.WorkspaceExecStatus{RuntimePodName: pod.Name, RuntimePodUID: string(pod.UID)},
	}
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pod).Build()
	processes := &ProcessClient{Kube: kube, Runtime: podexec.NewKubeRuntime(partialLogExecutor{}), Config: &rest.Config{}}

	var output, errorOutput bytes.Buffer

	require.Error(t, processes.Logs(t.Context(), process, &output, &errorOutput), "return the live read's failure")
	require.Equal(t, "partial", output.String(), "write the live output once, never followed by an offline copy")
	require.Equal(t, "rc-kube: error: truncated", errorOutput.String(), "keep bridge errors off the output")

	pods := new(corev1.PodList)
	require.NoError(t, kube.List(t.Context(), pods))
	require.Len(t, pods.Items, 1, "create no offline reader Pod")
}

type stateExecutor struct{ state processruntime.State }

func (executor stateExecutor) Exec(_ context.Context, _ processruntime.Target, _ []string, _ io.Reader, output io.Writer, _ io.Writer, _ bool) error {
	return json.NewEncoder(output).Encode(executor.state)
}

func TestRuntimeResultReadsTheSupervisor(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	pod := &corev1.Pod{Name: "runtime", Namespace: testInventoryNamespace, UID: "runtime-uid"}
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pod).Build()
	process := &workspacesv1alpha1.WorkspaceExec{
		Name: "job", Namespace: testInventoryNamespace,
		Status: workspacesv1alpha1.WorkspaceExecStatus{RuntimePodName: pod.Name, RuntimePodUID: string(pod.UID)},
	}

	zero, five := int32(0), int32(5)
	for name, test := range map[string]struct {
		state processruntime.State
		known bool
		code  int32
	}{
		"Succeeded":            {state: processruntime.State{Phase: supervisorPhaseExited, ExitCode: &zero}, known: true},
		"Failed":               {state: processruntime.State{Phase: supervisorPhaseExited, ExitCode: &five}, known: true, code: 5},
		supervisorPhaseStopped: {state: processruntime.State{Phase: supervisorPhaseStopped}, known: true},
		supervisorPhaseRunning: {state: processruntime.State{Phase: supervisorPhaseRunning}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			processes := &ProcessClient{Kube: kube, Runtime: podexec.NewKubeRuntime(stateExecutor{state: test.state})}
			known, result := processes.RuntimeResult(t.Context(), process)
			require.Equal(t, test.known, known)

			if test.code != 0 {
				var exit *ProcessExitError

				require.ErrorAs(t, result, &exit)
				assert.Equal(t, test.code, exit.Code)
			}

			if name == "Succeeded" || name == supervisorPhaseRunning {
				assert.NoError(t, result)
			}
		})
	}

	replaced := process.DeepCopy()
	replaced.Status.RuntimePodUID = "other-uid"
	processes := &ProcessClient{Kube: kube, Runtime: podexec.NewKubeRuntime(stateExecutor{state: processruntime.State{Phase: supervisorPhaseExited, ExitCode: &zero}})}
	known, _ := processes.RuntimeResult(t.Context(), replaced)
	assert.False(t, known, "never report a result from a replacement runtime")
}
