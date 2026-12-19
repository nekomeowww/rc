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

package workspacemodel

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
)

// CheckServiceReferences reports missing Secret and ConfigMap inputs before
// starting a container that would be stuck waiting for its environment.
// Pass the environment produced by CompileWorkspaceServices.
func CheckServiceReferences(ctx context.Context, reader client.Reader, namespace string, environment []corev1.EnvVar) error {
	for _, variable := range environment {
		var (
			object                     client.Object
			name, notFoundReason, kind string
		)

		switch source := variable.ValueFrom; {
		case source == nil:
			continue
		case source.SecretKeyRef != nil:
			if source.SecretKeyRef.Optional != nil && *source.SecretKeyRef.Optional {
				continue
			}

			object, name, notFoundReason, kind = new(corev1.Secret), source.SecretKeyRef.Name, "SecretNotFound", "Secret"
		case source.ConfigMapKeyRef != nil:
			if source.ConfigMapKeyRef.Optional != nil && *source.ConfigMapKeyRef.Optional {
				continue
			}

			object, name, notFoundReason, kind = new(corev1.ConfigMap), source.ConfigMapKeyRef.Name, "ConfigMapNotFound", "ConfigMap"
		default:
			continue
		}

		err := reader.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, object)
		if err != nil {
			if errors.IsNotFound(err) {
				return workspaceobj.RetryableRejection(notFoundReason, fmt.Sprintf("%s %s referenced by a service variable does not exist", kind, name))
			}

			return fmt.Errorf("get Workspace service %s: %w", kind, err)
		}
	}

	return nil
}
