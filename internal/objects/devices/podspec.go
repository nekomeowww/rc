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

package devices

import (
	"cmp"
	"fmt"
	"maps"
	"net"
	"slices"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/cliargs"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/podspec"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/utils/digest"
	"github.com/nekomeowww/rc/pkg/x86sim"
)

// DeviceModelEnv is the environment variable of the runtime container that holds
// the resolved device model.
const DeviceModelEnv = "RC_DEVICE_MODEL"

const (
	DeviceRuntimeContainerName = podmanifest.DeviceContainerName
	stateVolumeName            = "device-state"
	stateVolumeMountPath       = "/var/lib/rc-device"
	internalTokenVolumeName    = "internal-lifecycle-token"
	internalTokenMountPath     = podmanifest.InternalTokenDirectory
	InternalTokenSecretKey     = "token"
	accessTokenVolumeName      = "device-access-token"
	accessTokenMountPath       = "/run/rc-access"
	DeviceTokenSecretKey       = "token"
	RcKubeVolumeName           = "rc-kube-bin"
	RcKubeMountPath            = "/var/lib/rc-kube/bin"
	rcKubeBinSubPath           = "usr/local/bin"
	DefaultHardwarePort        = podmanifest.DefaultHardwarePort
	defaultX86SimDisplayPort   = x86sim.DefaultDisplayPort
)

// rcKubeRunMountPath is the Linux podlayout Run directory, where rc-kube run
// serves the Module table on rc-kube.sock.
//
// NOTICE: the x86sim image runs as a non-root user that cannot create
// /run/rc, so the Device Pod mounts the EmptyDir rcKubeRunVolumeName there.
const (
	rcKubeRunVolumeName = "rc-kube-run"
	rcKubeRunMountPath  = "/run/rc"
)

func BuildPVC(namespace, name string, plan *RuntimePlan, labels map[string]string) *corev1.PersistentVolumeClaim {
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
			Name:      name,
			Namespace: namespace,
			Labels:    maps.Clone(labels),
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{
				corev1.ReadWriteOnce,
			},
			StorageClassName: plan.StorageClassName.ToPtr(),
			VolumeMode:       plan.VolumeMode.ToPtr(),
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: plan.StorageSize.ToValue().DeepCopy(),
				},
			},
		},
	}
}

