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

package actorctrl

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/yaml"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyv1 "github.com/nekomeowww/rc/apis/sdk/go/needy/v1"
	needyobj "github.com/nekomeowww/rc/internal/objects/workspaces/needy"
	"github.com/nekomeowww/rc/pkg/needy"
)

func TestActorExecutorConfiguration(t *testing.T) {
	t.Parallel()

	plain := executorWorkspace()
	plain.Spec.Needy = nil
	harness := newActorHarness(t, plain, daemonClientSecret(), availableDaemon())
	harness.reconcile()

	actor := harness.actor()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseFailed, actor.Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonExecutorNotReady, readyReason(actor))
	assert.Empty(t, harness.daemon.minted)
}

func TestActorRunsWithEndpointBridgePod(t *testing.T) {
	t.Parallel()

	actorEnvSecret := &corev1.Secret{
		Name:      "actor-env",
		Namespace: testNamespace,
		Data:      map[string][]byte{"model-key": []byte("actor-only-key")},
	}

	harness := newActorHarness(t, daemonClientSecret(), availableDaemon(), actorEnvSecret)
	actor := harness.actor()
	actor.Spec.Profile.Inline = testBridgeProfile
	actor.Spec.Env = []corev1.EnvVar{
		{
			Name: "MODEL_API_KEY",
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					Name: "actor-env",
					Key:  "model-key",
				},
			},
		},
	}
	actor.Spec.Executors = []workspacesv1alpha1.ActorExecutor{
		{
			Name: testBridgeExec,
			Endpoint: &workspacesv1alpha1.ActorExecutorEndpoint{
				Image:   testBridgeImage,
				Command: []string{"bridge-cli"},
				Args:    []string{"device", "bridge", "--listen", "0.0.0.0:7788"},
				Env: []corev1.EnvVar{
					{Name: "BRIDGE_RELAY_URL", Value: "wss://gateway.example.invalid"},
					{
						Name: "BRIDGE_CLIENT_TOKEN",
						ValueFrom: &corev1.EnvVarSource{
							SecretKeyRef: &corev1.SecretKeySelector{
								Name: "bridge-creds",
								Key:  "client-token",
							},
						},
					},
					{
						Name: "BRIDGE_SESSION_TOKEN",
						ValueFrom: &corev1.EnvVarSource{
							SecretKeyRef: &corev1.SecretKeySelector{
								Name: "bridge-creds",
								Key:  "session-token",
							},
						},
					},
				},
			},
		},
	}
	require.NoError(t, harness.client.Update(context.Background(), actor))

	// First reconcile creates the Bridge Pod and waits for it to become Ready with a PodIP.
	result := harness.reconcile()
	assert.Zero(t, result.RequeueAfter, "a watch event starts the next pass")
	assert.Equal(t, workspacesv1alpha1.ActorPhasePending, harness.actor().Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonExecutorNotReady, readyReason(harness.actor()))
	assert.Empty(t, harness.daemon.created)
	assert.Empty(t, harness.daemon.minted)

	bridgePodName := needyobj.ActorBridgePodName(testActor(), testBridgeExec)

	var bridgePod corev1.Pod

	require.NoError(t, harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: bridgePodName}, &bridgePod))
	require.Len(t, bridgePod.OwnerReferences, 1)
	assert.Equal(t, testActorName, bridgePod.OwnerReferences[0].Name)
	assert.True(t, *bridgePod.OwnerReferences[0].Controller)
	assert.Equal(t, workspacesv1alpha1.NeedyComponentBridge, bridgePod.Labels[workspacesv1alpha1.NeedyComponentLabel])
	assert.Equal(t, testActorName, bridgePod.Labels[workspacesv1alpha1.NeedyActorLabel])
	assert.Equal(t, testBridgeExec, bridgePod.Labels[workspacesv1alpha1.NeedyExecutorLabel])

	// Verify hardened securityContext and Pod spec.
	require.NotNil(t, bridgePod.Spec.AutomountServiceAccountToken)
	assert.False(t, *bridgePod.Spec.AutomountServiceAccountToken)
	require.NotNil(t, bridgePod.Spec.SecurityContext)
	require.NotNil(t, bridgePod.Spec.SecurityContext.RunAsUser)
	assert.Equal(t, int64(1000), *bridgePod.Spec.SecurityContext.RunAsUser)
	require.NotNil(t, bridgePod.Spec.SecurityContext.RunAsGroup)
	assert.Equal(t, int64(1000), *bridgePod.Spec.SecurityContext.RunAsGroup)
	assert.True(t, *bridgePod.Spec.SecurityContext.RunAsNonRoot)
	require.Len(t, bridgePod.Spec.Containers, 1)

	container := bridgePod.Spec.Containers[0]
	assert.Equal(t, testBridgeImage, container.Image)
	assert.Equal(t, []string{"bridge-cli"}, container.Command)
	assert.Equal(t, []string{"device", "bridge", "--listen", "0.0.0.0:7788"}, container.Args)
	require.Len(t, container.Ports, 1)
	assert.Equal(t, int32(7788), container.Ports[0].ContainerPort)
	assert.Equal(t, needyobj.BridgePortName, container.Ports[0].Name)
	assert.Nil(t, container.ReadinessProbe, "bridge Pod must not use a TCPSocket ReadinessProbe (Cilium drops host-originated probes under strict Ingress NetworkPolicies)")
	require.NotNil(t, container.SecurityContext)
	assert.False(t, *container.SecurityContext.AllowPrivilegeEscalation)
	assert.True(t, *container.SecurityContext.RunAsNonRoot)
	assert.Equal(t, []corev1.Capability{"ALL"}, container.SecurityContext.Capabilities.Drop)
	require.Len(t, container.Env, 3)
	assert.Equal(t, "BRIDGE_RELAY_URL", container.Env[0].Name)
	assert.Equal(t, "BRIDGE_CLIENT_TOKEN", container.Env[1].Name)
	assert.Equal(t, "BRIDGE_SESSION_TOKEN", container.Env[2].Name)

	// PodRunning + PodIP without the bridge container Running must still wait.
	bridgePod.Status.Phase = corev1.PodRunning
	bridgePod.Status.PodIP = testBridgePodIP
	bridgePod.Status.ContainerStatuses = []corev1.ContainerStatus{
		{
			Name:  needyobj.ActorBridgeContainer,
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}},
		},
	}
	require.NoError(t, harness.client.Status().Update(context.Background(), &bridgePod))

	result = harness.reconcile()
	assert.Zero(t, result.RequeueAfter, "a watch event starts the next pass")
	assert.Equal(t, workspacesv1alpha1.ActorPhasePending, harness.actor().Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonExecutorNotReady, readyReason(harness.actor()))
	assert.Empty(t, harness.daemon.created)

	// Mark the bridge container Running with a PodIP and reconcile again.
	bridgePod.Status.ContainerStatuses = []corev1.ContainerStatus{
		{
			Name:  needyobj.ActorBridgeContainer,
			State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
		},
	}
	require.NoError(t, harness.client.Status().Update(context.Background(), &bridgePod))

	harness.reconcile()

	assert.Equal(t, workspacesv1alpha1.ActorPhaseRunning, harness.actor().Status.Phase)
	require.Len(t, harness.daemon.checked, 1)
	assert.NotContains(t, harness.daemon.checked[0], "actor-only-key", "placement check must not include resolved Secret env values")
	require.Len(t, harness.daemon.created, 1)

	var profile map[string]any

	require.NoError(t, yaml.Unmarshal([]byte(harness.daemon.created[0].ProfileYAML), &profile))

	// Executor must have endpoint set and runner NOT set.
	deviceExec := profile["executors"].(map[string]any)[testBridgeExec].(map[string]any)
	assert.Equal(t, needy.BridgeDialEndpoint(testBridgePodIP, 7788), deviceExec["endpoint"])
	assert.True(t, strings.HasPrefix(deviceExec["endpoint"].(string), "exec:node -e "))
	assert.NotContains(t, deviceExec, "runner")

	// Bridge env vars must NEVER appear in actor.env or on the actor runner Pod.
	actorEnv := profile["actor"].(map[string]any)["env"].(map[string]any)
	assert.Equal(t, "actor-only-key", actorEnv["MODEL_API_KEY"])
	assert.NotContains(t, actorEnv, "BRIDGE_RELAY_URL")
	assert.NotContains(t, actorEnv, "BRIDGE_CLIENT_TOKEN")
	assert.NotContains(t, actorEnv, "BRIDGE_SESSION_TOKEN")

	runnerPod := harness.pod()
	for _, envVar := range runnerPod.Spec.Containers[0].Env {
		assert.False(t, strings.HasPrefix(envVar.Name, "BRIDGE_"), "bridge env must never be on actor runner Pod")
	}

	// When the run finishes, cleanup deletes the Bridge Pod immediately even while
	// the runner Pod is still lingering.
	exit := int32(0)
	harness.daemon.runs[testRunID] = needy.Run{
		ID:         testRunID,
		State:      needyv1.RunState_RUN_STATE_FINISHED,
		ActorState: needyv1.ActorState_ACTOR_STATE_EXITED,
		ExitCode:   &exit,
	}
	harness.reconcile()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseSucceeded, harness.actor().Status.Phase)

	runnerPod.Status.Phase = corev1.PodRunning
	require.NoError(t, harness.client.Status().Update(context.Background(), runnerPod))
	harness.reconcile()

	err := harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: bridgePodName}, &bridgePod)
	assert.True(t, apierrors.IsNotFound(err), "bridge Pod should be deleted immediately when Actor completes, without waiting for podLinger")
}

