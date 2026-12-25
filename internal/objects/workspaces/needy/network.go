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
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

const (
	// managerPodLabel and managerPodValue select the manager's Pods.
	managerPodLabel = "control-plane"
	managerPodValue = "controller-manager"
)

// NamespacePolicies returns the namespace-wide NetworkPolicies for needy:
// actor confinement, daemon ingress/egress, and bridge confinement.
func NamespacePolicies(config Config, namespace string) []*networkingv1.NetworkPolicy {
	return []*networkingv1.NetworkPolicy{
		ActorPolicy(config, namespace),
		DaemonPolicy(config, namespace),
		BridgePolicy(config, namespace),
	}
}

// ActorPolicy confines every actor runner Pod in a namespace. The
// runner's gateway dials the actor's allowed hosts itself, so the Pod reaches
// the internet, but not the cluster or the metadata address; the runner
// refuses the same ranges for the addresses the actor names. Nothing dials
// an actor runner Pod.
func ActorPolicy(config Config, namespace string) *networkingv1.NetworkPolicy {
	return &networkingv1.NetworkPolicy{
		Namespace: namespace,
		Name:      ActorPolicyName,
		Labels:    map[string]string{workspacesv1alpha1.NeedyComponentLabel: ComponentActor.String()},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{workspacesv1alpha1.NeedyComponentLabel: ComponentActor.String()}},
			PolicyTypes: []networkingv1.PolicyType{
				networkingv1.PolicyTypeIngress,
				networkingv1.PolicyTypeEgress,
			},
			Egress: []networkingv1.NetworkPolicyEgressRule{
				{
					To: []networkingv1.NetworkPolicyPeer{internet(config)},
				},
				{
					To:    []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{MatchLabels: DaemonSelector()}}},
					Ports: []networkingv1.NetworkPolicyPort{tcpOrUDP(corev1.ProtocolTCP, ControlPort)},
				},
				dnsRule(),
			},
		},
	}
}

// DaemonPolicy admits the namespace's actor runners and executor
// Workspaces, and the manager, to the daemon's control port. The daemon
// itself dials only the internet: the base VM image and image layers.
func DaemonPolicy(config Config, namespace string) *networkingv1.NetworkPolicy {
	sources := []networkingv1.NetworkPolicyPeer{
		{PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{workspacesv1alpha1.NeedyComponentLabel: ComponentActor.String()}}},
		{PodSelector: &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{
			{
				Key:      WorkspaceManagedByLabel,
				Operator: metav1.LabelSelectorOpExists,
			},
		}}},
	}
	if config.ControllerNamespace != "" {
		sources = append(sources, networkingv1.NetworkPolicyPeer{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{corev1.LabelMetadataName: config.ControllerNamespace}},
			PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{managerPodLabel: managerPodValue}},
		})
	}

	return &networkingv1.NetworkPolicy{
		Namespace: namespace,
		Name:      DaemonPolicyName,
		Labels:    map[string]string{workspacesv1alpha1.NeedyComponentLabel: ComponentDaemon.String()},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: DaemonSelector()},
			PolicyTypes: []networkingv1.PolicyType{
				networkingv1.PolicyTypeIngress,
				networkingv1.PolicyTypeEgress,
			},
			Ingress: []networkingv1.NetworkPolicyIngressRule{
				{
					From:  sources,
					Ports: []networkingv1.NetworkPolicyPort{tcpOrUDP(corev1.ProtocolTCP, ControlPort)},
				},
			},
			Egress: []networkingv1.NetworkPolicyEgressRule{
				{
					To: []networkingv1.NetworkPolicyPeer{internet(config)},
				},
				{
					To: []networkingv1.NetworkPolicyPeer{
						{PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{workspacesv1alpha1.NeedyComponentLabel: ComponentBridge.String()}}},
					},
					Ports: bridgePorts(),
				},
				dnsRule(),
			},
		},
	}
}

// BridgePolicy confines per-Actor RBEP bridge Pods in a namespace.
// Only the namespace's needy daemon may dial a bridge Pod (Actor Pods cannot
// reach it), and the bridge Pod may dial cluster DNS and the public internet
// (excluding cluster CIDRs and the cloud metadata address) to reach external
// relays.
func BridgePolicy(config Config, namespace string) *networkingv1.NetworkPolicy {
	return &networkingv1.NetworkPolicy{
		Namespace: namespace,
		Name:      BridgePolicyName,
		Labels:    map[string]string{workspacesv1alpha1.NeedyComponentLabel: ComponentBridge.String()},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{workspacesv1alpha1.NeedyComponentLabel: ComponentBridge.String()}},
			PolicyTypes: []networkingv1.PolicyType{
				networkingv1.PolicyTypeIngress,
				networkingv1.PolicyTypeEgress,
			},
			Ingress: []networkingv1.NetworkPolicyIngressRule{
				{
					From: []networkingv1.NetworkPolicyPeer{
						{PodSelector: &metav1.LabelSelector{MatchLabels: DaemonSelector()}},
					},
					Ports: bridgePorts(),
				},
			},
			Egress: []networkingv1.NetworkPolicyEgressRule{
				{
					To: []networkingv1.NetworkPolicyPeer{internet(config)},
				},
				dnsRule(),
			},
		},
	}
}

