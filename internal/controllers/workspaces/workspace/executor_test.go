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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyv1 "github.com/nekomeowww/rc/apis/sdk/go/needy/v1"
	actorctrl "github.com/nekomeowww/rc/internal/controllers/needy/actor"
	daemonctrl "github.com/nekomeowww/rc/internal/controllers/needy/daemon"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspacesmodel "github.com/nekomeowww/rc/internal/models/workspaces"
	"github.com/nekomeowww/rc/internal/needypod"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/needy"
)

const testDeletingWorkspace = "workspace deletes"

// ROOT CAUSE:
// Executor activity touched the idle clock only during tool calls. Reasoning
// between calls could suspend a bound Workspace. Per-Actor leases now keep
// idle compute awake without overriding owner suspension or maximum run.
func TestExecutorLeases(t *testing.T) {
	t.Parallel()

	for _, scenario := range []string{"release", "expiry", "owner disappears", "owner completes", "owner deletes", "owner replaced", "manual suspend", "maximum run", testDeletingWorkspace} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
			workspace, pod := runningWorkspace("executor", now.Add(-2*time.Hour))
			workspace.UID = testLeasedWorkspaceUID
			workspace.Spec.IdleTimeout = &metav1.Duration{Duration: time.Minute}
			workspace.Spec.Needy = &workspacesv1alpha1.WorkspaceNeedy{Executor: &workspacesv1alpha1.WorkspaceNeedyExecutor{}}
			actors := []*workspacesv1alpha1.Actor{
				{Name: "first-actor", Namespace: workspace.Namespace, UID: "first-uid"},
				{Name: "second", Namespace: workspace.Namespace, UID: "second-uid"},
			}
			kube := newRetentionTestClient(t, workspace, pod, actors[0], actors[1], executorSecret(workspace))
			rec := withRetentionDefaults(t, &WorkspaceReconciler{Client: kube, APIReader: kube, Clock: clocktesting.NewFakeClock(now)})
			key := client.ObjectKeyFromObject(workspace)
			reconcileWorkspace := func() {
				t.Helper()

				_, err := rec.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)
				require.NoError(t, kube.Get(ctx, key, workspace))
			}

			session := reconcilex.NewSession(ctx, reconcilex.NewKube(kube, reconcilex.WithLiveReader(kube)))

			for _, actor := range actors {
				admitted, err := workspacesmodel.AcquireExecutorLease(session, workspace, actor, now, now.Add(time.Hour))
				require.NoError(t, err)
				require.True(t, admitted)
			}

			reconcileWorkspace()
			assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, workspace.Spec.DesiredState)
			assert.Nil(t, workspace.Status.Lifecycle.IdleSuspendAt)
			assert.Zero(t, workspace.Status.Lifecycle.ActiveExecutions, "leases do not invent WorkspaceExecs")
			require.NoError(t, workspacesmodel.ReleaseExecutorLease(session, key, actors[0].UID))
			reconcileWorkspace()
			assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, workspace.Spec.DesiredState, "one Actor cannot release another Actor's use")

			switch scenario {
			case "release":
				require.NoError(t, workspacesmodel.ReleaseExecutorLease(session, key, actors[1].UID))
			case "expiry":
				rec.Clock = clocktesting.NewFakeClock(now.Add(workspacesmodel.LeaseDuration + time.Second))
			case "owner disappears":
				require.NoError(t, kube.Delete(ctx, actors[1]))
			case "owner completes":
				actors[1].Status.Phase = workspacesv1alpha1.ActorPhaseSucceeded
				require.NoError(t, kube.Status().Update(ctx, actors[1]))
			case "owner deletes":
				actors[1].Finalizers = []string{"example.com/finalizer"}
				require.NoError(t, kube.Update(ctx, actors[1]))
				require.NoError(t, kube.Delete(ctx, actors[1]))
			case "owner replaced":
				require.NoError(t, kube.Delete(ctx, actors[1]))
				replacement := &workspacesv1alpha1.Actor{Name: actors[1].Name, Namespace: actors[1].Namespace, UID: "replacement-uid"}
				require.NoError(t, kube.Create(ctx, replacement))
			case "manual suspend":
				workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
				require.NoError(t, kube.Update(ctx, workspace))
			case "maximum run":
				workspace.Spec.MaxRunDuration = &metav1.Duration{Duration: time.Minute}
				require.NoError(t, kube.Update(ctx, workspace))
			case testDeletingWorkspace:
				require.NoError(t, kube.Delete(ctx, workspace))
			}

			reconcileWorkspace()

			if scenario == testDeletingWorkspace {
				assert.NotNil(t, workspace.DeletionTimestamp)
			} else {
				assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, workspace.Spec.DesiredState)
			}
		})
	}
}

