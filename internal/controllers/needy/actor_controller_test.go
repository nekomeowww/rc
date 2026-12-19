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

package needy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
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
	"github.com/nekomeowww/rc/internal/needypod"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/needy"
)

const (
	testActorName     = "review"
	testActorUID      = "0123abcd-89ab-cdef-0123-456789abcdef"
	testActorRunner   = "actor-0123abcd89ab"
	testRunID         = "run-1"
	testBridgeExec    = "device"
	testBridgeImage   = "registry.example.invalid/bridge-cli:latest"
	testBridgePodIP   = "10.244.1.42"
	testBridgeProfile = "extends: builtin:opencode\ncommands:\n  - { match: \"**\", to: device }\n"
)

// fakeDaemon records calls and serves runs from a map.
type fakeDaemon struct {
	runs        map[string]needy.Run
	created     []needy.RunSpec
	checked     []string
	minted      []string
	revoked     []string
	stopped     []string
	placement   error
	credentials map[string]string
	offline     map[string]bool
}

func newFakeDaemon() *fakeDaemon {
	return &fakeDaemon{
		runs:        make(map[string]needy.Run),
		credentials: make(map[string]string),
		offline:     make(map[string]bool),
	}
}

func (daemon *fakeDaemon) Dial(context.Context, string, string) (needy.Daemon, error) {
	return daemon, nil
}

func (daemon *fakeDaemon) CheckPlacement(_ context.Context, profileYAML string) error {
	daemon.checked = append(daemon.checked, profileYAML)

	return daemon.placement
}

func (daemon *fakeDaemon) IsActorRunnerConnected(_ context.Context, name string) (bool, error) {
	return !daemon.offline[name], nil
}

func (daemon *fakeDaemon) IsExecutorRunnerConnected(_ context.Context, name string) (bool, error) {
	return !daemon.offline[name], nil
}

func (daemon *fakeDaemon) MintRunnerCredential(_ context.Context, name string, _ time.Duration) (string, error) {
	daemon.minted = append(daemon.minted, name)
	// The daemon mints credentials in its prefixed form.
	secret, err := needy.NewSecret()
	credential := "needy-runner." + name + "." + secret
	daemon.credentials[name] = credential

	return credential, err
}

func (daemon *fakeDaemon) RevokeRunnerCredential(_ context.Context, name string) error {
	daemon.revoked = append(daemon.revoked, name)

	return nil
}

func (daemon *fakeDaemon) CreateRun(_ context.Context, spec needy.RunSpec) (needy.Run, error) {
	daemon.created = append(daemon.created, spec)
	run := needy.Run{
		ID:         testRunID,
		State:      needyv1.RunState_RUN_STATE_RUNNING,
		ActorState: needyv1.ActorState_ACTOR_STATE_STARTING,
	}
	daemon.runs[run.ID] = run
	daemon.runs[spec.Name] = run

	return run, nil
}

func (daemon *fakeDaemon) GetRun(_ context.Context, id string) (needy.Run, error) {
	run, found := daemon.runs[id]
	if !found {
		return needy.Run{}, needy.ErrNotFound
	}

	return run, nil
}

func (daemon *fakeDaemon) StopRun(_ context.Context, id string, _ time.Duration) error {
	daemon.stopped = append(daemon.stopped, id)

	return nil
}

func (*fakeDaemon) Close() error {
	return nil
}

func testActor() *workspacesv1alpha1.Actor {
	return &workspacesv1alpha1.Actor{
		Name: testActorName, Namespace: testNamespace, UID: testActorUID,
		Spec: workspacesv1alpha1.ActorSpec{
			Profile: workspacesv1alpha1.ActorProfile{Inline: "extends: builtin:opencode\ncommands:\n  - { match: \"**\", to: ws }\n"},
			Executors: []workspacesv1alpha1.ActorExecutor{
				{
					Name:         "ws",
					WorkspaceRef: &corev1.LocalObjectReference{Name: testExecutorName},
				},
			},
			Terminal:       true,
			MaxRunDuration: &metav1.Duration{Duration: time.Hour},
		},
	}
}

func availableDaemon() *appsv1.Deployment {
	return &appsv1.Deployment{
		Name: needypod.DaemonName, Namespace: testNamespace,
		Status: appsv1.DeploymentStatus{AvailableReplicas: 1},
	}
}

