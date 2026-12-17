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
	"fmt"
	"maps"
	"slices"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/needy"
)

const (
	daemonContainer = "daemon"
	stateClaimSize  = "2Gi"
	annotationTrue  = "true"

	// StateVolume and FilesVolume name the daemon's state and config volumes.
	StateVolume = "state"
	FilesVolume = "files"
	// DataDirectory is where needy stores VM images and synced feature stores.
	DataDirectory = "/var/lib/needy-data"

	dataVolume      = "data"
	runtimeVolume   = "runtime"
	controlPortName = "control"
	gatewayPortName = "gateway"
	appName         = "needy"
	appNameLabel    = "app.kubernetes.io/name"

	// Directories in the daemon and actor runner Pods. The state holds
	// state.db, trace.db, and run records; DataDirectory holds the base VM
	// image and guest disks; the runtime holds the management socket.
	stateDirectory   = "/var/lib/needy"
	runtimeDirectory = "/run/needy"
	filesDirectory   = "/etc/needy/files"

	// actorCredentialDirectory holds the runner credential. It is not under
	// /var/run, which is /run in many images, where needy keeps its sockets.
	actorCredentialDirectory = "/etc/needy/credential"
	// actorProxyDirectory holds the proxy's USERNAME:PASSWORD.
	actorProxyDirectory       = "/etc/needy/proxy"
	actorProxyCredentialsFile = "credentials"
)

// StateClaim builds the PersistentVolumeClaim for the namespace's needy daemon.
func StateClaim(namespace, storageClass string) *corev1.PersistentVolumeClaim {
	return &corev1.PersistentVolumeClaim{
		Namespace: namespace,
		Name:      StateClaimName,
		Labels:    map[string]string{workspacesv1alpha1.NeedyComponentLabel: ComponentDaemon.String()},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			StorageClassName: &storageClass,
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(stateClaimSize)},
			},
		},
	}
}

// DaemonSelector returns the Pod selector labels for the namespace's needy daemon.
func DaemonSelector() map[string]string {
	return map[string]string{
		workspacesv1alpha1.NeedyComponentLabel: ComponentDaemon.String(),
		appNameLabel:                           appName,
		"app.kubernetes.io/instance":           DaemonName,
	}
}

// DaemonDeploymentSpec builds the DeploymentSpec for the namespace's needy daemon.
func DaemonDeploymentSpec(config Config, replicas int32) appsv1.DeploymentSpec {
	return appsv1.DeploymentSpec{
		Replicas: &replicas,
		Strategy: appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType},
		Selector: &metav1.LabelSelector{MatchLabels: DaemonSelector()},
		Template: daemonTemplate(config),
	}
}

// DaemonServiceSpec builds the ServiceSpec for the namespace's needy daemon.
func DaemonServiceSpec() corev1.ServiceSpec {
	return corev1.ServiceSpec{
		Selector: DaemonSelector(),
		Ports: []corev1.ServicePort{
			{
				Name:       controlPortName,
				Port:       ControlPort,
				TargetPort: intstr.FromInt32(ControlPort),
			},
			{
				Name:       gatewayPortName,
				Port:       GatewayPort,
				TargetPort: intstr.FromInt32(GatewayPort),
			},
		},
	}
}

// ActorMaxRunDuration returns the configured max run duration or the default.
func ActorMaxRunDuration(actor *workspacesv1alpha1.Actor) time.Duration {
	if actor.Spec.MaxRunDuration == nil || actor.Spec.MaxRunDuration.Duration <= 0 {
		return ActorDefaultMaxRunDuration
	}

	return actor.Spec.MaxRunDuration.Duration
}

// ActorBridgePort returns the TCP port for an endpoint executor bridge Pod.
func ActorBridgePort(endpoint *workspacesv1alpha1.ActorExecutorEndpoint) int32 {
	if endpoint != nil && endpoint.Port > 0 {
		return endpoint.Port
	}

	return BridgeDefaultPort
}

// PodSecurityContext builds the base PodSecurityContext for daemon and actor
// runner Pods. Callers that need KVM device access apply supplemental groups
// via applyKVM.
func PodSecurityContext() *corev1.PodSecurityContext {
	return &corev1.PodSecurityContext{
		RunAsUser:           new(DaemonUser),
		RunAsGroup:          new(DaemonUser),
		RunAsNonRoot:        new(true),
		FSGroup:             new(DaemonUser),
		FSGroupChangePolicy: new(corev1.FSGroupChangeOnRootMismatch),
	}
}

