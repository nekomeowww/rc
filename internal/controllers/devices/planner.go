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
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
	"github.com/nekomeowww/rc/pkg/k8s/resourceclaim"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/utils/digest"
)

const (
	labelDeviceName       = "devices.rc.ayaka.io/device"
	labelDeviceDefinition = "devices.rc.ayaka.io/definition"
	labelWarmPoolName     = "devices.rc.ayaka.io/warmpool"
	labelWarmPoolState    = "devices.rc.ayaka.io/warmpool-state"
	labelWorkspaceDevices = "devices.rc.ayaka.io/workspace"

	annotationWarmPoolPVC   = "devices.rc.ayaka.io/warmpool-pvc"
	annotationPoolKeyDigest = "devices.rc.ayaka.io/pool-key-digest"

	warmPoolStateAvailable = "available"
	warmPoolStateClaimed   = "claimed"

	deviceRuntimeContainerName = "device"
	stateVolumeName            = "device-state"
	stateVolumeMountPath       = "/var/lib/rc-device"
	internalTokenVolumeName    = "internal-lifecycle-token"
	internalTokenMountPath     = "/run/rc-internal"
	internalTokenSecretKey     = "token"
	deviceTokenSecretKey       = "token"

	reasonDefinitionNotFound        = "DefinitionNotFound"
	reasonDriverMismatch            = "DriverMismatch"
	reasonInvalidDriverConfig       = "InvalidDriverConfig"
	reasonUnsupportedVolumeMode     = "UnsupportedVolumeMode"
	reasonRuntimeCapabilityConflict = "RuntimeCapabilityConflict"
)

// planError carries a fail-fast condition reason alongside the underlying error.
type planError struct {
	Reason string
	Err    error
}

func (e *planError) Error() string {
	return e.Err.Error()
}

func (e *planError) Unwrap() error {
	return e.Err
}

// deviceRuntimePlan is the resolved, immutable runtime specification for either
// a Device or a DeviceWarmPool replica.
type deviceRuntimePlan struct {
	DefinitionName   string
	Platform         devicesv1alpha1.DevicePlatform
	Driver           devicedef.DriverConfig
	DriverKind       devicedef.DriverKind
	Model            string
	Image            string
	RuntimeClassName *string
	RuntimeDef       runtimedef.Definition
	PodReq           *runtimedef.PodRequirements
	GPU              *devicesv1alpha1.DeviceGPU
	PodPlan          resourceclaim.PodPlan
	StorageSize      resource.Quantity
	StorageClassName *string
	VolumeMode       *corev1.PersistentVolumeMode
	Assets           []devicedef.ImageAsset
	Endpoints        []devicedef.EndpointSpec
	Env              []corev1.EnvVar
	EnvFrom          []corev1.EnvFromSource
	Sidecars         []corev1.Container
	ServiceAccount   string
	ImagePullSecrets []corev1.LocalObjectReference
	PoolKeyDigest    string
}

type planInput struct {
	Definition         *devicesv1alpha1.DeviceDefinition
	RuntimeDef         runtimedef.Definition
	Image              string
	RuntimeClassName   *string
	DriverOverride     *devicedef.DriverConfig
	Resources          corev1.ResourceRequirements
	GPU                *devicesv1alpha1.DeviceGPU
	ResourceClaims     []corev1.PodResourceClaim
	Storage            *devicesv1alpha1.DeviceStorageSpec
	Pod                *runtimedef.PodRequirements
	ServiceAccountName string
	ImagePullSecrets   []corev1.LocalObjectReference
	Env                []corev1.EnvVar
	EnvFrom            []corev1.EnvFromSource
	Sidecars           []corev1.Container
	Endpoints          []devicedef.EndpointSpec
}

