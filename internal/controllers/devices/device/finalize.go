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
	"slices"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// finalize removes the Device from every Workspace it was attached to before
// the finalizer goes. Owned children are garbage collected.
func finalize(p *reconcilex.Pass[*devicesv1alpha1.Device]) (bool, error) {
	s := &pass{Pass: p}
	dev := p.Object()

	workspaces := slices.Clone(dev.Status.AttachedWorkspaces)
	for _, att := range dev.Spec.Attachments {
		workspaces = append(workspaces, att.WorkspaceName)
	}

	slices.Sort(workspaces)

	for _, ws := range slices.Compact(workspaces) {
		if ws == "" {
			continue
		}

		// NOTICE: uncached read before an irreversible act. Once the
		// finalizer is gone nothing removes the Device's token from the
		// Workspace, so a cache that missed a recent attach must not hide
		// it.
		err := s.updateWorkspaceManifest(ws, true, func(data map[string][]byte) (map[string][]byte, bool, error) {
			return deviceobj.DetachFromWorkspaceManifest(data, dev.Name)
		})
		if err != nil {
			return false, err
		}
	}

	dev.Status.AttachedWorkspaces = nil

	return true, nil
}
