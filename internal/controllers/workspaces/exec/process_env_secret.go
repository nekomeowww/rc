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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// releaseEnvSecret deletes the caller-supplied environment Secret once
// rc-kube owns the process or the execution is terminal. Secrets not
// controlled by the WorkspaceExec belong to a direct API client and stay.
//
// It decides from the phase the pass read, not the phase this pass set: until
// a Running or terminal outcome is persisted, a retry may still need the
// Secret to rebuild the start request.
//
// NOTICE: rcctl labels the Secret with metadata.LabelSecretConsumer, so it
// stays visible to a label-filtered Secret cache. A Secret without the label
// may be invisible here and is then left to its creator.
func releaseEnvSecret(pass *execPass) (reconcilex.Observation, error) {
	process := pass.Object()
	if process.Spec.EnvSecretRef == nil {
		return reconcilex.Observation{}, nil
	}

	if !pass.storedPhase.Terminal() && pass.storedPhase != workspacesv1alpha1.WorkspaceExecPhaseRunning {
		return reconcilex.Observation{}, nil
	}

	secret, err := pass.Get[corev1.Secret](client.ObjectKey{Namespace: process.Namespace, Name: process.Spec.EnvSecretRef.Name})
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("get process environment Secret: %w", err)
	}

	if secret == nil || !metav1.IsControlledBy(secret, process) || !secret.DeletionTimestamp.IsZero() {
		return reconcilex.Observation{}, nil
	}

	err = pass.Delete(secret)
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("delete process environment Secret: %w", err)
	}

	logf.FromContext(pass).Info("Deleted process environment Secret", "name", secret.Name)

	return reconcilex.Observation{}, nil
}
