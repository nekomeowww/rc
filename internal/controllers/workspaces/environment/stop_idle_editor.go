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
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/nekomeowww/rc/internal/objects/workspaces/environmenteditor"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// stopIdleEditor deletes the editor Pod spec.editorIdleTimeout after the
// last process in it completed. The draft stays.
func stopIdleEditor(pass *environmentPass) (reconcilex.Observation, error) {
	editor := pass.ownedEditor()
	if editor == nil || !editor.DeletionTimestamp.IsZero() || pass.commitPending() {
		return reconcilex.Observation{}, nil
	}

	deadline, idle := environmenteditor.IdleDeadline(pass.Object(), pass.execs)
	if !idle {
		return reconcilex.Observation{}, nil
	}

	if pass.Now().Before(deadline) {
		// NOTICE: spec.editorIdleTimeout is a deadline. Nothing in the
		// cluster changes when it passes, so no watch event marks it.
		pass.RequeueAt(deadline)

		return reconcilex.Observation{}, nil
	}

	err := pass.Delete(editor)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	logf.FromContext(pass).Info("Deleted idle WorkspaceEnvironment editor Pod", "name", editor.Name)

	return reconcilex.Observation{}, nil
}
