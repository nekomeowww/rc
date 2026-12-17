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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

const (
	testNeedyImage  = "example.com/needy:1"
	testActorName   = "review"
	testKVMResource = "example.com/kvm"
	testClusterCIDR = "10.0.0.0/8"
)

func testConfig() Config {
	return Config{
		Image:           testNeedyImage,
		KVMResource:     testKVMResource,
		KVMNodeSelector: labels.Set{testKVMResource: annotationTrue},
		KVMTolerations: []corev1.Toleration{
			{
				Key:      testKVMResource,
				Operator: corev1.TolerationOpExists,
				Effect:   corev1.TaintEffectNoSchedule,
			},
		},
		KVMGroup: 104,
	}
}

func testActor() *workspacesv1alpha1.Actor {
	return &workspacesv1alpha1.Actor{
		Name:      testActorName,
		Namespace: "development",
		UID:       "0123abcd-89ab-cdef-0123-456789abcdef",
		Spec: workspacesv1alpha1.ActorSpec{
			MaxRunDuration: &metav1.Duration{Duration: time.Hour},
		},
	}
}

func TestPodSecurityContext(t *testing.T) {
	t.Parallel()

	sc := PodSecurityContext()
	require.NotNil(t, sc)
	require.NotNil(t, sc.RunAsUser)
	require.NotNil(t, sc.RunAsGroup)
	require.NotNil(t, sc.RunAsNonRoot)
	require.NotNil(t, sc.FSGroup)
	require.NotNil(t, sc.FSGroupChangePolicy)

	assert.Equal(t, DaemonUser, *sc.RunAsUser)
	assert.Equal(t, DaemonUser, *sc.RunAsGroup)
	assert.True(t, *sc.RunAsNonRoot)
	assert.Equal(t, DaemonUser, *sc.FSGroup)
	assert.Equal(t, corev1.FSGroupChangeOnRootMismatch, *sc.FSGroupChangePolicy)
	assert.Empty(t, sc.SupplementalGroups)
}

func TestActorRunnerPod(t *testing.T) {
	t.Parallel()

	t.Run("builds runner pod with KVM isolation and cloned config fields", func(t *testing.T) {
		t.Parallel()

		cfg := testConfig()
		actor := testActor()
		pod := ActorRunnerPod(actor, cfg, nil)

		assert.Equal(t, actor.Namespace, pod.Namespace)
		assert.Equal(t, ActorPodName(actor), pod.Name)
		assert.Equal(t, ComponentActor.String(), pod.Labels[workspacesv1alpha1.NeedyComponentLabel])
		assert.Equal(t, actor.Name, pod.Labels[workspacesv1alpha1.NeedyActorLabel])
		assert.Equal(t, corev1.RestartPolicyNever, pod.Spec.RestartPolicy)
		require.NotNil(t, pod.Spec.AutomountServiceAccountToken)
		assert.False(t, *pod.Spec.AutomountServiceAccountToken)
		require.NotNil(t, pod.Spec.ActiveDeadlineSeconds)
		assert.Equal(t, int64((time.Hour + ActorStartGrace).Seconds()), *pod.Spec.ActiveDeadlineSeconds)
		assert.Equal(t, []int64{104}, pod.Spec.SecurityContext.SupplementalGroups)
		assert.Equal(t, map[string]string{testKVMResource: annotationTrue}, pod.Spec.NodeSelector)
		assert.Len(t, pod.Spec.Tolerations, 1)

		// Mutating pod spec must not mutate shared Config maps/slices.
		pod.Spec.NodeSelector["mutated"] = "yes"
		pod.Spec.Tolerations[0].Key = "mutated"

		assert.NotContains(t, cfg.KVMNodeSelector, "mutated")
		assert.Equal(t, testKVMResource, cfg.KVMTolerations[0].Key)

		container := pod.Spec.Containers[0]
		assert.Equal(t, ActorRunnerContainer, container.Name)
		assert.Equal(t, cfg.Image, container.Image)
		assert.Equal(t, resource.MustParse("1"), container.Resources.Limits[cfg.KVMResource])
		assert.Contains(t, strings.Join(container.Command, " "), "--roles actor --ephemeral")
	})

	t.Run("mounts proxy credentials when proxy secret is configured", func(t *testing.T) {
		t.Parallel()

		proxy := &workspacesv1alpha1.ActorProxy{
			URL: "socks5h://203.0.113.10:1080",
			CredentialsSecretRef: &corev1.SecretKeySelector{
				Name: "proxy-login",
				Key:  "login",
			},
		}
		pod := ActorRunnerPod(testActor(), testConfig(), proxy)

		command := strings.Join(pod.Spec.Containers[0].Command, " ")
		assert.Contains(t, command, "--gateway-upstream socks5h://203.0.113.10:1080")
		assert.Contains(t, command, "--gateway-upstream-credentials-file /etc/needy/proxy/credentials")

		var found bool

		for _, vol := range pod.Spec.Volumes {
			if vol.Name == ActorProxyVolume {
				found = true

				require.NotNil(t, vol.Secret)
				assert.Equal(t, "proxy-login", vol.Secret.SecretName)
				assert.Equal(t, int32(0o440), *vol.Secret.DefaultMode)
			}
		}

		assert.True(t, found)
	})
}

