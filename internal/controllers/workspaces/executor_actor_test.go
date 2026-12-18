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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyv1 "github.com/nekomeowww/rc/apis/sdk/go/needy/v1"
	needycontroller "github.com/nekomeowww/rc/internal/controllers/needy"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/needy"
)

const (
	testLeasedWorkspaceUID = "leased-workspace-uid"
	testLeaseActorName     = "lease-owner"
)

type executorDaemon struct {
	connected bool
	run       needy.Run
	created   int
}

func (d *executorDaemon) Dial(context.Context, string, string) (needy.Daemon, error) { return d, nil }
func (*executorDaemon) Close() error                                                 { return nil }
func (*executorDaemon) CheckPlacement(context.Context, string) error                 { return nil }
func (*executorDaemon) IsActorRunnerConnected(context.Context, string) (bool, error) {
	return true, nil
}
func (d *executorDaemon) IsExecutorRunnerConnected(context.Context, string) (bool, error) {
	return d.connected, nil
}
func (*executorDaemon) MintRunnerCredential(_ context.Context, name string, _ time.Duration) (string, error) {
	return "needy-runner." + name + ".token", nil
}
func (*executorDaemon) RevokeRunnerCredential(context.Context, string) error { return nil }
func (*executorDaemon) StopRun(context.Context, string, time.Duration) error { return nil }
func (d *executorDaemon) CreateRun(context.Context, needy.RunSpec) (needy.Run, error) {
	d.created++
	d.run = needy.Run{ID: "run", State: needyv1.RunState_RUN_STATE_RUNNING}

	return d.run, nil
}
func (d *executorDaemon) GetRun(context.Context, string) (needy.Run, error) {
	if d.run.ID == "" {
		return needy.Run{}, needy.ErrNotFound
	}

	return d.run, nil
}

// ROOT CAUSE:
// Actor and namespace controllers read static flags while Workspaces read the
// ConfigMap, and Actor bindings neither woke compute nor retained executor use.
// One shared Store and a lifecycle-owned lease now coordinate all three paths.
func TestActorExecutorLifecycle(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, appsv1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	workspace, pod := runningWorkspace("executor", now.Add(-2*time.Hour))
	workspace.UID = testLeasedWorkspaceUID
	workspace.Spec.Needy = &workspacesv1alpha1.WorkspaceNeedy{Executor: &workspacesv1alpha1.WorkspaceNeedyExecutor{}}
	workspace.Spec.IdleTimeout = &metav1.Duration{Duration: time.Minute}
	actor := &workspacesv1alpha1.Actor{
		Name:              testLeaseActorName,
		Namespace:         workspace.Namespace,
		UID:               "0123abcd-89ab-cdef-0123-456789abcdef",
		CreationTimestamp: metav1.NewTime(now),
		Spec: workspacesv1alpha1.ActorSpec{
			Profile:   workspacesv1alpha1.ActorProfile{Inline: "actor:\n  driver: linux-firecracker\n  command: [echo, smoke]\nexecutors:\n  dev-binding:\n    driver: native\ncommands:\n  - match: 'echo **'\n    to: dev-binding\n"},
			Executors: []workspacesv1alpha1.ActorExecutor{{Name: "dev-binding", WorkspaceRef: &corev1.LocalObjectReference{Name: workspace.Name}}},
		},
	}
	kube := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(workspace, actor, pod, &appsv1.Deployment{}).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).
		WithObjects(workspace, pod, actor).Build()
	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte("needy:\n  image: registry.example.com/needy:1\n  kvmResource: example.com/kvm\n"), "1")
	require.NoError(t, err)

	namespace := needycontroller.NewReconciler(
		kube,
		scheme,
		needycontroller.Config{},
		needycontroller.WithManagerConfig(store),
	)
	_, err = namespace.Reconcile(ctx, reconcile.Request{Namespace: workspace.Namespace, Name: "needy-daemon"})
	require.NoError(t, err)

	var deployment appsv1.Deployment
	require.NoError(t, kube.Get(ctx, client.ObjectKey{Namespace: workspace.Namespace, Name: "needy-daemon"}, &deployment))
	assert.Equal(t, store.Current().Config.Needy.Image, deployment.Spec.Template.Spec.Containers[0].Image)
	deployment.Status.AvailableReplicas = 1
	require.NoError(t, kube.Status().Update(ctx, &deployment))

	workspaceRec := &WorkspaceReconciler{Config: store}
	cfg := workspaceRec.resolveManagerConfig(ctx, workspace)
	assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Image, cfg.Effective.Needy.Image)

	services, _, reason, _ := compileWorkspaceServices(workspace)
	require.Empty(t, reason)
	require.Len(t, services, 1)
	assert.Equal(t, needyExecutorServiceName, services[0].Name)

	retention := &WorkspaceRetentionReconciler{Client: kube, APIReader: kube, Clock: clocktesting.NewFakeClock(now)}
	wsRequest := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)}
	_, err = retention.Reconcile(ctx, wsRequest)
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, wsRequest.NamespacedName, workspace))
	require.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, workspace.Spec.DesiredState)
	// The fake client does not increment generation on the spec transition.
	workspace.Generation++
	require.NoError(t, kube.Update(ctx, workspace))

	daemon := &executorDaemon{}
	actorRec := needycontroller.NewActorReconciler(
		kube,
		scheme,
		needycontroller.Config{},
		needycontroller.WithActorAPIReader(kube),
		needycontroller.WithActorManagerConfig(store),
		needycontroller.WithActorDialer(daemon),
		needycontroller.WithActorClock(func() time.Time { return now }),
	)
	actorRequest := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(actor)}
	_, err = actorRec.Reconcile(ctx, actorRequest)
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, actorRequest.NamespacedName, actor))
	assert.Equal(t, "WaitingForExecutor", actor.Status.Conditions[0].Reason)
	assert.Zero(t, daemon.created)

	_, err = retention.Reconcile(ctx, wsRequest)
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, wsRequest.NamespacedName, workspace))
	assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, workspace.Spec.DesiredState)
	// Publish readiness for the resumed spec, as the Workspace controller does.
	workspace.Status.Conditions[0].ObservedGeneration = workspace.Generation
	require.NoError(t, kube.Status().Update(ctx, workspace))

	_, err = actorRec.Reconcile(ctx, actorRequest)
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, actorRequest.NamespacedName, actor))
	assert.Equal(t, "ExecutorWarming", actor.Status.Conditions[0].Reason)

	daemon.connected = true
	_, err = actorRec.Reconcile(ctx, actorRequest)
	require.NoError(t, err)
	assert.Equal(t, 1, daemon.created)
	// A reasoning turn produces no executor traffic. Renew before the short
	// lease expires and verify retention still ignores an already-due idle clock.
	now = now.Add(40 * time.Second)
	_, err = actorRec.Reconcile(ctx, actorRequest)
	require.NoError(t, err)

	retention.Clock = clocktesting.NewFakeClock(now)
	_, err = retention.Reconcile(ctx, wsRequest)
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, wsRequest.NamespacedName, workspace))
	assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, workspace.Spec.DesiredState)

	daemon.run.State = needyv1.RunState_RUN_STATE_FINISHED
	daemon.run.ExitCode = new(int32(0))
	_, err = actorRec.Reconcile(ctx, actorRequest)
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, actorRequest.NamespacedName, actor))
	assert.Equal(t, workspacesv1alpha1.ActorPhaseSucceeded, actor.Status.Phase)

	_, err = retention.Reconcile(ctx, wsRequest)
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, wsRequest.NamespacedName, workspace))
	assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, workspace.Spec.DesiredState, "completion restores normal idle policy")
}
