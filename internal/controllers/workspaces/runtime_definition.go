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
		home, rej := planHomeVolume(in.HomeVolume, rcName, nil)
		if rej != nil {
			return nil, rej
		}

		return &plannedRuntimeDefinition{
			HomeVolume:       home,
			RuntimeClassName: rcName,
			Placement:        in.requestedPlacement(),
		}, nil
	}

	def := managerconfig.ResolveRuntimeDefinition(in.EvalContext, in.RuntimeDefinitions)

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

	pod := lo.FromPtr(def.Pod)

	return &plannedRuntimeDefinition{
		RuntimeClassName:   rcName,
		Definition:         def,
		Placement:          in.resolvePlacement(pod),
		HostUsers:          cfval.PatchFromPtr(pod.HostUsers).ToPtr(),
		UseLXCFS:           def.LXCFSSupported(),
		HomeVolume:         home,
		UseBlockDocker:     in.Docker != nil && in.Docker.UseBlockVolume() && def.SupportsVolumeMode(corev1.PersistentVolumeBlock),
		DockerUnprivileged: in.Docker != nil && def.DockerMode() == runtimedef.DockerModeUnprivileged,
	}, nil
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

	driverType := cfg.ResolveDRA("").DriverType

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

func (in runtimeDefinitionInput) requestedPlacement() rcplatform.Placement {
	rcName := in.EvalContext.RuntimeClass
	placement := rcplatform.Placement{
		RuntimeClassName: cfval.Explicit(rcName).When(rcName != "").ToPtr(),
		Affinity:         in.Affinity,
	}
	if len(in.NodeSelector) > 0 {
		placement.NodeSelector = maps.Clone(in.NodeSelector)
	}
	if len(in.Tolerations) > 0 {
		placement.Tolerations = slices.Clone(in.Tolerations)
	}

	return placement
}

func (in runtimeDefinitionInput) resolvePlacement(pod runtimedef.PodRequirements) rcplatform.Placement {
	// Each omitted scheduling constraint inherits independently from matching Docker settings.
	rcName := in.EvalContext.RuntimeClass
	if docker := in.Docker; docker != nil && (rcName == "" || rcName == docker.RuntimeClass) {
		if len(pod.NodeSelector) == 0 {
			pod.NodeSelector = docker.NodeSelector
		}
		if len(pod.Tolerations) == 0 {
			pod.Tolerations = docker.Tolerations
		}
	}

	placement := in.requestedPlacement()
	if len(pod.NodeSelector) > 0 {
		if placement.NodeSelector == nil {
			placement.NodeSelector = make(map[string]string, len(pod.NodeSelector))
		}

		maps.Copy(placement.NodeSelector, pod.NodeSelector)
	}
	if len(pod.Tolerations) > 0 || len(in.Tolerations) > 0 {
		placement.Tolerations = lo.Uniq(slices.Concat(pod.Tolerations, in.Tolerations))
	}
	if placement.Affinity == nil {
		placement.Affinity = pod.Affinity.DeepCopy()
	}

	return placement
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
