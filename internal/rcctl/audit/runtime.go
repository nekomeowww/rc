package audit

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
)

// Finding codes of the RuntimeDefinition checks (ADR 0016).
const (
	// CodeRuntimeDefinitionTie: two or more definitions select a workload at
	// its highest priority, so it does not resolve.
	CodeRuntimeDefinitionTie = "RuntimeDefinitionTie"
	// CodeRuntimeSchedulingConflict: the workload and the definition that
	// applies to it set the same scheduling field differently.
	CodeRuntimeSchedulingConflict = "RuntimeSchedulingConflict"
	// CodeRuntimeResolutionRejected: the resolver rejects the workload for
	// another reason, such as a Feature its runtime cannot provide.
	CodeRuntimeResolutionRejected = "RuntimeResolutionRejected"
	// CodeRuntimeDefinitionStacking: several definitions select the workload.
	// Only the highest-priority one applies; fields from the others no longer
	// reach it.
	CodeRuntimeDefinitionStacking = "RuntimeDefinitionStacking"
	// CodeRuntimeDefinitionInvalid: the definition fails validation and is not
	// a candidate.
	CodeRuntimeDefinitionInvalid = "RuntimeDefinitionInvalid"
	// CodeRuntimeDefinitionNotAccepted: the cluster's RuntimeDefinition
	// controller reports Accepted=False.
	CodeRuntimeDefinitionNotAccepted = "RuntimeDefinitionNotAccepted"
	// CodeRuntimeDefinitionNotValidated: no RuntimeDefinition controller has
	// validated the current generation yet.
	CodeRuntimeDefinitionNotValidated = "RuntimeDefinitionNotValidated"
	// CodeLegacyDockerPlacement: the manager config still sets the removed
	// docker.nodeSelector or docker.tolerations.
	CodeLegacyDockerPlacement = "LegacyDockerPlacement"
	// CodeManagerConfigUnavailable: the manager config could not be read or
	// decoded, so the checks use the built-in defaults.
	CodeManagerConfigUnavailable = "ManagerConfigUnavailable"
)

const (
	configsAPI            = "configs.rc.ayaka.io/v1alpha1"
	devicesAPI            = "devices.rc.ayaka.io/v1alpha1"
	runtimeDefinitionKind = "RuntimeDefinition"
	deviceKind            = "Device"
	configMapKind         = "ConfigMap"
	severityWarning       = "warning"
	severityInfo          = "info"
)

// removedDockerPlacementFields are the manager config fields ADR 0016 removed:
// placement for Docker comes only from a RuntimeDefinition.
var removedDockerPlacementFields = []string{"nodeSelector", "tolerations"}

// ManagerConfigRef names the ConfigMap key the manager reads its
// configuration from.
type ManagerConfigRef struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Key       string `json:"key"`
}

// RuntimeReport is the result of the RuntimeDefinition checks: what was read
// and what it found.
type RuntimeReport struct {
	ManagerConfig ManagerConfigRef `json:"managerConfig"`
	Coverage      []Observation    `json:"coverage"`
	Findings      []Finding        `json:"findings"`
}

// ScanRuntime checks the cluster's RuntimeDefinitions against its Workspaces
// and Devices with the resolver of this rc version (ADR 0016), so an operator
// can fix ties, conflicts, and definitions that relied on stacking before an
// upgrade. It validates each definition locally instead of trusting its
// Accepted condition, because a cluster that runs an older manager has no
// RuntimeDefinition controller. It reports a manager config that still sets
// the removed Docker placement fields.
//
// TODO: WorkspaceWarmPools and DeviceWarmPools also resolve one
// RuntimeDefinition each and are not checked yet. Add them when an operator
// needs warm pool findings before an upgrade; the Workspace and Device checks
// cover the workloads users run.
//
// Workspaces and Devices are read in namespace (empty means all namespaces).
// Manager flags are not visible: the checks read only the ConfigMap. The
// reader must be uncached. Unavailable lists become incomplete observations;
// only cancellation is returned as an error.
func ScanRuntime(ctx context.Context, reader client.Reader, namespace string, ref ManagerConfigRef) (RuntimeReport, error) {
	report := RuntimeReport{ManagerConfig: ref, Coverage: make([]Observation, 0), Findings: make([]Finding, 0)}

	store, err := report.loadManagerConfig(ctx, reader)
	if err != nil {
		return RuntimeReport{}, err
	}

	defs := new(configsv1alpha1.RuntimeDefinitionList)
	if !report.list(ctx, reader, defs, configsAPI, runtimeDefinitionKind, "") {
		return report, ctx.Err() //nolint:wrapcheck // cancellation is returned as the context reports it
	}

	assessed := report.assessDefinitions(defs.Items)

	workspaces := new(workspacesv1alpha1.WorkspaceList)
	if report.list(ctx, reader, workspaces, workspaceAPI, workspaceKind, namespace) {
		for i := range workspaces.Items {
			report.checkWorkspace(ctx, store, &workspaces.Items[i], assessed)
		}
	}

	deviceDefs := new(devicesv1alpha1.DeviceDefinitionList)
	devices := new(devicesv1alpha1.DeviceList)
	if report.list(ctx, reader, deviceDefs, devicesAPI, "DeviceDefinition", "") && report.list(ctx, reader, devices, devicesAPI, deviceKind, namespace) {
		for i := range devices.Items {
			report.checkDevice(store, &devices.Items[i], deviceDefs.Items, assessed)
		}
	}

	return report, ctx.Err() //nolint:wrapcheck // cancellation is returned as the context reports it
}

