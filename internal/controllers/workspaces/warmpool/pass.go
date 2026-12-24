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

package warmpoolctrl

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/warmpods"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// pass is the state the phases of one WorkspaceWarmPool pass share. Fields
// are filled in table order: a phase reads only what an earlier phase set.
type pass struct {
	*reconcilex.Pass[*workspacesv1alpha1.WorkspaceWarmPool]

	r *WorkspaceWarmPoolReconciler

	// available holds the pool's unclaimed warm Pods that are not
	// terminating, as the cache and this controller's own writes show them.
	// recycle.go removes what it deletes; replicas_ready.go appends what it
	// creates.
	available []corev1.Pod

	cfg workspaceobj.ReconciledManagerConfig // runtime_resolved.go
	// plan is the resolved Workspace Plan, nil when the resolver rejected
	// the pool (runtime_resolved.go).
	plan *workspaceobj.PlannedRuntimeDefinition
	// templateHash keys the warm Pods built from plan; empty when plan is
	// nil (runtime_resolved.go).
	templateHash string
}

func (r *WorkspaceWarmPoolReconciler) newPass(p *reconcilex.Pass[*workspacesv1alpha1.WorkspaceWarmPool]) (*pass, error) {
	pool := p.Object()

	pods, err := p.List[corev1.PodList](
		client.InNamespace(pool.Namespace),
		client.MatchingLabels{
			warmpods.PoolNameLabel: pool.Name,
			warmpods.StateLabel:    warmpods.StateAvailable,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("list available warm Pods: %w", err)
	}

	s := &pass{
		Pass: p,
		r:    r,
	}

	// A Pod the pool does not control is not the pool's to count or delete,
	// even when it carries the pool's labels.
	for i := range pods.Items {
		pod := &pods.Items[i]
		if metav1.IsControlledBy(pod, pool) && pod.DeletionTimestamp.IsZero() {
			s.available = append(s.available, *pod)
		}
	}

	return s, nil
}
