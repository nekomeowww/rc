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
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/nekomeowww/rc/pkg/k8s/conditions"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	"github.com/nekomeowww/rc/pkg/cfval"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const ReasonIncompatibleRuntimeCapabilities = runtimedefinition.ReasonIncompatibleCapabilities

// runtimeDefinitionInput captures all workload fields needed to resolve a
// RuntimeClass definition and validate its capability constraints without I/O.
type runtimeDefinitionInput struct {
	EvalContext managerconfig.EvalContext
	// Kind names the workload in rejection messages.
	Kind string

	OS           corev1.OSName
	NodeSelector map[string]string
	Tolerations  []corev1.Toleration
	Affinity     *corev1.Affinity
	Docker       *DockerConfig // nil when the target does not request Docker.
	GPU          managerconfig.GPUConfig
	// DataPlane is the manager config of the Data Plane. Its signer selects
	// the dataPlane Feature mode when DataPlaneEnabled is set.
	DataPlane        managerconfig.DataPlaneConfig
	HomeVolume       homeVolumeInput
	DataPlaneEnabled bool
	// HotMounts is the manager config switch runtime.hotMounts: whether
	// rc-node serves the hot-mount bus on the nodes.
	HotMounts          bool
	RuntimeDefinitions []configsv1alpha1.RuntimeDefinition
	// Current is what the workload has now: whether it has a Pod and the
	// Resolved Runtime it recorded. Warm pools leave it empty.
	Current runtimedefinition.Current
}

// PlannedRuntimeDefinition is the pure Layer 1 IR produced by
// planRuntimeDefinition and shared by Workspace and WorkspaceWarmPool.
type PlannedRuntimeDefinition struct {
	RuntimeClassName string
	// Definition holds the effective Capabilities and the merged Pod
	// requirements of the resolved runtime.
	Definition runtimedef.Definition
	// Resolution is the resolver's decision, including the plan fingerprint
	// and the skipped RuntimeDefinitions.
	//
	// The Workspace controller records Resolution.Runtime() in status.runtime
	// and acts on Resolution.Action. When resolution fails, Resolution is the
	// only field set.
	Resolution runtimedefinition.Decision
	Placement  podspec.Placement
	HostUsers  *bool
	UseLXCFS   bool
	// UseHotMounts says the runtime receives Worktree hot mounts through the
	// rc node plugin bus (ADR 0018): the runtime supports them and the
	// manager config turns them on. Without it, Worktree mounts are static
	// Pod volumes.
	UseHotMounts   bool
	HomeVolume     homeVolumePlan
	UseBlockDocker bool
	// DockerMode is the decided Docker Feature mode, or DockerModeUnset when
	// the plan enables no Docker Feature.
	DockerMode runtimedef.DockerMode
}

// EnabledFeatures returns the Features the resolver enabled, sorted by name,
// or nil when the plan is nil or did not resolve.
func (plan *PlannedRuntimeDefinition) EnabledFeatures() []runtimedef.EnabledFeature {
	if plan == nil || plan.Resolution.Plan == nil {
		return nil
	}

	return slices.Clone(plan.Resolution.Plan.Features)
}

// RuntimeFingerprint returns the Resolved Runtime fingerprint of the plan, or
// "" when the plan is nil or did not resolve.
func (plan *PlannedRuntimeDefinition) RuntimeFingerprint() string {
	if plan == nil || plan.Resolution.Plan == nil {
		return ""
	}

	return plan.Resolution.Plan.Fingerprint
}

// DecidedGPUMode returns the GPU Feature mode the resolver decided, or
// GPUModeUnset when the plan enables no GPU Feature: the workload asks for no
// GPU, runs outside Linux, or failed to resolve. A nil plan decides nothing.
func (plan *PlannedRuntimeDefinition) DecidedGPUMode() runtimedef.GPUMode {
	if plan == nil {
		return runtimedef.GPUModeUnset
	}

	mode, _ := plan.Resolution.Plan.FeatureMode(runtimedef.FeatureGPU)

	return runtimedef.GPUMode(mode)
}