// list reads one kind and records whether the list was complete.
func (r *RuntimeReport) list(ctx context.Context, reader client.Reader, list client.ObjectList, api, kind, namespace string) bool {
	observation := Observation{Kind: kind, APIVersion: api, Complete: true}

	err := reader.List(ctx, list, client.InNamespace(namespace))
	if err != nil {
		observation.Complete = false
		observation.Error = err.Error()
	}

	r.Coverage = append(r.Coverage, observation)

	return err == nil
}

// loadManagerConfig builds the manager config store the controllers would
// build from the ConfigMap. It drops the removed Docker placement fields so
// the other checks still run, and falls back to the built-in defaults when
// the ConfigMap is missing or invalid.
func (r *RuntimeReport) loadManagerConfig(ctx context.Context, reader client.Reader) (*managerconfig.Store, error) {
	cmRef := ObjectRef{APIVersion: "v1", Kind: configMapKind, Namespace: r.ManagerConfig.Namespace, Name: r.ManagerConfig.Name}
	observation := Observation{Kind: configMapKind, APIVersion: "v1", Complete: true}

	cm := new(corev1.ConfigMap)
	err := reader.Get(ctx, client.ObjectKey{Namespace: cmRef.Namespace, Name: cmRef.Name}, cm)

	var raw []byte

	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err() //nolint:wrapcheck // cancellation is returned as the context reports it
	case apierrors.IsNotFound(err):
		r.addConfigUnavailable(cmRef, "Manager config ConfigMap was not found; the checks use the built-in defaults")
	case err != nil:
		observation.Complete, observation.Error = false, err.Error()
		r.addConfigUnavailable(cmRef, "Could not read the manager config ("+err.Error()+"); the checks use the built-in defaults")
	default:
		cmRef.UID, cmRef.ResourceVersion = cm.UID, cm.ResourceVersion
		raw = r.dropLegacyDockerPlacement(cmRef, managerconfig.ExtractConfigYAML(cm, r.ManagerConfig.Key))
	}

	r.Coverage = append(r.Coverage, observation)

	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, raw, cmRef.ResourceVersion)
	if err == nil {
		return store, nil
	}

	r.addConfigUnavailable(cmRef, "Manager config is invalid for this rc version ("+err.Error()+"); the checks use the built-in defaults")

	store, err = managerconfig.NewStore(managerconfig.ManagerConfig{}, nil, "")
	if err != nil {
		return nil, fmt.Errorf("build default manager config: %w", err)
	}

	return store, nil
}

func (r *RuntimeReport) addConfigUnavailable(cm ObjectRef, message string) {
	r.Findings = append(r.Findings, Finding{Code: CodeManagerConfigUnavailable, Severity: severityUnknown, Resource: cm, Message: message})
}

