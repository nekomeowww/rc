package repositories

import (
	"context"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repositoryaccess "github.com/nekomeowww/rc/internal/repositoryaccess"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// usageReferences mirrors holders in status, in hold set order.
func usageReferences(holders []holdset.Holder) []repositoriesv1alpha1.UsageReference {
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

// worktreeInUse derives the InUse condition from holders, then from Pods
// that use the volume outside the hold set.
func worktreeInUse(holders []holdset.Holder, consumers []string) (metav1.ConditionStatus, string, string) {
	names := make([]string, 0, len(holders))
	reason := ""

	for _, holder := range holders {
		names = append(names, fmt.Sprintf("%s/%s (%s)", holder.Kind, holder.Name, holder.Mode))

		switch {
		case holder.Kind == worktrees.KindWorkspace:
			reason = repositoriesv1alpha1.WorktreeReasonMountedByWorkspace
		case reason == "" && holder.Kind == worktrees.KindWorktreeExec:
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

// publishUsage mirrors the hold set in status.usedBy and InUse. It runs after
// the other status writers, reads outside the cache, and writes only on change.
func (r *WorktreeReconciler) publishUsage(ctx context.Context, key client.ObjectKey) error {
	return reconcilex.PatchStatusOnConflict(
		ctx,
		r.APIReader,
		r.Status(),
		key,
		func() *repositoriesv1alpha1.Worktree { return new(repositoriesv1alpha1.Worktree) },
		func(current *repositoriesv1alpha1.Worktree) (bool, error) {
			state, err := worktrees.Decode(current)
			if err != nil {
				return false, err
			}

			var consumers []string

			if len(state.Holders) == 0 && current.Status.VolumeClaimName != "" {
				consumers, err = volumeclaim.ActivePodsUsingClaim(ctx, r.Client, current.Namespace, current.Status.VolumeClaimName)
				if err != nil {
					return false, err
				}
			}

			beforeStatus := current.Status.DeepCopy()
			current.Status.UsedBy = usageReferences(state.Holders)
			status, reason, message := worktreeInUse(state.Holders, consumers)
			conditions.Set(&current.Status.Conditions, current.Generation, repositoriesv1alpha1.WorktreeConditionInUse, status, reason, message)

			return !equality.Semantic.DeepEqual(*beforeStatus, current.Status), nil
		},
		reconcilex.WithOptimisticLock(),
	)
}

// publishAccess mirrors the Repository's reservations in status.access. It
// reads outside the cache and writes only on change.
func (r *RepositoryReconciler) publishAccess(ctx context.Context, key client.ObjectKey) error {
	return reconcilex.PatchStatusOnConflict(
		ctx,
		r.APIReader,
		r.Status(),
		key,
		func() *repositoriesv1alpha1.Repository { return new(repositoriesv1alpha1.Repository) },
		func(current *repositoriesv1alpha1.Repository) (bool, error) {
			_, state, err := (repositoryaccess.Gate{Client: r.Client, Reader: r.APIReader}).Store(current).Load(ctx)
			if err != nil {
				return false, err
			}

			beforeStatus := current.Status.DeepCopy()

			current.Status.Access = nil
			if len(state.Holders) > 0 {
				current.Status.Access = &repositoriesv1alpha1.RepositoryAccessStatus{
					Mode:    string(state.Holders[0].Mode),
					Holders: usageReferences(state.Holders),
				}
			}

			return !equality.Semantic.DeepEqual(*beforeStatus, current.Status), nil
		},
		reconcilex.WithOptimisticLock(),
	)
}