func TestActorFailsWhenBridgePodFails(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, daemonClientSecret(), availableDaemon())
	actor := harness.actor()
	actor.Spec.Executors = []workspacesv1alpha1.ActorExecutor{
		{
			Name: testBridgeExec,
			Endpoint: &workspacesv1alpha1.ActorExecutorEndpoint{
				Image: testBridgeImage,
				Port:  8899,
			},
		},
	}
	require.NoError(t, harness.client.Update(context.Background(), actor))

	harness.reconcile()

	var bridgePod corev1.Pod

	bridgePodName := needyobj.ActorBridgePodName(testActor(), testBridgeExec)
	require.NoError(t, harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: bridgePodName}, &bridgePod))
	assert.Equal(t, int32(8899), bridgePod.Spec.Containers[0].Ports[0].ContainerPort)

	bridgePod.Status.Phase = corev1.PodFailed
	require.NoError(t, harness.client.Status().Update(context.Background(), &bridgePod))

	harness.reconcile()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseFailed, harness.actor().Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonExecutorNotReady, readyReason(harness.actor()))
	assert.Empty(t, harness.daemon.created)
}

func TestActorRejectsForeignBridgePod(t *testing.T) {
	t.Parallel()

	bridgePodName := needyobj.ActorBridgePodName(testActor(), testBridgeExec)
	foreignPod := &corev1.Pod{
		Name:      bridgePodName,
		Namespace: testNamespace,
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			PodIP: "10.244.1.99",
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name:  needyobj.ActorBridgeContainer,
					State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				},
			},
		},
	}

	harness := newActorHarness(t, daemonClientSecret(), availableDaemon(), foreignPod)
	actor := harness.actor()
	actor.Spec.Executors = []workspacesv1alpha1.ActorExecutor{
		{
			Name: testBridgeExec,
			Endpoint: &workspacesv1alpha1.ActorExecutorEndpoint{
				Image: testBridgeImage,
			},
		},
	}
	require.NoError(t, harness.client.Update(context.Background(), actor))

	harness.reconcile()

	updated := harness.actor()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseFailed, updated.Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonExecutorNotReady, readyReason(updated))
	assert.Contains(t, updated.Status.Message, "not controlled by Actor")
	assert.Empty(t, harness.daemon.created)

	// Cleanup must NOT delete a Pod that is not owned by this Actor.
	harness.reconcile()

	var stillThere corev1.Pod
	require.NoError(t, harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: bridgePodName}, &stillThere))
}

