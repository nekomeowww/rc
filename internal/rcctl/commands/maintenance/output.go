package maintenance

import (
	"fmt"
	"strings"
	"time"

	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/internal/rcctl/audit"
	clioutput "github.com/nekomeowww/rc/pkg/output"
)

const (
	resourceColumn = "RESOURCE"
	unknownValue   = "unknown"
)

// objectName renders Kind/namespace/name, or Kind/name for a cluster-scoped
// object.
func objectName(ref audit.ObjectRef) string {
	if ref.Namespace == "" {
		return ref.Kind + "/" + ref.Name
	}

	return ref.Kind + "/" + ref.Namespace + "/" + ref.Name
}

func capacity(bytes *int64) string {
	if bytes == nil {
		return unknownValue
	}

	return resource.NewQuantity(*bytes, resource.BinarySI).String()
}

func evidence(res audit.Resource) string {
	parts := []string{"uid=" + string(res.UID), "rv=" + res.ResourceVersion}
	for _, owner := range res.Owners {
		parts = append(parts, "owner="+owner.Kind+"/"+owner.Name+" uid="+string(owner.UID))
	}

	if res.DeletingAt != nil {
		parts = append(parts, "deleting="+res.DeletingAt.String())
	}

	if len(res.Finalizers) > 0 {
		parts = append(parts, "finalizers="+strings.Join(res.Finalizers, ","))
	}

	for _, holder := range res.Holders {
		parts = append(parts, "holder="+holder.Kind+"/"+holder.Name+" mode="+holder.Mode)
	}

	if res.Lifecycle != nil {
		parts = append(parts, fmt.Sprintf("active-executions=%d", res.Lifecycle.ActiveExecutions), "idle-suspend-at="+timestamp(res.Lifecycle.IdleSuspendAt), "delete-at="+timestamp(res.Lifecycle.DeleteAt))
	}

	if res.CapacityBytes != nil {
		parts = append(parts, "bound-capacity="+capacity(res.CapacityBytes))
	}

	for _, ref := range res.References {
		parts = append(parts, ref.Relation+"="+objectName(ref.Target))
	}

	return strings.Join(parts, "\n")
}

func reportTable(report audit.Report) clioutput.Table {
	table := clioutput.Table{Columns: []clioutput.Column{{Name: resourceColumn}, {Name: "STATE"}, {Name: "REQUESTED"}, {Name: "EVIDENCE"}, {Name: "FINDINGS"}}}

	scope := report.Inventory.Namespace
	if scope == "" {
		scope = "all namespaces"
	}

	table.Rows = append(table.Rows, []any{"Inventory", scope, "backend usage unknown", fmt.Sprintf("complete=%t; resources=%d; terminal-history=%d; visible-PVC-requests=%s; unknown-PVC-requests=%d", report.Inventory.Complete, report.Summary.Resources, report.Summary.TerminalRecords, capacity(&report.Summary.PVCRequestedBytes), report.Summary.UnknownPVCRequests), report.Inventory.ObservedAt.String()})

	for _, observation := range report.Inventory.Coverage {
		if !observation.Complete {
			table.Rows = append(table.Rows, []any{observation.Kind, unknownValue, "-", observation.Error, "VisibilityUnknown"})
		}
	}

	for _, r := range report.Inventory.Resources {
		messages := make([]string, 0)

		for _, finding := range report.Findings {
			if finding.Resource == r.ObjectRef {
				messages = append(messages, finding.Code+": "+finding.Message)
			}
		}

		requested := "-"
		if r.Kind == "PersistentVolumeClaim" {
			requested = capacity(r.RequestedBytes)
		}

		table.Rows = append(table.Rows, []any{objectName(r.ObjectRef), r.Phase, requested, evidence(r), strings.Join(messages, "\n")})
	}

	if report.Runtime != nil {
		table.Rows = append(table.Rows, runtimeRows(*report.Runtime)...)
	}

	return table
}

// runtimeRows renders the RuntimeDefinition checks: one row per list that
// could not be read and one row per finding, with the definitions it names
// as evidence.
func runtimeRows(report audit.RuntimeReport) [][]any {
	rows := make([][]any, 0)

	for _, observation := range report.Coverage {
		if !observation.Complete {
			rows = append(rows, []any{observation.Kind, unknownValue, "-", observation.Error, "VisibilityUnknown"})
		}
	}

	for _, finding := range report.Findings {
		related := lo.Map(finding.Related, func(ref audit.ObjectRef, _ int) string { return objectName(ref) })

		rows = append(rows, []any{objectName(finding.Resource), finding.Severity, "-", clioutput.ValueOrDash(strings.Join(related, "\n")), finding.Code + ": " + finding.Message})
	}

	return rows
}

// timestamp renders a published deadline; an empty deadline means no
// automatic action is scheduled.
func timestamp(t *metav1.Time) string {
	if t == nil {
		return "none"
	}

	return t.UTC().Format(time.RFC3339)
}
