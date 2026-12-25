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

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/resourceclaim"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/utils/digest"
)

const (
	ReasonDefinitionNotFound    = "DefinitionNotFound"
	ReasonDriverMismatch        = "DriverMismatch"
	ReasonInvalidDriverConfig   = "InvalidDriverConfig"
	ReasonUnsupportedVolumeMode = "UnsupportedVolumeMode"
)

// RuntimePlan is the resolved, immutable runtime specification for either
// a Device or a DeviceWarmPool replica.
type RuntimePlan struct {
	*managerconfig.ResolvedDeviceConfig

	// RuntimeDef holds the effective Capabilities and the merged Pod
	// requirements of the resolved runtime.
	RuntimeDef runtimedef.Definition
	// Resolution is the resolver's decision: the plan fingerprint, the
	// change-safety Action against WithCurrent, and the Resolved Runtime
	// summary for status.runtime.
	Resolution runtimedefinition.Decision

	// Template names and ownership differ for otherwise compatible pool and Device Pods.
	DesiredGPUTemplate *resourcev1.ResourceClaimTemplate
	PodPlan            resourceclaim.PodPlan
	PoolKeyDigest      string
}

// PlanOption configures PlanRuntime.
type PlanOption func(*planOptions)

type planOptions struct {
	current runtimedefinition.Current
}

// WithCurrent passes what the Device has now, whether it has a Pod and the
// Resolved Runtime it recorded, so the resolver can apply the ADR 0016
// change-safety rules. Warm pool replicas leave it out.
func WithCurrent(current runtimedefinition.Current) PlanOption {
	return func(o *planOptions) {
		o.current = current
	}
}

// PlanRuntime resolves everything a Device or DeviceWarmPool replica needs to
// build its Pod, in one pure pass. A spec that cannot be planned returns a
// *Rejection; any other error is a programming or encoding failure.
func PlanRuntime(snapshot *managerconfig.Snapshot, in managerconfig.DeviceInput, opts ...PlanOption) (*RuntimePlan, error) {
	var planOpts planOptions
	for _, opt := range opts {
		opt(&planOpts)
	}

	cfg, err := snapshot.Resolved().ForDevice(in)
	if err != nil {
		reason := ReasonInvalidDriverConfig
		switch {
		case in.Definition == nil:
			reason = ReasonDefinitionNotFound
		case errors.Is(err, devicedef.ErrDriverMismatch):
			reason = ReasonDriverMismatch
		}

		return nil, reject(reason, err.Error())
	}

	settingsDigest, err := computeSettingsDigest(cfg)
	if err != nil {
		return nil, fmt.Errorf("compute Device manifest settings digest: %w", err)
	}

	decision := resolveRuntimeDefinition(in, cfg, settingsDigest, planOpts.current)
	if !decision.Resolved() {
		rejection := reject(decision.Rejection.Reason, decision.Rejection.String())
		rejection.Candidates = decision.Candidates

		return nil, rejection
	}

	runtimeDef := decision.Plan.Definition

	// Do not reject an already-provisioned PVC solely because DeviceDefinition
	// defaults drifted; PVC VolumeMode is immutable after creation.
	existing := in.Device != nil && in.Device.Status.StateVolumeClaimName != ""
	mode := cfg.VolumeMode
	if mode.IsSet() && (!existing || mode.Source() == managerconfig.DeviceRequest) && !runtimeDef.SupportsVolumeMode(mode.ToValue()) {
		rejection := reject(
			ReasonUnsupportedVolumeMode,
			fmt.Sprintf("volumeMode %q is not supported by resolved RuntimeDefinition", mode.ToValue()),
		)
		rejection.Candidates = decision.Candidates

		return nil, rejection
	}

	gpuMode, _ := decision.Plan.FeatureMode(runtimedef.FeatureGPU)

	podPlan, desiredGPUTemplate, err := planResources(in, cfg, runtimedef.GPUMode(gpuMode))
	if err != nil {
		return nil, err
	}

	plan := &RuntimePlan{
		ResolvedDeviceConfig: cfg,
		RuntimeDef:           runtimeDef,
		Resolution:           decision,
		DesiredGPUTemplate:   desiredGPUTemplate,
		PodPlan:              podPlan,
	}

	plan.PoolKeyDigest, err = plan.computePoolKey()
	if err != nil {
		return nil, fmt.Errorf("compute pool key digest: %w", err)
	}

	return plan, nil
}