// ActorProxyPolicy admits one actor runner Pod to its proxy: the selected
// Pods, or the URL's address when it is an IP address. A proxy named by a
// host outside the cluster is reachable through ActorPolicy already.
func ActorProxyPolicy(actor *workspacesv1alpha1.Actor, proxy *workspacesv1alpha1.ActorProxy) (*networkingv1.NetworkPolicy, error) {
	parsed, err := url.Parse(proxy.URL)
	if err != nil {
		if urlErr, ok := errors.AsType[*url.Error](err); ok {
			return nil, fmt.Errorf("parse proxy URL: %w", urlErr.Err)
		}

		return nil, fmt.Errorf("parse proxy URL: %w", err)
	}

	port, err := strconv.ParseInt(parsed.Port(), 10, 32)
	if err != nil || port <= 0 || port > 65535 {
		sanitized := *parsed
		sanitized.User = nil

		return nil, errors.New("proxy URL " + sanitized.String() + " has no valid port")
	}

	var peer networkingv1.NetworkPolicyPeer

	switch address := net.ParseIP(parsed.Hostname()); {
	case proxy.PodSelector != nil:
		peer = networkingv1.NetworkPolicyPeer{PodSelector: proxy.PodSelector.DeepCopy()}
	case address != nil:
		bits := 32
		if address.To4() == nil {
			bits = 128
		}

		peer = networkingv1.NetworkPolicyPeer{IPBlock: &networkingv1.IPBlock{CIDR: fmt.Sprintf("%s/%d", address, bits)}}
	default:
		return nil, nil
	}

	return &networkingv1.NetworkPolicy{
		Namespace: actor.Namespace,
		Name:      ActorProxyPolicyName(actor),
		Labels:    map[string]string{workspacesv1alpha1.NeedyComponentLabel: ComponentActor.String()},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{workspacesv1alpha1.NeedyActorLabel: actor.Name}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Egress: []networkingv1.NetworkPolicyEgressRule{
				{
					To:    []networkingv1.NetworkPolicyPeer{peer},
					Ports: []networkingv1.NetworkPolicyPort{tcpOrUDP(corev1.ProtocolTCP, int32(port))},
				},
			},
		},
	}, nil
}

// internet is the internet without the cluster's ranges and the cloud
// metadata address. Under a CNI that replaces kube-proxy a ClusterIP may be
// rewritten to a node address before policy applies, so the node ranges
// belong in config.GatewayBlockCIDRs too.
func internet(config Config) networkingv1.NetworkPolicyPeer {
	except := append(make([]string, 0), config.GatewayBlockCIDRs...)
	except = append(except, MetadataCIDR)

	return networkingv1.NetworkPolicyPeer{IPBlock: &networkingv1.IPBlock{CIDR: "0.0.0.0/0", Except: except}}
}

func dnsRule() networkingv1.NetworkPolicyEgressRule {
	return networkingv1.NetworkPolicyEgressRule{
		To: []networkingv1.NetworkPolicyPeer{
			{
				NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{corev1.LabelMetadataName: "kube-system"}},
				PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"k8s-app": "kube-dns"}},
			},
		},
		Ports: []networkingv1.NetworkPolicyPort{
			tcpOrUDP(corev1.ProtocolUDP, 53),
			tcpOrUDP(corev1.ProtocolTCP, 53),
		},
	}
}

func tcpOrUDP(protocol corev1.Protocol, port int32) networkingv1.NetworkPolicyPort {
	value := intstr.FromInt32(port)

	return networkingv1.NetworkPolicyPort{
		Protocol: &protocol,
		Port:     &value,
	}
}

func tcpNamedPort(name string) networkingv1.NetworkPolicyPort {
	protocol := corev1.ProtocolTCP
	value := intstr.FromString(name)

	return networkingv1.NetworkPolicyPort{
		Protocol: &protocol,
		Port:     &value,
	}
}

func bridgePorts() []networkingv1.NetworkPolicyPort {
	return []networkingv1.NetworkPolicyPort{
		tcpOrUDP(corev1.ProtocolTCP, BridgeDefaultPort),
		tcpNamedPort(BridgePortName),
	}
}
