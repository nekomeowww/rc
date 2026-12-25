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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// UsagePhase owns InUse: it mirrors the hold set of the child volume.
type UsagePhase struct{}

// NewUsagePhaseParams are the dependencies of UsagePhase: it has none.
type NewUsagePhaseParams struct{}

// NewUsagePhase returns the constructor of UsagePhase.
func NewUsagePhase() func(NewUsagePhaseParams) (*UsagePhase, error) {
	return func(NewUsagePhaseParams) (*UsagePhase, error) {
		return &UsagePhase{}, nil
	}
}

// Observe reports the recorded InUse, which is healthy when False.
func (p *UsagePhase) Observe(req *pass) (reconcilex.Observation, error) {
	return recorded(req.Object(), repositoriesv1alpha1.WorktreeConditionInUse, reconcilex.FalseIsHealthy), nil
}

// Act mirrors the hold set in status.usedBy and InUse. Without
// holders, Pods outside rc that mount the child volume still count as use.
func (p *UsagePhase) Act(req *pass) (reconcilex.Observation, error) {
	worktree := req.Object()

	state, err := worktreeobj.Decode(worktree)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	var consumers []string

	if len(state.Holders) == 0 && worktree.Status.VolumeClaimName != "" {
		consumers, err = volumeclaim.ActivePodsUsingClaim(req, req.cachedReader(), worktree.Namespace, worktree.Status.VolumeClaimName)
		if err != nil {
			return reconcilex.Observation{}, err
		}
	}

	worktree.Status.UsedBy = repoobj.UsageReferences(state.Holders)

	status, reason, message := repoobj.WorktreeInUse(state.Holders, consumers)
	if status == metav1.ConditionTrue {
		return reconcilex.Unhealthy(reason, "%s", message), nil
	}

	return reconcilex.Healthy(reason, "%s", message), nil
}
