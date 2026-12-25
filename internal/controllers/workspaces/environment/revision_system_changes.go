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

package environmentctrl

import (
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	reasonNoUncapturedSystemChanges = "NoUncapturedSystemChanges"
	reasonSystemNotCaptured         = "SystemNotCaptured"
	reasonRevisionUnreadable        = "RevisionUnreadable"
)

// observeSystemChangesNeedImage warns when the current revision changes the
// system of a Linux Home environment but no captured image carries those
// changes: Workspaces cannot use them without one, so they refuse the
// revision.
func observeSystemChangesNeedImage(pass *environmentPass) (reconcilex.Observation, error) {
	env := pass.Object()
	entry := workspaceobj.FindEnvironmentRevision(env.Status, env.Status.CurrentRevision)

	content, err := readRevisionContent(pass, entry)
	if err != nil {
		return reconcilex.Unknown(reasonRevisionUnreadable, "The EnvSpec of the current revision cannot be read: %v", err), nil
	}

	if workspaceobj.NeedsCapturedSystemImage(env, entry, content.Spec) {
		return reconcilex.Unhealthy(reasonSystemNotCaptured,
			"The current revision changes the system (system packages or layers) but has no captured image, and Workspaces cannot use system changes without one, so they refuse this revision; "+
				"set spec.distribution.image so the next commit or build captures the system part into an image, or remove the system part from the EnvSpec"), nil
	}

	return reconcilex.Healthy(reasonNoUncapturedSystemChanges, "Workspaces can use the current revision: it changes no system files that an image would have to carry"), nil
}
