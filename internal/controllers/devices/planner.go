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
	"errors"
	"fmt"
	"slices"

	"github.com/samber/lo"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/resourceclaim"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/utils/digest"
)

const (
	// DefaultStorageSize is the writable capacity when both the definition and device omit it.
	DefaultStorageSize = "10Gi"

	reasonDefinitionNotFound    = "DefinitionNotFound"
	reasonDriverMismatch        = "DriverMismatch"
	reasonInvalidDriverConfig   = "InvalidDriverConfig"
	reasonUnsupportedVolumeMode = "UnsupportedVolumeMode"
)

// deviceRuntimePlan is the resolved, immutable runtime specification for either
// a Device or a DeviceWarmPool replica.
type deviceRuntimePlan struct {
	DefinitionName     string
	Driver             devicedef.DriverConfig
	Model              string
	Foldable           bool
	Image              string
	RCKubeImage        string
	RuntimeClassName   *string
	RuntimeDef         runtimedef.Definition
	DesiredGPUTemplate *resourcev1.ResourceClaimTemplate
	PodPlan            resourceclaim.PodPlan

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

// DeviceWarmPools supply the subset of DeviceSpec they support.
type planInput struct {
	Definition        *devicesv1alpha1.DeviceDefinition
	Spec              devicesv1alpha1.DeviceSpec
	Manager           *managerconfig.Snapshot
	StaticRCKubeImage string
	HasExistingPVC    bool
	OwnerNamespace    string
	OwnerRef          *metav1.OwnerReference
	OwnerLabels       map[string]string
}

func planDeviceRuntime(in planInput) (*deviceRuntimePlan, error) {
	def, spec := in.Definition, &in.Spec
	if def == nil {
		return nil, reconcilex.PermanentRejection(reasonDefinitionNotFound, "DeviceDefinition is required")
	}

	mergedDriver, err := resolveDriver(def.Spec.Driver, spec.DriverOverride)
	if err != nil {
		return nil, err
	}

	endpoints := mergeEndpoints(def.Spec.Endpoints, spec.Endpoints)
	if errs := devicedef.ValidateEndpoints(field.NewPath("spec", "endpoints"), endpoints); len(errs) > 0 {
		return nil, reconcilex.PermanentRejection(reasonInvalidDriverConfig, errs.ToAggregate().Error())
	}

	if errs := devicedef.ValidateAssets(field.NewPath("spec", "assets"), def.Spec.Assets); len(errs) > 0 {
		return nil, reconcilex.PermanentRejection(reasonInvalidDriverConfig, errs.ToAggregate().Error())
	}

	defaults := def.Spec.Defaults
	runtimeClassName := cmp.Or(spec.RuntimeClassName, defaults.RuntimeClassName)
	// Devices use the selected class preset. Workspace-specific rollouts do not apply.
	resolvedDef := runtimedef.ResolveDefault(ptr.Deref(runtimeClassName, ""))
	storage := ptr.Deref(spec.Storage, devicesv1alpha1.DeviceStorageSpec{})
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
	for _, pod := range []*runtimedef.PodRequirements{defaults.Pod, spec.Pod} {
		if pod != nil {
			resolvedDef = resolvedDef.ApplyOverride(runtimedef.Definition{Pod: pod})
		}
	}

	gpu := cmp.Or(spec.GPU, defaults.GPU)
	podPlan, desiredGPUTemplate, err := in.planResources(gpu)
	if err != nil {
		return nil, err
	}

	rcKubeImage := in.StaticRCKubeImage
	if in.Manager != nil {
		rcKubeImage = cmp.Or(in.Manager.Config.Runtime.RCKubeImage, rcKubeImage)
	}

	plan := &deviceRuntimePlan{
		DefinitionName:     def.Name,
		Driver:             mergedDriver,
		Model:              def.Spec.Model,
		Foldable:           def.Spec.FormFactor.Foldable,
		Image:              cmp.Or(spec.Image, def.Spec.Image),
		RCKubeImage:        rcKubeImage,
		RuntimeClassName:   runtimeClassName,
		RuntimeDef:         resolvedDef,
		DesiredGPUTemplate: desiredGPUTemplate,
		PodPlan:            podPlan,
		StorageSize:        cmp.Or(storage.Size, defaults.StorageSize, new(resource.MustParse(DefaultStorageSize))).DeepCopy(),
		StorageClassName:   cmp.Or(storage.StorageClassName, defaults.StorageClassName),
		VolumeMode:         volumeMode,
		Assets:             def.Spec.Assets,
		Endpoints:          endpoints,
		Env:                slices.Concat(defaults.Env, spec.Env),
		EnvFrom:            spec.EnvFrom,
		Sidecars:           spec.Sidecars,
		ServiceAccount:     spec.ServiceAccountName,
		ImagePullSecrets:   mergeImagePullSecrets(defaults.ImagePullSecrets, spec.ImagePullSecrets),
	}
	plan.PoolKeyDigest, err = plan.computePoolKeyDigest(gpu)
	if err != nil {
		return nil, fmt.Errorf("compute pool key digest: %w", err)
	}

	return plan, nil
}

// Keep the serialized key stable across upgrades so existing warm Pods still match.
type poolKeyPayload struct {
	DefinitionName   string                     `json:"definitionName"`
	Image            string                     `json:"image"`
	RuntimeClassName string                     `json:"runtimeClassName,omitempty"`
	Driver           devicedef.DriverConfig     `json:"driver"`
	GPU              *devicesv1alpha1.DeviceGPU `json:"gpu,omitempty"`
	StorageClassName string                     `json:"storageClassName,omitempty"`
}

func (p *deviceRuntimePlan) computePoolKeyDigest(gpu *devicesv1alpha1.DeviceGPU) (string, error) {
	return digest.SHA256JSONHex(poolKeyPayload{
		DefinitionName:   p.DefinitionName,
		Image:            p.Image,
		RuntimeClassName: ptr.Deref(p.RuntimeClassName, ""),
		Driver:           p.Driver,
		GPU:              gpu,
		StorageClassName: ptr.Deref(p.StorageClassName, ""),
	})
}

func resolveDriver(base devicedef.DriverConfig, override *devicedef.DriverConfig) (devicedef.DriverConfig, error) {
	if errs := base.ValidateRequired(field.NewPath("spec", "driver")); len(errs) > 0 {
		return devicedef.DriverConfig{}, reconcilex.PermanentRejection(reasonInvalidDriverConfig, errs.ToAggregate().Error())
	}

	if errs := override.Validate(field.NewPath("spec", "driverOverride")); len(errs) > 0 {
		return devicedef.DriverConfig{}, reconcilex.PermanentRejection(reasonInvalidDriverConfig, errs.ToAggregate().Error())
	}

	mergedDriver, err := base.ApplyOverride(override)
	if err != nil {
		reason := reasonInvalidDriverConfig
		if errors.Is(err, devicedef.ErrDriverMismatch) {
			reason = reasonDriverMismatch
		}

		return devicedef.DriverConfig{}, reconcilex.PermanentRejection(reason, err.Error())
	}

	return mergedDriver, nil
}

func mergeImagePullSecrets(base, override []corev1.LocalObjectReference) []corev1.LocalObjectReference {
	if len(base) == 0 && len(override) == 0 {
		return nil
	}

	return lo.Uniq(lo.Filter(slices.Concat(base, override), func(secret corev1.LocalObjectReference, _ int) bool {
		return secret.Name != ""
	}))
}

func mergeEndpoints(base, override []devicedef.EndpointSpec) []devicedef.EndpointSpec {
	out := make([]devicedef.EndpointSpec, len(base), len(base)+len(override))
	copy(out, base)
	if len(override) == 0 {
		return out
	}

	byName := make(map[string]int, len(base)+len(override))
	for i, ep := range base {
		byName[ep.Name] = i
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
