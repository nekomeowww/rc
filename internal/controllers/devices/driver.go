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
	"fmt"
	"maps"
	"path"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/pkg/deviceproto"
)

const (
	deviceUID             int64 = 1000
	deviceGID             int64 = 1000
	deviceStateMount            = "/var/lib/rc-device"
	deviceTokenMount            = "/var/run/rc-device/token"
	rcKubeBinMount              = "/opt/rc/bin"
	deviceStateVolumeName       = "device-state"
	deviceTokenVolumeName       = "device-token"
	rcKubeBinVolumeName         = "rc-kube-bin"
	deviceContainer             = "device"
	rcKubeInitName              = "install-rc-kube"
	labelManagedBy              = "app.kubernetes.io/managed-by"
	labelDeviceName             = "rc.ayaka.io/device"
	controllerManagerTag        = "rc-device-controller"
)

// GPUResourceNames maps logical GPU requests to Kubernetes extended resource names.
type GPUResourceNames struct {
	Count  corev1.ResourceName
	Memory corev1.ResourceName
	Cores  corev1.ResourceName
}

// DefaultGPUResourceNames returns the standard NVIDIA/HAMi extended resource names.
func DefaultGPUResourceNames() GPUResourceNames {
	return GPUResourceNames{
		Count:  "nvidia.com/gpu",
		Memory: "nvidia.com/gpumem",
		Cores:  "nvidia.com/gpucores",
	}
}

// PodPlanInput provides resolved inputs to a DriverPlanner when building a Device Pod.
type PodPlanInput struct {
	Device          *devicesv1alpha1.Device
	Definition      *devicesv1alpha1.DeviceDefinition
	StatePVCName    string
	TokenSecretName string
	RCKubeImage     string
	GPUResources    GPUResourceNames
}

// DriverPlanner translates a Device and DeviceDefinition into a Kubernetes runtime Pod spec.
type DriverPlanner interface {
	PlanPod(input PodPlanInput) (*corev1.Pod, error)
}

// DriverRegistry maps DeviceDriver enum values to DriverPlanner implementations.
type DriverRegistry struct {
	planners map[devicesv1alpha1.DeviceDriver]DriverPlanner
}

// NewDefaultDriverRegistry returns a registry pre-populated with built-in device drivers.
func NewDefaultDriverRegistry() *DriverRegistry {
	return &DriverRegistry{
		planners: map[devicesv1alpha1.DeviceDriver]DriverPlanner{
			devicesv1alpha1.DeviceDriverEmulatorx86Sim: &x86SimDriverPlanner{},
			// TODO: Register EmulatorCuttlefish, EmulatorAndroid, PeachSim, and HardwareBridge
			// planners as their runtime images and host bridge contracts are implemented.
		},
	}
}

// Lookup returns the DriverPlanner registered for driver.
func (r *DriverRegistry) Lookup(driver devicesv1alpha1.DeviceDriver) (DriverPlanner, bool) {
	if r == nil {
		return nil, false
	}

	planner, ok := r.planners[driver]

	return planner, ok
}

type x86SimDriverPlanner struct{}

var _ DriverPlanner = (*x86SimDriverPlanner)(nil)

type resolvedStreamConfig struct {
	enabled   bool
	port      int32
	transport devicesv1alpha1.DeviceStreamTransport
}