func planDeviceRuntime(in planInput) (*deviceRuntimePlan, error) {
	def := in.Definition
	if def == nil {
		return nil, &planError{
			Reason: reasonDefinitionNotFound,
			Err:    errors.New("DeviceDefinition is required"),
		}
	}

	if errs := def.Spec.Driver.ValidateRequired(field.NewPath("spec", "driver")); len(errs) > 0 {
		return nil, &planError{
			Reason: reasonInvalidDriverConfig,
			Err:    errs.ToAggregate(),
		}
	}

	if errs := in.DriverOverride.Validate(field.NewPath("spec", "driverOverride")); len(errs) > 0 {
		return nil, &planError{
			Reason: reasonInvalidDriverConfig,
			Err:    errs.ToAggregate(),
		}
	}

	mergedDriver, err := def.Spec.Driver.ApplyOverride(in.DriverOverride)
	if err != nil {
		reason := reasonInvalidDriverConfig
		if errors.Is(err, devicedef.ErrDriverMismatch) {
			reason = reasonDriverMismatch
		}

		return nil, &planError{
			Reason: reason,
			Err:    err,
		}
	}

	endpoints := mergeEndpoints(def.Spec.Endpoints, in.Endpoints)
	if errs := devicedef.ValidateEndpoints(field.NewPath("spec", "endpoints"), endpoints); len(errs) > 0 {
		return nil, &planError{
			Reason: reasonInvalidDriverConfig,
			Err:    errs.ToAggregate(),
		}
	}

	if errs := devicedef.ValidateAssets(field.NewPath("spec", "assets"), def.Spec.Assets); len(errs) > 0 {
		return nil, &planError{
			Reason: reasonInvalidDriverConfig,
			Err:    errs.ToAggregate(),
		}
	}

	image := def.Spec.Image
	if in.Image != "" {
		image = in.Image
	}

	runtimeClassName := def.Spec.Defaults.RuntimeClassName
	if in.RuntimeClassName != nil {
		runtimeClassName = in.RuntimeClassName
	}

	storageSize := resource.MustParse("10Gi")
	if def.Spec.Defaults.StorageSize != nil {
		storageSize = def.Spec.Defaults.StorageSize.DeepCopy()
	}

	storageClassName := def.Spec.Defaults.StorageClassName
	volumeMode := def.Spec.Defaults.VolumeMode

	if in.Storage != nil {
		if in.Storage.Size != nil {
			storageSize = in.Storage.Size.DeepCopy()
		}

		if in.Storage.StorageClassName != nil {
			storageClassName = in.Storage.StorageClassName
		}

		if in.Storage.VolumeMode != nil {
			volumeMode = in.Storage.VolumeMode
		}
	}

	if volumeMode != nil && in.RuntimeDef.Capabilities != nil && !in.RuntimeDef.SupportsVolumeMode(*volumeMode) {
		return nil, &planError{
			Reason: reasonUnsupportedVolumeMode,
			Err:    fmt.Errorf("volumeMode %q is not supported by resolved RuntimeDefinition", *volumeMode),
		}
	}

	// Layer PodRequirements: RuntimeDefinition.Pod -> DeviceDefinition.spec.defaults.pod -> Device.spec.pod.
	resolvedDef := in.RuntimeDef
	if def.Spec.Defaults.Pod != nil {
		resolvedDef = resolvedDef.ApplyOverride(runtimedef.Definition{
			Pod: def.Spec.Defaults.Pod,
		})
	}

	if in.Pod != nil {
		resolvedDef = resolvedDef.ApplyOverride(runtimedef.Definition{
			Pod: in.Pod,
		})
	}

	gpu := def.Spec.Defaults.GPU
	if in.GPU != nil {
		gpu = in.GPU
	}

	baseRes := def.Spec.Defaults.Resources.DeepCopy()
	if len(in.Resources.Requests) > 0 || len(in.Resources.Limits) > 0 {
		baseRes = in.Resources.DeepCopy()
	}

	userClaims := def.Spec.Defaults.ResourceClaims
	if len(in.ResourceClaims) > 0 {
		userClaims = in.ResourceClaims
	}

	podPlan, err := resourceclaim.PlanForPod(resourceclaim.PodPlanInput{
		BaseResources: *baseRes,
		UserClaims:    userClaims,
	})
	if err != nil {
		return nil, &planError{
			Reason: reasonInvalidDriverConfig,
			Err:    fmt.Errorf("plan DRA resource claims: %w", err),
		}
	}

	env := make([]corev1.EnvVar, 0, len(def.Spec.Defaults.Env)+len(in.Env))
	env = append(env, def.Spec.Defaults.Env...)
	env = append(env, in.Env...)

	poolDigest, err := computePoolKeyDigest(poolKeyPayload{
		DefinitionName:   def.Name,
		Image:            image,
		RuntimeClassName: ptr.Deref(runtimeClassName, ""),
		Driver:           mergedDriver,
		GPU:              gpu,
		StorageClassName: ptr.Deref(storageClassName, ""),
	})
	if err != nil {
		return nil, fmt.Errorf("compute pool key digest: %w", err)
	}

	return &deviceRuntimePlan{
		DefinitionName:   def.Name,
		Platform:         def.Spec.Platform,
		Driver:           mergedDriver,
		DriverKind:       mergedDriver.Kind(),
		Model:            def.Spec.Model,
		Image:            image,
		RuntimeClassName: runtimeClassName,
		RuntimeDef:       resolvedDef,
		PodReq:           resolvedDef.Pod,
		GPU:              gpu.DeepCopy(),
		PodPlan:          podPlan,
		StorageSize:      storageSize,
		StorageClassName: storageClassName,
		VolumeMode:       volumeMode,
		Assets:           def.Spec.Assets,
		Endpoints:        endpoints,
		Env:              env,
		EnvFrom:          in.EnvFrom,
		Sidecars:         in.Sidecars,
		ServiceAccount:   in.ServiceAccountName,
		ImagePullSecrets: in.ImagePullSecrets,
		PoolKeyDigest:    poolDigest,
	}, nil
}