func TestActorWaitsForTerminatingBridgePod(t *testing.T) {
	t.Parallel()

	now := metav1.NewTime(time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC))
	bridgePodName := needyobj.ActorBridgePodName(testActor(), testBridgeExec)
	terminatingPod := &corev1.Pod{
		Name:              bridgePodName,
		Namespace:         testNamespace,
		DeletionTimestamp: &now,
		Finalizers:        []string{"test.example.com/hold"},
		OwnerReferences: []metav1.OwnerReference{
			{
				APIVersion: workspacesv1alpha1.GroupVersion.String(),
				Kind:       "Actor",
				Name:       testActorName,
				UID:        testActorUID,
				Controller: new(true),
			},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			PodIP: testBridgePodIP,
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name:  needyobj.ActorBridgeContainer,
					State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				},
			},
		},
	}

	harness := newActorHarness(t, daemonClientSecret(), availableDaemon(), terminatingPod)
	actor := harness.actor()
	actor.Spec.Executors = []workspacesv1alpha1.ActorExecutor{
		{
			Name: testBridgeExec,
			Endpoint: &workspacesv1alpha1.ActorExecutorEndpoint{
				Image: testBridgeImage,
			},
		},
	}
	require.NoError(t, harness.client.Update(context.Background(), actor))

	result := harness.reconcile()
	assert.Zero(t, result.RequeueAfter, "a watch event starts the next pass")
	assert.Equal(t, workspacesv1alpha1.ActorPhasePending, harness.actor().Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonExecutorNotReady, readyReason(harness.actor()))
	assert.Empty(t, harness.daemon.created)
}

