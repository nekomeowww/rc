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

package workspaces

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/cfval"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const reasonIncompatibleRuntimeCapabilities = "IncompatibleRuntimeCapabilities"

func listRuntimeDefinitions(ctx context.Context, reader client.Reader) ([]configsv1alpha1.RuntimeDefinition, error) {
	if reader == nil {
		return nil, nil
	}

	var list configsv1alpha1.RuntimeDefinitionList

	err := reader.List(ctx, &list)
	if err != nil {
		if runtime.IsNotRegisteredError(err) || meta.IsNoMatchError(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("list RuntimeDefinitions: %w", err)
	}

	return list.Items, nil
}

// runtimeDefinitionInput captures all workload fields needed to resolve a
// RuntimeClass definition and validate its capability constraints without I/O.
type runtimeDefinitionInput struct {
	EvalContext managerconfig.EvalContext

	OS                   corev1.OSName
	NodeSelector         map[string]string
	Tolerations          []corev1.Toleration
	Affinity             *corev1.Affinity
	Docker               *DockerConfig // nil when the target does not request Docker.
	GPU                  managerconfig.GPUConfig
	PodCertificateSigner string
	HomeVolume           homeVolumeInput
	DataPlaneEnabled     bool
	RuntimeDefinitions   []configsv1alpha1.RuntimeDefinition
}

// plannedRuntimeDefinition is the pure Layer 1 IR produced by
// planRuntimeDefinition and shared by Workspace and WorkspaceWarmPool.
type plannedRuntimeDefinition struct {
	RuntimeClassName   string
	Definition         runtimedef.Definition
	Placement          rcplatform.Placement
	HostUsers          *bool
	UseLXCFS           bool
	HomeVolume         homeVolumePlan
	UseBlockDocker     bool
	DockerUnprivileged bool
}

func (resolved *resolvedWorkspace) applyRuntimeDefinition(plan *plannedRuntimeDefinition) error {
	if resolved.runtime.OS() == corev1.Linux {
		merged, err := rcplatform.Resolve(rcplatform.Target{
			OS:        corev1.Linux,
			Placement: plan.Placement,
		})
		if err != nil {
			return fmt.Errorf("resolve runtime placement: %w", err)
		}

		resolved.runtime = merged
	}

	if !plan.UseLXCFS {
		resolved.lxcfsDir = ""
	}

	resolved.runtimeDef = plan

	return nil
}

// allowsDockerWithoutFlag reports whether the resolved RuntimeDefinition
// explicitly enables Docker-in-Docker (privileged or unprivileged), allowing
// DinD even when the legacy --docker-runtime-class controller flag is unset.
func (p *plannedRuntimeDefinition) allowsDockerWithoutFlag() bool {
	if p == nil {
		return false
	}

	mode := p.Definition.DockerMode()

	return mode == runtimedef.DockerModeUnprivileged || mode == runtimedef.DockerModePrivileged
}

// planRuntimeDefinition resolves the effective RuntimeClass and its
// runtimedef.Definition, validates every capability constraint (DinD, Block
// volumes, GPU/DRA driver compatibility, SPIFFE transport), and merges
// placement overlays in a single pure pass.
func planRuntimeDefinition(in runtimeDefinitionInput) (*plannedRuntimeDefinition, *planRejection) {
	rcName := in.EvalContext.RuntimeClass
	if in.OS != "" && in.OS != corev1.Linux {
		var nodeSelector map[string]string
		if len(in.NodeSelector) > 0 {
			nodeSelector = maps.Clone(in.NodeSelector)
		}

		var tolerations []corev1.Toleration
		if len(in.Tolerations) > 0 {
			tolerations = slices.Clone(in.Tolerations)
		}

		home, rej := planHomeVolume(in.HomeVolume, rcName, nil)
		if rej != nil {
			return nil, rej
		}

		return &plannedRuntimeDefinition{
			HomeVolume:       home,
			RuntimeClassName: rcName,
			Placement: rcplatform.Placement{
				NodeSelector:     nodeSelector,
				Tolerations:      tolerations,
				Affinity:         in.Affinity,
				RuntimeClassName: cfval.Explicit(rcName).When(rcName != "").ToPtr(),
			},
		}, nil
	}

	def := managerconfig.ResolveRuntimeDefinition(in.EvalContext, in.RuntimeDefinitions)

	var hostUsers *bool
	if def.Pod != nil && def.Pod.HostUsers != nil {
		hostUsers = new(*def.Pod.HostUsers)
	}

	blockSupported := def.SupportsVolumeMode(corev1.PersistentVolumeBlock)
	dockerUnprivileged := in.Docker != nil && def.DockerMode() == runtimedef.DockerModeUnprivileged
	plan := &plannedRuntimeDefinition{
		RuntimeClassName: rcName,
		Definition:       def,
		Placement:        mergeRuntimePlacement(in, def),
		HostUsers:        hostUsers,
		UseLXCFS:         def.LXCFSSupported(),

		UseBlockDocker:     in.Docker != nil && in.Docker.UseBlockVolume() && blockSupported,
		DockerUnprivileged: dockerUnprivileged,
	}

	if in.Docker != nil {
		rej := validateDinDCapability(rcName, def, *in.Docker)
		if rej != nil {
			return nil, rej
		}
	}

	home, rej := planHomeVolume(in.HomeVolume, rcName, &def)
	if rej != nil {
		return nil, rej
	}

	plan.HomeVolume = home

	if in.EvalContext.HasGPU {
		rej := validateGPUCapability(rcName, def, in.GPU)
		if rej != nil {
			return nil, rej
		}
	}

	if in.DataPlaneEnabled &&
		!def.SupportsSPIFFEMode(runtimedef.SPIFFEModeCSI) &&
		strings.TrimSpace(in.PodCertificateSigner) == "" {
		return nil, permanentRejection(
			reasonIncompatibleRuntimeCapabilities,
			fmt.Sprintf("RuntimeClass %q requires dataPlane.podCertificateSigner for SPIFFE Data Plane mTLS", rcName),
		)
	}

	return plan, nil
}

func validateDinDCapability(
	rcName string,
	def runtimedef.Definition,
	dockerCfg DockerConfig,
) *planRejection {
	switch def.DockerMode() {
	case runtimedef.DockerModeUnset, runtimedef.DockerModeDisabled:
		return permanentRejection(
			reasonIncompatibleRuntimeCapabilities,
			fmt.Sprintf("RuntimeClass %q does not support Docker-in-Docker", rcName),
		)
	case runtimedef.DockerModeUnsafePrivileged:
		if !dockerCfg.AllowUnsafeDefaultRuntime {
			return permanentRejection(
				reasonIncompatibleRuntimeCapabilities,
				fmt.Sprintf("RuntimeClass %q requires docker.allowUnsafeDefaultRuntime=true for Docker-in-Docker", rcName),
			)
		}
	case runtimedef.DockerModeUnprivileged, runtimedef.DockerModePrivileged:
	}

	return nil
}

func validateGPUCapability(
	rcName string,
	def runtimedef.Definition,
	cfg managerconfig.GPUConfig,
) *planRejection {
	gpuMode := def.GPUMode()
	if gpuMode == runtimedef.GPUModeUnset || gpuMode == runtimedef.GPUModeDisabled {
		return permanentRejection(
			reasonIncompatibleRuntimeCapabilities,
			fmt.Sprintf("RuntimeClass %q does not support GPU workloads", rcName),
		)
	}

	if cfg.Mode != managerconfig.GPUModeDRA {
		return nil
	}

	driverType := managerconfig.DRADriverTypeHostDevice
	if cfg.DRA != nil && cfg.DRA.DriverType != "" {
		driverType = cfg.DRA.DriverType
	}

	switch gpuMode {
	case runtimedef.GPUModeVFIO:
		if driverType != managerconfig.DRADriverTypeVFIO {
			return permanentRejection(
				reasonIncompatibleRuntimeCapabilities,
				fmt.Sprintf("RuntimeClass %q requires VFIO GPU passthrough, incompatible with %s DRA driver", rcName, driverType),
			)
		}
	case runtimedef.GPUModeHostDevice, runtimedef.GPUModeNVProxy:
		if driverType == managerconfig.DRADriverTypeVFIO {
			return permanentRejection(
				reasonIncompatibleRuntimeCapabilities,
				fmt.Sprintf("RuntimeClass %q requires host-device GPU access, incompatible with VFIO DRA driver", rcName),
			)
		}
	case runtimedef.GPUModeUnset, runtimedef.GPUModeDisabled:
	}

	return nil
}

func mergeRuntimePlacement(
	in runtimeDefinitionInput,
	def runtimedef.Definition,
) rcplatform.Placement {
	rcName := in.EvalContext.RuntimeClass
	useDockerFallback := in.Docker != nil && (rcName == "" || rcName == in.Docker.RuntimeClass)

	var overlaySelector map[string]string
	if def.Pod != nil && len(def.Pod.NodeSelector) > 0 {
		overlaySelector = def.Pod.NodeSelector
	} else if useDockerFallback {
		overlaySelector = in.Docker.NodeSelector
	}

	var overlayTolerations []corev1.Toleration
	if def.Pod != nil && len(def.Pod.Tolerations) > 0 {
		overlayTolerations = def.Pod.Tolerations
	} else if useDockerFallback {
		overlayTolerations = in.Docker.Tolerations
	}

	var nodeSelector map[string]string
	if len(in.NodeSelector) > 0 || len(overlaySelector) > 0 {
		nodeSelector = make(map[string]string, len(in.NodeSelector)+len(overlaySelector))
		maps.Copy(nodeSelector, in.NodeSelector)
		maps.Copy(nodeSelector, overlaySelector)
	}

	var tolerations []corev1.Toleration
	if len(overlayTolerations) > 0 || len(in.Tolerations) > 0 {
		tolerations = lo.Uniq(slices.Concat(overlayTolerations, in.Tolerations))
	}

	affinity := in.Affinity
	if affinity == nil && def.Pod != nil && def.Pod.Affinity != nil {
		affinity = def.Pod.Affinity.DeepCopy()
	}

	var runtimeClassName *string
	if rcName != "" {
		runtimeClassName = new(rcName)
	}

	return rcplatform.Placement{
		NodeSelector:     nodeSelector,
		Tolerations:      tolerations,
		Affinity:         affinity,
		RuntimeClassName: runtimeClassName,
	}
}

// runtimeDefinitionMatchesNamespace reports whether a RuntimeDefinition's
// namespace glob list can match namespace (an empty list matches all namespaces).
func runtimeDefinitionMatchesNamespace(def *configsv1alpha1.RuntimeDefinition, namespace string) bool {
	if def == nil {
		return true
	}

	return managerconfig.MatchesAnyGlob(namespace, def.Spec.Match.Namespaces)
}

// runtimeDefinitionMatchesAnyNamespace reports whether any of defs can match
// namespace (an empty slice or a nil/wildcard def matches all namespaces).
func runtimeDefinitionMatchesAnyNamespace(namespace string, defs ...*configsv1alpha1.RuntimeDefinition) bool {
	if len(defs) == 0 {
		return true
	}

	return lo.ContainsBy(defs, func(def *configsv1alpha1.RuntimeDefinition) bool {
		return runtimeDefinitionMatchesNamespace(def, namespace)
	})
}

// runtimeDefinitionWatchHandler creates an EventHandler for RuntimeDefinition
// watches that unions old and new Spec.Match.Namespaces on Update events so
// narrowing namespace matchers still reconciles previously matched objects.
func runtimeDefinitionWatchHandler(
	enqueue func(ctx context.Context, defs ...*configsv1alpha1.RuntimeDefinition) []reconcile.Request,
) handler.EventHandler {
	enqueueAll := func(ctx context.Context, q workqueue.TypedRateLimitingInterface[reconcile.Request], defs ...*configsv1alpha1.RuntimeDefinition) {
		for _, req := range enqueue(ctx, defs...) {
			q.Add(req)
		}
	}

	return handler.Funcs{
		CreateFunc: func(ctx context.Context, e event.CreateEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			def, _ := e.Object.(*configsv1alpha1.RuntimeDefinition)
			enqueueAll(ctx, q, def)
		},
		UpdateFunc: func(ctx context.Context, e event.UpdateEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			oldDef, _ := e.ObjectOld.(*configsv1alpha1.RuntimeDefinition)
			newDef, _ := e.ObjectNew.(*configsv1alpha1.RuntimeDefinition)
			enqueueAll(ctx, q, oldDef, newDef)
		},
		DeleteFunc: func(ctx context.Context, e event.DeleteEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			def, _ := e.Object.(*configsv1alpha1.RuntimeDefinition)
			enqueueAll(ctx, q, def)
		},
		GenericFunc: func(ctx context.Context, e event.GenericEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			def, _ := e.Object.(*configsv1alpha1.RuntimeDefinition)
			enqueueAll(ctx, q, def)
		},
	}
}

// Warm pools use the target policy as-is. Workspaces also contribute
// placement requirements and constraints from existing or cloned homes.
func (cfg reconciledManagerConfig) runtimeInput(defs []configsv1alpha1.RuntimeDefinition) runtimeDefinitionInput {
	in := runtimeDefinitionInput{
		OS:                   corev1.Linux,
		EvalContext:          cfg.RuntimeContext(),
		HomeVolume:           homeVolumeInput{Requested: cfg.HomeVolumeMode()},
		RuntimeDefinitions:   defs,
		GPU:                  cfg.Effective.GPU,
		PodCertificateSigner: cfg.Effective.DataPlane.PodCertificateSigner,
	}
	if cfg.DockerEnabled().ToValue() {
		in.Docker = &cfg.docker
	}

	return in
}

func (cfg reconciledManagerConfig) planWorkspaceRuntimeDefinition(
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	runtimeDefs []configsv1alpha1.RuntimeDefinition,
) (*plannedRuntimeDefinition, *planRejection) {
	in := cfg.runtimeInput(runtimeDefs)
	in.OS = resolved.runtime.OS()
	in.NodeSelector = workspace.Spec.NodeSelector
	in.Tolerations = workspace.Spec.Tolerations
	in.Affinity = workspace.Spec.Affinity
	in.HomeVolume = resolved.homeVolume
	in.DataPlaneEnabled = workspace.Spec.DataPlane != nil && workspace.Spec.DataPlane.Enabled

	return planRuntimeDefinition(in)
}

type homeVolumeInput struct {
	Requested cfval.Field[corev1.PersistentVolumeMode]
	Existing  cfval.Field[corev1.PersistentVolumeMode]
	CloneFrom cfval.Field[corev1.PersistentVolumeMode]
}

type homeVolumePlan struct {
	Requested cfval.Field[corev1.PersistentVolumeMode]
	Effective corev1.PersistentVolumeMode
}

// Only new homes with adjustable defaults can change mode. Non-Linux
// platforms have no RuntimeDefinition, but still honor PVC constraints.
func planHomeVolume(in homeVolumeInput, class string, def *runtimedef.Definition) (homeVolumePlan, *planRejection) {
	requested := in.Requested.Or(cfval.Of(corev1.PersistentVolumeFilesystem, cfval.SourceBuiltin))
	constraint := in.Existing.Or(in.CloneFrom)
	if constraint.IsSet() && requested.IsExplicit() && constraint.ToValue() != requested.ToValue() {
		return homeVolumePlan{}, permanentRejection(reasonIncompatibleRuntimeCapabilities, fmt.Sprintf("Requested volumeMode=%s conflicts with home PVC volumeMode=%s", requested.ToValue(), constraint.ToValue()))
	}

	mode := constraint.Or(requested).ToValue()
	if def != nil && !def.SupportsVolumeMode(mode) {
		fallback, ok := def.SelectFallbackVolumeMode()
		if !ok {
			return homeVolumePlan{}, permanentRejection(reasonIncompatibleRuntimeCapabilities, fmt.Sprintf("RuntimeClass %q does not support volumeMode=%s home PVCs", class, mode))
		}
		if constraint.IsSet() || !requested.IsDefault() {
			return homeVolumePlan{}, permanentRejection(reasonIncompatibleRuntimeCapabilities, fmt.Sprintf("RuntimeClass %q does not support volumeMode=%s home PVCs; use %s", class, mode, fallback))
		}

		mode = fallback
	}

	return homeVolumePlan{Requested: requested, Effective: mode}, nil
}
