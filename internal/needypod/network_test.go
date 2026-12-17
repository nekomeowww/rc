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

package needypod

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

func TestNamespacePolicies(t *testing.T) {
	t.Parallel()

	cfg := testConfig()
	cfg.GatewayBlockCIDRs = []string{testClusterCIDR}
	cfg.ControllerNamespace = "rc-system"

	policies := NamespacePolicies(cfg, "development")
	require.Len(t, policies, 3)

	byName := make(map[string]*networkingv1.NetworkPolicy, len(policies))
	for _, p := range policies {
		byName[p.Name] = p
	}

	actorPolicy := byName[ActorPolicyName]
	require.NotNil(t, actorPolicy)
	assert.Equal(t, "development", actorPolicy.Namespace)
	assert.Empty(t, actorPolicy.Spec.Ingress)
	require.Len(t, actorPolicy.Spec.Egress, 3)
	assert.Equal(t, []string{testClusterCIDR, MetadataCIDR}, actorPolicy.Spec.Egress[0].To[0].IPBlock.Except)
	assert.Equal(t, int32(ControlPort), actorPolicy.Spec.Egress[1].Ports[0].Port.IntVal)

	daemonPolicy := byName[DaemonPolicyName]
	require.NotNil(t, daemonPolicy)
	require.Len(t, daemonPolicy.Spec.Ingress[0].From, 3)
	assert.Equal(t, "rc-system", daemonPolicy.Spec.Ingress[0].From[2].NamespaceSelector.MatchLabels[corev1.LabelMetadataName])
	require.Len(t, daemonPolicy.Spec.Egress, 3)
	assert.Equal(t, ComponentBridge.String(), daemonPolicy.Spec.Egress[1].To[0].PodSelector.MatchLabels[workspacesv1alpha1.NeedyComponentLabel])

	bridgePolicy := byName[BridgePolicyName]
	require.NotNil(t, bridgePolicy)
	require.Len(t, bridgePolicy.Spec.Ingress, 1)
	assert.Equal(t, DaemonSelector(), bridgePolicy.Spec.Ingress[0].From[0].PodSelector.MatchLabels)
	require.Len(t, bridgePolicy.Spec.Egress, 2)
	assert.Equal(t, []string{testClusterCIDR, MetadataCIDR}, bridgePolicy.Spec.Egress[0].To[0].IPBlock.Except)
}

func TestActorProxyPolicy(t *testing.T) {
	t.Parallel()

	t.Run("admits selected Pods", func(t *testing.T) {
		t.Parallel()

		policy, err := ActorProxyPolicy(testActor(), &workspacesv1alpha1.ActorProxy{
			URL:         "socks5h://proxy:1080",
			PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "proxy"}},
		})
		require.NoError(t, err)
		require.NotNil(t, policy)
		assert.Equal(t, ActorProxyPolicyName(testActor()), policy.Name)
		assert.Equal(t, []networkingv1.PolicyType{networkingv1.PolicyTypeEgress}, policy.Spec.PolicyTypes)
		assert.Equal(t, map[string]string{"app": "proxy"}, policy.Spec.Egress[0].To[0].PodSelector.MatchLabels)
		assert.Equal(t, int32(1080), policy.Spec.Egress[0].Ports[0].Port.IntVal)
	})

	t.Run("admits IPv4 and IPv6 literal addresses", func(t *testing.T) {
		t.Parallel()

		v4, err := ActorProxyPolicy(testActor(), &workspacesv1alpha1.ActorProxy{URL: "socks5h://203.0.113.7:1081"})
		require.NoError(t, err)
		require.NotNil(t, v4)
		assert.Equal(t, "203.0.113.7/32", v4.Spec.Egress[0].To[0].IPBlock.CIDR)

		v6, err := ActorProxyPolicy(testActor(), &workspacesv1alpha1.ActorProxy{URL: "socks5h://[2001:db8::1]:1082"})
		require.NoError(t, err)
		require.NotNil(t, v6)
		assert.Equal(t, "2001:db8::1/128", v6.Spec.Egress[0].To[0].IPBlock.CIDR)
	})

	t.Run("returns nil for external hostname", func(t *testing.T) {
		t.Parallel()

		policy, err := ActorProxyPolicy(testActor(), &workspacesv1alpha1.ActorProxy{URL: "socks5h://proxy.example.com:1080"})
		require.NoError(t, err)
		assert.Nil(t, policy)
	})

	t.Run("rejects missing port without leaking credentials", func(t *testing.T) {
		t.Parallel()

		policy, err := ActorProxyPolicy(testActor(), &workspacesv1alpha1.ActorProxy{URL: "socks5h://user:secret@proxy.example.invalid"})
		require.ErrorContains(t, err, "proxy.example.invalid")
		assert.Nil(t, policy)
		assert.NotContains(t, err.Error(), "user")
		assert.NotContains(t, err.Error(), "secret")
	})

	t.Run("rejects invalid URL and out-of-range port", func(t *testing.T) {
		t.Parallel()

		policy, err := ActorProxyPolicy(testActor(), &workspacesv1alpha1.ActorProxy{URL: "://invalid"})
		require.ErrorContains(t, err, "parse proxy URL")
		assert.Nil(t, policy)

		policy, err = ActorProxyPolicy(testActor(), &workspacesv1alpha1.ActorProxy{URL: "socks5h://proxy.example.invalid:70000"})
		require.ErrorContains(t, err, "has no valid port")
		assert.Nil(t, policy)
	})
}
