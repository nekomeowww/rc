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

package managerconfig

import (
	"cmp"
	"errors"
	"fmt"
	"slices"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/pkg/cfval"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// DeviceInput carries a loaded definition and exactly one target.
// StaticRCKubeImage supplies the bootstrap image without a manager snapshot.
type DeviceInput struct {
	Device             *devicesv1alpha1.Device
	WarmPool           *devicesv1alpha1.DeviceWarmPool
	Definition         *devicesv1alpha1.DeviceDefinition
	RuntimeDefinitions []configsv1alpha1.RuntimeDefinition
	StaticRCKubeImage  string
}

// DeviceSource names a replacement layer independently of its priority.
type DeviceSource string

const (
	DeviceBuiltin    DeviceSource = "builtin"
	DeviceDefinition DeviceSource = "deviceDefinition"
	DeviceRequest    DeviceSource = "resourceSpec"
)

// DeviceDefaults supplies the built-in values shared by Devices and warm replicas.
func DeviceDefaults() devicesv1alpha1.DeviceRuntimeDefaults {
	return devicesv1alpha1.DeviceRuntimeDefaults{StorageSize: new(resource.MustParse("10Gi"))}
}

// ResolvedDeviceConfig holds the fields used to build one Device or warm replica.
// Treat the loaded inputs and all reference-bearing values as read-only.
type ResolvedDeviceConfig struct {
	DefinitionName   string
	Driver           devicedef.DriverConfig
	Model            string
	Foldable         bool
	Image            string
	RCKubeImage      string
	RuntimeClassName cfval.Resolution[DeviceSource, string]
	RuntimeDef       runtimedef.Definition
	StorageSize      cfval.Resolution[DeviceSource, resource.Quantity]
	StorageClassName cfval.Resolution[DeviceSource, string]
	VolumeMode       cfval.Resolution[DeviceSource, corev1.PersistentVolumeMode]
	Assets           []devicedef.ImageAsset
	Endpoints        []devicedef.EndpointSpec
	Env              []corev1.EnvVar
	EnvFrom          []corev1.EnvFromSource
	Sidecars         []corev1.Container
	ServiceAccount   string
	ImagePullSecrets []corev1.LocalObjectReference

	Resources   corev1.ResourceRequirements
	Claims      []corev1.PodResourceClaim
	GPU         cfval.Resolution[DeviceSource, devicesv1alpha1.DeviceGPU]
	GPUConfig   *GPUConfig
	IdleTimeout cfval.Resolution[DeviceSource, metav1.Duration]
}

// ForDevice resolves the target's settings before PVC compatibility and resource planning.
func (c ResolvedConfig) ForDevice(in DeviceInput) (*ResolvedDeviceConfig, error) {
	if in.Definition == nil {
		return nil, errors.New("DeviceDefinition is required")
	}
	if (in.Device == nil) == (in.WarmPool == nil) {
		return nil, errors.New("expected exactly one Device or DeviceWarmPool")
	}

	def := &in.Definition.Spec
	spec, target := in.request()
	driver, err := resolveDeviceDriver(def.Driver, spec.DriverOverride)
	if err != nil {
		return nil, err
	}

	endpoints := mergeEndpoints(def.Endpoints, spec.Endpoints)
	if errs := devicedef.ValidateEndpoints(field.NewPath("spec", "endpoints"), endpoints); len(errs) > 0 {
		return nil, fmt.Errorf("invalid device endpoints: %w", errs.ToAggregate())
	}
	if errs := devicedef.ValidateAssets(field.NewPath("spec", "assets"), def.Assets); len(errs) > 0 {
		return nil, fmt.Errorf("invalid device assets: %w", errs.ToAggregate())
	}

	base := &def.Defaults
	layers := deviceLayers(base, spec)

	type layer = devicesv1alpha1.DeviceRuntimeDefaults

	cfg := &ResolvedDeviceConfig{
		DefinitionName:   in.Definition.Name,
		Driver:           driver,
		Model:            def.Model,
		Foldable:         def.FormFactor.Foldable,
		Image:            cmp.Or(spec.Image, def.Image),
		RCKubeImage:      in.StaticRCKubeImage,
		Assets:           def.Assets,
		Endpoints:        endpoints,
		Env:              slices.Concat(base.Env, spec.Env),
		EnvFrom:          spec.EnvFrom,
		Sidecars:         spec.Sidecars,
		ServiceAccount:   spec.ServiceAccountName,
		ImagePullSecrets: mergeImagePullSecrets(base.ImagePullSecrets, spec.ImagePullSecrets),
		Resources:        base.Resources,
		Claims:           base.ResourceClaims,
		StorageSize:      layers.ResolvePtr(func(s *layer) *resource.Quantity { return s.StorageSize }),
		StorageClassName: layers.ResolvePtr(func(s *layer) *string { return s.StorageClassName }),
		VolumeMode:       layers.ResolvePtr(func(s *layer) *corev1.PersistentVolumeMode { return s.VolumeMode }),
		RuntimeClassName: layers.ResolvePtr(func(s *layer) *string { return s.RuntimeClassName }),
		GPU:              layers.ResolvePtr(func(s *layer) *devicesv1alpha1.DeviceGPU { return s.GPU }),
		IdleTimeout:      layers.ResolvePtr(func(s *layer) *metav1.Duration { return s.IdleTimeout }),
	}
	if c.snapshot != nil {
		cfg.GPUConfig = &c.snapshot.Config.GPU
		cfg.RCKubeImage = cmp.Or(c.snapshot.Config.Runtime.RCKubeImage, cfg.RCKubeImage)
	}
	if len(spec.Resources.Requests) > 0 || len(spec.Resources.Limits) > 0 {
		cfg.Resources = spec.Resources
	}
	if spec.ResourceClaims != nil {
		cfg.Claims = spec.ResourceClaims
	}

	// Match the selected class and resource metadata, never the generated Pod's labels.
	ctx := targetContext(*target)
	ctx.RuntimeClass = cfg.RuntimeClassName.ToValue()
	ctx.HasGPU = cfg.GPU.ToValue().Count > 0
	ctx.HasResourceClaims = len(cfg.Claims) > 0
	cfg.RuntimeDef = ResolveRuntimeDefinition(ctx, in.RuntimeDefinitions)
	// Layer PodRequirements: RuntimeDefinition.Pod -> DeviceDefinition.spec.defaults.pod -> Device.spec.pod.
	for _, pod := range []*runtimedef.PodRequirements{base.Pod, spec.Pod} {
		if pod != nil {
			cfg.RuntimeDef = cfg.RuntimeDef.ApplyOverride(runtimedef.Definition{Pod: pod})
		}
	}

	return cfg, nil
}

// DeviceWarmPools supply the subset of DeviceSpec they support.
func (in DeviceInput) request() (*devicesv1alpha1.DeviceSpec, *metav1.ObjectMeta) {
	if in.Device != nil {
		return &in.Device.Spec, &in.Device.ObjectMeta
	}

	pool := in.WarmPool

	return &devicesv1alpha1.DeviceSpec{
		Image:              pool.Spec.Image,
		RuntimeClassName:   pool.Spec.RuntimeClassName,
		DriverOverride:     pool.Spec.DriverOverride,
		Resources:          pool.Spec.Resources,
		GPU:                pool.Spec.GPU,
		Storage:            pool.Spec.Storage,
		Pod:                pool.Spec.Pod,
		ServiceAccountName: pool.Spec.ServiceAccountName,
		ImagePullSecrets:   pool.Spec.ImagePullSecrets,
	}, &pool.ObjectMeta
}

// Device and DeviceWarmPool share these replacement fields, low to high.
// Pod requirements and ordered collections have separate merge rules.
func deviceLayers(base *devicesv1alpha1.DeviceRuntimeDefaults, spec *devicesv1alpha1.DeviceSpec) cfval.Layers[DeviceSource, *devicesv1alpha1.DeviceRuntimeDefaults] {
	type layer = devicesv1alpha1.DeviceRuntimeDefaults

	storage := ptr.Deref(spec.Storage, devicesv1alpha1.DeviceStorageSpec{})

	return cfval.Layers[DeviceSource, *layer]{
		{Source: DeviceBuiltin, Data: new(DeviceDefaults())},
		{Source: DeviceDefinition, Data: base},
		{
			Source: DeviceRequest,
			Data: &layer{
				StorageSize:      storage.Size,
				StorageClassName: storage.StorageClassName,
				VolumeMode:       storage.VolumeMode,
				RuntimeClassName: spec.RuntimeClassName,
				GPU:              spec.GPU,
				IdleTimeout:      spec.IdleTimeout,
			},
		},
	}
}

func resolveDeviceDriver(base devicedef.DriverConfig, override *devicedef.DriverConfig) (devicedef.DriverConfig, error) {
	if errs := base.ValidateRequired(field.NewPath("spec", "driver")); len(errs) > 0 {
		return devicedef.DriverConfig{}, fmt.Errorf("invalid device driver: %w", errs.ToAggregate())
	}

	if errs := override.Validate(field.NewPath("spec", "driverOverride")); len(errs) > 0 {
		return devicedef.DriverConfig{}, fmt.Errorf("invalid device driver override: %w", errs.ToAggregate())
	}

	driver, err := base.ApplyOverride(override)
	if err != nil {
		return devicedef.DriverConfig{}, fmt.Errorf("apply driver override: %w", err)
	}

	return driver, nil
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