func (p *x86SimDriverPlanner) PlanPod(input PodPlanInput) (*corev1.Pod, error) {
	device := input.Device
	def := input.Definition

	image := resolveRuntimeImage(device, def)
	if image == "" {
		return nil, fmt.Errorf("device %s/%s has no runtime image in spec or DeviceDefinition %q", device.Namespace, device.Name, def.Name)
	}

	streamCfg := resolveStreamConfig(device)
	fidelity := resolveFidelity(device, def)
	gpu := resolveGPU(device, def)
	resources := mergeResources(def.Spec.Defaults.Resources, device.Spec.Resources, gpu, input.GPUResources)
	volumes, volumeMounts, assetLinks := buildBaseAndAssetVolumes(input.StatePVCName, input.TokenSecretName, def.Spec.Assets)

	var initContainers []corev1.Container
	if strings.TrimSpace(input.RCKubeImage) != "" {
		volumes, volumeMounts, initContainers = appendRCKubeInit(volumes, volumeMounts, input.RCKubeImage)
	}

	var resourceClaims []corev1.PodResourceClaim
	if gpu != nil && strings.TrimSpace(gpu.ResourceClaimTemplateName) != "" {
		resourceClaims = append(resourceClaims, corev1.PodResourceClaim{
			Name:                      "gpu",
			ResourceClaimTemplateName: new(strings.TrimSpace(gpu.ResourceClaimTemplateName)),
		})
		resources.Claims = append(resources.Claims, corev1.ResourceClaim{
			Name: "gpu",
		})
	}

	command, args := buildDeviceCommand(input.RCKubeImage, deviceproto.DefaultControlPort, streamCfg.port)
	env := buildDeviceEnv(device, def, fidelity, streamCfg, assetLinks)

	nodeSelector := map[string]string{
		"kubernetes.io/os": "linux",
	}
	maps.Copy(nodeSelector, def.Spec.Defaults.NodeSelector)
	maps.Copy(nodeSelector, device.Spec.NodeSelector)

	tolerations := make([]corev1.Toleration, 0, len(def.Spec.Defaults.Tolerations)+len(device.Spec.Tolerations))
	tolerations = append(tolerations, def.Spec.Defaults.Tolerations...)
	tolerations = append(tolerations, device.Spec.Tolerations...)

	runAsNonRoot := true
	uid := deviceUID
	gid := deviceGID

	return &corev1.Pod{
		Name:      device.Name,
		Namespace: device.Namespace,
		Labels: map[string]string{
			labelManagedBy:                controllerManagerTag,
			labelDeviceName:               device.Name,
			"rc.ayaka.io/device-platform": string(def.Spec.Platform),
			"rc.ayaka.io/device-driver":   string(def.Spec.Driver),
		},
		Spec: corev1.PodSpec{
			RestartPolicy:      corev1.RestartPolicyAlways,
			NodeSelector:       nodeSelector,
			Tolerations:        tolerations,
			ServiceAccountName: device.Spec.ServiceAccountName,
			ImagePullSecrets:   device.Spec.ImagePullSecrets,
			ResourceClaims:     resourceClaims,
			SecurityContext: &corev1.PodSecurityContext{
				RunAsNonRoot: &runAsNonRoot,
				RunAsUser:    &uid,
				RunAsGroup:   &gid,
				FSGroup:      &gid,
				SeccompProfile: &corev1.SeccompProfile{
					Type: corev1.SeccompProfileTypeRuntimeDefault,
				},
			},
			InitContainers: initContainers,
			Containers: []corev1.Container{
				{
					Name:            deviceContainer,
					Image:           image,
					ImagePullPolicy: corev1.PullIfNotPresent,
					Command:         command,
					Args:            args,
					Env:             env,
					Resources:       resources,
					Ports: []corev1.ContainerPort{
						{
							Name:          "control",
							ContainerPort: deviceproto.DefaultControlPort,
							Protocol:      corev1.ProtocolTCP,
						},
						{
							Name:          "stream",
							ContainerPort: streamCfg.port,
							Protocol:      corev1.ProtocolTCP,
						},
					},
					VolumeMounts:    volumeMounts,
					SecurityContext: nonRootContainerSecurityContext(),
				},
			},
			Volumes: volumes,
		},
	}, nil
}

func resolveRuntimeImage(device *devicesv1alpha1.Device, def *devicesv1alpha1.DeviceDefinition) string {
	if image := strings.TrimSpace(device.Spec.Image); image != "" {
		return image
	}

	return strings.TrimSpace(def.Spec.Image)
}

func resolveStreamConfig(device *devicesv1alpha1.Device) resolvedStreamConfig {
	cfg := resolvedStreamConfig{
		enabled:   true,
		port:      deviceproto.DefaultStreamPort,
		transport: devicesv1alpha1.DeviceStreamTransportAuto,
	}
	if device.Spec.Stream == nil {
		return cfg
	}

	if device.Spec.Stream.Enabled != nil {
		cfg.enabled = *device.Spec.Stream.Enabled
	}

	if device.Spec.Stream.Port > 0 {
		cfg.port = device.Spec.Stream.Port
	}

	if device.Spec.Stream.Transport != "" {
		cfg.transport = device.Spec.Stream.Transport
	}

	return cfg
}

func resolveFidelity(device *devicesv1alpha1.Device, def *devicesv1alpha1.DeviceDefinition) devicesv1alpha1.DeviceFidelity {
	if device.Spec.Fidelity != "" {
		return device.Spec.Fidelity
	}

	if def.Spec.Defaults.Fidelity != "" {
		return def.Spec.Defaults.Fidelity
	}

	return devicesv1alpha1.DeviceFidelityFast
}

