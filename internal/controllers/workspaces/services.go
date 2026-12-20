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
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	reasonNeedyNotConfigured = "NeedyNotConfigured"
)

// resolveWorkspaceServices compiles services and checks that each referenced
// Secret and ConfigMap exists, so a missing one is reported on the Workspace
// rather than as a runtime container that cannot start.
func (r *WorkspaceReconciler) resolveWorkspaceServices(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace) error {
	if workspace.Spec.Needy != nil && workspace.Spec.Needy.Executor != nil {
		needyImg := resolved.ManagerConfig.Effective.Needy.Image
		if needyImg == "" {
			return reconcilex.PermanentRejection(reasonNeedyNotConfigured, "The manager has no needy image (--needy-image)")
		}

		resolved.NeedyImage = needyImg
	}

	services, environment, reason, message := workspaceobj.CompileWorkspaceServices(workspace)
	if reason != "" {
		return reconcilex.PermanentRejection(reason, message)
	}

	for _, variable := range environment {
		var (
			object                     client.Object
			name, notFoundReason, kind string
		)

		switch source := variable.ValueFrom; {
		case source.SecretKeyRef != nil:
			if source.SecretKeyRef.Optional != nil && *source.SecretKeyRef.Optional {
				continue
			}

			object, name, notFoundReason, kind = new(corev1.Secret), source.SecretKeyRef.Name, "SecretNotFound", "Secret"
		default:
			if source.ConfigMapKeyRef.Optional != nil && *source.ConfigMapKeyRef.Optional {
				continue
			}

			object, name, notFoundReason, kind = new(corev1.ConfigMap), source.ConfigMapKeyRef.Name, "ConfigMapNotFound", "ConfigMap"
		}

		err := r.Get(ctx, types.NamespacedName{Name: name, Namespace: workspace.Namespace}, object)
		if err != nil {
			if errors.IsNotFound(err) {
				return reconcilex.RetryableRejection(notFoundReason, fmt.Sprintf("%s %s referenced by a service variable does not exist", kind, name), workspaceDependencyRequeue)
			}

			return fmt.Errorf("get Workspace service %s: %w", kind, err)
		}
	}

	resolved.Services, resolved.ServiceEnvironment = services, environment

	return nil
}
