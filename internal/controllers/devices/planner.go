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
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/resourceclaim"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/utils/digest"
)

const (
	// DefaultStorageSize is the writable capacity when both the definition and device omit it.
	DefaultStorageSize = "10Gi"

	labelDeviceName       = "devices.rc.ayaka.io/device"
	labelDeviceDefinition = "devices.rc.ayaka.io/definition"
	labelWarmPoolName     = "devices.rc.ayaka.io/warmpool"
	labelWarmPoolState    = "devices.rc.ayaka.io/warmpool-state"
	labelWorkspaceDevices = "devices.rc.ayaka.io/workspace"

	annotationWarmPoolPVC                 = "devices.rc.ayaka.io/warmpool-pvc"
	annotationWarmPoolInternalTokenSecret = "devices.rc.ayaka.io/warmpool-internal-token-secret"
	annotationPoolKeyDigest               = "devices.rc.ayaka.io/pool-key-digest"

	warmPoolStateAvailable = "available"
	warmPoolStateClaimed   = "claimed"

	deviceRuntimeContainerName = "device"
	stateVolumeName            = "device-state"
	stateVolumeMountPath       = "/var/lib/rc-device"
	internalTokenVolumeName    = "internal-lifecycle-token"
	internalTokenMountPath     = "/run/rc-internal"
	internalTokenSecretKey     = "token"
	accessTokenVolumeName      = "device-access-token"
	accessTokenMountPath       = "/run/rc-access"
	deviceTokenSecretKey       = "token"
	rcKubeVolumeName           = "rc-kube-bin"
	rcKubeMountPath            = "/var/lib/rc-kube/bin"
	rcKubeBinSubPath           = "usr/local/bin"
	deviceGPUClaimName         = "rc-gpu"
	defaultHardwarePort        = 44775

	reasonDefinitionNotFound    = "DefinitionNotFound"
	reasonDriverMismatch        = "DriverMismatch"
	reasonInvalidDriverConfig   = "InvalidDriverConfig"
	reasonUnsupportedVolumeMode = "UnsupportedVolumeMode"
	reasonDRAPlanInvalid        = "DRAPlanInvalid"
	reasonStorageTerminating    = "StorageTerminating"

	maxPortNameLength = 15
	portNameHashBytes = 3
)

// deviceRuntimePlan is the resolved, immutable runtime specification for either
// a Device or a DeviceWarmPool replica.
type deviceRuntimePlan struct {
	DefinitionName     string
	Platform           devicesv1alpha1.DevicePlatform
	Driver             devicedef.DriverConfig
	DriverKind         devicedef.DriverKind
	Model              string
	Foldable           bool
	Image              string
	RCKubeImage        string
	RuntimeClassName   *string
	RuntimeDef         runtimedef.Definition
	PodReq             *runtimedef.PodRequirements
	GPU                *devicesv1alpha1.DeviceGPU
	DesiredGPUTemplate *resourcev1.ResourceClaimTemplate
	PodPlan            resourceclaim.PodPlan
	StorageSize        resource.Quantity
	StorageClassName   *string
	VolumeMode         *corev1.PersistentVolumeMode
	Assets             []devicedef.ImageAsset
	Endpoints          []devicedef.EndpointSpec
	Env                []corev1.EnvVar
	EnvFrom            []corev1.EnvFromSource
	Sidecars           []corev1.Container
	ServiceAccount     string
	ImagePullSecrets   []corev1.LocalObjectReference
	PoolKeyDigest      string
}

// deviceDefaults supplies the controller defaults shared by Devices and DeviceWarmPools.
type deviceDefaults struct {
	RCKubeImage string
	GPUConfig   *managerconfig.GPUConfig
}

func resolveDeviceDefaults(snapshot *managerconfig.Snapshot, rcKubeImage string) deviceDefaults {
	defaults := deviceDefaults{
		RCKubeImage: rcKubeImage,
	}
	if snapshot != nil {
		defaults.RCKubeImage = cmp.Or(snapshot.Config.Runtime.RCKubeImage, rcKubeImage)
		defaults.GPUConfig = &snapshot.Config.GPU
	}

	return defaults
}