func daemonClientSecret() *corev1.Secret {
	return &corev1.Secret{
		Name: needypod.ClientSecretName, Namespace: testNamespace,
		Data: map[string][]byte{needypod.ClientTokenKey: []byte("needy-client.rc.token")},
	}
}

type actorHarness struct {
	t          *testing.T
	client     client.Client
	daemon     *fakeDaemon
	reconciler *ActorReconciler
	now        time.Time
}

func newActorHarness(t *testing.T, objects ...client.Object) *actorHarness {
	t.Helper()
	scheme := needyTestScheme(t)

	objects = append(objects, testActor())
	kube := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(&workspacesv1alpha1.Actor{}, &corev1.Pod{}, &appsv1.Deployment{}).
		WithObjects(objects...).Build()
	harness := &actorHarness{
		t:      t,
		client: kube,
		daemon: newFakeDaemon(),
		now:    time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC),
	}
	harness.reconciler = NewActorReconciler(
		kube,
		scheme,
		needyTestConfig(),
		WithActorDialer(harness.daemon),
		WithActorClock(func() time.Time {
			return harness.now
		}),
	)

	return harness
}

func (harness *actorHarness) reconcile() reconcile.Result {
	harness.t.Helper()
	result, err := harness.reconciler.Reconcile(context.Background(), reconcile.Request{Namespace: testNamespace, Name: testActorName})
	require.NoError(harness.t, err)

	return result
}

func (harness *actorHarness) actor() *workspacesv1alpha1.Actor {
	harness.t.Helper()

	var actor workspacesv1alpha1.Actor

	require.NoError(harness.t, harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: testActorName}, &actor))

	return &actor
}

func (harness *actorHarness) pod() *corev1.Pod {
	harness.t.Helper()

	var pod corev1.Pod

	require.NoError(harness.t, harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: testActorName + "-runner"}, &pod))

	return &pod
}

func TestActorWaitsForTheDaemon(t *testing.T) {
	t.Parallel()

	// The token exists before the daemon is available.
	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret())
	result := harness.reconcile()

	actor := harness.actor()
	assert.Equal(t, workspacesv1alpha1.ActorPhasePending, actor.Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonWaitingForDaemon, actor.Status.Conditions[0].Reason)
	assert.Contains(t, actor.Finalizers, actorFinalizer)
	assert.Positive(t, result.RequeueAfter)
	assert.Empty(t, harness.daemon.minted)
}

func TestActorExecutorConfiguration(t *testing.T) {
	t.Parallel()

	plain := executorWorkspace()
	plain.Spec.Needy = nil
	harness := newActorHarness(t, plain, daemonClientSecret(), availableDaemon())
	harness.reconcile()

	actor := harness.actor()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseFailed, actor.Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonExecutorNotReady, actor.Status.Conditions[0].Reason)
	assert.Empty(t, harness.daemon.minted)
}

func TestActorStartsARunOnItsOwnRunner(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	harness.reconcile()

	actor := harness.actor()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseRunning, actor.Status.Phase)
	assert.Equal(t, testRunID, actor.Status.RunID)
	assert.Equal(t, testActorRunner, actor.Status.RunnerName)
	assert.Equal(t, []string{testActorRunner}, harness.daemon.minted)

	require.Len(t, harness.daemon.created, 1)
	created := harness.daemon.created[0]
	assert.True(t, created.Terminal)
	assert.Equal(t, "actor:"+testActorName, created.ProfileName)
	assert.True(t, strings.HasPrefix(created.Name, testActorName+"-"))

	var profile map[string]any

	require.NoError(t, yaml.Unmarshal([]byte(created.ProfileYAML), &profile))
	assert.Equal(t, testActorRunner, profile["actor"].(map[string]any)["runner"])
	assert.Equal(t, "ws-"+testExecutorName, profile["executors"].(map[string]any)["ws"].(map[string]any)["runner"])

	var credential corev1.Secret

	require.NoError(t, harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: testActorName + "-needy-runner"}, &credential))
	assert.Equal(t, harness.daemon.credentials[testActorRunner], string(credential.Data[needypod.CredentialKey]))
	assert.Equal(t, testActorName, credential.OwnerReferences[0].Name)

	spec := harness.pod().Spec
	assert.Equal(t, corev1.RestartPolicyNever, spec.RestartPolicy)
	assert.False(t, *spec.AutomountServiceAccountToken)
	assert.Equal(t, []int64{testKVMGroup}, spec.SecurityContext.SupplementalGroups)
	assert.Equal(t, map[string]string{testKVMResource: testTrueValue}, spec.NodeSelector)
	assert.Len(t, spec.Tolerations, 1)
	assert.Equal(t, int64((time.Hour + needypod.ActorStartGrace).Seconds()), *spec.ActiveDeadlineSeconds)
	container := spec.Containers[0]
	assert.Equal(t, testNeedyImage, container.Image)
	assert.Equal(t, resource.MustParse("1"), container.Resources.Limits[testKVMResource])
	command := strings.Join(container.Command, " ")
	assert.Contains(t, command, "--roles actor --ephemeral")
	assert.Contains(t, command, "--gateway tcp://needy-daemon."+testNamespace+".svc:7401")
}

