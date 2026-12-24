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

package execctrl

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// pass is the state the phases of one WorkspaceExec pass share.
type execPass struct {
	*reconcilex.Pass[*workspacesv1alpha1.WorkspaceExec]

	// originalPod is the claimed runtime Pod as the cache shows it. It is nil
	// before the claim and when the Pod is gone.
	originalPod *corev1.Pod
	// target is the ready start target. observeTargetReady sets it while the
	// command still has to start.
	target *TargetReadiness
	// lost explains why the claimed runtime is gone. observeTargetReady sets
	// it.
	lost *runtimeLoss
	// targetMoved is true when lost comes from the target now running a
	// different Pod than the claimed one, rather than from the claimed Pod
	// itself.
	targetMoved bool
	// storedPhase is the phase as the pass read it, before any phase of this
	// pass changed it in memory.
	storedPhase workspacesv1alpha1.WorkspaceExecPhase
}

func (r *WorkspaceExecReconciler) newPass(p *reconcilex.Pass[*workspacesv1alpha1.WorkspaceExec]) (*execPass, error) {
	process := p.Object()
	pass := &execPass{
		Pass:        p,
		storedPhase: process.Status.Phase,
	}
	if !isClaimed(process) || process.Status.Phase.Terminal() {
		return pass, nil
	}

	pod, err := pass.Get[corev1.Pod](originalPodKey(process))
	if err != nil {
		return nil, fmt.Errorf("get original runtime Pod: %w", err)
	}

	pass.originalPod = pod

	return pass, nil
}

// isClaimed reports whether process is bound to one runtime Pod incarnation.
func isClaimed(process *workspacesv1alpha1.WorkspaceExec) bool {
	return process.Status.RuntimePodName != "" && process.Status.RuntimePodUID != ""
}

func originalPodKey(process *workspacesv1alpha1.WorkspaceExec) client.ObjectKey {
	return client.ObjectKey{
		Namespace: process.Namespace,
		Name:      process.Status.RuntimePodName,
	}
}

// keptObservation reports a condition stored by an earlier pass again, so a
// finished WorkspaceExec keeps the conditions it ended with.
func keptObservation(conds []metav1.Condition, conditionType string) (reconcilex.Observation, bool) {
	stored := meta.FindStatusCondition(conds, conditionType)
	if stored == nil {
		return reconcilex.Observation{}, false
	}

	switch stored.Status {
	case metav1.ConditionTrue:
		return reconcilex.Healthy(stored.Reason, "%s", stored.Message), true
	case metav1.ConditionFalse:
		return reconcilex.Unhealthy(stored.Reason, "%s", stored.Message), true
	default:
		return reconcilex.Unknown(stored.Reason, "%s", stored.Message), true
	}
}
