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

package workspaces

import (
	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

// CachedUserSecretNames returns, in spec order and without repeats, the
// names of the user Secrets that the Workspace controller reads from its
// cache for ws: spec.secretRefs, the required secretKeyRefs of service
// variables (spec.services[].env, and spec.env, which services inherit),
// and the Data Plane access token Secret when the Data Plane is enabled.
// The controller labels them so the label-filtered cache holds them.
//
// Optional secretKeyRefs are left out: the controller never reads them, and
// the kubelet reads them for the Pod. Secrets named by Credentials and
// AgentCredentials are left out too: their own controllers label them.
func CachedUserSecretNames(ws *workspacesv1alpha1.Workspace) []string {
	var names []string

	for _, ref := range ws.Spec.SecretRefs {
		names = append(names, ref.Name)
	}

	var variables []corev1.EnvVar
	if len(ws.Spec.Services) > 0 {
		variables = append(variables, ws.Spec.Env...)
	}

	for _, service := range ws.Spec.Services {
		variables = append(variables, service.Env...)
	}

	for _, variable := range variables {
		from := variable.ValueFrom
		if from == nil || from.SecretKeyRef == nil {
			continue
		}

		if from.SecretKeyRef.Optional != nil && *from.SecretKeyRef.Optional {
			continue
		}

		names = append(names, from.SecretKeyRef.Name)
	}

	if dp := ws.Spec.DataPlane; dp != nil && dp.Enabled && dp.AccessTokenSecretRef != nil {
		names = append(names, dp.AccessTokenSecretRef.Name)
	}

	return lo.Uniq(lo.Compact(names))
}
