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
	"strconv"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/podspec"
	"github.com/nekomeowww/rc/pkg/x86sim"
)

// DeviceModelEnv is the environment variable of the runtime container that holds
// the resolved device model.
const DeviceModelEnv = "RC_DEVICE_MODEL"

const (
	DeviceRuntimeContainerName = "device"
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
	internalTokenVol := podspec.Secret(internalTokenVolumeName, internalTokenSecretName, 0)

	attachments := make([]podspec.Attachment, 0, 4+len(plan.Assets))
	attachments = append(attachments,
		stateVol.Mount(stateVolumeMountPath),
		internalTokenVol.Mount(internalTokenMountPath, podspec.ReadOnly()),
	)

	if accessTokenSecretName != "" {
		accessTokenVol := podspec.Secret(accessTokenVolumeName, accessTokenSecretName, 0)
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

	sidecarSpecs := make([]podspec.ContainerSpec, 0, len(plan.Sidecars))
	for i := range plan.Sidecars {
		sidecarSpecs = append(sidecarSpecs, podspec.FromContainer(plan.Sidecars[i]))
	}

	pod, err := podspec.NewPod(func(podSpec *podspec.Pod) {
		podSpec.RestartPolicy(corev1.RestartPolicyOnFailure)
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

		podSpec.Container(DeviceRuntimeContainerName, plan.Image, func(container *podspec.Container) {
			if plan.RCKubeImage != "" && plan.Driver.X86Sim != nil {
				container.Command(buildServeDeviceCommand(plan, accessTokenSecretName, pauseWhenReady)...)
			}

			container.Ports(ports...)
			container.Env(env...)
			if len(plan.EnvFrom) > 0 {
				container.EnvFrom(plan.EnvFrom...)
			}

			container.Attach(attachments...)
			container.Resources(plan.PodPlan.Resources)

			if plan.Driver.X86Sim != nil && ptr.Deref(plan.Driver.X86Sim.NonRoot, true) {
				container.SecurityContext(&corev1.SecurityContext{
					RunAsNonRoot:             ptr.To(true),
					AllowPrivilegeEscalation: ptr.To(false),
					Capabilities: &corev1.Capabilities{
						Drop: []corev1.Capability{
							"ALL",
						},
					},
				})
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

func buildServeDeviceCommand(plan *RuntimePlan, accessTokenSecretName string, pauseWhenReady bool) []string {
	displayPort := plan.Driver.X86Sim.DisplayPort
	if displayPort <= 0 {
		displayPort = defaultX86SimDisplayPort
	}

	model := cmp.Or(plan.Driver.X86Sim.Model, plan.Model)
	runtimeBuild := cmp.Or(plan.Driver.X86Sim.RuntimeBuild, plan.OSBuild)

	cmd := []string{
		RcKubeMountPath + "/rc-kube",
		"serve-device",
		"--internal-listen",
		fmt.Sprintf(":%d", podmanifest.DefaultInternalLifecyclePort),
		"--internal-token-file",
		internalTokenMountPath + "/" + InternalTokenSecretKey,
		"--model",
		model,
		"--display-port",
		strconv.Itoa(int(displayPort)),
		"--auto-start",
	}
	if accessTokenSecretName != "" {
		cmd = append(cmd,
			"--hardware-listen",
			fmt.Sprintf(":%d", DefaultHardwarePort),
			"--token-file",
			accessTokenMountPath+"/"+DeviceTokenSecretKey,
		)
	} else {
		cmd = append(cmd, "--hardware-listen", "")
	}

	if runtimeBuild != "" {
		cmd = append(cmd, "--runtime-build", runtimeBuild)
	}

	if plan.Driver.X86Sim.Fidelity != "" {
		cmd = append(cmd, "--fidelity", string(plan.Driver.X86Sim.Fidelity))
	}

	if plan.Foldable {
		cmd = append(cmd, "--foldable")
	}

	if pauseWhenReady {
		cmd = append(cmd, "--pause-when-ready")
	}

	for _, asset := range plan.Assets {
		if asset.MountPath != "" && asset.TargetPath != "" {
			cmd = append(cmd, "--asset-link", asset.MountPath+"="+asset.TargetPath)
		}
	}

	return cmd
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
	svcHost := fmt.Sprintf("%s.%s.svc", DeviceServiceName(dev.Name), dev.Namespace)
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