// ActorBridgePod constructs a per-Actor isolated bridge Pod for an RBEP
// endpoint executor. Bridge credentials in endpoint.Env stay strictly inside
// this Pod and are never passed to the Actor runner or VM.
func ActorBridgePod(actor *workspacesv1alpha1.Actor, binding workspacesv1alpha1.ActorExecutor) *corev1.Pod {
	endpoint := binding.Endpoint
	port := ActorBridgePort(endpoint)
	deadline := int64((ActorMaxRunDuration(actor) + ActorStartGrace).Seconds())

	env := make([]corev1.EnvVar, len(endpoint.Env))
	for i := range endpoint.Env {
		env[i] = *endpoint.Env[i].DeepCopy()
	}

	return &corev1.Pod{
		Namespace: actor.Namespace,
		Name:      ActorBridgePodName(actor, binding.Name),
		Labels: map[string]string{
			workspacesv1alpha1.NeedyComponentLabel: ComponentBridge.String(),
			workspacesv1alpha1.NeedyActorLabel:     actor.Name,
			workspacesv1alpha1.NeedyExecutorLabel:  binding.Name,
			appNameLabel:                           appName,
		},
		Annotations: map[string]string{"karpenter.sh/do-not-disrupt": annotationTrue},
		Spec: corev1.PodSpec{
			RestartPolicy:                 corev1.RestartPolicyNever,
			AutomountServiceAccountToken:  new(false),
			ActiveDeadlineSeconds:         &deadline,
			TerminationGracePeriodSeconds: new(int64(30)),
			SecurityContext: &corev1.PodSecurityContext{
				RunAsUser:    new(DaemonUser),
				RunAsGroup:   new(DaemonUser),
				RunAsNonRoot: new(true),
				SeccompProfile: &corev1.SeccompProfile{
					Type: corev1.SeccompProfileTypeRuntimeDefault,
				},
			},
			Containers: []corev1.Container{
				{
					Name:      ActorBridgeContainer,
					Image:     endpoint.Image,
					Command:   slices.Clone(endpoint.Command),
					Args:      slices.Clone(endpoint.Args),
					Env:       env,
					Resources: *endpoint.Resources.DeepCopy(),
					Ports: []corev1.ContainerPort{
						{
							Name:          BridgePortName,
							ContainerPort: port,
							Protocol:      corev1.ProtocolTCP,
						},
					},
					// NOTICE: Do not attach a TCPSocket ReadinessProbe here. Under Cilium with
					// strict Ingress NetworkPolicies (needy-bridge admits only needy-daemon Pods),
					// kubelet's host-originated TCPSocket probes are dropped and deadlock the Pod
					// in NotReady. An Exec probe would couple bridge Pods to a specific shell or
					// runtime in the image. Instead, the controller waits for the bridge container
					// to reach Running and pkg/needy.BridgeDialEndpoint retries transient dial errors.
					SecurityContext: &corev1.SecurityContext{
						AllowPrivilegeEscalation: new(false),
						RunAsNonRoot:             new(true),
						Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{corev1.Capability("ALL")}},
						SeccompProfile: &corev1.SeccompProfile{
							Type: corev1.SeccompProfileTypeRuntimeDefault,
						},
					},
				},
			},
		},
	}
}

