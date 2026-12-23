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

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// expireResult deletes a finished WorkspaceExec once its result window ends,
// so callers can read the outcome until then.
func expireResult(pass *execPass) (reconcilex.Observation, error) {
	process := pass.Object()
	if !process.Status.Phase.Terminal() {
		return reconcilex.Observation{}, nil
	}

	if process.Status.CompletedAt == nil {
		completed := metav1.NewTime(pass.Now())
		process.Status.CompletedAt = &completed
	}

	deadline := process.Status.CompletedAt.Add(resultWindow)
	if pass.Now().Before(deadline) {
		// NOTICE: the result window is a real deadline.
		pass.RequeueAt(deadline)
		return reconcilex.Observation{}, nil
	}

	err := pass.Delete(process)
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("delete expired WorkspaceExec: %w", err)
	}

	logf.FromContext(pass).Info("Deleted finished WorkspaceExec", "name", process.Name)

	return reconcilex.Observation{}, nil
}
