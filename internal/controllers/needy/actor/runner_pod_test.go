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
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/yaml"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyobj "github.com/nekomeowww/rc/internal/objects/workspaces/needy"
	"github.com/nekomeowww/rc/pkg/needy"
	"github.com/nekomeowww/rc/pkg/needy/profile"
)

func TestActorWaitsForItsRunnerBeforeCheckingPlacement(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	harness.daemon.offline[testActorRunner] = true
	harness.daemon.placement = assert.AnError
	result := harness.reconcile()

	actor := harness.actor()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseStarting, actor.Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonWaitingForRunner, readyReason(actor))
	assert.Positive(t, result.RequeueAfter)
	assert.Empty(t, harness.daemon.created)

	pod := harness.pod()
	pod.Status.Phase = corev1.PodFailed
	require.NoError(t, harness.client.Status().Update(context.Background(), pod))
	harness.reconcile()
	actor = harness.actor()
	assert.Equal(t, workspacesv1alpha1.ActorPhaseFailed, actor.Status.Phase)
	assert.Equal(t, workspacesv1alpha1.ActorReasonRunnerFailed, readyReason(actor))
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
	assert.Equal(t, workspacesv1alpha1.ActorReasonInvalidProfile, readyReason(actor))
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
	harness.now = harness.now.Add(podLinger)
	harness.reconcile()
	harness.reconcile()
	assert.Equal(t, []string{testActorRunner, testActorRunner}, harness.daemon.revoked)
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

		reconciler := NewReconciler(kube, scheme, needyTestConfig(), WithDialer(newFakeDaemon()))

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
		reconciler := NewReconciler(kube, scheme, cfg, WithDialer(newFakeDaemon()))

		_, err := reconciler.Reconcile(context.Background(), reconcile.Request{Namespace: testNamespace, Name: testActorName})
		require.ErrorIs(t, err, apiBoom)

		var updated workspacesv1alpha1.Actor
		require.NoError(t, kube.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: testActorName}, &updated))
		assert.NotEqual(t, workspacesv1alpha1.ActorPhaseFailed, updated.Status.Phase)
	})
}

const (
	testClusterRange    = "10.0.0.0/8"
	testProxySecret     = "proxy-login"
	testProxyCredential = "login"
)

func TestActorProxyPolicy(t *testing.T) {
	t.Parallel()

	selected, err := needyobj.ActorProxyPolicy(testActor(), &workspacesv1alpha1.ActorProxy{
		URL:         "socks5h://proxy:1080",
		PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "proxy"}},
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{workspacesv1alpha1.NeedyActorLabel: testActorName}, selected.Spec.PodSelector.MatchLabels)
	assert.Equal(t, []networkingv1.PolicyType{networkingv1.PolicyTypeEgress}, selected.Spec.PolicyTypes)
	assert.Equal(t, map[string]string{"app": "proxy"}, selected.Spec.Egress[0].To[0].PodSelector.MatchLabels)
	assert.Equal(t, int32(1080), selected.Spec.Egress[0].Ports[0].Port.IntVal)

	address, err := needyobj.ActorProxyPolicy(testActor(), &workspacesv1alpha1.ActorProxy{URL: "socks5h://203.0.113.7:1081"})
	require.NoError(t, err)
	assert.Equal(t, "203.0.113.7/32", address.Spec.Egress[0].To[0].IPBlock.CIDR)

	external, err := needyobj.ActorProxyPolicy(testActor(), &workspacesv1alpha1.ActorProxy{URL: "socks5h://proxy.example.com:1080"})
	require.NoError(t, err)
	assert.Nil(t, external, "a proxy on the internet is reachable under the actor policy")

	_, err = needyobj.ActorProxyPolicy(testActor(), &workspacesv1alpha1.ActorProxy{URL: "socks5h://proxy-user:super-secret@proxy.example.invalid"})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "proxy-user")
	assert.NotContains(t, err.Error(), "super-secret")
	assert.Contains(t, err.Error(), "proxy.example.invalid")
}