func TestActorWaitsForItsRunnerBeforeCheckingPlacement(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	harness.daemon.offline[testActorRunner] = true
	harness.daemon.placement = assert.AnError
	result := harness.reconcile()

	actor := harness.actor()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseStarting, actor.Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonWaitingForRunner, actor.Status.Conditions[0].Reason)
	assert.Positive(t, result.RequeueAfter)
	assert.Empty(t, harness.daemon.created)

	pod := harness.pod()
	pod.Status.Phase = corev1.PodFailed
	require.NoError(t, harness.client.Status().Update(context.Background(), pod))
	harness.reconcile()
	actor = harness.actor()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseFailed, actor.Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonRunnerFailed, actor.Status.Conditions[0].Reason)
}

func TestActorDoesNotCreateASecondRunAfterACrash(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	harness.reconcile()

	// The status update after CreateRun was lost.
	actor := harness.actor()
	actor.Status.RunID = ""
	actor.Status.Phase = workspacesv1alpha1.ActorPhaseStarting
	require.NoError(t, harness.client.Status().Update(context.Background(), actor))
	harness.reconcile()

	assert.Len(t, harness.daemon.created, 1)
	assert.Equal(t, []string{testActorRunner}, harness.daemon.minted)
	assert.Equal(t, testRunID, harness.actor().Status.RunID)
}

func TestActorRefusesAProfileThatPicksRunners(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	actor := harness.actor()
	actor.Spec.Profile.Inline = "actor:\n  runner: somewhere\n"
	require.NoError(t, harness.client.Update(context.Background(), actor))
	harness.reconcile()

	actor = harness.actor()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseFailed, actor.Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonInvalidProfile, actor.Status.Conditions[0].Reason)
	assert.Empty(t, harness.daemon.minted)
	assert.Empty(t, harness.daemon.created)
}

func TestActorRevokesTheCredentialWhenPlacementFails(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	harness.daemon.placement = assert.AnError
	harness.reconcile()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseFailed, harness.actor().Status.Phase)
	assert.Empty(t, harness.daemon.created)

	// The runner Pod started before placement was checked; the credential is
	// revoked once the Pod is gone.
	harness.reconcile()
	assert.Equal(t, []string{testActorRunner}, harness.daemon.revoked)
	harness.now = harness.now.Add(actorPodLinger)
	harness.reconcile()
	harness.reconcile()
	assert.Equal(t, []string{testActorRunner, testActorRunner}, harness.daemon.revoked)
}

func TestActorFollowsTheRunAndRevokesAfterThePodEnds(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	harness.reconcile()

	exit := int32(0)
	harness.daemon.runs[testRunID] = needy.Run{
		ID:         testRunID,
		State:      needyv1.RunState_RUN_STATE_FINISHED,
		ActorState: needyv1.ActorState_ACTOR_STATE_EXITED,
		ExitCode:   &exit,
	}
	harness.reconcile()
	actor := harness.actor()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseSucceeded, actor.Status.Phase)
	assert.Equal(t, "FINISHED", actor.Status.RunState)
	assert.Equal(t, "EXITED", actor.Status.ActorState)
	require.NotNil(t, actor.Status.CompletedAt)

	// While the runner Pod runs, its credential stays: a refused credential
	// makes the ephemeral runner exit with an error. The first revoke freed
	// the name before minting.
	harness.reconcile()
	assert.Equal(t, []string{testActorRunner}, harness.daemon.revoked)

	pod := harness.pod()
	pod.Status.Phase = corev1.PodSucceeded
	require.NoError(t, harness.client.Status().Update(context.Background(), pod))
	harness.reconcile()
	assert.Equal(t, []string{testActorRunner, testActorRunner}, harness.daemon.revoked)
	assert.Equal(t, testTrueValue, harness.actor().Annotations[workspaceobj.ActorCredentialRevokedAnnotation])
}