// HotMountsEnabled reports whether the Workspace receives Worktree hot
// mounts: it runs on Linux, its runtime supports them, and the manager
// config turns them on.
func (resolved *ResolvedWorkspace) HotMountsEnabled() bool {
	return resolved.Runtime.OS() == corev1.Linux && lo.FromPtr(resolved.RuntimeDef).UseHotMounts
}

func (resolved *ResolvedWorkspace) ApplyRuntimeDefinition(plan *PlannedRuntimeDefinition) error {
	if resolved.Runtime.OS() == corev1.Linux {
		merged, err := podspec.Resolve(podspec.Target{
			OS:        corev1.Linux,
			Placement: plan.Placement,
		})
		if err != nil {
			return fmt.Errorf("resolve runtime placement: %w", err)
		}

		resolved.Runtime = merged
	}

	if !plan.UseLXCFS {
		resolved.LXCFSDir = ""
	}

	resolved.RuntimeDef = plan

	return nil
}

// PlanRuntimeDefinition resolves the single RuntimeDefinition that applies to
// the workload (ADR 0016), decides the requested Features (Docker, GPU, Data
// Plane identity) against its Capabilities and Feature Gates, merges its Pod
// requirements with the workload's, and plans the home volume in one pure
// pass. A rejection is a *conditions.BlockedError; controllers that act
// on a rejection use ResolveRuntimePlan.
func PlanRuntimeDefinition(in runtimeDefinitionInput) (*PlannedRuntimeDefinition, error) {
	plan, err := ResolveRuntimePlan(in)
	if err != nil {
		return nil, err
	}

	if rejection := plan.Resolution.Rejection; rejection != nil {
		return nil, conditions.Block(rejection.Reason, rejection.String())
	}

	return plan, nil
}

// ResolveRuntimePlan is PlanRuntimeDefinition for callers that act on a
// failed resolution: when the resolver rejects the workload, it returns a plan
// whose only field is Resolution, which holds the Rejection and the Hold or
// Block action, and a nil error.
func ResolveRuntimePlan(in runtimeDefinitionInput) (*PlannedRuntimeDefinition, error) {
	rcName := in.EvalContext.RuntimeClass
	if in.OS != "" && in.OS != corev1.Linux {
		home, err := planHomeVolume(in.HomeVolume, rcName, nil)
		if err != nil {
			return nil, err
		}

		return &PlannedRuntimeDefinition{
			HomeVolume:       home,
			RuntimeClassName: rcName,
			Placement:        in.requestedPlacement(),
		}, nil
	}

	decision := in.decide()
	if !decision.Resolved() {
		return &PlannedRuntimeDefinition{Resolution: decision}, nil
	}

	def := decision.Plan.Definition

	home, err := planHomeVolume(in.HomeVolume, rcName, &def)
	if err != nil {
		return nil, err
	}

	pod := lo.FromPtr(def.Pod)
	placement := podspec.Placement{
		RuntimeClassName: cfval.Explicit(rcName).When(rcName != "").ToPtr(),
		NodeSelector:     pod.NodeSelector,
		Tolerations:      pod.Tolerations,
		Affinity:         pod.Affinity,
	}
	dockerMode, _ := decision.Plan.FeatureMode(runtimedef.FeatureDocker)

	return &PlannedRuntimeDefinition{
		RuntimeClassName: rcName,
		Definition:       def,
		Resolution:       decision,
		Placement:        placement,
		HostUsers:        pod.HostUsers,
		UseLXCFS:         def.LXCFSSupported(),
		// NOTICE: the switch is not part of the Resolved Runtime fingerprint,
		// so turning it on or off does not replace running Pods. A Pod keeps
		// the bus it was created with; a Workspace that mounts Worktrees
		// still gets a new Workspace Plan fingerprint, because its mounts move
		// between static Pod volumes and hot mounts, and is replaced under
		// the update policy.
		UseHotMounts:   in.HotMounts && def.HotMountSupported(),
		HomeVolume:     home,
		UseBlockDocker: in.Docker != nil && in.Docker.UseBlockVolume() && def.SupportsVolumeMode(corev1.PersistentVolumeBlock) && runtimedef.DockerMode(dockerMode) != runtimedef.DockerModeUnprivileged,
		DockerMode:     runtimedef.DockerMode(dockerMode),
	}, nil
}