// dropLegacyDockerPlacement reports and removes docker.nodeSelector and
// docker.tolerations. Strict decoding rejects them since ADR 0016, so leaving
// them in would hide every other setting of the document.
func (r *RuntimeReport) dropLegacyDockerPlacement(configMap ObjectRef, raw []byte) []byte {
	document := make(map[string]any)
	if yaml.Unmarshal(raw, &document) != nil {
		// NewStore reports the decode error.
		return raw
	}

	docker, ok := document["docker"].(map[string]any)
	if !ok {
		return raw
	}

	found := lo.Filter(removedDockerPlacementFields, func(name string, _ int) bool { return lo.HasKey(docker, name) })
	if len(found) == 0 {
		return raw
	}

	paths := lo.Map(found, func(name string, _ int) string { return "docker." + name })
	r.Findings = append(r.Findings, Finding{
		Code:     CodeLegacyDockerPlacement,
		Severity: severityWarning,
		Resource: configMap,
		Message: "Manager config sets " + strings.Join(paths, " and ") +
			", which this rc version removed; express that placement as a RuntimeDefinition that matches the Docker runtime build",
	})

	for _, name := range found {
		delete(docker, name)
	}

	cleaned, err := yaml.Marshal(document)
	if err != nil {
		return raw
	}

	return cleaned
}

// assessDefinitions validates each definition as this rc version's
// RuntimeDefinition controller would and returns copies whose Accepted
// condition holds that result, so the resolver selects exactly what it will
// select after an upgrade.
func (r *RuntimeReport) assessDefinitions(defs []configsv1alpha1.RuntimeDefinition) []configsv1alpha1.RuntimeDefinition {
	assessed := make([]configsv1alpha1.RuntimeDefinition, 0, len(defs))

	for i := range defs {
		def := defs[i].DeepCopy()
		ref := runtimeDefinitionRef(def.Name, def.UID, def.ResourceVersion)
		recorded := meta.FindStatusCondition(def.Status.Conditions, configsv1alpha1.RuntimeDefinitionConditionAccepted)
		errs := runtimedefinition.Validate(&def.Spec, field.NewPath("spec"))

		accepted := metav1.Condition{
			Type:               configsv1alpha1.RuntimeDefinitionConditionAccepted,
			Status:             metav1.ConditionTrue,
			ObservedGeneration: def.Generation,
			Reason:             configsv1alpha1.RuntimeDefinitionReasonAccepted,
			Message:            "RuntimeDefinition is valid",
		}

		switch {
		case len(errs) > 0:
			accepted.Status, accepted.Reason, accepted.Message = metav1.ConditionFalse, configsv1alpha1.RuntimeDefinitionReasonInvalid, errs.ToAggregate().Error()
			r.Findings = append(r.Findings, Finding{Code: CodeRuntimeDefinitionInvalid, Severity: severityWarning, Resource: ref, Message: "RuntimeDefinition is not a candidate for any workload: " + accepted.Message})
		case recorded == nil || recorded.ObservedGeneration != def.Generation:
			r.Findings = append(r.Findings, Finding{Code: CodeRuntimeDefinitionNotValidated, Severity: severityInfo, Resource: ref, Message: fmt.Sprintf("No RuntimeDefinition controller has validated generation %d; it is valid for this rc version", def.Generation)})
		case recorded.Status != metav1.ConditionTrue:
			r.Findings = append(r.Findings, Finding{Code: CodeRuntimeDefinitionNotAccepted, Severity: severityWarning, Resource: ref, Message: "Accepted=" + string(recorded.Status) + " (" + recorded.Reason + "): " + recorded.Message + "; it is valid for this rc version, so the manager may run another version"})
		}

		meta.SetStatusCondition(&def.Status.Conditions, accepted)
		assessed = append(assessed, *def)
	}

	return assessed
}

func (r *RuntimeReport) checkWorkspace(ctx context.Context, store *managerconfig.Store, ws *workspacesv1alpha1.Workspace, defs []configsv1alpha1.RuntimeDefinition) {
	if !ws.DeletionTimestamp.IsZero() {
		return
	}

	ref := ObjectRef{APIVersion: workspaceAPI, Kind: workspaceKind, Namespace: ws.Namespace, Name: ws.Name, UID: ws.UID, ResourceVersion: ws.ResourceVersion}

	target, err := store.ResolveForWorkspace(ctx, ws, nil)
	if err != nil {
		r.Findings = append(r.Findings, Finding{Code: CodeRuntimeResolutionRejected, Severity: severityUnknown, Resource: ref, Message: "Could not resolve the manager config for the Workspace: " + err.Error()})
		return
	}

	decision, ok, err := workspaceobj.ReconcileHomeConfig(target, archiveobj.Config{}).DecideRuntimeDefinition(ws, defs)
	if err != nil || !ok {
		// A platform error is the controller's to report; a Workspace that
		// does not run on Linux uses no RuntimeDefinition.
		return
	}

	r.addDecision(ref, decision.Rejection, decision.Candidates, defs)
}