func TestActorDeletesALingeringRunnerPod(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	harness.reconcile()
	harness.daemon.runs[testRunID] = needy.Run{
		ID:    testRunID,
		State: needyv1.RunState_RUN_STATE_FAILED,
	}
	harness.reconcile()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseFailed, harness.actor().Status.Phase)

	harness.now = harness.now.Add(actorPodLinger)
	harness.reconcile()

	var pod corev1.Pod

	err := harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: testActorName + "-runner"}, &pod)
	assert.True(t, apierrors.IsNotFound(err))
}

func TestActorStopsAtMaxRunDuration(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	harness.reconcile()

	harness.now = harness.now.Add(time.Hour)
	harness.reconcile()
	assert.Equal(t, []string{testRunID}, harness.daemon.stopped)
	assert.Equal(t, workspacesv1alpha1.ActorStopReasonMaxRunDuration, harness.actor().Status.StopReason)

	harness.daemon.runs[testRunID] = needy.Run{
		ID:    testRunID,
		State: needyv1.RunState_RUN_STATE_STOPPED,
	}
	harness.reconcile()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseStopped, harness.actor().Status.Phase)
	assert.Len(t, harness.daemon.stopped, 1)
}

func TestActorStopsWhenIdle(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	actor := harness.actor()
	actor.Spec.IdleTimeout = &metav1.Duration{Duration: 10 * time.Minute}
	require.NoError(t, harness.client.Update(context.Background(), actor))
	harness.reconcile()

	run := harness.daemon.runs[testRunID]
	run.LastActivity = harness.now.Add(5 * time.Minute)
	harness.daemon.runs[testRunID] = run
	harness.now = harness.now.Add(14 * time.Minute)
	harness.reconcile()
	assert.Empty(t, harness.daemon.stopped)

	harness.now = harness.now.Add(time.Minute)
	harness.reconcile()
	assert.Equal(t, []string{testRunID}, harness.daemon.stopped)
	assert.Equal(t, workspacesv1alpha1.ActorStopReasonIdle, harness.actor().Status.StopReason)
}

func TestDeletingALiveActorStopsItsRun(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	harness.reconcile()

	require.NoError(t, harness.client.Delete(context.Background(), harness.actor()))
	harness.reconcile()
	assert.Equal(t, []string{testRunID}, harness.daemon.stopped)
	assert.Equal(t, []string{testActorRunner, testActorRunner}, harness.daemon.revoked)

	var actor workspacesv1alpha1.Actor

	err := harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: testActorName}, &actor)
	assert.True(t, apierrors.IsNotFound(err))
}

func TestActorResolvesLiteralAndSecretEnv(t *testing.T) {
	t.Parallel()

	apiKeySecret := &corev1.Secret{
		Name:      "llm-keys",
		Namespace: testNamespace,
		Data: map[string][]byte{
			"anthropic": []byte("sk-ant-secret-123"),
		},
	}

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon(), apiKeySecret)
	actor := harness.actor()
	actor.Spec.Profile.Inline = "extends: builtin:opencode\nactor:\n  env:\n    PROFILE_VAR: from-profile\ncommands:\n  - { match: \"**\", to: ws }\n"
	optionalTrue := true
	actor.Spec.Env = []corev1.EnvVar{
		{Name: "PLAIN_VAR", Value: "hello"},
		{
			Name: "ANTHROPIC_API_KEY",
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					Name: "llm-keys",
					Key:  "anthropic",
				},
			},
		},
		{
			Name: "OPTIONAL_VAR",
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					Name:     "missing-optional",
					Key:      "nope",
					Optional: &optionalTrue,
				},
			},
		},
	}
	require.NoError(t, harness.client.Update(context.Background(), actor))

	harness.reconcile()

	require.Len(t, harness.daemon.created, 1)

	var profile map[string]any

	require.NoError(t, yaml.Unmarshal([]byte(harness.daemon.created[0].ProfileYAML), &profile))
	actorEnv := profile["actor"].(map[string]any)["env"].(map[string]any)
	assert.Equal(t, "from-profile", actorEnv["PROFILE_VAR"])
	assert.Equal(t, "hello", actorEnv["PLAIN_VAR"])
	assert.Equal(t, "sk-ant-secret-123", actorEnv["ANTHROPIC_API_KEY"])
	assert.NotContains(t, actorEnv, "OPTIONAL_VAR")

	// Secret value must never be persisted on the Actor CR itself.
	stored := harness.actor()
	for _, envVar := range stored.Spec.Env {
		assert.NotEqual(t, "sk-ant-secret-123", envVar.Value)
	}
}

