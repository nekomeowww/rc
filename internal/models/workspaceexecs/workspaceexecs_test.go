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

package workspaceexecs_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

func TestWorkspaceExecs(t *testing.T) {
	t.Parallel()

	const (
		testNamespace = "default"
		targetName    = "shared"
	)

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	ws := &workspacesv1alpha1.Workspace{Name: targetName, Namespace: testNamespace}
	pod := &corev1.Pod{Name: targetName, Namespace: testNamespace, UID: "pod-uid-1"}

	wsActive := &workspacesv1alpha1.WorkspaceExec{
		Name:      "exec-active",
		Namespace: testNamespace,
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
				Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
				Name: targetName,
			},
		},
		Status: workspacesv1alpha1.WorkspaceExecStatus{
			Phase:          workspacesv1alpha1.WorkspaceExecPhaseRunning,
			RuntimePodName: pod.Name,
			RuntimePodUID:  string(pod.UID),
		},
	}
	wsDone := &workspacesv1alpha1.WorkspaceExec{
		Name:      "exec-done",
		Namespace: testNamespace,
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
				Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace,
				Name: targetName,
			},
		},
		Status: workspacesv1alpha1.WorkspaceExecStatus{
			Phase:          workspacesv1alpha1.WorkspaceExecPhaseSucceeded,
			RuntimePodName: pod.Name,
			RuntimePodUID:  string(pod.UID),
		},
	}
	envExec := &workspacesv1alpha1.WorkspaceExec{
		Name:      "exec-env",
		Namespace: testNamespace,
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{
				Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
				Name: targetName,
			},
		},
		Status: workspacesv1alpha1.WorkspaceExecStatus{
			Phase: workspacesv1alpha1.WorkspaceExecPhasePending,
		},
	}

	kubeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, func(obj client.Object) []string {
			exec := obj.(*workspacesv1alpha1.WorkspaceExec)
			if exec.Spec.TargetRef.Name == "" {
				return nil
			}

			return []string{exec.Spec.TargetRef.Name}
		}).
		WithObjects(wsActive, wsDone, envExec).
		Build()

	session := reconcilex.NewSession(t.Context(), reconcilex.NewKube(kubeClient))

	wsItems, err := workspaceexecs.FindManyInWorkspace(session, ws)
	require.NoError(t, err)
	require.Len(t, wsItems, 2)
	assert.True(t, workspaceexecs.HasActive(wsItems))
	assert.True(t, workspaceexecs.HasActiveOnPod(wsItems, pod))
	assert.False(t, workspaceexecs.HasActiveOnPod(wsItems, &corev1.Pod{Name: pod.Name, UID: "other-uid"}))

	liveItems, err := workspaceexecs.FindManyLiveInWorkspace(session, ws)
	require.NoError(t, err)
	require.Len(t, liveItems, 2)

	envItems, err := workspaceexecs.FindManyInEnvironment(session, testNamespace, targetName)
	require.NoError(t, err)
	require.Len(t, envItems, 1)
	assert.Equal(t, envExec.Name, envItems[0].Name)
	assert.True(t, workspaceexecs.HasActive(envItems))
}