func BuildPod(
	namespace string,
	name string,
	pvcName string,
	internalTokenSecretName string,
	accessTokenSecretName string,
	plan *RuntimePlan,
	labels map[string]string,
	annotations map[string]string,
	pauseWhenReady bool,
) (*corev1.Pod, error) {
	stateVol := podspec.PVC(stateVolumeName, pvcName)
	internalTokenVol := podspec.Secret(internalTokenVolumeName, internalTokenSecretName, podspec.SecretFileMode)

	attachments := make([]podspec.Attachment, 0, 4+len(plan.Assets))
	attachments = append(attachments,
		stateVol.Mount(stateVolumeMountPath),
		internalTokenVol.Mount(internalTokenMountPath, podspec.ReadOnly()),
	)

	if accessTokenSecretName != "" {
		accessTokenVol := podspec.Secret(accessTokenVolumeName, accessTokenSecretName, podspec.SecretFileMode)
		attachments = append(attachments, accessTokenVol.Mount(accessTokenMountPath, podspec.ReadOnly()))
	}

	if plan.RCKubeImage != "" {
		rcKubeVol := podspec.Image(RcKubeVolumeName, plan.RCKubeImage, corev1.PullIfNotPresent)
		attachments = append(attachments, rcKubeVol.Mount(
			RcKubeMountPath,
			podspec.ReadOnly(),
			podspec.SubPath(rcKubeBinSubPath),
		))
	}

	for _, asset := range plan.Assets {
		pullPolicy := asset.PullPolicy
		if pullPolicy == "" {
			pullPolicy = corev1.PullIfNotPresent
		}

		assetVol := podspec.Image(assetVolumeName(asset.Name), asset.Image, pullPolicy)

		mountOpts := []podspec.MountOption{podspec.ReadOnly()}
		if asset.SubPath != "" {
			mountOpts = append(mountOpts, podspec.SubPath(asset.SubPath))
		}

		attachments = append(attachments, assetVol.Mount(asset.MountPath, mountOpts...))
	}

	ports := make([]corev1.ContainerPort, 0, len(plan.Endpoints)+2)
	ports = append(ports,
		corev1.ContainerPort{
			Name:          "rc-internal",
			ContainerPort: podmanifest.DefaultInternalLifecyclePort,
			Protocol:      corev1.ProtocolTCP,
		},
		corev1.ContainerPort{
			Name:          "rc-hardware",
			ContainerPort: DefaultHardwarePort,
			Protocol:      corev1.ProtocolTCP,
		},
	)

	for _, ep := range plan.Endpoints {
		ports = append(ports, corev1.ContainerPort{
			Name:          formatPortName(ep.Name),
			ContainerPort: ep.Port,
			Protocol:      corev1.ProtocolTCP,
		})
	}

	resolvedModel := plan.Model
	if plan.Driver.X86Sim != nil && plan.Driver.X86Sim.Model != "" {
		resolvedModel = plan.Driver.X86Sim.Model
	}

	// NOTICE: serve-device read the RC_DEVICE_* variables; the device Module
	// reads only the Pod Manifest. They stay for Device images that run
	// their own entrypoint.
	env := make([]corev1.EnvVar, 0, len(plan.Env)+7)
	env = append(env,
		corev1.EnvVar{
			Name:  DeviceModelEnv,
			Value: resolvedModel,
		},
		corev1.EnvVar{
			Name:  "RC_DEVICE_DRIVER",
			Value: string(plan.Driver.Kind()),
		},
		corev1.EnvVar{
			Name:  "RC_DEVICE_INTERNAL_PORT",
			Value: strconv.Itoa(int(podmanifest.DefaultInternalLifecyclePort)),
		},
		corev1.EnvVar{
			Name:  "RC_DEVICE_INTERNAL_TOKEN_FILE",
			Value: internalTokenMountPath + "/" + InternalTokenSecretKey,
		},
	)

	if pauseWhenReady {
		env = append(env, corev1.EnvVar{
			Name:  "RC_DEVICE_PAUSE_WHEN_READY",
			Value: "true",
		})
	}

	if plan.Driver.X86Sim != nil {
		if plan.Driver.X86Sim.Fidelity != "" {
			env = append(env, corev1.EnvVar{
				Name:  "RC_DEVICE_FIDELITY",
				Value: string(plan.Driver.X86Sim.Fidelity),
			})
		}

		if ptr.Deref(plan.Driver.X86Sim.NonRoot, true) {
			env = append(env, corev1.EnvVar{
				Name:  "X86SIM_DARLING_MODE",
				Value: "nonroot",
			})
		}
	}

	env = append(env, plan.Env...)

	encodedManifest, err := encodeManifest(plan, accessTokenSecretName != "", pauseWhenReady)
	if err != nil {
		return nil, fmt.Errorf("build Device Pod %s/%s: %w", namespace, name, err)
	}

	if encodedManifest != "" {
		runVol := podspec.EmptyDir(rcKubeRunVolumeName)
		attachments = append(attachments, runVol.Mount(rcKubeRunMountPath))
	}

	sidecarSpecs := make([]podspec.ContainerSpec, 0, len(plan.Sidecars))
	for i := range plan.Sidecars {
		sidecarSpecs = append(sidecarSpecs, podspec.FromContainer(plan.Sidecars[i]))
	}

	pod, err := podspec.NewPod(func(podSpec *podspec.Pod) {
		podSpec.RestartPolicy(corev1.RestartPolicyOnFailure)
		podSpec.TerminationGracePeriodSeconds(int64(podmanifest.TerminationGracePeriod.Seconds()))
		if plan.RuntimeClassName.IsSet() {
			podSpec.RuntimeClassName(plan.RuntimeClassName.ToValue())
		}

		podSpec.ServiceAccountName(plan.ServiceAccount)
		if len(plan.ImagePullSecrets) > 0 {
			podSpec.ImagePullSecrets(plan.ImagePullSecrets...)
		}

		if req := plan.RuntimeDef.Pod; req != nil {
			if req.HostUsers != nil {
				podSpec.HostUsers(*req.HostUsers)
			}

			podSpec.Scheduling(func(s *podspec.Scheduling) {
				if req.NodeSelector != nil {
					s.NodeSelector(req.NodeSelector)
				}

				if req.Affinity != nil {
					s.Affinity(req.Affinity)
				}

				if len(req.Tolerations) > 0 {
					s.Tolerations(req.Tolerations...)
				}
			})
		}

		if podSC := devicePodSecurityContext(plan); podSC != nil {
			podSpec.SecurityContext(podSC)
		}

		podSpec.Container(DeviceRuntimeContainerName, plan.Image, func(container *podspec.Container) {
			if encodedManifest != "" {
				container.Command(RcKubeMountPath+"/rc-kube", podmanifest.RunSubcommand)
				container.Args(cliargs.New().
					String(podmanifest.ContainerFlag, podmanifest.DeviceContainerName).
					String(podmanifest.ManifestFlag, encodedManifest).
					Strings()...)
			}

			container.Ports(ports...)
			container.Env(appendDeviceDriverEnv(env, plan)...)
			if len(plan.EnvFrom) > 0 {
				container.EnvFrom(plan.EnvFrom...)
			}

			container.Attach(attachments...)
			container.Resources(plan.PodPlan.Resources)

			if containerSC := deviceContainerSecurityContext(plan); containerSC != nil {
				container.SecurityContext(containerSC)
			}
		})

		if len(sidecarSpecs) > 0 {
			podSpec.Containers(sidecarSpecs...)
		}
	}).BuildPod(metav1.ObjectMeta{
		Name:        name,
		Namespace:   namespace,
		Labels:      maps.Clone(labels),
		Annotations: maps.Clone(annotations),
	})
	if err != nil {
		return nil, fmt.Errorf("build Device Pod %s/%s: %w", namespace, name, err)
	}

	plan.PodPlan.ApplyToPod(pod, DeviceRuntimeContainerName)

	return pod, nil
}