func TestActorFailsWhenRequiredEnvSecretIsMissing(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	actor := harness.actor()
	actor.Spec.Env = []corev1.EnvVar{
		{
			Name: "MISSING_SECRET",
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					Name: "does-not-exist",
					Key:  "token",
				},
			},
		},
	}
	require.NoError(t, harness.client.Update(context.Background(), actor))

	harness.reconcile()

	updated := harness.actor()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseFailed, updated.Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonInvalidProfile, updated.Status.Conditions[0].Reason)
	assert.Empty(t, harness.daemon.created)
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
	assert.Positive(t, result.RequeueAfter)
	assert.Equal(t, workspacesv1alpha1.ActorPhasePending, harness.actor().Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonExecutorNotReady, harness.actor().Status.Conditions[0].Reason)
	assert.Empty(t, harness.daemon.created)
	assert.Empty(t, harness.daemon.minted)

	bridgePodName := needypod.ActorBridgePodName(testActor(), testBridgeExec)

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
	assert.Equal(t, needypod.BridgePortName, container.Ports[0].Name)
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
			Name:  needypod.ActorBridgeContainer,
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}},
		},
	}
	require.NoError(t, harness.client.Status().Update(context.Background(), &bridgePod))

	result = harness.reconcile()
	assert.Positive(t, result.RequeueAfter)
	assert.Equal(t, workspacesv1alpha1.ActorPhasePending, harness.actor().Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonExecutorNotReady, harness.actor().Status.Conditions[0].Reason)
	assert.Empty(t, harness.daemon.created)

	// Mark the bridge container Running with a PodIP and reconcile again.
	bridgePod.Status.ContainerStatuses = []corev1.ContainerStatus{
		{
			Name:  needypod.ActorBridgeContainer,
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
	assert.True(t, apierrors.IsNotFound(err), "bridge Pod should be deleted immediately when Actor completes, without waiting for actorPodLinger")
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

	bridgePodName := needypod.ActorBridgePodName(testActor(), testBridgeExec)
	require.NoError(t, harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: bridgePodName}, &bridgePod))
	assert.Equal(t, int32(8899), bridgePod.Spec.Containers[0].Ports[0].ContainerPort)

	bridgePod.Status.Phase = corev1.PodFailed
	require.NoError(t, harness.client.Status().Update(context.Background(), &bridgePod))

	harness.reconcile()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseFailed, harness.actor().Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonExecutorNotReady, harness.actor().Status.Conditions[0].Reason)
	assert.Empty(t, harness.daemon.created)
}