func TestActorBridgePod(t *testing.T) {
	t.Parallel()

	t.Run("builds hardened bridge pod with default port and deep-copied env", func(t *testing.T) {
		t.Parallel()

		actor := testActor()
		binding := workspacesv1alpha1.ActorExecutor{
			Name: "device",
			Endpoint: &workspacesv1alpha1.ActorExecutorEndpoint{
				Image:   "registry.example.invalid/bridge:latest",
				Command: []string{"bridge"},
				Args:    []string{"--listen", "0.0.0.0:7788"},
				Env: []corev1.EnvVar{
					{
						Name:  "TOKEN",
						Value: "secret",
					},
				},
			},
		}

		pod := ActorBridgePod(actor, binding)

		assert.Equal(t, actor.Namespace, pod.Namespace)
		assert.Equal(t, ActorBridgePodName(actor, "device"), pod.Name)
		assert.Equal(t, ComponentBridge.String(), pod.Labels[workspacesv1alpha1.NeedyComponentLabel])
		assert.Equal(t, actor.Name, pod.Labels[workspacesv1alpha1.NeedyActorLabel])
		assert.Equal(t, "device", pod.Labels[workspacesv1alpha1.NeedyExecutorLabel])
		require.NotNil(t, pod.Spec.AutomountServiceAccountToken)
		assert.False(t, *pod.Spec.AutomountServiceAccountToken)
		require.NotNil(t, pod.Spec.SecurityContext)
		assert.True(t, *pod.Spec.SecurityContext.RunAsNonRoot)

		require.Len(t, pod.Spec.Containers, 1)
		c := pod.Spec.Containers[0]
		assert.Equal(t, ActorBridgeContainer, c.Name)
		assert.Equal(t, int32(BridgeDefaultPort), c.Ports[0].ContainerPort)
		assert.Equal(t, BridgePortName, c.Ports[0].Name)
		assert.Nil(t, c.ReadinessProbe)
		require.NotNil(t, c.SecurityContext)
		assert.False(t, *c.SecurityContext.AllowPrivilegeEscalation)
		assert.Equal(t, []corev1.Capability{"ALL"}, c.SecurityContext.Capabilities.Drop)

		// Deep-copy check.
		c.Env[0].Value = "mutated"
		assert.Equal(t, "secret", binding.Endpoint.Env[0].Value)
	})

	t.Run("honors custom port", func(t *testing.T) {
		t.Parallel()

		binding := workspacesv1alpha1.ActorExecutor{
			Name: "device",
			Endpoint: &workspacesv1alpha1.ActorExecutorEndpoint{
				Image: "registry.example.invalid/bridge:latest",
				Port:  8899,
			},
		}

		pod := ActorBridgePod(testActor(), binding)
		assert.Equal(t, int32(8899), pod.Spec.Containers[0].Ports[0].ContainerPort)
	})
}

func TestDaemonDeploymentSpec(t *testing.T) {
	t.Parallel()

	t.Run("without KVM or storage class uses emptyDir and no KVM limits", func(t *testing.T) {
		t.Parallel()

		spec := DaemonDeploymentSpec(testConfig(), 1)
		require.NotNil(t, spec.Replicas)
		assert.Equal(t, int32(1), *spec.Replicas)
		assert.Equal(t, appsv1.RecreateDeploymentStrategyType, spec.Strategy.Type)

		podSpec := spec.Template.Spec
		assert.False(t, *podSpec.AutomountServiceAccountToken)
		assert.Empty(t, podSpec.NodeSelector)
		assert.Empty(t, podSpec.SecurityContext.SupplementalGroups)
		assert.NotNil(t, podSpec.Volumes[0].EmptyDir)
		assert.NotContains(t, podSpec.Containers[0].Resources.Limits, corev1.ResourceName(testKVMResource))
	})

	t.Run("with DaemonKVM and DaemonStorageClass applies KVM and PVC mounts", func(t *testing.T) {
		t.Parallel()

		cfg := testConfig()
		cfg.DaemonKVM = true
		cfg.DaemonStorageClass = "fast"
		cfg.GatewayBlockCIDRs = []string{testClusterCIDR}

		spec := DaemonDeploymentSpec(cfg, 1)
		podSpec := spec.Template.Spec

		require.NotNil(t, podSpec.Volumes[0].PersistentVolumeClaim)
		assert.Equal(t, StateClaimName, podSpec.Volumes[0].PersistentVolumeClaim.ClaimName)
		assert.Equal(t, map[string]string{testKVMResource: annotationTrue}, podSpec.NodeSelector)
		assert.Equal(t, []int64{104}, podSpec.SecurityContext.SupplementalGroups)
		assert.Equal(t, resource.MustParse("1"), podSpec.Containers[0].Resources.Limits[cfg.KVMResource])
		assert.Contains(t, strings.Join(podSpec.Containers[0].Command, " "), "--gateway-block-cidr "+testClusterCIDR)
	})
}