// resolveRuntimeDefinition resolves the single RuntimeDefinition that
// applies to a Device or DeviceWarmPool replica through the same resolver as
// Workspaces. Devices request only the gpu Feature, and only when they ask
// for a GPU: they run no Docker daemon and mount no Data Plane identity.
// settingsDigest covers the Device entry of the Pod Manifest.
func resolveRuntimeDefinition(
	in managerconfig.DeviceInput,
	cfg *managerconfig.ResolvedDeviceConfig,
	settingsDigest string,
	current runtimedefinition.Current,
) runtimedefinition.Decision {
	ctx := cfg.RuntimeContext
	kind := "Device"
	if in.Device == nil {
		kind = kindDeviceWarmPool
	}

	spec := field.NewPath("spec")
	workload := runtimedefinition.Workload{
		Kind:              kind,
		Namespace:         ctx.Namespace,
		Name:              ctx.Name,
		UID:               ctx.UID,
		Labels:            ctx.Labels,
		Annotations:       ctx.Annotations,
		RuntimeClassName:  ctx.RuntimeClass,
		HasGPU:            ctx.HasGPU,
		HasResourceClaims: ctx.HasResourceClaims,
		Scheduling:        cfg.Pod,
		SchedulingPath:    spec.Child("pod"),
	}

	if ctx.HasGPU {
		workload.Features = append(workload.Features, runtimedefinition.FeatureRequest{
			Feature: runtimedef.FeatureGPU,
			Modes:   runtimedefinition.GPUModes(cfg.GPUConfig),
			Path:    spec.Child("gpu"),
		})
	}

	// The Device entry joins the plan fingerprint, so a change to its
	// settings follows the update policy (decision R1 of the Pod Modules
	// design). A nil Settings leaves the fingerprint of a Pod that runs its
	// image entrypoint unchanged.
	var settings any
	if settingsDigest != "" {
		settings = settingsDigest
	}

	return runtimedefinition.Resolve(runtimedefinition.Input{
		Workload:    workload,
		Preset:      runtimedef.ResolveDefault(ctx.RuntimeClass),
		Definitions: runtimedefinition.NewDefinitions(in.RuntimeDefinitions),
		Current:     current,
		Settings:    settings,
	})
}

// Pool keys are stored on Pods. Keep the serialized field order stable and
// exclude resolution sources, idle policy and owner-specific template names.
//
// The runtime enters the key as the resolver's Workspace Plan fingerprint
// (ADR 0016), so a DeviceWarmPool and the Devices that claim its Pods share
// one plan, and an idle warm Pod of an older plan is recycled.
func (p *RuntimePlan) computePoolKey() (string, error) {
	var gpuTemplate *resourcev1.ResourceClaimTemplateSpec
	if p.DesiredGPUTemplate != nil {
		gpuTemplate = &p.DesiredGPUTemplate.Spec
	}

	return digest.SHA256JSONHex(struct {
		DefinitionName   string
		Driver           devicedef.DriverConfig
		Model            string
		OSBuild          string
		Foldable         bool
		Image            string
		RCKubeImage      string
		RuntimeClassName *string
		Fingerprint      string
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
		GPUTemplate      *resourcev1.ResourceClaimTemplateSpec
		Resources        corev1.ResourceRequirements
		Claims           []corev1.PodResourceClaim
	}{
		DefinitionName:   p.DefinitionName,
		Driver:           p.Driver,
		Model:            p.Model,
		OSBuild:          p.OSBuild,
		Foldable:         p.Foldable,
		Image:            p.Image,
		RCKubeImage:      p.RCKubeImage,
		RuntimeClassName: p.RuntimeClassName.ToPtr(),
		Fingerprint:      p.Resolution.Plan.Fingerprint,
		StorageSize:      p.StorageSize.ToValue(),
		StorageClassName: p.StorageClassName.ToPtr(),
		VolumeMode:       p.VolumeMode.ToPtr(),
		Assets:           p.Assets,
		Endpoints:        p.Endpoints,
		Env:              p.Env,
		EnvFrom:          p.EnvFrom,
		Sidecars:         p.Sidecars,
		ServiceAccount:   p.ServiceAccount,
		ImagePullSecrets: p.ImagePullSecrets,
		GPUTemplate:      gpuTemplate,
		Resources:        p.PodPlan.Resources,
		Claims:           p.Claims,
	})
}