type planInput struct {
	Definition         *devicesv1alpha1.DeviceDefinition
	Defaults           deviceDefaults
	OwnerNamespace     string
	OwnerName          string
	OwnerRef           *metav1.OwnerReference
	OwnerLabels        map[string]string
	Image              string
	RuntimeClassName   *string
	DriverOverride     *devicedef.DriverConfig
	Resources          corev1.ResourceRequirements
	GPU                *devicesv1alpha1.DeviceGPU
	ResourceClaims     []corev1.PodResourceClaim
	Storage            *devicesv1alpha1.DeviceStorageSpec
	HasExistingPVC     bool
	Pod                *runtimedef.PodRequirements
	ServiceAccountName string
	ImagePullSecrets   []corev1.LocalObjectReference
	Env                []corev1.EnvVar
	EnvFrom            []corev1.EnvFromSource
	Sidecars           []corev1.Container
	Endpoints          []devicedef.EndpointSpec
}

type poolKeyPayload struct {
	DefinitionName   string                     `json:"definitionName"`
	Image            string                     `json:"image"`
	RuntimeClassName string                     `json:"runtimeClassName,omitempty"`
	Driver           devicedef.DriverConfig     `json:"driver"`
	GPU              *devicesv1alpha1.DeviceGPU `json:"gpu,omitempty"`
	StorageClassName string                     `json:"storageClassName,omitempty"`
}