func appendDeviceDriverEnv(env []corev1.EnvVar, plan *RuntimePlan) []corev1.EnvVar {
	if plan.Driver.X86Sim != nil && !ptr.Deref(plan.Driver.X86Sim.NonRoot, true) {
		return append(env, corev1.EnvVar{Name: "X86SIM_DARLING_MODE", Value: ""})
	}

	return env
}

func devicePodSecurityContext(plan *RuntimePlan) *corev1.PodSecurityContext {
	if plan.Driver.X86Sim == nil || !ptr.Deref(plan.Driver.X86Sim.NonRoot, true) {
		return nil
	}

	fsGroupChangePolicy := corev1.FSGroupChangeOnRootMismatch

	return &corev1.PodSecurityContext{
		RunAsNonRoot:        ptr.To(true),
		RunAsUser:           ptr.To[int64](1000),
		RunAsGroup:          ptr.To[int64](1000),
		FSGroup:             ptr.To[int64](1000),
		FSGroupChangePolicy: &fsGroupChangePolicy,
		SeccompProfile: &corev1.SeccompProfile{
			Type: corev1.SeccompProfileTypeRuntimeDefault,
		},
	}
}

func deviceContainerSecurityContext(plan *RuntimePlan) *corev1.SecurityContext {
	if plan.Driver.X86Sim == nil {
		return nil
	}

	if ptr.Deref(plan.Driver.X86Sim.NonRoot, true) {
		return &corev1.SecurityContext{
			RunAsNonRoot:             ptr.To(true),
			AllowPrivilegeEscalation: ptr.To(false),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{
					"ALL",
				},
			},
		}
	}

	return &corev1.SecurityContext{
		RunAsNonRoot: ptr.To(false),
		RunAsUser:    ptr.To[int64](0),
		RunAsGroup:   ptr.To[int64](0),
	}
}

// runsDeviceModule reports whether the Device Pod of cfg runs rc-kube run
// with the device Module. Other Pods run their image entrypoint.
func runsDeviceModule(cfg *managerconfig.ResolvedDeviceConfig) bool {
	return cfg.RCKubeImage != "" && cfg.Driver.X86Sim != nil
}