func TestActorRejectsForeignBridgePod(t *testing.T) {
	t.Parallel()

	bridgePodName := needypod.ActorBridgePodName(testActor(), testBridgeExec)
	foreignPod := &corev1.Pod{
		Name:      bridgePodName,
		Namespace: testNamespace,
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			PodIP: "10.244.1.99",
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name:  needypod.ActorBridgeContainer,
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
	assert.Equal(t, workspacesv1alpha1.ActorReasonExecutorNotReady, updated.Status.Conditions[0].Reason)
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
	bridgePodName := needypod.ActorBridgePodName(testActor(), testBridgeExec)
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
					Name:  needypod.ActorBridgeContainer,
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
	assert.Positive(t, result.RequeueAfter)
	assert.Equal(t, workspacesv1alpha1.ActorPhasePending, harness.actor().Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonExecutorNotReady, harness.actor().Status.Conditions[0].Reason)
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

	bridgePodName := needypod.ActorBridgePodName(testActor(), testBridgeExec)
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
	reconciler := NewActorReconciler(
		kube,
		scheme,
		needyTestConfig(),
		WithActorDialer(daemon),
		WithActorClock(func() time.Time {
			return time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
		}),
	)

	result, err := reconciler.Reconcile(context.Background(), reconcile.Request{Namespace: testNamespace, Name: testActorName})
	require.NoError(t, err)
	assert.Positive(t, result.RequeueAfter)
	assert.Empty(t, daemon.created)

	var updated workspacesv1alpha1.Actor
	require.NoError(t, kube.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: testActorName}, &updated))
	assert.Equal(t, workspacesv1alpha1.ActorPhasePending, updated.Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonExecutorNotReady, updated.Status.Conditions[0].Reason)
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

			bridgePodName := needypod.ActorBridgePodName(testActor(), testBridgeExec)

			var bridgePod corev1.Pod
			require.NoError(t, harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: bridgePodName}, &bridgePod))

			bridgePod.Status.Phase = corev1.PodRunning
			bridgePod.Status.PodIP = testBridgePodIP
			bridgePod.Status.ContainerStatuses = []corev1.ContainerStatus{
				{
					Name:  needypod.ActorBridgeContainer,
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
			assert.Equal(t, workspacesv1alpha1.ActorReasonExecutorNotReady, updated.Status.Conditions[0].Reason)
			assert.Contains(t, updated.Status.Message, "terminated unexpectedly")
			assert.Equal(t, []string{testRunID}, harness.daemon.stopped)
		})
	}
}

func TestActorFinalizeDeletesBridgePod(t *testing.T) {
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

	harness.reconcile()

	bridgePodName := needypod.ActorBridgePodName(testActor(), testBridgeExec)

	var bridgePod corev1.Pod
	require.NoError(t, harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: bridgePodName}, &bridgePod))

	bridgePod.Status.Phase = corev1.PodRunning
	bridgePod.Status.PodIP = testBridgePodIP
	bridgePod.Status.ContainerStatuses = []corev1.ContainerStatus{
		{
			Name:  needypod.ActorBridgeContainer,
			State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
		},
	}
	require.NoError(t, harness.client.Status().Update(context.Background(), &bridgePod))

	harness.reconcile()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseRunning, harness.actor().Status.Phase)

	require.NoError(t, harness.client.Delete(context.Background(), harness.actor()))

	harness.reconcile()

	assert.Equal(t, []string{testRunID}, harness.daemon.stopped)

	err := harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: bridgePodName}, &bridgePod)
	assert.True(t, apierrors.IsNotFound(err), "finalize should delete the bridge Pod")
}

// ROOT CAUSE:
//
// ActorReconciler.finalize previously ignored errNeedyDaemonNotReady during
// credential revocation without checking daemonProvider.IsGone, and IsGone
// checked Service/needy-daemon instead of Deployment/needy-daemon.
// A transient daemon restart (Deployment present with 0 available replicas)
// caused finalize to remove the finalizer and orphan the runner credential.
//
// Now IsGone checks Deployment/needy-daemon (matching Dial) and finalize
// requeues on errNeedyDaemonNotReady whenever the Deployment still exists.
func TestActorFinalizeCredentialRevocation(t *testing.T) {
	t.Parallel()

	t.Run("requeues credential revocation when daemon Deployment is temporarily unavailable", func(t *testing.T) {
		t.Parallel()

		harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
		harness.reconcile()

		// Transition Actor to terminal with an unrevoked runner credential.
		actor := harness.actor()
		actor.Status.Phase = workspacesv1alpha1.ActorPhaseFailed
		require.NoError(t, harness.client.Status().Update(context.Background(), actor))

		// Simulate transient daemon unavailability: Deployment exists with 0 available replicas.
		var deployment appsv1.Deployment
		require.NoError(t, harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: needypod.DaemonName}, &deployment))
		deployment.Status.AvailableReplicas = 0
		require.NoError(t, harness.client.Status().Update(context.Background(), &deployment))

		require.NoError(t, harness.client.Delete(context.Background(), harness.actor()))

		result := harness.reconcile()
		assert.Equal(t, needyDaemonPoll, result.RequeueAfter, "must requeue instead of orphaning credential")
		assert.Contains(t, harness.actor().Finalizers, actorFinalizer, "finalizer must stay until daemon returns")

		// Bring daemon back and verify revocation completes and finalizer is removed.
		deployment.Status.AvailableReplicas = 1
		require.NoError(t, harness.client.Status().Update(context.Background(), &deployment))

		harness.reconcile()
		assert.Equal(t, []string{testActorRunner, testActorRunner}, harness.daemon.revoked)

		var gone workspacesv1alpha1.Actor

		err := harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: testActorName}, &gone)
		assert.True(t, apierrors.IsNotFound(err))
	})

	t.Run("completes finalization when daemon Deployment is gone", func(t *testing.T) {
		t.Parallel()

		harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
		harness.reconcile()

		var deployment appsv1.Deployment
		require.NoError(t, harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: needypod.DaemonName}, &deployment))
		require.NoError(t, harness.client.Delete(context.Background(), &deployment))

		require.NoError(t, harness.client.Delete(context.Background(), harness.actor()))

		harness.reconcile()

		var gone workspacesv1alpha1.Actor

		err := harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: testActorName}, &gone)
		assert.True(t, apierrors.IsNotFound(err))
	})
}