// ActorRunnerPod runs the ephemeral actor runner. The runner never listens:
// it dials the daemon's control port and gateway, and the VM has no network
// interface. The credential stays in the runner and never enters the VM.
func ActorRunnerPod(actor *workspacesv1alpha1.Actor, config Config, proxy *workspacesv1alpha1.ActorProxy) *corev1.Pod {
	opts := []needy.ActorRunnerOption{
		needy.WithActorAddress("tcp://" + DaemonAddress(actor.Namespace)),
		needy.WithActorGateway("tcp://" + GatewayAddress(actor.Namespace)),
		needy.WithActorCredentialFile(actorCredentialDirectory + "/" + CredentialKey),
		needy.WithActorWorkDir(DataDirectory + "/vm"),
	}
	if proxy != nil {
		opts = append(opts, needy.WithActorUpstream(proxy.URL))
		if proxy.CredentialsSecretRef != nil {
			opts = append(opts, needy.WithActorUpstreamCredentialsFile(actorProxyDirectory+"/"+actorProxyCredentialsFile))
		}
	}

	serve := needy.NewCLI().ActorRunner(opts...)

	resources := *actor.Spec.Resources.DeepCopy()
	if resources.Requests == nil {
		resources.Requests = corev1.ResourceList{
			corev1.ResourceCPU:              resource.MustParse("1500m"),
			corev1.ResourceMemory:           resource.MustParse("4Gi"),
			corev1.ResourceEphemeralStorage: resource.MustParse("10Gi"),
		}
	}

	deadline := int64((ActorMaxRunDuration(actor) + ActorStartGrace).Seconds())

	spec := corev1.PodSpec{
		RestartPolicy:                 corev1.RestartPolicyNever,
		AutomountServiceAccountToken:  new(false),
		ActiveDeadlineSeconds:         &deadline,
		TerminationGracePeriodSeconds: new(int64(30)),
		SecurityContext:               PodSecurityContext(),
		Containers: []corev1.Container{
			{
				Name:      ActorRunnerContainer,
				Image:     config.Image,
				Command:   []string{"sh", "-c", needy.PullBaseImageScript + "mkdir -p " + DataDirectory + "/vm\nexec " + serve.String()},
				Env:       environment(),
				Resources: resources,
				VolumeMounts: []corev1.VolumeMount{
					{
						Name:      dataVolume,
						MountPath: DataDirectory,
					},
					{
						Name:      StateVolume,
						MountPath: stateDirectory,
					},
					{
						Name:      runtimeVolume,
						MountPath: runtimeDirectory,
					},
					{
						Name:      "credential",
						MountPath: actorCredentialDirectory,
						ReadOnly:  true,
					},
				},
				SecurityContext: containerSecurityContext(),
			},
		},
		Volumes: []corev1.Volume{
			{
				Name:     dataVolume,
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
			{
				Name:     StateVolume,
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
			{
				Name:     runtimeVolume,
				EmptyDir: &corev1.EmptyDirVolumeSource{Medium: corev1.StorageMediumMemory},
			},
			{
				Name: "credential",
				Secret: &corev1.SecretVolumeSource{
					SecretName:  ActorCredentialSecretName(actor),
					DefaultMode: new(int32(0o440)),
				},
			},
		},
	}
	if reference := proxyCredentialsReference(proxy); reference != nil {
		// needy refuses a credentials file that other users can read; 0440
		// with the Pod's fsGroup is the narrowest a Secret volume gives.
		spec.Volumes = append(spec.Volumes, corev1.Volume{
			Name: ActorProxyVolume,
			Secret: &corev1.SecretVolumeSource{
				SecretName: reference.Name,
				Items: []corev1.KeyToPath{
					{
						Key:  reference.Key,
						Path: actorProxyCredentialsFile,
					},
				},
				DefaultMode: new(int32(0o440)),
			},
		})
		spec.Containers[0].VolumeMounts = append(spec.Containers[0].VolumeMounts, corev1.VolumeMount{
			Name:      ActorProxyVolume,
			MountPath: actorProxyDirectory,
			ReadOnly:  true,
		})
	}

	applyKVM(&spec, config)

	return &corev1.Pod{
		Namespace: actor.Namespace,
		Name:      ActorPodName(actor),
		Labels: map[string]string{
			workspacesv1alpha1.NeedyComponentLabel: ComponentActor.String(),
			workspacesv1alpha1.NeedyActorLabel:     actor.Name,
			appNameLabel:                           appName,
		},
		// A node consolidation would end the run.
		Annotations: map[string]string{"karpenter.sh/do-not-disrupt": annotationTrue},
		Spec:        spec,
	}
}

// daemonTemplate runs `needy daemon serve` with the flags that a shared
// cluster needs: no host files, the static runners file, and the gateway
// blocked from cluster ranges.
func daemonTemplate(config Config) corev1.PodTemplateSpec {
	cli := needy.NewCLI()
	serve := cli.DaemonServe(
		needy.WithDaemonListen(fmt.Sprintf("tcp://0.0.0.0:%d", ControlPort)),
		needy.WithDaemonGatewayListen(fmt.Sprintf("tcp://0.0.0.0:%d", GatewayPort)),
		needy.WithDaemonRunnersFile(filesDirectory+"/"+RunnersFileKey),
		needy.WithDaemonClientsFile(filesDirectory+"/"+ClientsFileKey),
		needy.WithDaemonGatewayBlockCIDRs(config.GatewayBlockCIDRs...),
	)
	state := corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}
	mounts := []corev1.VolumeMount{
		{
			Name:      StateVolume,
			MountPath: stateDirectory,
		},
		{
			Name:      dataVolume,
			MountPath: DataDirectory,
		},
		{
			Name:      runtimeVolume,
			MountPath: runtimeDirectory,
		},
		{
			Name:      FilesVolume,
			MountPath: filesDirectory,
			ReadOnly:  true,
		},
	}

	if config.DaemonStorageClass != "" {
		state = corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: StateClaimName}}
		// Keep synced agent feature stores (such as ~/.codex and
		// ~/.local/share/opencode), their 3-way merge baselines, and conflict
		// records on the persistent state volume while leaving large ephemeral
		// VM base images on emptyDir.
		for _, dir := range []string{"files", "sync", "conflicts"} {
			mounts = append(mounts, corev1.VolumeMount{
				Name:      StateVolume,
				MountPath: DataDirectory + "/" + dir,
				SubPath:   "data-" + dir,
			})
		}
	}

	container := corev1.Container{
		Name:    daemonContainer,
		Image:   config.Image,
		Command: []string{"sh", "-c", needy.PullBaseImageScript + "exec " + serve.String()},
		Env:     environment(),
		Ports: []corev1.ContainerPort{
			{
				Name:          controlPortName,
				ContainerPort: ControlPort,
			},
			{
				Name:          gatewayPortName,
				ContainerPort: GatewayPort,
			},
		},
		ReadinessProbe: &corev1.Probe{
			Exec:           &corev1.ExecAction{Command: cli.DaemonCheck().Args()},
			PeriodSeconds:  5,
			TimeoutSeconds: 5,
		},
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("250m"),
				corev1.ResourceMemory: resource.MustParse("512Mi"),
			},
			Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("4Gi")},
		},
		VolumeMounts:    mounts,
		SecurityContext: containerSecurityContext(),
	}

	spec := corev1.PodSpec{
		AutomountServiceAccountToken:  new(false),
		TerminationGracePeriodSeconds: new(int64(15)),
		SecurityContext:               PodSecurityContext(),
		Containers:                    []corev1.Container{container},
		Volumes: []corev1.Volume{
			{
				Name:         StateVolume,
				VolumeSource: state,
			},
			{
				Name:     dataVolume,
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
			{
				Name:     runtimeVolume,
				EmptyDir: &corev1.EmptyDirVolumeSource{Medium: corev1.StorageMediumMemory},
			},
			{
				Name: FilesVolume,
				// A directory mount, never subPath: a subPath mount does not
				// receive updates, and needy reloads both files.
				Secret: &corev1.SecretVolumeSource{
					SecretName:  FilesSecretName,
					DefaultMode: new(int32(0o440)),
				},
			},
		},
	}
	if config.DaemonKVM {
		applyKVM(&spec, config)
	}

	return corev1.PodTemplateSpec{
		Labels: DaemonSelector(),
		Spec:   spec,
	}
}