// decide runs the RuntimeDefinition resolver on a Linux workload.
func (in runtimeDefinitionInput) decide() runtimedefinition.Decision {
	return runtimedefinition.Resolve(runtimedefinition.Input{
		Workload:    in.workload(),
		Preset:      runtimedef.ResolveDefault(in.EvalContext.RuntimeClass),
		Definitions: runtimedefinition.NewDefinitions(in.RuntimeDefinitions),
		Gates:       in.gates(),
		Current:     in.Current,
		Settings:    in.manifestSettings(),
	})
}

// manifestSettings returns the manager config settings that the Feature
// renderers write into the Pod Manifest of the workload, or nil when it
// requests neither Docker nor the Data Plane. Decision R1 of the Pod Modules
// design makes them plan fingerprint inputs, so a change to them follows the
// RuntimeDefinition update policy: Pin keeps the Pod and reports Outdated.
// Settings that the Workspace spec decides, such as the SSH listener, are not
// here; a spec change replaces an idle Pod under any policy.
//
// NOTICE: a warm pool and the Workspaces that claim its Pods must return
// equal settings, because the manifest fingerprint is the plan fingerprint.
// Only the Docker part applies to warm pools: a Workspace with a Data Plane
// is not eligible for one.
//
//nolint:tagliatelle // the fingerprint keeps its Go field names
func (in runtimeDefinitionInput) manifestSettings() any {
	type dockerSettings struct {
		Lazy              bool   `json:",omitempty"`
		RegistryMirror    string `json:",omitempty"`
		StorageVolumeMode string `json:",omitempty"`
	}

	type dataPlaneSettings struct {
		GatewaySPIFFEID      string `json:",omitempty"`
		SPIFFESocketDir      string `json:",omitempty"`
		PodCertificateSigner string `json:",omitempty"`
	}

	settings := struct {
		Docker    *dockerSettings    `json:",omitempty"`
		DataPlane *dataPlaneSettings `json:",omitempty"`
	}{}

	if in.Docker != nil {
		settings.Docker = &dockerSettings{
			Lazy:              in.Docker.Lazy,
			RegistryMirror:    in.Docker.RegistryMirror,
			StorageVolumeMode: in.Docker.StorageVolumeMode,
		}
	}

	if in.DataPlaneEnabled {
		settings.DataPlane = &dataPlaneSettings{
			GatewaySPIFFEID:      strings.TrimSpace(in.DataPlane.GatewaySPIFFEID),
			SPIFFESocketDir:      strings.TrimSpace(in.DataPlane.SPIFFESocketDir),
			PodCertificateSigner: strings.TrimSpace(in.DataPlane.PodCertificateSigner),
		}
	}

	if settings.Docker == nil && settings.DataPlane == nil {
		return nil
	}

	return settings
}