func TestActorBridgePodNameIncorporatesUID(t *testing.T) {
	t.Parallel()

	first := testActor()
	first.UID = "11111111-1111-1111-1111-111111111111"

	second := testActor()
	second.UID = "22222222-2222-2222-2222-222222222222"

	firstName := needypod.ActorBridgePodName(first, testBridgeExec)
	secondName := needypod.ActorBridgePodName(second, testBridgeExec)

	assert.NotEqual(t, firstName, secondName, "recreated Actor with same name and new UID must not collide with terminating bridge Pod")
	assert.Equal(t, firstName, needypod.ActorBridgePodName(first, testBridgeExec), "name must remain deterministic for the same Actor UID")
	assert.LessOrEqual(t, len(firstName), 63)
	assert.LessOrEqual(t, len(secondName), 63)
}

func TestActorBridgeDialScriptRetriesUntilListenerBinds(t *testing.T) {
	t.Parallel()

	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available in PATH")
	}

	// Reserve a free loopback port, then close it so initial dial attempts fail
	// with ECONNREFUSED until the delayed listener binds.
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	addr := probe.Addr().(*net.TCPAddr)
	require.NoError(t, probe.Close())

	// Allow headroom above needy.BridgeDialScript's 15s internal retry deadline:
	// on loaded Windows CI runners, node cold-start plus TCP loopback SYN
	// retransmission before ECONNREFUSED can exceed 10s.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, nodeBin, "-e", needy.BridgeDialScript, "127.0.0.1", strconv.Itoa(addr.Port))
	cmd.Stdin = strings.NewReader("hello bridge\n")

	var stdout, stderr bytes.Buffer

	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	require.NoError(t, cmd.Start())

	// Start the TCP listener 300ms after the dial script begins so the script
	// must survive at least one ECONNREFUSED retry.
	time.Sleep(300 * time.Millisecond)

	listener, err := net.Listen("tcp", addr.String())
	require.NoError(t, err)

	defer func() {
		_ = listener.Close()
	}()

	serverErr := make(chan error, 1)

	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			serverErr <- acceptErr
			return
		}

		defer func() {
			_ = conn.Close()
		}()

		received, readErr := io.ReadAll(conn)
		if readErr != nil {
			serverErr <- readErr
			return
		}

		_, writeErr := conn.Write(append([]byte("ack: "), received...))
		serverErr <- writeErr
	}()

	require.NoError(t, cmd.Wait(), "stderr: %s", stderr.String())
	require.NoError(t, <-serverErr)
	assert.Equal(t, "ack: hello bridge\n", stdout.String())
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
		harness.daemon.offline[needypod.WorkspaceRunnerName(testExecutorName)] = true
		harness.reconcile()
		assert.Empty(t, harness.daemon.created)
		assert.Equal(t, "ExecutorWarming", harness.actor().Status.Conditions[0].Reason)
		harness.daemon.offline[needypod.WorkspaceRunnerName(testExecutorName)] = false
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
		assert.Equal(t, "ExecutorWarming", harness.actor().Status.Conditions[0].Reason)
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
			assert.Equal(t, workspacesv1alpha1.ActorReasonExecutorNotReady, harness.actor().Status.Conditions[0].Reason)
		})
	}
}