func planDeviceRuntime(in planInput) (*deviceRuntimePlan, error) {
	def := in.Definition
	if def == nil {
		return nil, reconcilex.PermanentRejection(reasonDefinitionNotFound, "DeviceDefinition is required")
	}

	if errs := def.Spec.Driver.ValidateRequired(field.NewPath("spec", "driver")); len(errs) > 0 {
		return nil, reconcilex.PermanentRejection(reasonInvalidDriverConfig, errs.ToAggregate().Error())
	}

	if errs := in.DriverOverride.Validate(field.NewPath("spec", "driverOverride")); len(errs) > 0 {
		return nil, reconcilex.PermanentRejection(reasonInvalidDriverConfig, errs.ToAggregate().Error())
	}

	mergedDriver, err := def.Spec.Driver.ApplyOverride(in.DriverOverride)
	if err != nil {
		reason := reasonInvalidDriverConfig
		if errors.Is(err, devicedef.ErrDriverMismatch) {
			reason = reasonDriverMismatch
		}

		return nil, reconcilex.PermanentRejection(reason, err.Error())
	}

	endpoints := mergeEndpoints(def.Spec.Endpoints, in.Endpoints)
	if errs := devicedef.ValidateEndpoints(field.NewPath("spec", "endpoints"), endpoints); len(errs) > 0 {
		return nil, reconcilex.PermanentRejection(reasonInvalidDriverConfig, errs.ToAggregate().Error())
	}

	if errs := devicedef.ValidateAssets(field.NewPath("spec", "assets"), def.Spec.Assets); len(errs) > 0 {
		return nil, reconcilex.PermanentRejection(reasonInvalidDriverConfig, errs.ToAggregate().Error())
	}

	defaults := def.Spec.Defaults
	image := cmp.Or(in.Image, def.Spec.Image)
	runtimeClassName := cmp.Or(in.RuntimeClassName, defaults.RuntimeClassName)
	// Devices use the selected class preset. Workspace-specific rollouts do not apply.
	resolvedDef := runtimedef.ResolveDefault(ptr.Deref(runtimeClassName, ""))
	storage := ptr.Deref(in.Storage, devicesv1alpha1.DeviceStorageSpec{})
	storageSize := cmp.Or(storage.Size, defaults.StorageSize, new(resource.MustParse(DefaultStorageSize))).DeepCopy()
	storageClassName := cmp.Or(storage.StorageClassName, defaults.StorageClassName)
	volumeMode := cmp.Or(storage.VolumeMode, defaults.VolumeMode)

	// Do not reject an already-provisioned PVC solely because DeviceDefinition
	// defaults drifted; PVC VolumeMode is immutable after creation.
	if volumeMode != nil && (!in.HasExistingPVC || storage.VolumeMode != nil) &&
		!resolvedDef.SupportsVolumeMode(*volumeMode) {
		return nil, reconcilex.PermanentRejection(
			reasonUnsupportedVolumeMode,
			fmt.Sprintf("volumeMode %q is not supported by resolved RuntimeDefinition", *volumeMode),
		)
	}

	// Layer PodRequirements: RuntimeDefinition.Pod -> DeviceDefinition.spec.defaults.pod -> Device.spec.pod.
	if defaults.Pod != nil {
		resolvedDef = resolvedDef.ApplyOverride(runtimedef.Definition{
			Pod: defaults.Pod,
		})
	}

	if in.Pod != nil {
		resolvedDef = resolvedDef.ApplyOverride(runtimedef.Definition{
			Pod: in.Pod,
		})
	}

	gpu := cmp.Or(in.GPU, defaults.GPU)

	baseRes := defaults.Resources.DeepCopy()
	if len(in.Resources.Requests) > 0 || len(in.Resources.Limits) > 0 {
		baseRes = in.Resources.DeepCopy()
	}

	userClaims := defaults.ResourceClaims
	if len(in.ResourceClaims) > 0 {
		userClaims = in.ResourceClaims
	}

	desiredGPUTemplate, synthesizedGPUClaim, extendedGPU, gpuErr := planDeviceGPU(gpu, in)
	if gpuErr != nil {
		return nil, gpuErr
	}

	podPlan, err := resourceclaim.PlanForPod(resourceclaim.PodPlanInput{
		BaseResources:     *baseRes,
		ExtendedResources: extendedGPU,
		SynthesizedClaim:  synthesizedGPUClaim,
		UserClaims:        userClaims,
	})
	if err != nil {
		return nil, reconcilex.PermanentRejection(reasonInvalidDriverConfig, fmt.Sprintf("plan DRA resource claims: %v", err))
	}

	env := make([]corev1.EnvVar, 0, len(defaults.Env)+len(in.Env))
	env = append(env, defaults.Env...)
	env = append(env, in.Env...)

	imagePullSecrets := mergeImagePullSecrets(defaults.ImagePullSecrets, in.ImagePullSecrets)

	poolDigest, err := digest.SHA256JSONHex(poolKeyPayload{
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
		DefinitionName:     def.Name,
		Platform:           def.Spec.Platform,
		Driver:             mergedDriver,
		DriverKind:         mergedDriver.Kind(),
		Model:              def.Spec.Model,
		Foldable:           def.Spec.FormFactor.Foldable,
		Image:              image,
		RCKubeImage:        in.Defaults.RCKubeImage,
		RuntimeClassName:   runtimeClassName,
		RuntimeDef:         resolvedDef,
		PodReq:             resolvedDef.Pod,
		GPU:                gpu.DeepCopy(),
		DesiredGPUTemplate: desiredGPUTemplate,
		PodPlan:            podPlan,
		StorageSize:        storageSize,
		StorageClassName:   storageClassName,
		VolumeMode:         volumeMode,
		Assets:             def.Spec.Assets,
		Endpoints:          endpoints,
		Env:                env,
		EnvFrom:            in.EnvFrom,
		Sidecars:           in.Sidecars,
		ServiceAccount:     in.ServiceAccountName,
		ImagePullSecrets:   imagePullSecrets,
		PoolKeyDigest:      poolDigest,
	}, nil
}

func planDeviceGPU(
	gpu *devicesv1alpha1.DeviceGPU,
	in planInput,
) (*resourcev1.ResourceClaimTemplate, *corev1.PodResourceClaim, corev1.ResourceList, error) {
	if gpu == nil || gpu.Count == 0 || in.Defaults.GPUConfig == nil {
		return nil, nil, nil, nil
	}

	cfg := in.Defaults.GPUConfig
	if cfg.Mode == managerconfig.GPUModeDRA {
		deviceClass := strings.TrimSpace(gpu.DeviceClassName)
		if deviceClass == "" && cfg.DRA != nil {
			deviceClass = strings.TrimSpace(cfg.DRA.DeviceClassName)
		}

		if deviceClass == "" {
			return nil, nil, nil, reconcilex.PermanentRejection(
				reasonDRAPlanInvalid,
				"gpu.mode is DRA but neither spec.gpu.deviceClassName nor manager gpu.dra.deviceClassName is set",
			)
		}

		if in.OwnerRef == nil || in.OwnerNamespace == "" || in.OwnerName == "" {
			return nil, nil, nil, nil
		}

		var memKey, coresKey string
		if cfg.DRA != nil {
			memKey = cfg.DRA.MemoryCapacityKey
			coresKey = cfg.DRA.CoresCapacityKey
		}

		tmpl, err := resourceclaim.BuildGPUTemplate(resourceclaim.GPUTemplateSpec{
			Namespace: in.OwnerNamespace,
			OwnerName: in.OwnerName,
			OwnerRef:  *in.OwnerRef,
			Request: resourceclaim.GPURequest{
				DeviceClassName:   deviceClass,
				Count:             int64(gpu.Count),
				Memory:            gpu.Memory,
				MemoryCapacityKey: memKey,
				Cores:             int64(gpu.Cores),
				CoresCapacityKey:  coresKey,
			},
			Labels: in.OwnerLabels,
		})
		if err != nil {
			return nil, nil, nil, reconcilex.PermanentRejection(reasonDRAPlanInvalid, err.Error())
		}

		synthesized := &corev1.PodResourceClaim{
			Name:                      deviceGPUClaimName,
			ResourceClaimTemplateName: ptr.To(tmpl.Name),
		}

		return tmpl, synthesized, nil, nil
	}

	extended := make(corev1.ResourceList)
	countRes := corev1.ResourceName(cmp.Or(cfg.Resource, managerconfig.DefaultGPUResource))

	extended[countRes] = *resource.NewQuantity(int64(gpu.Count), resource.DecimalSI)

	if gpu.Memory != nil && !gpu.Memory.IsZero() {
		memRes := corev1.ResourceName(cmp.Or(cfg.MemoryResource, managerconfig.DefaultGPUMemoryResource))

		extended[memRes] = gpu.Memory.DeepCopy()
	}

	if gpu.Cores > 0 {
		coresRes := corev1.ResourceName(cmp.Or(cfg.CoresResource, managerconfig.DefaultGPUCoresResource))

		extended[coresRes] = *resource.NewQuantity(int64(gpu.Cores), resource.DecimalSI)
	}

	return nil, nil, extended, nil
}

func mergeImagePullSecrets(base, override []corev1.LocalObjectReference) []corev1.LocalObjectReference {
	if len(base) == 0 && len(override) == 0 {
		return nil
	}

	seen := make(map[string]struct{}, len(base)+len(override))
	out := make([]corev1.LocalObjectReference, 0, len(base)+len(override))

	for _, s := range base {
		if s.Name == "" {
			continue
		}

		if _, exists := seen[s.Name]; exists {
			continue
		}

		seen[s.Name] = struct{}{}
		out = append(out, s)
	}

	for _, s := range override {
		if s.Name == "" {
			continue
		}

		if _, exists := seen[s.Name]; exists {
			continue
		}

		seen[s.Name] = struct{}{}
		out = append(out, s)
	}

	return out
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

func formatPortName(name string) string {
	clean := k8sutils.FormatDNS1123LabelWithHash("p-"+name, "")
	if len(clean) <= maxPortNameLength {
		return clean
	}

	sum := sha256.Sum256([]byte(name))
	hash := hex.EncodeToString(sum[:portNameHashBytes])
	maxPrefix := maxPortNameLength - 1 - len(hash)

	prefix := strings.TrimRight(clean[:maxPrefix], "-")
	if prefix == "" {
		return "p-" + hash
	}

	return prefix + "-" + hash
}

func devicePodName(deviceName string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-device-"+deviceName, "")
}

func deviceServiceName(deviceName string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-device-"+deviceName, "")
}

func deviceTokenSecretName(deviceName string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-device-"+deviceName, "-token")
}

func deviceInternalTokenSecretName(deviceName string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-device-"+deviceName, "-internal-token")
}

func deviceStatePVCName(deviceName string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-device-"+deviceName, "-state")
}

func workspaceDevicesSecretName(workspaceName string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-workspace-"+workspaceName, "-devices")
}

func assetVolumeName(assetName string) string {
	return k8sutils.FormatDNS1123LabelWithHash("asset-"+assetName, "")
}

func warmReplicaPodName(poolName, suffix string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-dwp-"+poolName, "-"+suffix)
}

func warmReplicaPVCName(poolName, suffix string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-dwp-"+poolName, "-"+suffix+"-state")
}

func warmReplicaTokenSecretName(poolName, suffix string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-dwp-"+poolName, "-"+suffix+"-internal-token")
}