func environment() []corev1.EnvVar {
	return []corev1.EnvVar{
		{
			Name:  "NEEDY_STATE_DIR",
			Value: stateDirectory + "/state",
		},
		{
			Name:  "NEEDY_CACHE_DIR",
			Value: stateDirectory + "/cache",
		},
		{
			Name:  "NEEDY_DATA_DIR",
			Value: DataDirectory,
		},
		{
			Name:  "NEEDY_RUNTIME_DIR",
			Value: runtimeDirectory + "/private",
		},
		{
			Name:  "RUST_LOG",
			Value: "info",
		},
	}
}

func containerSecurityContext() *corev1.SecurityContext {
	return &corev1.SecurityContext{
		AllowPrivilegeEscalation: new(false),
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{corev1.Capability("ALL")}},
	}
}

// applyKVM schedules a Pod on a KVM node and gives its first container
// the KVM device.
func applyKVM(spec *corev1.PodSpec, config Config) {
	spec.NodeSelector = maps.Clone(config.KVMNodeSelector)
	spec.Tolerations = slices.Clone(config.KVMTolerations)

	if config.KVMGroup != 0 {
		if spec.SecurityContext == nil {
			spec.SecurityContext = &corev1.PodSecurityContext{}
		}

		spec.SecurityContext.SupplementalGroups = []int64{config.KVMGroup}
	}

	container := &spec.Containers[0]
	if container.Resources.Limits == nil {
		container.Resources.Limits = corev1.ResourceList{}
	}

	container.Resources.Limits[config.KVMResource] = resource.MustParse("1")
}

func proxyCredentialsReference(proxy *workspacesv1alpha1.ActorProxy) *corev1.SecretKeySelector {
	if proxy == nil {
		return nil
	}

	return proxy.CredentialsSecretRef
}