// workload builds the resolver's view of the Workspace or warm pool.
func (in runtimeDefinitionInput) workload() runtimedefinition.Workload {
	spec := field.NewPath("spec")
	workload := runtimedefinition.Workload{
		Kind:              in.Kind,
		Namespace:         in.EvalContext.Namespace,
		Name:              in.EvalContext.Name,
		UID:               in.EvalContext.UID,
		Labels:            in.EvalContext.Labels,
		Annotations:       in.EvalContext.Annotations,
		RuntimeClassName:  in.EvalContext.RuntimeClass,
		HasGPU:            in.EvalContext.HasGPU,
		HasResourceClaims: in.EvalContext.HasResourceClaims,
		Scheduling: runtimedef.PodRequirements{
			NodeSelector: in.NodeSelector,
			Tolerations:  in.Tolerations,
			Affinity:     in.Affinity,
		},
		SchedulingPath: spec,
	}

	if in.Docker != nil {
		workload.Features = append(workload.Features, runtimedefinition.FeatureRequest{
			Feature: runtimedef.FeatureDocker,
			Path:    spec.Child("docker"),
		})
	}

	if in.EvalContext.HasGPU {
		workload.Features = append(workload.Features, runtimedefinition.FeatureRequest{
			Feature: runtimedef.FeatureGPU,
			Modes:   runtimedefinition.GPUModes(&in.GPU),
			Path:    spec.Child("gpu"),
		})
	}

	if in.DataPlaneEnabled {
		// The Pod mounts a PodCertificate projection when a signer is
		// configured and the SPIFFE CSI driver otherwise.
		mode := runtimedef.SPIFFEModeCSI
		if strings.TrimSpace(in.DataPlane.PodCertificateSigner) != "" {
			mode = runtimedef.SPIFFEModePodCertificate
		}

		workload.Features = append(workload.Features, runtimedefinition.FeatureRequest{
			Feature: runtimedef.FeatureDataPlane,
			Modes:   []string{string(mode)},
			Path:    spec.Child("dataPlane"),
		})
	}

	return workload
}

// gates returns the Feature Gate decisions for the workload.
func (in runtimeDefinitionInput) gates() []runtimedefinition.Gate {
	if in.Docker == nil {
		return nil
	}

	return []runtimedefinition.Gate{{
		Name:    "docker.allowUnsafeDefaultRuntime",
		Feature: runtimedef.FeatureDocker,
		Mode:    string(runtimedef.DockerModeUnsafePrivileged),
		Allowed: in.Docker.AllowUnsafeDefaultRuntime,
	}}
}

