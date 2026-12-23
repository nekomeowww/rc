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
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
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
	// Resolution is the resolver's decision, including the plan fingerprint.
	//
	// TODO: the Device controller does not record Resolution.Runtime() in
	// status.runtime or act on its Action yet. Ticket T6 moves Devices onto
	// the shared change-safety rules.
	Resolution runtimedefinition.Decision

	// Template names and ownership differ for otherwise compatible pool and Device Pods.
	DesiredGPUTemplate *resourcev1.ResourceClaimTemplate
	PodPlan            resourceclaim.PodPlan
	PoolKeyDigest      string
}

func PlanRuntime(snapshot *managerconfig.Snapshot, in managerconfig.DeviceInput) (*RuntimePlan, error) {
	cfg, err := snapshot.Resolved().ForDevice(in)
	if err != nil {
		reason := ReasonInvalidDriverConfig
		switch {
		case in.Definition == nil:
			reason = ReasonDefinitionNotFound
		case errors.Is(err, devicedef.ErrDriverMismatch):
			reason = ReasonDriverMismatch
		}

		return nil, reconcilex.PermanentRejection(reason, err.Error())
	}

	decision := resolveRuntimeDefinition(in, cfg)
	if !decision.Resolved() {
		return nil, reconcilex.PermanentRejection(decision.Rejection.Reason, decision.Rejection.String())
	}

	runtimeDef := decision.Plan.Definition

	// Do not reject an already-provisioned PVC solely because DeviceDefinition
	// defaults drifted; PVC VolumeMode is immutable after creation.
	existing := in.Device != nil && in.Device.Status.StateVolumeClaimName != ""
	mode := cfg.VolumeMode
	if mode.IsSet() && (!existing || mode.Source() == managerconfig.DeviceRequest) && !runtimeDef.SupportsVolumeMode(mode.ToValue()) {
		return nil, reconcilex.PermanentRejection(
			ReasonUnsupportedVolumeMode,
			fmt.Sprintf("volumeMode %q is not supported by resolved RuntimeDefinition", mode.ToValue()),
		)
	}

	podPlan, desiredGPUTemplate, err := planResources(in, cfg)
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
// Workspaces.
//
// NOTICE: Devices request no Features yet, so their GPU requests are not
// checked against the runtime's GPU Capability, as before ADR 0016. Ticket T6
// decides which Features Devices request.
func resolveRuntimeDefinition(in managerconfig.DeviceInput, cfg *managerconfig.ResolvedDeviceConfig) runtimedefinition.Decision {
	ctx := cfg.RuntimeContext
	kind := "Device"
	if in.Device == nil {
		kind = kindDeviceWarmPool
	}

	return runtimedefinition.Resolve(runtimedefinition.Input{
		Workload: runtimedefinition.Workload{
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
			SchedulingPath:    field.NewPath("spec", "pod"),
		},
		Preset:      runtimedef.ResolveDefault(ctx.RuntimeClass),
		Definitions: runtimedefinition.NewDefinitions(in.RuntimeDefinitions),
	})
}

// Pool keys are stored on Pods. Keep the serialized field order stable and
// exclude resolution sources, idle policy and owner-specific template names.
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
		RuntimeDef       runtimedef.Definition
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
		RuntimeDef:       p.RuntimeDef,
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
