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
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyv1 "github.com/nekomeowww/rc/apis/sdk/go/needy/v1"
	needyobj "github.com/nekomeowww/rc/internal/objects/workspaces/needy"
	"github.com/nekomeowww/rc/pkg/needy"
)

const (
	testNamespace    = "development"
	testTrueValue    = "true"
	testExecutorName = "dev"
	testKVMResource  = "example.com/kvm"
	testNeedyImage   = "example.com/needy:1"
	testKVMGroup     = int64(104)
	testProxyURL     = "socks5h://203.0.113.10:1080"
)

func needyTestConfig() needyobj.Config {
	return needyobj.Config{
		Image:           testNeedyImage,
		KVMResource:     testKVMResource,
		KVMNodeSelector: labels.Set{testKVMResource: testTrueValue},
		KVMTolerations: []corev1.Toleration{
			{
				Key:      testKVMResource,
				Operator: corev1.TolerationOpExists,
				Effect:   corev1.TaintEffectNoSchedule,
			},
		},
		KVMGroup: testKVMGroup,
	}
}
func needyTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, appsv1.AddToScheme(scheme))
	require.NoError(t, networkingv1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	return scheme
}
func executorWorkspace() *workspacesv1alpha1.Workspace {
	return &workspacesv1alpha1.Workspace{
		Name:      testExecutorName,
		Namespace: testNamespace,
		UID:       "dev-uid",
		Status: workspacesv1alpha1.WorkspaceStatus{Conditions: []metav1.Condition{{
			Type:   workspacesv1alpha1.WorkspaceConditionReady,
			Status: metav1.ConditionTrue,
		}}},
		Spec: workspacesv1alpha1.WorkspaceSpec{
			Needy: &workspacesv1alpha1.WorkspaceNeedy{Executor: &workspacesv1alpha1.WorkspaceNeedyExecutor{}},
		},
	}
}

// readyReason returns the reason of the Actor's Ready condition, or "" when
// it has none.
func readyReason(actor *workspacesv1alpha1.Actor) string {
	ready := meta.FindStatusCondition(actor.Status.Conditions, workspacesv1alpha1.ActorConditionReady)
	if ready == nil {
		return ""
	}

	return ready.Reason
}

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
		Name: needyobj.DaemonName, Namespace: testNamespace,
		Status: appsv1.DeploymentStatus{AvailableReplicas: 1},
	}
}

func daemonClientSecret() *corev1.Secret {
	return &corev1.Secret{
		Name: needyobj.ClientSecretName, Namespace: testNamespace,
		Data: map[string][]byte{needyobj.ClientTokenKey: []byte("needy-client.rc.token")},
	}
}

type actorHarness struct {
	t          *testing.T
	client     client.Client
	daemon     *fakeDaemon
	reconciler *Reconciler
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
	harness.reconciler = NewReconciler(
		kube,
		scheme,
		needyTestConfig(),
		WithDialer(harness.daemon),
		WithClock(func() time.Time {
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

func condition(t *testing.T, actor *workspacesv1alpha1.Actor, condType string) metav1.Condition {
	t.Helper()

	c := meta.FindStatusCondition(actor.Status.Conditions, condType)
	require.NotNil(t, c, "condition %s", condType)

	return *c
}
