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
	"fmt"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/runtimepods"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// RecoverTerminalRuntime inspects the live runtime Pod before dependency
// resolution so losing a Worktree or Environment never hides a terminal
// runtime or blocks its cleanup.
func (ws *Workspace) RecoverTerminalRuntime(
	session reconcilex.Session,
	hotMounts *HotMounter,
	hotMountImage string,
	recordDiagnosis func(plan *workspaceobj.TerminalRuntimePlan, checkpoint bool) error,
) error {
	raw := ws.Raw
	if raw.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended {
		return nil
	}

	pod, err := runtimepods.FindOneLiveOf(session, raw)
	if err != nil {
		return fmt.Errorf("get: %w", err)
	}
	if pod == nil || !runtimepods.IsOwnedBy(pod, raw) || !conditions.IsPodTerminal(pod) {
		return nil
	}

	execs, err := workspaceexecs.FindManyLiveInWorkspace(session, raw)
	if err != nil {
		return fmt.Errorf("list: %w", err)
	}

	plan := workspaceobj.PlanTerminalRuntime(pod, workspaceexecs.HasActiveOnPod(execs, pod))

	record := func(checkpoint bool) error {
		if recordDiagnosis == nil {
			return nil
		}

		return recordDiagnosis(plan, checkpoint)
	}

	if !plan.Replace {
		err = record(false)
		if err != nil {
			return err
		}

		return reconcilex.RequeueAfter(workspaceobj.DefaultDependencyRequeue)
	}

	// Persist the real exit diagnosis before cleanup deletes the Pod.
	err = record(true)
	if err != nil {
		return err
	}

	// Do not release write reservations until the old runtime AND every helper
	// have disappeared. Failed helpers require their existing node cleanup Pods.
	removed, err := hotMounts.RemoveAll(session, raw, hotMountImage)
	if err != nil {
		return err
	}
	if !removed {
		plan.Message += "; waiting for old Worktree mounts to unmount"

		err = record(false)
		if err != nil {
			return err
		}

		return reconcilex.RequeueAfter(workspaceobj.DefaultDependencyRequeue)
	}

	if pod.DeletionTimestamp.IsZero() {
		err = runtimepods.Delete(session, pod)
		if err != nil {
			return fmt.Errorf("delete terminal Workspace runtime Pod: %w", err)
		}
	}

	return reconcilex.RequeueAfter(workspaceobj.DefaultDependencyRequeue)
}
