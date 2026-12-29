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

package worktreectrl

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/metric"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/metrics"
)

// RegisterWorktreeMetricsObserver registers an OpenTelemetry observable gauge
// callback that aggregates Worktree states from the controller Informer cache.
func RegisterWorktreeMetricsObserver(reader client.Reader, rm *metrics.RepositoryMetrics) (metric.Registration, error) {
	return rm.RegisterWorktreeObserver(func(ctx context.Context) ([]metrics.WorktreeSnapshot, error) {
		list := new(repositoriesv1alpha1.WorktreeList)

		err := reader.List(ctx, list)
		if err != nil {
			return nil, fmt.Errorf("list Worktrees: %w", err)
		}

		snapshots := make([]metrics.WorktreeSnapshot, len(list.Items))
		for index := range list.Items {
			snapshots[index] = worktreeSnapshot(&list.Items[index])
		}

		return snapshots, nil
	})
}

func worktreeSnapshot(wt *repositoriesv1alpha1.Worktree) metrics.WorktreeSnapshot {
	ready := meta.FindStatusCondition(wt.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
	if ready != nil && ready.Status == metav1.ConditionTrue {
		return metrics.WorktreeSnapshot{Reason: metrics.WorktreeReasonReady}
	}

	if ready != nil {
		return metrics.WorktreeSnapshot{Reason: normalizeWorktreeReason(ready.Reason)}
	}

	return metrics.WorktreeSnapshot{Reason: metrics.WorktreeReasonOther}
}

func normalizeWorktreeReason(reason string) string {
	switch reason {
	case reasonWorktreeReady:
		return metrics.WorktreeReasonReady
	case reasonPending, reasonProvisioning, reasonExpanding, reasonRepositoryNotReady:
		return metrics.WorktreeReasonCloning
	case reasonVolumeDetaching:
		return metrics.WorktreeReasonWaitingForDetach
	case reasonInitializing:
		return metrics.WorktreeReasonBootstrapping
	case reasonWaitingForWorkspace:
		return metrics.WorktreeReasonWaitingForWorkspace
	case string(repositoriesv1alpha1.WorktreeReasonBootstrapFailed),
		string(repositoriesv1alpha1.WorktreeReasonBootstrapJobConflict):
		return metrics.WorktreeReasonBootstrapFailed
	case string(repositoriesv1alpha1.WorktreeReasonVolumeClaimLost):
		return metrics.WorktreeReasonVolumeClaimLost
	case string(repositoriesv1alpha1.WorktreeReasonVolumeClaimConflict),
		string(repositoriesv1alpha1.WorktreeReasonVolumeClaimSpecChanged):
		return metrics.WorktreeReasonVolumeClaimConflict
	case string(repositoriesv1alpha1.WorktreeReasonRepositoryNotFound):
		return metrics.WorktreeReasonRepositoryNotFound
	case string(repositoriesv1alpha1.WorktreeReasonCloneSourceNotReady):
		return metrics.WorktreeReasonCloneSourceNotReady
	default:
		return metrics.WorktreeReasonOther
	}
}