func resolveGPU(device *devicesv1alpha1.Device, def *devicesv1alpha1.DeviceDefinition) *devicesv1alpha1.DeviceGPU {
	if device.Spec.GPU != nil {
		return device.Spec.GPU
	}

	return def.Spec.Defaults.GPU
}

func buildBaseAndAssetVolumes(
	statePVCName string,
	tokenSecretName string,
	assets []devicesv1alpha1.DeviceImageAsset,
) ([]corev1.Volume, []corev1.VolumeMount, []string) {
	volumes := make([]corev1.Volume, 0, 3+len(assets))
	volumes = append(volumes,
		corev1.Volume{
			Name: deviceStateVolumeName,
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
				ClaimName: statePVCName,
			},
		},
		corev1.Volume{
			Name: deviceTokenVolumeName,
			Secret: &corev1.SecretVolumeSource{
				SecretName: tokenSecretName,
			},
		},
		corev1.Volume{
			Name:     "tmp",
			EmptyDir: &corev1.EmptyDirVolumeSource{},
		},
	)

	volumeMounts := make([]corev1.VolumeMount, 0, 3+len(assets))
	volumeMounts = append(volumeMounts,
		corev1.VolumeMount{
			Name:      deviceStateVolumeName,
			MountPath: deviceStateMount,
		},
		corev1.VolumeMount{
			Name:      deviceTokenVolumeName,
			MountPath: deviceTokenMount,
			ReadOnly:  true,
		},
		corev1.VolumeMount{
			Name:      "tmp",
			MountPath: "/tmp",
		},
	)

	assetLinks := make([]string, 0, len(assets))
	for _, asset := range assets {
		volName := "asset-" + asset.Name

		pullPolicy := asset.PullPolicy
		if pullPolicy == "" {
			pullPolicy = corev1.PullIfNotPresent
		}

		volumes = append(volumes, corev1.Volume{
			Name: volName,
			Image: &corev1.ImageVolumeSource{
				Reference:  asset.Image,
				PullPolicy: pullPolicy,
			},
		})
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      volName,
			MountPath: asset.MountPath,
			SubPath:   asset.SubPath,
			ReadOnly:  true,
		})

		if asset.TargetPath != "" {
			assetLinks = append(assetLinks, asset.MountPath+"="+asset.TargetPath)
		}
	}

	return volumes, volumeMounts, assetLinks
}

func appendRCKubeInit(
	volumes []corev1.Volume,
	volumeMounts []corev1.VolumeMount,
	rcKubeImage string,
) ([]corev1.Volume, []corev1.VolumeMount, []corev1.Container) {
	volumes = append(volumes, corev1.Volume{
		Name:     rcKubeBinVolumeName,
		EmptyDir: &corev1.EmptyDirVolumeSource{},
	})
	volumeMounts = append(volumeMounts, corev1.VolumeMount{
		Name:      rcKubeBinVolumeName,
		MountPath: rcKubeBinMount,
		ReadOnly:  true,
	})
	inits := []corev1.Container{
		{
			Name:            rcKubeInitName,
			Image:           rcKubeImage,
			ImagePullPolicy: corev1.PullIfNotPresent,
			Command: []string{
				"cp",
				"/usr/local/bin/rc-kube",
				path.Join(rcKubeBinMount, "rc-kube"),
			},
			VolumeMounts: []corev1.VolumeMount{
				{
					Name:      rcKubeBinVolumeName,
					MountPath: rcKubeBinMount,
				},
			},
			SecurityContext: nonRootContainerSecurityContext(),
		},
	}

	return volumes, volumeMounts, inits
}

func buildDeviceCommand(rcKubeImage string, controlPort, streamPort int32) ([]string, []string) {
	if strings.TrimSpace(rcKubeImage) == "" {
		return nil, nil
	}

	return []string{path.Join(rcKubeBinMount, "rc-kube")}, []string{
		"serve-device",
		"--listen",
		fmt.Sprintf("0.0.0.0:%d", controlPort),
		"--stream-port",
		strconv.Itoa(int(streamPort)),
		"--token-file",
		path.Join(deviceTokenMount, deviceproto.AccessTokenSecretKey),
	}
}

