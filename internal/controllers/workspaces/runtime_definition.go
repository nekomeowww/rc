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
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/configvalue"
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
	OS                 corev1.OSName
	Namespace          string
	Name               string
	UID                string
	Labels             map[string]string
	Annotations        map[string]string
	RuntimeClassName   *string
	NodeSelector       map[string]string
	Tolerations        []corev1.Toleration
	Affinity           *corev1.Affinity
	DockerEnabled      bool
	HomeVolume         homeVolumeInput
	HasGPU             bool
	HasResourceClaims  bool
	DataPlaneEnabled   bool
	RuntimeDefinitions []configsv1alpha1.RuntimeDefinition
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

// effectiveRuntimeClassName is the single precedence rule for selecting a
// workload's RuntimeClass across rollout evaluation, Workspace planning,
// Docker placement, and WarmPool creation:
//
//  1. explicit spec.runtimeClassName
//  2. docker.runtimeClass (when Docker-in-Docker is enabled)
//  3. cluster defaultRuntimeClassName
func effectiveRuntimeClassName(
	explicit *string,
	defaultRuntimeClass string,
	dockerRuntimeClass string,
	dockerEnabled bool,
) string {
	if name := strings.TrimSpace(ptr.Deref(explicit, "")); name != "" {
		return name
	}

	if dockerEnabled {
		if name := strings.TrimSpace(dockerRuntimeClass); name != "" {
			return name
		}
	}

	return strings.TrimSpace(defaultRuntimeClass)
}