// NewManifest returns the Pod Manifest of the Device Pod that plan decides,
// or nil when the Pod runs its image entrypoint instead of the device
// Module. hardware serves DeviceHardwareService with the access token the Pod
// mounts; warm Pods have none. pauseWhenReady pauses the auto-started guest
// once it is ready, for warm Pods. The manifest has a gpu entry when the plan
// enables the gpu Feature, so its entries match status.runtime.features one
// to one.
func NewManifest(plan *RuntimePlan, hardware bool, pauseWhenReady bool) *podmanifest.Manifest {
	entry := newDeviceEntry(plan.ResolvedDeviceConfig, hardware, pauseWhenReady)
	if entry == nil {
		return nil
	}

	manifest := &podmanifest.Manifest{
		APIVersion:  podmanifest.APIVersion,
		Fingerprint: plan.Resolution.Plan.Fingerprint,
		Device:      entry,
	}

	// NOTICE: the Device container has no gpu-cdi Module: the GPU reaches
	// the container through its resource claim or extended resource. The
	// entry records the decided mode only, and DockerCDI stays false, as a
	// Device Pod has no Docker sidecar.
	if mode, ok := plan.Resolution.Plan.FeatureMode(runtimedef.FeatureGPU); ok {
		manifest.GPU = &podmanifest.GPU{Mode: runtimedef.GPUMode(mode)}
	}

	return manifest
}

// newDeviceEntry returns the Device entry of the Pod Manifest of a Device Pod
// of cfg, or nil when the Pod runs its image entrypoint. It reads only cfg,
// so the planner can fingerprint the entry before the resolver runs.
func newDeviceEntry(cfg *managerconfig.ResolvedDeviceConfig, hardware bool, pauseWhenReady bool) *podmanifest.Device {
	if !runsDeviceModule(cfg) {
		return nil
	}

	x86 := cfg.Driver.X86Sim

	displayPort := x86.DisplayPort
	if displayPort <= 0 {
		displayPort = defaultX86SimDisplayPort
	}

	entry := &podmanifest.Device{
		InternalListen:    ":" + strconv.Itoa(int(podmanifest.DefaultInternalLifecyclePort)),
		InternalTokenFile: internalTokenMountPath + "/" + InternalTokenSecretKey,
		AutoStart:         true,
		PauseWhenReady:    pauseWhenReady,
		X86Sim: &podmanifest.DeviceX86Sim{
			Model:        cmp.Or(x86.Model, cfg.Model),
			RuntimeBuild: cmp.Or(x86.RuntimeBuild, cfg.OSBuild),
			Fidelity:     x86.Fidelity,
			DisplayPort:  displayPort,
			Foldable:     cfg.Foldable,
		},
	}

	if hardware {
		entry.HardwareListen = ":" + strconv.Itoa(int(DefaultHardwarePort))
		entry.HardwareTokenFile = accessTokenMountPath + "/" + DeviceTokenSecretKey
	}

	for _, asset := range cfg.Assets {
		if asset.MountPath != "" && asset.TargetPath != "" {
			entry.X86Sim.AssetLinks = append(entry.X86Sim.AssetLinks, podmanifest.DeviceAssetLink{
				Source: asset.MountPath,
				Target: asset.TargetPath,
			})
		}
	}

	return entry
}

// computeSettingsDigest returns the digest of the Device entry that a Device
// Pod of cfg runs, without the settings of a warm Pod (hardware listener and
// pause-when-ready), or "" when the Pod runs its image entrypoint. The
// planner passes it to the resolver, so every value of the entry is covered
// by the plan fingerprint (decision R1 of the Pod Modules design).
func computeSettingsDigest(cfg *managerconfig.ResolvedDeviceConfig) (string, error) {
	entry := newDeviceEntry(cfg, false, false)
	if entry == nil {
		return "", nil
	}

	return digest.SHA256JSONHex(entry)
}

// encodeManifest returns the encoded Pod Manifest of the Device container,
// the value of its --manifest argument, or "" when the Pod runs its image
// entrypoint.
func encodeManifest(plan *RuntimePlan, hardware bool, pauseWhenReady bool) (string, error) {
	manifest := NewManifest(plan, hardware, pauseWhenReady)
	if manifest == nil {
		return "", nil
	}

	encoded, err := podmanifest.Encode(manifest)
	if err != nil {
		return "", fmt.Errorf("render the Device Pod Manifest: %w", err)
	}

	return encoded, nil
}

// DecodeManifest returns the Pod Manifest the Device container of pod runs
// with. It returns nil without an error when the container has no
// --manifest argument, as a Pod that runs its image entrypoint.
func DecodeManifest(pod *corev1.Pod) (*podmanifest.Manifest, error) {
	i := slices.IndexFunc(pod.Spec.Containers, func(c corev1.Container) bool { return c.Name == DeviceRuntimeContainerName })
	if i < 0 {
		return nil, fmt.Errorf("pod %s has no %s container", pod.Name, DeviceRuntimeContainerName)
	}

	encoded, ok := cliargs.Lookup(pod.Spec.Containers[i].Args, podmanifest.ManifestFlag)
	if !ok {
		return nil, nil
	}

	return podmanifest.Decode(encoded)
}

