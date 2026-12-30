package audit

import (
	"fmt"
	"strings"
	"time"

	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

const (
	severityUnknown    = "unknown"
	missingRuntimeCode = "MissingRuntime"
	missingStorageCode = "MissingStorage"

	readyCondition           = "Ready"
	deletionBlockedCondition = "DeletionBlocked"
)

func diagnose(inventory Inventory, policy Policy) []Finding {
	findings := make([]Finding, 0)

	for _, observation := range inventory.Coverage {
		if !observation.Complete {
			findings = append(findings, Finding{Code: "VisibilityUnknown", Severity: severityUnknown, Resource: ObjectRef{APIVersion: observation.APIVersion, Kind: observation.Kind, Namespace: inventory.Namespace}, Message: observation.Error})
		}
	}

	g := newGraph(inventory)

	managed := g.managed()
	for _, r := range inventory.Resources {
		if !managed.Contains(key(r.ObjectRef)) && r.Kind != pvcKind {
			continue
		}

		findings = append(findings, resourceFindings(r, g, inventory, policy)...)
	}

	return findings
}

func resourceFindings(res Resource, depGraph graph, inventory Inventory, policy Policy) []Finding {
	findings := make([]Finding, 0)

	add := func(code, severity, message string, related ...ObjectRef) {
		findings = append(findings, Finding{Code: code, Severity: severity, Resource: res.ObjectRef, Message: message, Related: related})
	}

	if res.DeletingAt != nil {
		related := make([]ObjectRef, 0, len(res.References))
		for _, ref := range depGraph.incoming(res) {
			related = append(related, ref.Target)
		}

		for _, ref := range res.References {
			if ref.Relation == holderRelation {
				related = append(related, ref.Target)
			}
		}

		code, details := deletionEvidence(res, inventory.ObservedAt.Time, policy)
		if len(res.Holders) > 0 {
			details.WriteString("; holders=" + holderList(res.Holders))
		}

		add(code, "warning", details.String(), related...)
	}

	if isRC(res) {
		if res.ObservedGeneration < res.Generation {
			add("StaleStatus", severityUnknown, "Status does not reflect the current spec generation")
		}

		for _, c := range res.Conditions {
			if c.Type == readyCondition || c.Type == "StorageReady" || c.Type == "VolumeReady" {
				if c.Status != metav1.ConditionTrue && older(c.LastTransitionTime, inventory.ObservedAt.Time, policy.UnhealthyFor) {
					add("LongUnhealthy", "warning", c.Type+"="+string(c.Status)+": "+c.Reason+"; "+c.Message)
				}
			}
		}

		findings = append(findings, dependencyFindings(res, depGraph, inventory)...)
	}

	if res.Kind == worktreeKind && inventory.Complete && res.DeletingAt == nil && len(depGraph.worktreeBlockers(res, inventory, policy)) == 0 {
		add("UnreferencedWorktree", "warning", "No observed mounts, active/recent executions, live PVC consumers or holders; Git data safety remains unknown")
	}

	pvcFindings(res, depGraph, policy, add)

	if isHistory(res) && res.Terminal {
		add("TerminalHistory", "info", "Terminal "+res.Phase+" record; retention and dependencies determine cleanup eligibility")
	}

	return findings
}

// deletionEvidence explains a pending deletion. Kinds whose controller
// publishes DeletionBlocked report its reason, message and age; other kinds,
// and publishing kinds whose controller has not yet written the condition, fall
// back to the finalizers that hold the object.
func deletionEvidence(r Resource, now time.Time, policy Policy) (string, *strings.Builder) {
	details := &strings.Builder{}
	since := *r.DeletingAt

	blocked := meta.FindStatusCondition(r.Conditions, deletionBlockedCondition)

	switch {
	case publishesDeletionBlocked(r) && blocked != nil && blocked.Status == metav1.ConditionTrue:
		since = blocked.LastTransitionTime
		details.WriteString("DeletionBlocked=" + blocked.Reason + " for " + age(since, now) + ": " + blocked.Message)
	case publishesDeletionBlocked(r):
		details.WriteString("Deletion has not converged; DeletionBlocked is not published; finalizers=" + strings.Join(r.Finalizers, ","))
	default:
		details.WriteString("Deletion has not converged; finalizers=" + strings.Join(r.Finalizers, ","))
	}

	if older(since, now, policy.UnhealthyFor) {
		return "DeletionBlocker", details
	}

	return "DeletionPending", details
}

// publishesDeletionBlocked lists the kinds whose finalizer-holding (or, for
// Repository, garbage-collection-observing) controller writes DeletionBlocked.
func publishesDeletionBlocked(r Resource) bool {
	return (r.APIVersion == workspaceAPI && r.Kind == workspaceKind) ||
		(r.APIVersion == repoAPI && (r.Kind == worktreeKind || r.Kind == repositoryKind))
}

func age(since metav1.Time, now time.Time) string {
	if since.IsZero() || since.After(now) {
		return "unknown time"
	}

	return now.Sub(since.Time).Round(time.Second).String()
}

// dependencyFindings reports storage and runtime failures that the controller
// published in StorageReady/VolumeReady and RuntimeReady. It keeps one direct
// existence check of the PVC and Pod named in status: a stale Ready condition
// from a controller that is down cannot establish that they exist.
func dependencyFindings(res Resource, graph graph, inventory Inventory) []Finding {
	result := make([]Finding, 0)
	// missing records relations the controller already reports as absent, so
	// the existence check does not repeat them.
	missing := make(map[string]bool)
	add := func(code, relation, message string) {
		related := lo.FilterMap(res.References, func(ref Reference, _ int) (ObjectRef, bool) {
			return ref.Target, ref.Relation == relation
		})

		missing[relation] = missing[relation] || code == missingStorageCode || code == missingRuntimeCode
		result = append(result, Finding{Code: code, Severity: "warning", Resource: res.ObjectRef, Message: message, Related: related})
	}

	if storage := storageCondition(res); storage != nil && storage.Status != metav1.ConditionTrue {
		switch storage.Reason {
		case workspacesv1alpha1.ReasonVolumeClaimLost:
			add(missingStorageCode, pvcRelation, storage.Type+"="+storage.Reason+": "+storage.Message)
		case workspacesv1alpha1.ReasonVolumeClaimConflict:
			add("PVCConflict", pvcRelation, storage.Type+"="+storage.Reason+": "+storage.Message)
		}
	}

	if runtime := meta.FindStatusCondition(res.Conditions, workspacesv1alpha1.WorkspaceConditionRuntimeReady); res.Kind == workspaceKind && runtime != nil && runtime.Status != metav1.ConditionTrue {
		switch runtime.Reason {
		case workspacesv1alpha1.WorkspaceReasonRuntimeMissing:
			add(missingRuntimeCode, runtimeRelation, runtime.Type+"="+runtime.Reason+": "+runtime.Message)
		case workspacesv1alpha1.WorkspaceReasonRuntimeTerminal:
			// The message tells whether the runtime completed or failed, and why.
			add("TerminalRuntimePod", runtimeRelation, runtime.Type+"="+runtime.Reason+": "+runtime.Message)
		}
	}

	if res.Kind == worktreeKind && res.DeletingAt == nil {
		if checkout := worktreeBootstrapFailure(res); checkout != nil {
			add("WorktreeBootstrapFailed", "", "Worktree bootstrap failed: "+checkout.Message+" (retry with: rcctl worktree retry "+res.Name+")")
		}
	}

	if res.StorageUnpublished && res.DeletingAt == nil && !missing[pvcRelation] {
		result = append(result, Finding{Code: "StorageUnpublished", Severity: severityUnknown, Resource: res.ObjectRef, Message: "Status names no PVC; storage is unknown until the controller publishes it"})
	}

	for _, ref := range res.References {
		if (ref.Relation != pvcRelation && ref.Relation != runtimeRelation) || missing[ref.Relation] {
			continue
		}

		if _, exists := graph.resolve(ref.Target); !exists {
			result = append(result, unresolvedDependency(res, ref, inventory))
		}
	}

	return result
}

// storageCondition returns the condition in which the object's controller
// publishes PVC health: VolumeReady on Worktree, StorageReady elsewhere.
func storageCondition(r Resource) *metav1.Condition {
	if r.Kind == worktreeKind {
		return meta.FindStatusCondition(r.Conditions, repositoriesv1alpha1.WorktreeConditionVolumeReady)
	}

	return meta.FindStatusCondition(r.Conditions, workspacesv1alpha1.ConditionStorageReady)
}

func worktreeBootstrapFailure(r Resource) *metav1.Condition {
	if checkout := meta.FindStatusCondition(r.Conditions, repositoriesv1alpha1.WorktreeConditionCheckoutReady); checkout != nil && checkout.Status != metav1.ConditionTrue && checkout.Reason == string(repositoriesv1alpha1.WorktreeReasonBootstrapFailed) {
		return checkout
	}

	if ready := meta.FindStatusCondition(r.Conditions, repositoriesv1alpha1.WorktreeConditionReady); ready != nil && ready.Status != metav1.ConditionTrue && ready.Reason == string(repositoriesv1alpha1.WorktreeReasonBootstrapFailed) {
		return ready
	}

	return nil
}

func unresolvedDependency(r Resource, ref Reference, inventory Inventory) Finding {
	code, noun := missingStorageCode, "storage PVC"

	unknownCode := "StorageUnknown"

	if ref.Relation == runtimeRelation {
		code, noun, unknownCode = missingRuntimeCode, "runtime Pod", "RuntimeUnknown"
	}

	finding := Finding{Code: code, Severity: "warning", Resource: r.ObjectRef, Related: []ObjectRef{ref.Target}, Message: "Referenced " + noun + " " + ref.Target.Namespace + "/" + ref.Target.Name + " is absent from the successfully read inventory; Ready status may be stale"}
	if !inventory.covers(ref.Target) {
		finding.Code, finding.Severity = unknownCode, severityUnknown
		finding.Message = "Cannot determine whether referenced " + noun + " " + ref.Target.Namespace + "/" + ref.Target.Name + " exists: target kind or namespace was not fully observed"
	}

	return finding
}

// covers requires positive evidence that this exact kind and namespace were
// listed. Overall partial visibility does not invalidate successful other lists.
func (inventory Inventory) covers(ref ObjectRef) bool {
	if inventory.Namespace != "" && inventory.Namespace != ref.Namespace {
		return false
	}

	for _, observation := range inventory.Coverage {
		if observation.APIVersion == ref.APIVersion && observation.Kind == ref.Kind {
			return observation.Complete
		}
	}

	return false
}

// pvcFindings reports PVC evidence through the caller's add, keeping one
// Finding constructor per resource.
func pvcFindings(res Resource, g graph, policy Policy, add func(code, severity, message string, related ...ObjectRef)) {
	if res.Kind != pvcKind {
		return
	}

	if len(res.Owners) == 0 {
		add("UnverifiedPVCOwner", severityUnknown, "PVC has no owner reference; provenance and data lifetime cannot be inferred")
	}

	if res.Phase == "Pending" {
		add("PendingPVC", "warning", "PVC is Pending; requested capacity is not provisioned backend usage")

		for _, incoming := range g.incoming(res) {
			event, _ := g.resolve(incoming.Target)
			if event.Kind == "Event" && event.Reason == "ProvisioningFailed" {
				add("ProvisioningFailure", "warning", "Pending PVC: "+event.Message, event.ObjectRef)
			}
		}
	}

	if res.RequestedBytes != nil && *res.RequestedBytes >= policy.LargePVCBytes {
		add("LargeStorageRequest", "info", fmt.Sprintf("PVC requests %d bytes; actual backend usage is unknown", *res.RequestedBytes))
	}
}