func (r *RuntimeReport) checkDevice(store *managerconfig.Store, dev *devicesv1alpha1.Device, deviceDefs []devicesv1alpha1.DeviceDefinition, defs []configsv1alpha1.RuntimeDefinition) {
	if !dev.DeletionTimestamp.IsZero() {
		return
	}

	definition, ok := lo.Find(deviceDefs, func(def devicesv1alpha1.DeviceDefinition) bool { return def.Name == dev.Spec.DefinitionRef.Name })
	if !ok {
		// The Device controller reports a missing DeviceDefinition.
		return
	}

	ref := ObjectRef{APIVersion: devicesAPI, Kind: deviceKind, Namespace: dev.Namespace, Name: dev.Name, UID: dev.UID, ResourceVersion: dev.ResourceVersion}
	current, _ := deviceobj.NewCurrent(dev.Status.RuntimePodName != "", dev.Status.Runtime, defs)

	plan, err := deviceobj.PlanRuntime(store.Current(), managerconfig.DeviceInput{
		Device:             dev,
		Definition:         &definition,
		RuntimeDefinitions: defs,
	}, deviceobj.WithCurrent(current))

	if rejection, isRejection := errors.AsType[*deviceobj.Rejection](err); isRejection {
		// A volume mode the winning definition does not support is a
		// runtime finding too: it shows a Device that relied on a capability
		// from a lower-priority definition.
		if isResolverReason(rejection.Reason) || rejection.Reason == deviceobj.ReasonUnsupportedVolumeMode {
			r.addDecision(ref, &runtimedefinition.Rejection{Reason: rejection.Reason, Message: rejection.Message}, rejection.Candidates, defs)
		}

		return
	}

	if err != nil {
		return
	}

	r.addDecision(ref, nil, plan.Resolution.Candidates, defs)
}

// addDecision turns one resolver decision into findings: the rejection, if
// any, and reliance on stacking when several definitions select the workload.
func (r *RuntimeReport) addDecision(workload ObjectRef, rejection *runtimedefinition.Rejection, candidates []string, defs []configsv1alpha1.RuntimeDefinition) {
	related := lo.Map(candidates, func(name string, _ int) ObjectRef { return definitionRef(name, defs) })

	if rejection != nil {
		code := CodeRuntimeResolutionRejected

		switch rejection.Reason {
		case runtimedefinition.ReasonDefinitionTie:
			code = CodeRuntimeDefinitionTie
		case runtimedefinition.ReasonSchedulingConflict:
			code = CodeRuntimeSchedulingConflict
		}

		r.Findings = append(r.Findings, Finding{Code: code, Severity: severityWarning, Resource: workload, Message: rejection.Reason + ": " + rejection.String(), Related: related})

		if code == CodeRuntimeDefinitionTie {
			return
		}
	}

	if len(candidates) < 2 {
		return
	}

	described := lo.Map(candidates, func(name string, _ int) string {
		def, _ := lo.Find(defs, func(def configsv1alpha1.RuntimeDefinition) bool { return def.Name == name })

		return fmt.Sprintf("%s (priority %d)", name, def.Spec.Priority)
	})

	r.Findings = append(r.Findings, Finding{
		Code:     CodeRuntimeDefinitionStacking,
		Severity: severityWarning,
		Resource: workload,
		Message: "RuntimeDefinitions " + strings.Join(described, ", ") + " select this workload; only " + candidates[0] +
			" applies, and fields set only by the others no longer reach it. Merge them into one definition",
		Related: related,
	})
}

func isResolverReason(reason string) bool {
	return slices.Contains([]string{
		runtimedefinition.ReasonDefinitionTie,
		runtimedefinition.ReasonSchedulingConflict,
		runtimedefinition.ReasonIncompatibleCapabilities,
		runtimedefinition.ReasonFeatureGateRefused,
		runtimedefinition.ReasonAppliedDefinitionUnavailable,
	}, reason)
}

func definitionRef(name string, defs []configsv1alpha1.RuntimeDefinition) ObjectRef {
	def, _ := lo.Find(defs, func(def configsv1alpha1.RuntimeDefinition) bool { return def.Name == name })

	return runtimeDefinitionRef(name, def.UID, def.ResourceVersion)
}

func runtimeDefinitionRef(name string, uid types.UID, resourceVersion string) ObjectRef {
	return ObjectRef{APIVersion: configsAPI, Kind: runtimeDefinitionKind, Name: name, UID: uid, ResourceVersion: resourceVersion}
}
