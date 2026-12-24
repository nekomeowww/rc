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

package devicectrl

import (
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// syncAttachments keeps the Device's entry and access token in the devices
// Secret of every attached Workspace, and removes them from Workspaces it no
// longer attaches to. It writes a Secret only when its data changes.
func syncAttachments(run *pass) (reconcilex.Observation, error) {
	dev := run.Object()

	desired := make([]string, 0, len(dev.Spec.Attachments))
	for _, att := range dev.Spec.Attachments {
		desired = append(desired, att.WorkspaceName)
	}

	for _, ws := range dev.Status.AttachedWorkspaces {
		if slices.Contains(desired, ws) {
			continue
		}

		err := run.updateWorkspaceManifest(ws, false, func(data map[string][]byte) (map[string][]byte, bool, error) {
			return deviceobj.DetachFromWorkspaceManifest(data, dev.Name)
		})
		if err != nil {
			return reconcilex.Observation{}, err
		}
	}

	for _, att := range dev.Spec.Attachments {
		entry := deviceobj.NewWorkspaceManifestEntry(dev, att.Alias)

		err := run.updateWorkspaceManifest(att.WorkspaceName, false, func(data map[string][]byte) (map[string][]byte, bool, error) {
			return deviceobj.AttachToWorkspaceManifest(data, entry, run.accessToken)
		})
		if err != nil {
			return reconcilex.Observation{}, err
		}
	}

	dev.Status.AttachedWorkspaces = desired

	return reconcilex.Observation{}, nil
}

// updateWorkspaceManifest applies edit to the devices Secret of workspace,
// creating the Secret when edit adds the first entry. The Secret is shared
// by every Device attached to the Workspace, so it has no controller owner,
// and updates are guarded by its resourceVersion: a concurrent writer makes
// this pass fail and retry with backoff.
//
// live reads the Secret from the API server instead of the cache, for the
// finalizer, whose removal is irreversible.
func (s *pass) updateWorkspaceManifest(
	workspace string,
	live bool,
	edit func(map[string][]byte) (map[string][]byte, bool, error),
) error {
	dev := s.Object()
	key := client.ObjectKey{Namespace: dev.Namespace, Name: deviceobj.WorkspaceDevicesSecretName(workspace)}

	get := s.Get[corev1.Secret]
	if live {
		get = s.GetLive[corev1.Secret]
	}

	sec, err := get(key)
	if err != nil {
		return fmt.Errorf("get Workspace devices Secret %s: %w", key.Name, err)
	}

	var data map[string][]byte
	if sec != nil {
		data = sec.Data
	}

	next, changed, err := edit(data)
	if err != nil {
		return fmt.Errorf("edit Workspace devices Secret %s: %w", key.Name, err)
	}

	switch {
	case !changed:
		return nil
	case sec == nil:
		// NOTICE: Pass.Create would make the Device the controller owner,
		// but this Secret outlives any one Device, so it is created
		// directly, without an owner and without an expectation. A pass
		// that misses it in the cache fails with AlreadyExists and retries.
		created := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      key.Name,
				Namespace: key.Namespace,
				Labels: map[string]string{
					deviceobj.LabelWorkspaceDevices: workspace,
				},
			},
			Type: corev1.SecretTypeOpaque,
			Data: next,
		}

		err = s.Kube().Client().Create(s, created)
		if err != nil {
			return fmt.Errorf("create Workspace devices Secret %s: %w", key.Name, err)
		}

		return nil
	}

	updated := sec.DeepCopy()
	updated.Data = next

	err = s.Kube().Client().Update(s, updated)
	if err != nil {
		return fmt.Errorf("update Workspace devices Secret %s: %w", key.Name, err)
	}

	return nil
}