func (in runtimeDefinitionInput) requestedPlacement() podspec.Placement {
	rcName := in.EvalContext.RuntimeClass
	placement := podspec.Placement{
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

// runtimeDefinitionMatchesNamespace reports whether a RuntimeDefinition's
// namespace glob list can match namespace (an empty list matches all namespaces).
func runtimeDefinitionMatchesNamespace(def *configsv1alpha1.RuntimeDefinition, namespace string) bool {
	if def == nil {
		return true
	}

	return managerconfig.MatchesAnyGlob(namespace, def.Spec.Match.Namespaces)
}

// RuntimeDefinitionMatchesAnyNamespace reports whether any of defs can match
// namespace (an empty slice or a nil/wildcard def matches all namespaces).
func RuntimeDefinitionMatchesAnyNamespace(namespace string, defs ...*configsv1alpha1.RuntimeDefinition) bool {
	if len(defs) == 0 {
		return true
	}

	return lo.ContainsBy(defs, func(def *configsv1alpha1.RuntimeDefinition) bool {
		return runtimeDefinitionMatchesNamespace(def, namespace)
	})
}

// Warm pools use the target policy as-is. Workspaces also contribute
// placement requirements and constraints from existing or cloned homes.
func (cfg ReconciledManagerConfig) RuntimeInput(defs []configsv1alpha1.RuntimeDefinition) runtimeDefinitionInput {
	in := runtimeDefinitionInput{
		Kind:               "WorkspaceWarmPool",
		OS:                 corev1.Linux,
		EvalContext:        cfg.RuntimeContext(),
		Tolerations:        cfg.ResolveTolerations(nil),
		HomeVolume:         homeVolumeInput{Requested: cfg.HomeVolumeMode()},
		RuntimeDefinitions: defs,
		GPU:                cfg.Effective.GPU,
		DataPlane:          cfg.Effective.DataPlane,
		HotMounts:          cfg.HotMounts(),
	}
	if cfg.DockerEnabled().ToValue() {
		in.Docker = &cfg.Docker
	}

	return in
}

// ResolveRuntime applies placement, storage defaults and GPU requirements
// before a Workspace can claim a warm Pod or create storage. hasPod reports
// whether the Workspace has a runtime Pod now.
//
// When the resolver rejects the Workspace, ResolveRuntime still sets
// resolved.RuntimeDef so the caller can read the Decision, and returns a
// *conditions.BlockedError naming the rejection.
func (resolved *ResolvedWorkspace) ResolveRuntime(
	workspace *workspacesv1alpha1.Workspace,
	home *corev1.PersistentVolumeClaim,
	runtimeDefs []configsv1alpha1.RuntimeDefinition,
	hasPod bool,
) error {
	mgrCfg := resolved.ManagerConfig
	resolved.HomeVolume.Requested = mgrCfg.HomeVolumeMode()
	if resolved.Environment != "" && !resolved.HomeVolume.Requested.IsExplicit() {
		resolved.HomeVolume.Requested = cfval.FromPtr(resolved.Storage.VolumeMode, cfval.SourceExplicit).Or(resolved.HomeVolume.Requested)
	}

	if home != nil {
		resolved.HomeVolume.Existing = cfval.Observed(ptr.Deref(home.Spec.VolumeMode, corev1.PersistentVolumeFilesystem))
	}

	rtPlan, err := mgrCfg.PlanRuntimeDefinitionForWorkspace(workspace, resolved, runtimeDefs, hasPod)
	if err != nil {
		return err
	}

	if rejection := rtPlan.Resolution.Rejection; rejection != nil {
		resolved.RuntimeDef = rtPlan

		return conditions.Block(rejection.Reason, rejection.String())
	}

	resolved.Storage.VolumeMode = new(rtPlan.HomeVolume.Effective)
	if resolved.Storage.StorageClassName == "" {
		resolved.Storage.StorageClassName = mgrCfg.HomeStorageClass().ToValue()
	}

	err = resolved.ApplyRuntimeDefinition(rtPlan)
	if err != nil {
		return err
	}

	gpuPlan, err := PlanGPU(workspace, rtPlan.DecidedGPUMode(), mgrCfg.Effective.GPU)
	if err != nil {
		return err
	}

	resolved.GPUPlan = gpuPlan

	return nil
}

func (cfg ReconciledManagerConfig) PlanRuntimeDefinitionForWorkspace(
	workspace *workspacesv1alpha1.Workspace,
	resolved *ResolvedWorkspace,
	runtimeDefs []configsv1alpha1.RuntimeDefinition,
	hasPod bool,
) (*PlannedRuntimeDefinition, error) {
	in := cfg.workspaceRuntimeInput(workspace, resolved.Runtime.OS(), runtimeDefs, hasPod)
	in.HomeVolume = resolved.HomeVolume

	return ResolveRuntimePlan(in)
}

// DecideRuntimeDefinition runs the RuntimeDefinition resolver for a Workspace
// with the inputs the Workspace controller passes, without planning its home
// volume. It reads only the manager config, the Workspace, and defs, and
// treats a recorded status.podName as a running Pod. The bool is false when
// the Workspace does not run on Linux, where no RuntimeDefinition applies.
//
// rcctl doctor calls it, so its report and the controller agree.
func (cfg ReconciledManagerConfig) DecideRuntimeDefinition(
	workspace *workspacesv1alpha1.Workspace,
	runtimeDefs []configsv1alpha1.RuntimeDefinition,
) (runtimedefinition.Decision, bool, error) {
	platform, err := resolveWorkspacePlatform(workspace, cfg)
	if err != nil {
		return runtimedefinition.Decision{}, false, err
	}

	if platform.OS() != corev1.Linux {
		return runtimedefinition.Decision{}, false, nil
	}

	in := cfg.workspaceRuntimeInput(workspace, corev1.Linux, runtimeDefs, workspace.Status.PodName != "")

	return in.decide(), true, nil
}

// workspaceRuntimeInput builds the resolver input of a Workspace, without
// its home volume.
func (cfg ReconciledManagerConfig) workspaceRuntimeInput(
	workspace *workspacesv1alpha1.Workspace,
	os corev1.OSName,
	runtimeDefs []configsv1alpha1.RuntimeDefinition,
	hasPod bool,
) runtimeDefinitionInput {
	in := cfg.RuntimeInput(runtimeDefs)
	in.Kind = "Workspace"
	in.OS = os
	in.NodeSelector = workspace.Spec.NodeSelector
	in.Tolerations = cfg.ResolveTolerations(workspace.Spec.Tolerations)
	in.Affinity = workspace.Spec.Affinity
	in.DataPlaneEnabled = workspace.Spec.DataPlane != nil && workspace.Spec.DataPlane.Enabled
	in.Current = runtimedefinition.Current{
		HasPod:   hasPod,
		Recorded: workspace.Status.Runtime,
	}

	// A Workspace without a Pod whose applied definition was deleted resolves
	// again from the definitions that exist now (ADR 0016). The caller
	// records a Warning Event naming the old and the new definition.
	if !hasPod && AppliedRuntimeDefinitionDeleted(workspace.Status.Runtime, runtimeDefs) {
		in.Current.Recorded = nil
	}

	return in
}

// AppliedRuntimeDefinitionDeleted reports whether recorded names an applied
// RuntimeDefinition that is not in defs. A definition with the recorded name
// but another UID was deleted and created again.
func AppliedRuntimeDefinitionDeleted(recorded *runtimedef.ResolvedRuntime, defs []configsv1alpha1.RuntimeDefinition) bool {
	if recorded == nil || recorded.Definition == nil {
		return false
	}

	return !lo.ContainsBy(defs, func(def configsv1alpha1.RuntimeDefinition) bool {
		return recorded.Definition.Identifies(def.Name, def.UID)
	})
}

type homeVolumeInput struct {
	Requested   cfval.Field[corev1.PersistentVolumeMode]
	Existing    cfval.Field[corev1.PersistentVolumeMode]
	CloneFrom   cfval.Field[corev1.PersistentVolumeMode]
	RestoreFrom cfval.Field[corev1.PersistentVolumeMode]
}

type homeVolumePlan struct {
	Requested cfval.Field[corev1.PersistentVolumeMode]
	Effective corev1.PersistentVolumeMode
}

// Only new homes with adjustable defaults can change mode. Non-Linux
// platforms have no RuntimeDefinition, but still honor PVC constraints.
func planHomeVolume(in homeVolumeInput, class string, def *runtimedef.Definition) (homeVolumePlan, error) {
	requested := in.Requested.Or(cfval.Of(corev1.PersistentVolumeFilesystem, cfval.SourceBuiltin))
	constraint := in.Existing.Or(in.RestoreFrom).Or(in.CloneFrom)
	if constraint.IsSet() && requested.IsExplicit() && constraint.ToValue() != requested.ToValue() {
		return homeVolumePlan{}, conditions.Block(ReasonIncompatibleRuntimeCapabilities, fmt.Sprintf("Requested volumeMode=%s conflicts with home PVC volumeMode=%s", requested.ToValue(), constraint.ToValue()))
	}

	mode := constraint.Or(requested).ToValue()
	if def != nil && !def.SupportsVolumeMode(mode) {
		fallback, ok := def.SelectFallbackVolumeMode()
		if !ok {
			return homeVolumePlan{}, conditions.Block(ReasonIncompatibleRuntimeCapabilities, fmt.Sprintf("RuntimeClass %q does not support volumeMode=%s home PVCs", class, mode))
		}
		if constraint.IsSet() || !requested.IsDefault() {
			return homeVolumePlan{}, conditions.Block(ReasonIncompatibleRuntimeCapabilities, fmt.Sprintf("RuntimeClass %q does not support volumeMode=%s home PVCs; use %s", class, mode, fallback))
		}

		mode = fallback
	}

	return homeVolumePlan{Requested: requested, Effective: mode}, nil
}