func TestActorRunsThroughItsProxy(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	harness.reconciler.Config.NetworkPolicies = true
	actor := harness.actor()
	actor.Spec.Proxy = &workspacesv1alpha1.ActorProxy{
		URL: testProxyURL,
		CredentialsSecretRef: &corev1.SecretKeySelector{
			Name: testProxySecret,
			Key:  testProxyCredential,
		},
	}
	require.NoError(t, harness.client.Update(context.Background(), actor))
	harness.reconcile()

	pod := harness.pod()
	assert.Equal(t, testActorName, pod.Labels[workspacesv1alpha1.NeedyActorLabel])
	command := strings.Join(pod.Spec.Containers[0].Command, " ")
	assert.Contains(t, command, "--gateway-upstream socks5h://203.0.113.10:1080 --gateway-upstream-credentials-file /etc/needy/proxy/credentials")

	var volume *corev1.Volume

	for i := range pod.Spec.Volumes {
		if pod.Spec.Volumes[i].Name == needyobj.ActorProxyVolume {
			volume = &pod.Spec.Volumes[i]
		}
	}

	require.NotNil(t, volume)
	assert.Equal(t, testProxySecret, volume.Secret.SecretName)
	assert.Equal(t, []corev1.KeyToPath{
		{
			Key:  testProxyCredential,
			Path: "credentials",
		},
	}, volume.Secret.Items)
	assert.Equal(t, int32(0o440), *volume.Secret.DefaultMode)

	var policy networkingv1.NetworkPolicy

	require.NoError(t, harness.client.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: testActorName + "-needy-proxy"}, &policy))
	assert.Equal(t, "203.0.113.10/32", policy.Spec.Egress[0].To[0].IPBlock.CIDR)
	assert.Equal(t, testActorName, policy.OwnerReferences[0].Name)
}

func TestActorProxyWithoutPoliciesAddsNone(t *testing.T) {
	t.Parallel()

	harness := newActorHarness(t, executorWorkspace(), daemonClientSecret(), availableDaemon())
	actor := harness.actor()
	actor.Spec.Proxy = &workspacesv1alpha1.ActorProxy{URL: testProxyURL}
	require.NoError(t, harness.client.Update(context.Background(), actor))
	harness.reconcile()

	assert.Contains(t, strings.Join(harness.pod().Spec.Containers[0].Command, " "), "--gateway-upstream socks5h://203.0.113.10:1080")

	var policies networkingv1.NetworkPolicyList

	require.NoError(t, harness.client.List(context.Background(), &policies))
	assert.Empty(t, policies.Items, "an Egress policy for the proxy alone would cut the Pod off from the daemon")
}

// ROOT CAUSE:
// The interactive Actor sample referenced a Workspace that did not enable its
// executor or initialize the project directory. The paired smoke sample owns
// those prerequisites and exercises routing without model credentials.
func TestPairedSmokeSample(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile("../../../../config/samples/workspaces_v1alpha1_needy_smoke.yaml")
	require.NoError(t, err)

	normalized := strings.ReplaceAll(string(data), "\r\n", "\n")
	documents := strings.Split(normalized, "\n---\n")
	require.Len(t, documents, 2)

	var workspace workspacesv1alpha1.Workspace
	require.NoError(t, yaml.UnmarshalStrict([]byte(documents[0]), &workspace))

	var actor workspacesv1alpha1.Actor
	require.NoError(t, yaml.UnmarshalStrict([]byte(documents[1]), &actor))
	require.NotNil(t, workspace.Spec.Needy)
	require.NotNil(t, workspace.Spec.Needy.Executor)
	require.Len(t, actor.Spec.Executors, 1)
	assert.Equal(t, workspace.Name, actor.Spec.Executors[0].WorkspaceRef.Name)
	assert.NotEmpty(t, workspace.Spec.Lifecycle.Initialize)
	assert.Empty(t, actor.Spec.Env)
	profiles, err := needy.NewLaunchProfilesFromString(
		actor.Spec.Profile.Inline,
		needy.WithActorRunner("actor-smoke"),
		needy.WithExecutors(map[string]needy.ExecutorBinding{
			"dev": {Runner: needyobj.WorkspaceRunnerName(workspace.Name)},
		}),
	)
	require.NoError(t, err)
	decoded, err := profile.Decode([]byte(profiles.RunYAML))
	require.NoError(t, err)
	assert.Nil(t, decoded.Actor.Image, "the smoke path uses the base image without feature builds")
}