func buildDeviceEnv(
	device *devicesv1alpha1.Device,
	def *devicesv1alpha1.DeviceDefinition,
	fidelity devicesv1alpha1.DeviceFidelity,
	streamCfg resolvedStreamConfig,
	assetLinks []string,
) []corev1.EnvVar {
	env := make([]corev1.EnvVar, 0, len(def.Spec.Defaults.Env)+16)
	env = append(env, def.Spec.Defaults.Env...)

	env = append(env,
		corev1.EnvVar{Name: "X86SIM_DARLING_MODE", Value: "nonroot"},
		corev1.EnvVar{Name: "RC_DEVICE_NAME", Value: device.Name},
		corev1.EnvVar{Name: "RC_DEVICE_NAMESPACE", Value: device.Namespace},
		corev1.EnvVar{Name: "RC_DEVICE_PLATFORM", Value: string(def.Spec.Platform)},
		corev1.EnvVar{Name: "RC_DEVICE_DRIVER", Value: string(def.Spec.Driver)},
		corev1.EnvVar{Name: "RC_DEVICE_MODEL", Value: def.Spec.Model},
		corev1.EnvVar{Name: "RC_DEVICE_OS_VERSION", Value: def.Spec.OS.Version},
		corev1.EnvVar{Name: "RC_DEVICE_OS_BUILD", Value: def.Spec.OS.Build},
		corev1.EnvVar{Name: "RC_DEVICE_FIDELITY", Value: strings.ToLower(string(fidelity))},
		corev1.EnvVar{Name: "RC_DEVICE_STATE_DIR", Value: deviceStateMount},
		corev1.EnvVar{Name: "RC_DEVICE_TOKEN_FILE", Value: path.Join(deviceTokenMount, deviceproto.AccessTokenSecretKey)},
		corev1.EnvVar{Name: "RC_DEVICE_CONTROL_PORT", Value: strconv.Itoa(int(deviceproto.DefaultControlPort))},
		corev1.EnvVar{Name: "RC_DEVICE_STREAM_ENABLED", Value: strconv.FormatBool(streamCfg.enabled)},
		corev1.EnvVar{Name: "RC_DEVICE_STREAM_PORT", Value: strconv.Itoa(int(streamCfg.port))},
		corev1.EnvVar{Name: "RC_DEVICE_STREAM_TRANSPORT", Value: string(streamCfg.transport)},
	)
	if len(assetLinks) > 0 {
		env = append(env, corev1.EnvVar{
			Name:  "RC_DEVICE_ASSET_LINKS",
			Value: strings.Join(assetLinks, ","),
		})
	}

	return env
}

func nonRootContainerSecurityContext() *corev1.SecurityContext {
	allowPrivilegeEscalation := false

	return &corev1.SecurityContext{
		AllowPrivilegeEscalation: &allowPrivilegeEscalation,
		Capabilities: &corev1.Capabilities{
			Drop: []corev1.Capability{"ALL"},
		},
	}
}

func mergeResources(
	base corev1.ResourceRequirements,
	override corev1.ResourceRequirements,
	gpu *devicesv1alpha1.DeviceGPU,
	names GPUResourceNames,
) corev1.ResourceRequirements {
	merged := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{},
		Limits:   corev1.ResourceList{},
	}
	maps.Copy(merged.Requests, base.Requests)
	maps.Copy(merged.Limits, base.Limits)
	maps.Copy(merged.Requests, override.Requests)
	maps.Copy(merged.Limits, override.Limits)

	if gpu == nil || strings.TrimSpace(gpu.ResourceClaimTemplateName) != "" {
		return merged
	}

	if names.Count == "" {
		names = DefaultGPUResourceNames()
	}

	if gpu.Count > 0 {
		q := *resource.NewQuantity(int64(gpu.Count), resource.DecimalSI)
		merged.Requests[names.Count] = q
		merged.Limits[names.Count] = q
	}

	if gpu.Memory != nil && !gpu.Memory.IsZero() && names.Memory != "" {
		mib := (gpu.Memory.Value() + (1<<20 - 1)) / (1 << 20)
		q := *resource.NewQuantity(mib, resource.DecimalSI)
		merged.Requests[names.Memory] = q
		merged.Limits[names.Memory] = q
	}

	if gpu.Cores > 0 && names.Cores != "" {
		q := *resource.NewQuantity(int64(gpu.Cores), resource.DecimalSI)
		merged.Requests[names.Cores] = q
		merged.Limits[names.Cores] = q
	}

	return merged
}