func TestExecutorWake(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	for _, ownerEdited := range []bool{false, true} {
		t.Run(map[bool]string{false: "wakes only automatic idle suspension", true: "respects a later owner spec edit"}[ownerEdited], func(t *testing.T) {
			t.Parallel()

			workspace, pod := runningWorkspace("executor", now.Add(-2*time.Hour))
			workspace.UID = types.UID("executor-uid")
			workspace.Generation = 1
			workspace.Spec.Needy = &workspacesv1alpha1.WorkspaceNeedy{Executor: &workspacesv1alpha1.WorkspaceNeedyExecutor{}}
			workspace.Spec.IdleTimeout = &metav1.Duration{Duration: time.Minute}
			actor := &workspacesv1alpha1.Actor{Name: testLeaseActorName, Namespace: workspace.Namespace, UID: "actor-uid"}
			kube := newRetentionTestClient(t, workspace, pod, actor, executorSecret(workspace))
			rec := withRetentionDefaults(t, &WorkspaceReconciler{Client: kube, APIReader: kube, Clock: clocktesting.NewFakeClock(now)})
			request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)}
			_, err := rec.Reconcile(ctx, request)
			require.NoError(t, err)
			require.NoError(t, kube.Get(ctx, request.NamespacedName, workspace))
			// Match the generation the real API assigns to automatic suspension.
			// The fake client does not implement generation updates.
			workspace.Generation++
			require.NoError(t, kube.Update(ctx, workspace))
			require.True(t, workspacesmodel.CanWakeExecutor(workspace))

			if ownerEdited {
				workspace.Generation++ // The fake client does not implement API generation.
				require.NoError(t, kube.Update(ctx, workspace))
			}

			session := reconcilex.NewSession(ctx, reconcilex.NewKube(kube, reconcilex.WithLiveReader(kube)))
			admitted, err := workspacesmodel.AcquireExecutorLease(session, workspace, actor, now, now.Add(time.Hour))
			require.NoError(t, err)
			assert.Equal(t, !ownerEdited, admitted)

			_, err = rec.Reconcile(ctx, request)
			require.NoError(t, err)
			require.NoError(t, kube.Get(ctx, request.NamespacedName, workspace))

			expected := workspacesv1alpha1.WorkspaceDesiredStateRunning
			if ownerEdited {
				expected = workspacesv1alpha1.WorkspaceDesiredStateSuspended
			}

			assert.Equal(t, expected, workspace.Spec.DesiredState)
		})
	}
}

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

func (*executorDaemon) Close() error { return nil }