// DescribeModuleFailure returns one line naming the required Module that
// ended the last run of the Device container of pod, from the Module table
// rc-kube writes to the termination message, or "" when the container did
// not end that way. It reads only the Pod the caller already has.
func DescribeModuleFailure(pod *corev1.Pod) string {
	i := slices.IndexFunc(pod.Status.ContainerStatuses, func(status corev1.ContainerStatus) bool {
		return status.Name == DeviceRuntimeContainerName
	})
	if i < 0 {
		return ""
	}

	status := pod.Status.ContainerStatuses[i]

	terminated := status.State.Terminated
	if terminated == nil {
		terminated = status.LastTerminationState.Terminated
	}

	if terminated == nil {
		return ""
	}

	line, _ := podmanifest.DescribeTermination(terminated.ExitCode, terminated.Message)

	return line
}

// WarmPodMatchesPlan reports whether the warm Pod runs what plan decides:
// its pool key is the plan's, and its Pod Manifest is the one a Device Pod of
// plan gets. The hardware listener and pause-when-ready are settings of the
// warm Pod, not of the plan, so they are not compared. A Pod rendered before the device
// Module has no manifest and does not match a plan that renders one.
func WarmPodMatchesPlan(pod *corev1.Pod, plan *RuntimePlan) bool {
	if pod.Annotations[AnnotationPoolKeyDigest] != plan.PoolKeyDigest {
		return false
	}

	got, err := DecodeManifest(pod)
	if err != nil {
		return false
	}

	want := NewManifest(plan, false, false)

	switch {
	case want == nil || got == nil:
		return want == nil && got == nil
	case got.Device == nil:
		return false
	}

	device := *got.Device
	device.HardwareListen = ""
	device.HardwareTokenFile = ""
	device.PauseWhenReady = false

	normalized := *got
	normalized.Device = &device

	return equality.Semantic.DeepEqual(&normalized, want)
}

// BuildService builds the ClusterIP Service exposing ONLY the Device's
// advertised endpoints. It intentionally NEVER exposes DefaultInternalLifecyclePort.
func BuildService(dev *devicesv1alpha1.Device, endpoints []devicedef.EndpointSpec) *corev1.Service {
	svcPorts := make([]corev1.ServicePort, 0, len(endpoints))
	for _, ep := range endpoints {
		if ep.Port == podmanifest.DefaultInternalLifecyclePort {
			continue
		}

		svcPorts = append(svcPorts, corev1.ServicePort{
			Name:       formatPortName(ep.Name),
			Port:       ep.Port,
			TargetPort: intstr.FromInt32(ep.Port),
			Protocol:   corev1.ProtocolTCP,
		})
	}

	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
			Name:      DeviceServiceName(dev.Name),
			Namespace: dev.Namespace,
			Labels: map[string]string{
				LabelDeviceName: dev.Name,
			},
		},
		Spec: corev1.ServiceSpec{
			Type: corev1.ServiceTypeClusterIP,
			Selector: map[string]string{
				LabelDeviceName: dev.Name,
			},
			Ports: svcPorts,
		},
	}
}

func BuildEndpointStatuses(dev *devicesv1alpha1.Device, endpoints []devicedef.EndpointSpec, ready bool) []devicesv1alpha1.DeviceEndpointStatus {
	svcHost := DeviceServiceName(dev.Name) + "." + dev.Namespace + ".svc"
	out := make([]devicesv1alpha1.DeviceEndpointStatus, 0, len(endpoints))

	for _, ep := range endpoints {
		if ep.Port == podmanifest.DefaultInternalLifecyclePort {
			continue
		}

		out = append(out, devicesv1alpha1.DeviceEndpointStatus{
			Name:           ep.Name,
			Protocol:       ep.Protocol,
			Transport:      ep.Transport,
			Port:           ep.Port,
			Path:           ep.Path,
			ServiceAddress: net.JoinHostPort(svcHost, strconv.Itoa(int(ep.Port))),
			Ready:          ready,
		})
	}

	return out
}
