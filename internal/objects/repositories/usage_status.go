package repositories

import (
	"fmt"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

// UsageReferences mirrors holders in status, in hold set order.
func UsageReferences(holders []holdset.Holder) []repositoriesv1alpha1.UsageReference {
	if len(holders) == 0 {
		return nil
	}

	references := make([]repositoriesv1alpha1.UsageReference, 0, len(holders))

	for _, holder := range holders {
		reference := repositoriesv1alpha1.UsageReference{Kind: holder.Kind, Name: holder.Name, UID: holder.UID, Mode: string(holder.Mode)}
		if !holder.Since.IsZero() {
			reference.Since = holder.Since.DeepCopy()
		}

		references = append(references, reference)
	}

	return references
}

// WorktreeInUse derives the InUse condition from holders, then from Pods
// that use the volume outside the hold set.
func WorktreeInUse(holders []holdset.Holder, consumers []string) (metav1.ConditionStatus, string, string) {
	names := make([]string, 0, len(holders))
	reason := ""

	for _, holder := range holders {
		names = append(names, fmt.Sprintf("%s/%s (%s)", holder.Kind, holder.Name, holder.Mode))

		switch {
		case holder.Kind == worktreeobj.KindWorkspace:
			reason = repositoriesv1alpha1.WorktreeReasonMountedByWorkspace
		case reason == "" && holder.Kind == worktreeobj.KindWorktreeExec:
			reason = repositoriesv1alpha1.WorktreeReasonWriterExec
		}
	}

	if len(holders) > 0 {
		if reason == "" {
			reason = repositoriesv1alpha1.WorktreeReasonMountedByWorkspace
		}

		return metav1.ConditionTrue, reason, "Used by " + strings.Join(names, ", ")
	}

	if len(consumers) > 0 {
		return metav1.ConditionTrue, repositoriesv1alpha1.WorktreeReasonPodConsumer, "Pods use the volume: " + strings.Join(consumers, ", ")
	}

	return metav1.ConditionFalse, repositoriesv1alpha1.WorktreeReasonIdle, "Nothing uses the Worktree"
}
