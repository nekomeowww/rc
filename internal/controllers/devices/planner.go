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
	"time"

	"github.com/samber/lo"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/resourceclaim"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/utils/digest"
)

const (
	reasonDefinitionNotFound    = "DefinitionNotFound"
	reasonDriverMismatch        = "DriverMismatch"
	reasonInvalidDriverConfig   = "InvalidDriverConfig"
	reasonUnsupportedVolumeMode = "UnsupportedVolumeMode"
)

// deviceRuntimePlan is the resolved, immutable runtime specification for either
// a Device or a DeviceWarmPool replica.
type deviceRuntimePlan struct {
	IdleTimeout      time.Duration `json:"-"`
	DefinitionName   string
	Driver           devicedef.DriverConfig
	Model            string
	Foldable         bool
	Image            string
	RCKubeImage      string
	RuntimeClassName *string
	RuntimeDef       runtimedef.Definition
	// Template names and ownership differ for otherwise compatible pool and Device Pods.
	DesiredGPUTemplate *resourcev1.ResourceClaimTemplate `json:"-"`
	PodPlan            resourceclaim.PodPlan             `json:"-"`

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
	PoolKeyDigest    string `json:"-"`
}

// DeviceWarmPools supply the subset of DeviceSpec they support.
type planInput struct {
	Definition         *devicesv1alpha1.DeviceDefinition
	Spec               devicesv1alpha1.DeviceSpec
	Manager            *managerconfig.Snapshot
	StaticRCKubeImage  string
	HasExistingPVC     bool
	Target             metav1.ObjectMeta
	RuntimeDefinitions []configsv1alpha1.RuntimeDefinition
	Pool               bool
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
	cfg := resolveDefaults(&defaults, spec)
	gpu := cfg.gpu.ToPtr()
	claims := defaults.ResourceClaims
	if spec.ResourceClaims != nil {
		claims = spec.ResourceClaims
	}

	// Match the selected class and resource metadata, never the generated Pod's labels.
	resolvedDef := managerconfig.ResolveRuntimeDefinition(managerconfig.EvalContext{
		Namespace:         in.Target.Namespace,
		Name:              in.Target.Name,
		UID:               string(in.Target.UID),
		RuntimeClass:      cfg.runtimeClass.ToValue(),
		Labels:            in.Target.Labels,
		Annotations:       in.Target.Annotations,
		HasGPU:            gpu != nil && gpu.Count > 0,
		HasResourceClaims: len(claims) > 0,
	}, in.RuntimeDefinitions)

	volumeMode := cfg.mode.ToPtr()

	// Do not reject an already-provisioned PVC solely because DeviceDefinition
	// defaults drifted; PVC VolumeMode is immutable after creation.
	if volumeMode != nil && (!in.HasExistingPVC || cfg.mode.Source() == requested) &&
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

	podPlan, desiredGPUTemplate, err := in.planResources(gpu, claims)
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
		RuntimeClassName:   cfg.runtimeClass.ToPtr(),
		IdleTimeout:        cfg.idleTimeout.ToValue().Duration,
		RuntimeDef:         resolvedDef,
		DesiredGPUTemplate: desiredGPUTemplate,
		PodPlan:            podPlan,
		StorageSize:        cfg.size.ToValue().DeepCopy(),
		StorageClassName:   cfg.class.ToPtr(),
		VolumeMode:         volumeMode,
		Assets:             def.Spec.Assets,
		Endpoints:          endpoints,
		Env:                slices.Concat(defaults.Env, spec.Env),
		EnvFrom:            spec.EnvFrom,
		Sidecars:           spec.Sidecars,
		ServiceAccount:     spec.ServiceAccountName,
		ImagePullSecrets:   mergeImagePullSecrets(defaults.ImagePullSecrets, spec.ImagePullSecrets),
	}

	var gpuTemplate *resourcev1.ResourceClaimTemplateSpec
	if desiredGPUTemplate != nil {
		gpuTemplate = &desiredGPUTemplate.Spec
	}

	// Fingerprint effective inputs once, excluding object identity and provenance.
	// Keys predating RuntimeDefinition support must miss to prevent stale adoption.
	plan.PoolKeyDigest, err = digest.SHA256JSONHex(struct {
		*deviceRuntimePlan

		GPUTemplate *resourcev1.ResourceClaimTemplateSpec
		Resources   corev1.ResourceRequirements
		Claims      []corev1.PodResourceClaim
	}{
		deviceRuntimePlan: plan,
		GPUTemplate:       gpuTemplate,
		Resources:         podPlan.Resources,
		Claims:            claims,
	})
	if err != nil {
		return nil, fmt.Errorf("compute pool key digest: %w", err)
	}

	return plan, nil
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