type poolKeyPayload struct {
	DefinitionName   string                     `json:"definitionName"`
	Image            string                     `json:"image"`
	RuntimeClassName string                     `json:"runtimeClassName,omitempty"`
	Driver           devicedef.DriverConfig     `json:"driver"`
	GPU              *devicesv1alpha1.DeviceGPU `json:"gpu,omitempty"`
	StorageClassName string                     `json:"storageClassName,omitempty"`
}

func computePoolKeyDigest(payload poolKeyPayload) (string, error) {
	return digest.SHA256JSONHex(payload)
}

func mergeEndpoints(base, override []devicedef.EndpointSpec) []devicedef.EndpointSpec {
	if len(override) == 0 {
		out := make([]devicedef.EndpointSpec, len(base))
		copy(out, base)

		return out
	}

	byName := make(map[string]int, len(base)+len(override))
	out := make([]devicedef.EndpointSpec, 0, len(base)+len(override))

	for _, ep := range base {
		byName[ep.Name] = len(out)
		out = append(out, ep)
	}

	for _, ep := range override {
		if idx, exists := byName[ep.Name]; exists {
			out[idx] = ep
		} else {
			byName[ep.Name] = len(out)
			out = append(out, ep)
		}
	}

	return out
}

func buildDevicePVC(namespace, name string, plan *deviceRuntimePlan, labels map[string]string) *corev1.PersistentVolumeClaim {
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
			Name:      name,
			Namespace: namespace,
			Labels:    maps.Clone(labels),
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{
				corev1.ReadWriteOnce,
			},
			StorageClassName: plan.StorageClassName,
			VolumeMode:       plan.VolumeMode,
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: plan.StorageSize,
				},
			},
		},
	}

	return pvc
}