func (*executorDaemon) CheckPlacement(context.Context, string) error { return nil }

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
	scheme := newTestScheme(t)

	workspace, _ := runningWorkspace("executor", now.Add(-2*time.Hour))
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
		WithStatusSubresource(workspace, actor, &corev1.Pod{}, &corev1.PersistentVolumeClaim{}, &appsv1.Deployment{}).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).
		WithObjects(workspace, actor, executorSecret(workspace)).Build()
	startReadyRuntimes(t, kube, workspace)

	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte("needy:\n  image: registry.example.com/needy:1\n  kvmResource: example.com/kvm\n"), "1")
	require.NoError(t, err)

	namespace := daemonctrl.NewReconciler(
		kube,
		scheme,
		needypod.Config{},
		daemonctrl.WithManagerConfig(store),
	)
	_, err = namespace.Reconcile(ctx, reconcile.Request{Namespace: workspace.Namespace, Name: "needy-daemon"})
	require.NoError(t, err)

	var deployment appsv1.Deployment
	require.NoError(t, kube.Get(ctx, client.ObjectKey{Namespace: workspace.Namespace, Name: "needy-daemon"}, &deployment))
	assert.Equal(t, store.Current().Config.Needy.Image, deployment.Spec.Template.Spec.Containers[0].Image)
	deployment.Status.AvailableReplicas = 1
	require.NoError(t, kube.Status().Update(ctx, &deployment))

	workspaceRec := &WorkspaceReconciler{Config: store}
	cfg := resolveTestWorkspaceConfig(t, workspaceRec, ctx, workspace)
	assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Image, cfg.Effective.Needy.Image)

	services, _, reason, _ := workspaceobj.CompileWorkspaceServices(workspace)
	require.Empty(t, reason)
	require.Len(t, services, 1)
	assert.Equal(t, workspaceobj.NeedyExecutorServiceName, services[0].Name)

	retention := withRetentionDefaults(t, &WorkspaceReconciler{Client: kube, APIReader: kube, Clock: clocktesting.NewFakeClock(now)})
	wsRequest := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)}
	_, err = retention.Reconcile(ctx, wsRequest)
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, wsRequest.NamespacedName, workspace))
	require.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, workspace.Spec.DesiredState)
	// The fake client does not increment generation on the spec transition.
	workspace.Generation++
	require.NoError(t, kube.Update(ctx, workspace))

	daemon := &executorDaemon{}
	actorRec := actorctrl.NewReconciler(
		kube,
		scheme,
		needypod.Config{},
		actorctrl.WithAPIReader(kube),
		actorctrl.WithManagerConfig(store),
		actorctrl.WithDialer(daemon),
		actorctrl.WithClock(func() time.Time { return now }),
	)
	actorRequest := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(actor)}
	_, err = actorRec.Reconcile(ctx, actorRequest)
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, actorRequest.NamespacedName, actor))
	assert.Equal(t, "WaitingForExecutor", meta.FindStatusCondition(actor.Status.Conditions, workspacesv1alpha1.ActorConditionReady).Reason)
	assert.Zero(t, daemon.created)

	_, err = retention.Reconcile(ctx, wsRequest)
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, wsRequest.NamespacedName, workspace))
	assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, workspace.Spec.DesiredState)
	require.True(t, meta.IsStatusConditionTrue(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady), "the wake keeps the running runtime")

	_, err = actorRec.Reconcile(ctx, actorRequest)
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, actorRequest.NamespacedName, actor))
	assert.Equal(t, "ExecutorWarming", meta.FindStatusCondition(actor.Status.Conditions, workspacesv1alpha1.ActorConditionReady).Reason)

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

func TestWorkspaceNeedyExecutorService(t *testing.T) {
	t.Parallel()

	workspace := serviceWorkspace()
	workspace.Spec.Needy = &workspacesv1alpha1.WorkspaceNeedy{Executor: &workspacesv1alpha1.WorkspaceNeedyExecutor{}}
	services, environment, reason, _ := workspaceobj.CompileWorkspaceServices(workspace)
	require.Empty(t, reason)
	require.Len(t, services, 2)
	service := services[1]
	assert.Equal(t, workspaceobj.NeedyExecutorServiceName, service.Name)
	assert.Equal(t, "/opt/needy/bin/needy runner serve --address tcp://needy-daemon."+testNamespace+".svc:7400 "+
		"--name ws-"+workspace.Name+" "+
		"--credential-env "+workspaceobj.NeedyCredentialVariable+" --roles executor --activity-hook /opt/rc/bin/rc-kube process touch",
		strings.Join(service.Command, " "))

	var credential *corev1.EnvVar

	for i := range environment {
		if source := environment[i].ValueFrom; source != nil && source.SecretKeyRef != nil && source.SecretKeyRef.Name == workspace.Name+"-needy-runner" {
			credential = &environment[i]
		}
	}

	require.NotNil(t, credential)
	assert.Equal(t, needypod.CredentialKey, credential.ValueFrom.SecretKeyRef.Key)

	workspace.Spec.Services[0].Name = workspaceobj.NeedyExecutorServiceName
	_, _, reason, _ = workspaceobj.CompileWorkspaceServices(workspace) //nolint:dogsled // test only inspects failure reason
	assert.Equal(t, workspaceobj.ReasonInvalidServiceEnvironment, reason)
}

// executorSecret is the executor runner credential the needy namespace
// controller creates for an executor Workspace.
func executorSecret(workspace *workspacesv1alpha1.Workspace) *corev1.Secret {
	return &corev1.Secret{
		Name:      needypod.ExecutorSecretName(workspace.Name),
		Namespace: workspace.Namespace,
	}
}