func TestEnsureBridgePodHandlesAlreadyExists(t *testing.T) {
	t.Parallel()

	scheme := needyTestScheme(t)
	actor := testActor()
	actor.Spec.Executors = []workspacesv1alpha1.ActorExecutor{
		{
			Name: testBridgeExec,
			Endpoint: &workspacesv1alpha1.ActorExecutorEndpoint{
				Image: testBridgeImage,
			},
		},
	}

	bridgePodName := needyobj.ActorBridgePodName(testActor(), testBridgeExec)
	kube := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(&workspacesv1alpha1.Actor{}, &corev1.Pod{}, &appsv1.Deployment{}).
		WithObjects(actor, daemonClientSecret(), availableDaemon()).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if pod, ok := obj.(*corev1.Pod); ok && pod.Name == bridgePodName {
					return apierrors.NewAlreadyExists(schema.GroupResource{Resource: "pods"}, pod.Name)
				}

				return c.Create(ctx, obj, opts...)
			},
		}).Build()

	daemon := newFakeDaemon()
	reconciler := NewReconciler(
		kube,
		scheme,
		needyTestConfig(),
		WithDialer(daemon),
		WithClock(func() time.Time {
			return time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
		}),
	)

	result, err := reconciler.Reconcile(context.Background(), reconcile.Request{Namespace: testNamespace, Name: testActorName})
	require.NoError(t, err)
	assert.Zero(t, result.RequeueAfter, "a watch event starts the next pass")
	assert.Empty(t, daemon.created)

	var updated workspacesv1alpha1.Actor
	require.NoError(t, kube.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: testActorName}, &updated))
	assert.Equal(t, workspacesv1alpha1.ActorPhasePending, updated.Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonExecutorNotReady, readyReason(&updated))
}

func TestActorFailsWhenBridgePodDiesWhileRunning(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name   string
		mutate func(t *testing.T, harness *actorHarness, pod *corev1.Pod)
	}{
		{
			name: "bridge pod failed",
			mutate: func(t *testing.T, harness *actorHarness, pod *corev1.Pod) {
				t.Helper()

				pod.Status.Phase = corev1.PodFailed
				require.NoError(t, harness.client.Status().Update(context.Background(), pod))
			},
		},
		{
			name: "bridge pod disappeared",
			mutate: func(t *testing.T, harness *actorHarness, pod *corev1.Pod) {
				t.Helper()
				require.NoError(t, harness.client.Delete(context.Background(), pod))
			},
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			harness := newActorHarness(t, daemonClientSecret(), availableDaemon())
			actor := harness.actor()
			actor.Spec.Profile.Inline = testBridgeProfile
			actor.Spec.Executors = []workspacesv1alpha1.ActorExecutor{
				{
					Name: testBridgeExec,
					Endpoint: &workspacesv1alpha1.ActorExecutorEndpoint{
						Image: testBridgeImage,
					},
				},
			}
			require.NoError(t, harness.client.Update(context.Background(), actor))

			// Create Bridge Pod and bring it Ready.
			harness.reconcile()

			bridgePodName := needyobj.ActorBridgePodName(testActor(), testBridgeExec)

			var bridgePod corev1.Pod
			require.NoError(t, harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: bridgePodName}, &bridgePod))

			bridgePod.Status.Phase = corev1.PodRunning
			bridgePod.Status.PodIP = testBridgePodIP
			bridgePod.Status.ContainerStatuses = []corev1.ContainerStatus{
				{
					Name:  needyobj.ActorBridgeContainer,
					State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				},
			}
			require.NoError(t, harness.client.Status().Update(context.Background(), &bridgePod))

			// Start run.
			harness.reconcile()
			assert.Equal(t, workspacesv1alpha1.ActorPhaseRunning, harness.actor().Status.Phase)

			// Kill or delete the Bridge Pod while the run is still live.
			testCase.mutate(t, harness, &bridgePod)

			harness.reconcile()

			updated := harness.actor()
			assert.Equal(t, workspacesv1alpha1.ActorPhaseFailed, updated.Status.Phase)
			assert.Equal(t, workspacesv1alpha1.ActorReasonExecutorNotReady, readyReason(updated))
			assert.Contains(t, updated.Status.Message, "terminated unexpectedly")
			assert.Equal(t, []string{testRunID}, harness.daemon.stopped)
		})
	}
}