func buildDevicePod(
	namespace string,
	name string,
	pvcName string,
	internalTokenSecretName string,
	plan *deviceRuntimePlan,
	labels map[string]string,
	annotations map[string]string,
	pauseWhenReady bool,
) *corev1.Pod {
	volumes := make([]corev1.Volume, 0, 2+len(plan.Assets))
	volumes = append(volumes,
		corev1.Volume{
			Name: stateVolumeName,
			VolumeSource: corev1.VolumeSource{ //nolint:modernize // standard Kubernetes API struct literal style
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
					ClaimName: pvcName,
				},
			},
		},
		corev1.Volume{
			Name: internalTokenVolumeName,
			VolumeSource: corev1.VolumeSource{ //nolint:modernize // standard Kubernetes API struct literal style
				Secret: &corev1.SecretVolumeSource{
					SecretName: internalTokenSecretName,
				},
			},
		},
	)

	volumeMounts := make([]corev1.VolumeMount, 0, 2+len(plan.Assets))
	volumeMounts = append(volumeMounts,
		corev1.VolumeMount{
			Name:      stateVolumeName,
			MountPath: stateVolumeMountPath,
		},
		corev1.VolumeMount{
			Name:      internalTokenVolumeName,
			MountPath: internalTokenMountPath,
			ReadOnly:  true,
		},
	)

	for _, asset := range plan.Assets {
		volName := k8sutils.FormatDNS1123WithSuffix("asset-"+asset.Name, "")
		pullPolicy := asset.PullPolicy
		if pullPolicy == "" {
			pullPolicy = corev1.PullIfNotPresent
		}

		volumes = append(volumes, corev1.Volume{
			Name: volName,
			VolumeSource: corev1.VolumeSource{ //nolint:modernize // standard Kubernetes API struct literal style
				Image: &corev1.ImageVolumeSource{
					Reference:  asset.Image,
					PullPolicy: pullPolicy,
				},
			},
		})
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      volName,
			MountPath: asset.MountPath,
			SubPath:   asset.SubPath,
			ReadOnly:  true,
		})
	}

	ports := make([]corev1.ContainerPort, 0, len(plan.Endpoints)+1)
	ports = append(ports, corev1.ContainerPort{
		Name:          "rc-internal",
		ContainerPort: DefaultInternalLifecyclePort,
		Protocol:      corev1.ProtocolTCP,
	})

	for _, ep := range plan.Endpoints {
		ports = append(ports, corev1.ContainerPort{
			Name:          formatPortName(ep.Name),
			ContainerPort: ep.Port,
			Protocol:      corev1.ProtocolTCP,
		})
	}

	env := make([]corev1.EnvVar, 0, len(plan.Env)+6)
	env = append(env,
		corev1.EnvVar{
			Name:  "RC_DEVICE_MODEL",
			Value: plan.Model,
		},
		corev1.EnvVar{
			Name:  "RC_DEVICE_DRIVER",
			Value: string(plan.DriverKind),
		},
		corev1.EnvVar{
			Name:  "RC_DEVICE_INTERNAL_PORT",
			Value: strconv.Itoa(int(DefaultInternalLifecyclePort)),
		},
		corev1.EnvVar{
			Name:  "RC_DEVICE_INTERNAL_TOKEN_FILE",
			Value: internalTokenMountPath + "/" + internalTokenSecretKey,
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

	mainContainer := corev1.Container{
		Name:         deviceRuntimeContainerName,
		Image:        plan.Image,
		Ports:        ports,
		Env:          env,
		EnvFrom:      plan.EnvFrom,
		VolumeMounts: volumeMounts,
		Resources:    plan.PodPlan.Resources,
	}

	if plan.Driver.X86Sim != nil && ptr.Deref(plan.Driver.X86Sim.NonRoot, true) {
		mainContainer.SecurityContext = &corev1.SecurityContext{
			RunAsNonRoot:             ptr.To(true),
			AllowPrivilegeEscalation: ptr.To(false),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
			},
		}
	}

	containers := make([]corev1.Container, 0, 1+len(plan.Sidecars))
	containers = append(containers, mainContainer)
	containers = append(containers, plan.Sidecars...)

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
			Name:        name,
			Namespace:   namespace,
			Labels:      maps.Clone(labels),
			Annotations: maps.Clone(annotations),
		},
		Spec: corev1.PodSpec{
			RestartPolicy:      corev1.RestartPolicyOnFailure,
			RuntimeClassName:   plan.RuntimeClassName,
			ServiceAccountName: plan.ServiceAccount,
			ImagePullSecrets:   plan.ImagePullSecrets,
			Containers:         containers,
			Volumes:            volumes,
		},
	}

	if plan.PodReq != nil {
		pod.Spec.HostUsers = plan.PodReq.HostUsers
		pod.Spec.NodeSelector = maps.Clone(plan.PodReq.NodeSelector)
		pod.Spec.Affinity = plan.PodReq.Affinity.DeepCopy()
		pod.Spec.Tolerations = append([]corev1.Toleration(nil), plan.PodReq.Tolerations...)
	}

	plan.PodPlan.ApplyToPod(pod, deviceRuntimeContainerName)

	return pod
}

// buildDeviceService builds the ClusterIP Service exposing ONLY the Device's
// advertised endpoints. It intentionally NEVER exposes DefaultInternalLifecyclePort.
func buildDeviceService(dev *devicesv1alpha1.Device, endpoints []devicedef.EndpointSpec) *corev1.Service {
	svcPorts := make([]corev1.ServicePort, 0, len(endpoints))
	for _, ep := range endpoints {
		if ep.Port == DefaultInternalLifecyclePort {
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
			Name:      deviceServiceName(dev.Name),
			Namespace: dev.Namespace,
			Labels: map[string]string{
				labelDeviceName: dev.Name,
			},
		},
		Spec: corev1.ServiceSpec{
			Type: corev1.ServiceTypeClusterIP,
			Selector: map[string]string{
				labelDeviceName: dev.Name,
			},
			Ports: svcPorts,
		},
	}
}

func formatPortName(name string) string {
	clean := k8sutils.FormatDNS1123WithSuffix("p-"+name, "")
	if len(clean) > 15 {
		clean = strings.TrimRight(clean[:15], "-")
	}

	return clean
}

func deviceServiceName(deviceName string) string {
	return k8sutils.FormatDNS1123WithSuffix("rc-device-"+deviceName, "")
}

func deviceTokenSecretName(deviceName string) string {
	return k8sutils.FormatDNS1123WithSuffix("rc-device-"+deviceName, "-token")
}

func deviceInternalTokenSecretName(deviceName string) string {
	return k8sutils.FormatDNS1123WithSuffix("rc-device-"+deviceName, "-internal-token")
}

func deviceStatePVCName(deviceName string) string {
	return k8sutils.FormatDNS1123WithSuffix("rc-device-"+deviceName, "-state")
}

func workspaceDevicesSecretName(workspaceName string) string {
	return k8sutils.FormatDNS1123WithSuffix("rc-workspace-"+workspaceName, "-devices")
}