// planRuntimeDefinition resolves the effective RuntimeClass and its
// runtimedef.Definition, validates every capability constraint (DinD, Block
// volumes, GPU/DRA driver compatibility, SPIFFE transport), and merges
// placement overlays in a single pure pass.
func planRuntimeDefinition(
	in runtimeDefinitionInput,
	cfg reconciledManagerConfig,
) (*plannedRuntimeDefinition, *planRejection) {
	if in.OS != "" && in.OS != corev1.Linux {
		var (
			rcName           string
			runtimeClassName *string
		)

		if name := strings.TrimSpace(ptr.Deref(in.RuntimeClassName, "")); name != "" {
			rcName = name
			runtimeClassName = new(name)
		}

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
				RuntimeClassName: runtimeClassName,
			},
		}, nil
	}

	rcName := effectiveRuntimeClassName(
		in.RuntimeClassName,
		cfg.defaultRuntimeClassName,
		cfg.docker.RuntimeClass,
		in.DockerEnabled,
	)
	evalCtx := managerconfig.EvalContext{
		Namespace:         in.Namespace,
		Name:              in.Name,
		UID:               in.UID,
		RuntimeClass:      rcName,
		Labels:            in.Labels,
		Annotations:       in.Annotations,
		HasGPU:            in.HasGPU,
		HasResourceClaims: in.HasResourceClaims,
	}
	def := managerconfig.ResolveRuntimeDefinition(evalCtx, in.RuntimeDefinitions)

	var hostUsers *bool
	if def.Pod != nil && def.Pod.HostUsers != nil {
		hostUsers = new(*def.Pod.HostUsers)
	}

	blockSupported := def.SupportsVolumeMode(corev1.PersistentVolumeBlock)
	dockerUnprivileged := in.DockerEnabled && def.DockerMode() == runtimedef.DockerModeUnprivileged
	plan := &plannedRuntimeDefinition{
		RuntimeClassName: rcName,
		Definition:       def,
		Placement:        mergeRuntimePlacement(in, cfg.docker, rcName, def),
		HostUsers:        hostUsers,
		UseLXCFS:         def.LXCFSSupported(),

		UseBlockDocker:     in.DockerEnabled && cfg.docker.UseBlockVolume() && blockSupported,
		DockerUnprivileged: dockerUnprivileged,
	}

	if in.DockerEnabled {
		rej := validateDinDCapability(rcName, def, cfg.docker)
		if rej != nil {
			return nil, rej
		}
	}

	home, rej := planHomeVolume(in.HomeVolume, rcName, &def)
	if rej != nil {
		return nil, rej
	}

	plan.HomeVolume = home

	if in.HasGPU {
		rej := validateGPUCapability(rcName, def, cfg)
		if rej != nil {
			return nil, rej
		}
	}

	if in.DataPlaneEnabled &&
		!def.SupportsSPIFFEMode(runtimedef.SPIFFEModeCSI) &&
		strings.TrimSpace(cfg.dataPlanePodCertificateSigner) == "" {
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
	cfg reconciledManagerConfig,
) *planRejection {
	gpuMode := def.GPUMode()
	if gpuMode == runtimedef.GPUModeUnset || gpuMode == runtimedef.GPUModeDisabled {
		return permanentRejection(
			reasonIncompatibleRuntimeCapabilities,
			fmt.Sprintf("RuntimeClass %q does not support GPU workloads", rcName),
		)
	}

	if cfg.gpuMode != managerconfig.GPUModeDRA {
		return nil
	}

	driverType := managerconfig.DRADriverTypeHostDevice
	if cfg.gpuDRA != nil && cfg.gpuDRA.DriverType != "" {
		driverType = cfg.gpuDRA.DriverType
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
	dockerCfg DockerConfig,
	rcName string,
	def runtimedef.Definition,
) rcplatform.Placement {
	useDockerFallback := in.DockerEnabled && (rcName == "" || rcName == dockerCfg.RuntimeClass)

	var overlaySelector map[string]string
	if def.Pod != nil && len(def.Pod.NodeSelector) > 0 {
		overlaySelector = def.Pod.NodeSelector
	} else if useDockerFallback {
		overlaySelector = dockerCfg.NodeSelector
	}

	var overlayTolerations []corev1.Toleration
	if def.Pod != nil && len(def.Pod.Tolerations) > 0 {
		overlayTolerations = def.Pod.Tolerations
	} else if useDockerFallback {
		overlayTolerations = dockerCfg.Tolerations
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

func workspaceRuntimeDefinitionInput(
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	dockerCfg DockerConfig,
	runtimeDefs []configsv1alpha1.RuntimeDefinition,
) runtimeDefinitionInput {
	return runtimeDefinitionInput{
		OS:                 resolved.runtime.OS(),
		Namespace:          workspace.Namespace,
		Name:               workspace.Name,
		UID:                string(workspace.UID),
		Labels:             workspace.Labels,
		Annotations:        workspace.Annotations,
		RuntimeClassName:   workspace.Spec.RuntimeClassName,
		NodeSelector:       workspace.Spec.NodeSelector,
		Tolerations:        workspace.Spec.Tolerations,
		Affinity:           workspace.Spec.Affinity,
		DockerEnabled:      workspaceDockerEnabled(workspace, dockerCfg),
		HomeVolume:         resolved.homeVolume,
		HasGPU:             workspace.Spec.GPU != nil && workspace.Spec.GPU.Count > 0,
		HasResourceClaims:  len(workspace.Spec.ResourceClaims) > 0,
		DataPlaneEnabled:   workspace.Spec.DataPlane != nil && workspace.Spec.DataPlane.Enabled,
		RuntimeDefinitions: runtimeDefs,
	}
}

type homeVolumeInput struct {
	Requested configvalue.Decision[corev1.PersistentVolumeMode]
	Existing  configvalue.Decision[corev1.PersistentVolumeMode]
	CloneFrom configvalue.Decision[corev1.PersistentVolumeMode]
}

type homeVolumePlan struct {
	Requested configvalue.Decision[corev1.PersistentVolumeMode]
	Effective corev1.PersistentVolumeMode
}

// Only new homes with adjustable defaults can change mode. Non-Linux
// platforms have no RuntimeDefinition, but still honor PVC constraints.
func planHomeVolume(in homeVolumeInput, class string, def *runtimedef.Definition) (homeVolumePlan, *planRejection) {
	requested := in.Requested.Or(configvalue.Of(corev1.PersistentVolumeFilesystem, configvalue.SourceBuiltin))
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