func TestActorBridgePodNameIncorporatesUID(t *testing.T) {
	t.Parallel()

	first := testActor()
	first.UID = "11111111-1111-1111-1111-111111111111"

	second := testActor()
	second.UID = "22222222-2222-2222-2222-222222222222"

	firstName := needyobj.ActorBridgePodName(first, testBridgeExec)
	secondName := needyobj.ActorBridgePodName(second, testBridgeExec)

	assert.NotEqual(t, firstName, secondName, "recreated Actor with same name and new UID must not collide with terminating bridge Pod")
	assert.Equal(t, firstName, needyobj.ActorBridgePodName(first, testBridgeExec), "name must remain deterministic for the same Actor UID")
	assert.LessOrEqual(t, len(firstName), 63)
	assert.LessOrEqual(t, len(secondName), 63)
}

// ROOT CAUSE:
// Workspace bindings ignored suspension and connectivity, so an offline
// executor reached placement validation and failed as InvalidProfile.
// Readiness now waits before placement; only the lifecycle owner wakes compute.
func TestActorExecutorWarming(t *testing.T) {
	t.Parallel()
	t.Run("waits for a suspended executor", func(t *testing.T) {
		t.Parallel()

		workspace := executorWorkspace()
		workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
		workspace.Annotations = map[string]string{"workspaces.rc.ayaka.io/executor-idle-generation": "0"}
		harness := newActorHarness(t, workspace, daemonClientSecret(), availableDaemon())
		harness.reconcile()
		assert.Empty(t, harness.daemon.created)
		assert.NotEqual(t, workspacesv1alpha1.ActorPhaseFailed, harness.actor().Status.Phase)
	})
}

func TestActorExecutorReadiness(t *testing.T) {
	t.Parallel()
	t.Run("waits for native executor connectivity then succeeds", func(t *testing.T) {
		t.Parallel()
		harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
		harness.daemon.offline[needyobj.WorkspaceRunnerName(testExecutorName)] = true
		harness.reconcile()
		assert.Empty(t, harness.daemon.created)
		assert.Equal(t, "ExecutorWarming", readyReason(harness.actor()))
		harness.daemon.offline[needyobj.WorkspaceRunnerName(testExecutorName)] = false
		harness.reconcile()
		assert.Len(t, harness.daemon.created, 1)
		harness.daemon.runs[testRunID] = needy.Run{ID: testRunID, State: needyv1.RunState_RUN_STATE_FINISHED, ExitCode: new(int32(0))}
		harness.reconcile()
		assert.Equal(t, workspacesv1alpha1.ActorPhaseSucceeded, harness.actor().Status.Phase)

		var workspace workspacesv1alpha1.Workspace
		require.NoError(t, harness.client.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: testExecutorName}, &workspace))
		assert.Empty(t, workspace.Annotations, "completion releases the Actor lease")
	})
	t.Run("retries unavailable placement without losing the lease", func(t *testing.T) {
		t.Parallel()
		harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
		harness.daemon.placement = needy.ErrPlacementUnavailable
		harness.reconcile()
		assert.Equal(t, "ExecutorWarming", readyReason(harness.actor()))
		assert.NotEqual(t, workspacesv1alpha1.ActorPhaseFailed, harness.actor().Status.Phase)
		harness.daemon.placement = nil
		harness.reconcile()
		assert.Len(t, harness.daemon.created, 1)
	})

	for _, scenario := range []string{"missing", "deleting", "manual suspend", "maximum run"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			workspace := executorWorkspace()
			harness := newActorHarness(t, workspace, daemonClientSecret(), availableDaemon())
			harness.reconcile()
			require.NoError(t, harness.client.Get(ctx, client.ObjectKeyFromObject(workspace), workspace))

			switch scenario {
			case "missing":
				require.NoError(t, harness.client.Delete(ctx, workspace))
			case "deleting":
				workspace.Finalizers = []string{"example.com/finalizer"}
				require.NoError(t, harness.client.Update(ctx, workspace))
				require.NoError(t, harness.client.Delete(ctx, workspace))
			case "manual suspend":
				workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
				require.NoError(t, harness.client.Update(ctx, workspace))
			case "maximum run":
				workspace.Spec.MaxRunDuration = &metav1.Duration{Duration: time.Minute}
				workspace.Status.RunningSince = &metav1.Time{Time: harness.now.Add(-time.Hour)}
				require.NoError(t, harness.client.Update(ctx, workspace))
			}

			harness.reconcile()
			assert.Equal(t, workspacesv1alpha1.ActorPhaseFailed, harness.actor().Status.Phase)
			assert.Equal(t, []string{testRunID}, harness.daemon.stopped)
			assert.Equal(t, workspacesv1alpha1.ActorReasonExecutorNotReady, readyReason(harness.actor()))
		})
	}
}