func TestStateClaim(t *testing.T) {
	t.Parallel()

	pvc := StateClaim("development", "fast")
	require.NotNil(t, pvc)
	assert.Equal(t, "development", pvc.Namespace)
	assert.Equal(t, StateClaimName, pvc.Name)
	assert.Equal(t, map[string]string{workspacesv1alpha1.NeedyComponentLabel: ComponentDaemon.String()}, pvc.Labels)
	assert.Equal(t, []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, pvc.Spec.AccessModes)
	require.NotNil(t, pvc.Spec.StorageClassName)
	assert.Equal(t, "fast", *pvc.Spec.StorageClassName)
	assert.Equal(t, resource.MustParse(stateClaimSize), pvc.Spec.Resources.Requests[corev1.ResourceStorage])
}

func TestDaemonServiceSpec(t *testing.T) {
	t.Parallel()

	spec := DaemonServiceSpec()
	assert.Equal(t, DaemonSelector(), spec.Selector)
	require.Len(t, spec.Ports, 2)
	assert.Equal(t, controlPortName, spec.Ports[0].Name)
	assert.Equal(t, int32(ControlPort), spec.Ports[0].Port)
	assert.Equal(t, int32(ControlPort), spec.Ports[0].TargetPort.IntVal)
	assert.Equal(t, gatewayPortName, spec.Ports[1].Name)
	assert.Equal(t, int32(GatewayPort), spec.Ports[1].Port)
	assert.Equal(t, int32(GatewayPort), spec.Ports[1].TargetPort.IntVal)
}

func TestActorMaxRunDuration(t *testing.T) {
	t.Parallel()

	t.Run("NilUsesDefault", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, ActorDefaultMaxRunDuration, ActorMaxRunDuration(&workspacesv1alpha1.Actor{}))
	})

	t.Run("ZeroUsesDefault", func(t *testing.T) {
		t.Parallel()

		actor := &workspacesv1alpha1.Actor{
			Spec: workspacesv1alpha1.ActorSpec{
				MaxRunDuration: &metav1.Duration{Duration: 0},
			},
		}
		assert.Equal(t, ActorDefaultMaxRunDuration, ActorMaxRunDuration(actor))
	})

	t.Run("ExplicitPositive", func(t *testing.T) {
		t.Parallel()

		actor := &workspacesv1alpha1.Actor{
			Spec: workspacesv1alpha1.ActorSpec{
				MaxRunDuration: &metav1.Duration{Duration: 45 * time.Minute},
			},
		}
		assert.Equal(t, 45*time.Minute, ActorMaxRunDuration(actor))
	})
}

func TestApplyKVM(t *testing.T) {
	t.Parallel()

	t.Run("InitializesNilSecurityContextAndLimits", func(t *testing.T) {
		t.Parallel()

		spec := &corev1.PodSpec{
			Containers: []corev1.Container{
				{Name: ActorRunnerContainer},
			},
		}
		cfg := testConfig()

		applyKVM(spec, cfg)

		require.NotNil(t, spec.SecurityContext)
		assert.Equal(t, []int64{cfg.KVMGroup}, spec.SecurityContext.SupplementalGroups)
		assert.Equal(t, map[string]string{testKVMResource: annotationTrue}, spec.NodeSelector)
		assert.Equal(t, cfg.KVMTolerations, spec.Tolerations)
		assert.Equal(t, resource.MustParse("1"), spec.Containers[0].Resources.Limits[cfg.KVMResource])
	})

	t.Run("SkipsSupplementalGroupWhenZero", func(t *testing.T) {
		t.Parallel()

		spec := &corev1.PodSpec{
			Containers: []corev1.Container{
				{Name: ActorRunnerContainer},
			},
		}
		cfg := testConfig()
		cfg.KVMGroup = 0

		applyKVM(spec, cfg)

		assert.Nil(t, spec.SecurityContext)
		assert.Equal(t, resource.MustParse("1"), spec.Containers[0].Resources.Limits[cfg.KVMResource])
	})
}