func TestActorLeaseCleanup(t *testing.T) {
	t.Parallel()

	for _, scenario := range []string{"fails", "deletes"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
			harness.reconcile()
			actor := harness.actor()

			switch scenario {
			case "fails":
				harness.daemon.runs[testRunID] = needy.Run{ID: testRunID, State: needyv1.RunState_RUN_STATE_FAILED}
			case "deletes":
				require.NoError(t, harness.client.Delete(context.Background(), actor))
			}

			harness.reconcile()

			var workspace workspacesv1alpha1.Workspace
			require.NoError(t, harness.client.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: testExecutorName}, &workspace))
			assert.Empty(t, workspace.Annotations, "only the ending Actor lease is released")
		})
	}
}

// ROOT CAUSE:
//
// loadActorProfileSource and ensureProxyPolicy previously mapped every error
// directly to r.fail(..., ActorReasonInvalidProfile, ...). A transient API
// server failure reading a profile ConfigMap or creating a proxy NetworkPolicy
// permanently transitioned the Actor to Failed instead of retrying.
//
// Now only user-config errors wrapped with errActorInvalidSpec fail the Actor
// with InvalidProfile; transient Kubernetes API errors propagate for retry.
func TestActorTransientAPIErrorsDoNotFailInvalidProfile(t *testing.T) {
	t.Parallel()

	t.Run("propagates transient ConfigMap get error instead of failing Actor", func(t *testing.T) {
		t.Parallel()

		scheme := needyTestScheme(t)
		actor := testActor()
		actor.Spec.Profile = workspacesv1alpha1.ActorProfile{
			ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
				Name: "profiles",
				Key:  "default.yaml",
			},
		}

		apiBoom := errors.New("apiserver temporarily unavailable")
		kube := fake.NewClientBuilder().WithScheme(scheme).
			WithStatusSubresource(&workspacesv1alpha1.Actor{}, &corev1.Pod{}, &appsv1.Deployment{}).
			WithObjects(actor, executorWorkspace(), daemonClientSecret(), availableDaemon()).
			WithInterceptorFuncs(interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if _, ok := obj.(*corev1.ConfigMap); ok {
						return apiBoom
					}

					return c.Get(ctx, key, obj, opts...)
				},
			}).Build()

		reconciler := NewActorReconciler(kube, scheme, needyTestConfig(), WithActorDialer(newFakeDaemon()))

		_, err := reconciler.Reconcile(context.Background(), reconcile.Request{Namespace: testNamespace, Name: testActorName})
		require.ErrorIs(t, err, apiBoom)

		var updated workspacesv1alpha1.Actor
		require.NoError(t, kube.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: testActorName}, &updated))
		assert.NotEqual(t, workspacesv1alpha1.ActorPhaseFailed, updated.Status.Phase)
	})

	t.Run("propagates transient proxy NetworkPolicy create error instead of failing Actor", func(t *testing.T) {
		t.Parallel()

		scheme := needyTestScheme(t)
		actor := testActor()
		actor.Spec.Proxy = &workspacesv1alpha1.ActorProxy{
			URL: testProxyURL,
		}

		apiBoom := errors.New("networkpolicy write timeout")
		kube := fake.NewClientBuilder().WithScheme(scheme).
			WithStatusSubresource(&workspacesv1alpha1.Actor{}, &corev1.Pod{}, &appsv1.Deployment{}).
			WithObjects(actor, executorWorkspace(), daemonClientSecret(), availableDaemon()).
			WithInterceptorFuncs(interceptor.Funcs{
				Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
					if _, ok := obj.(*networkingv1.NetworkPolicy); ok {
						return apiBoom
					}

					return c.Create(ctx, obj, opts...)
				},
			}).Build()

		cfg := needyTestConfig()
		cfg.NetworkPolicies = true
		reconciler := NewActorReconciler(kube, scheme, cfg, WithActorDialer(newFakeDaemon()))

		_, err := reconciler.Reconcile(context.Background(), reconcile.Request{Namespace: testNamespace, Name: testActorName})
		require.ErrorIs(t, err, apiBoom)

		var updated workspacesv1alpha1.Actor
		require.NoError(t, kube.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: testActorName}, &updated))
		assert.NotEqual(t, workspacesv1alpha1.ActorPhaseFailed, updated.Status.Phase)
	})
}
