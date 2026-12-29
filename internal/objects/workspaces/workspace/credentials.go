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

package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	credwire "github.com/nekomeowww/rc/internal/common/credentials"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
)

// SyncCredentialsConfigMap renders the non-secret Workspace credentials staging
// manifest ConfigMap and keeps it converged without issuing writes when
// unchanged. It mirrors SyncEnvironmentConfigMap.
func (ws *Workspace) SyncCredentialsConfigMap(ctx context.Context, kube client.Client, access ConfigMapAccess) error {
	raw, resolved := ws.Raw, ws.Plan
	if resolved.CredentialStaging == nil {
		return nil
	}

	encoded, err := json.Marshal(resolved.CredentialStaging)
	if err != nil {
		return fmt.Errorf("encode Workspace credentials staging manifest: %w", err)
	}

	data := map[string]string{
		credwire.ManifestFileName: string(encoded),
	}

	key := client.ObjectKey{Namespace: raw.Namespace, Name: workspaceobj.CredentialsConfigMapName(raw)}
	labels := map[string]string{archiveobj.WorkspaceManagedByLabel: raw.Name}

	current, err := access.GetConfigMap(key)
	if err != nil {
		return fmt.Errorf("get Workspace credentials ConfigMap: %w", err)
	}

	if current == nil {
		err = access.Create(&corev1.ConfigMap{
			Name:      key.Name,
			Namespace: key.Namespace,
			Labels:    labels,
			Data:      data,
		})
		if err != nil {
			return fmt.Errorf("create Workspace credentials ConfigMap: %w", err)
		}

		return nil
	}

	if !metav1.IsControlledBy(current, raw) {
		return fmt.Errorf("configmap %s is not owned by Workspace %s", key.Name, raw.Name)
	}

	if maps.Equal(current.Data, data) && current.Labels[archiveobj.WorkspaceManagedByLabel] == raw.Name {
		return nil
	}

	next := current.DeepCopy()
	if next.Labels == nil {
		next.Labels = make(map[string]string, 1)
	}

	next.Labels[archiveobj.WorkspaceManagedByLabel] = raw.Name
	next.Data = data

	err = kube.Patch(ctx, next, client.MergeFromWithOptions(current, client.MergeFromWithOptimisticLock{}))
	if err != nil {
		return fmt.Errorf("patch Workspace credentials ConfigMap: %w", err)
	}

	return nil
}
