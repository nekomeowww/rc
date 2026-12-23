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
	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/internal/models/environmentclaims"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// resizeStorage expands the current PVC, and a bound draft PVC, online to
// spec.storage.size, and reports the current PVC's capacity and expansion in
// status.storageCapacity and the StorageResizing condition.
func resizeStorage(pass *environmentPass) (reconcilex.Observation, error) {
	env := pass.Object()

	current, err := pass.Get[corev1.PersistentVolumeClaim](pass.key(env.Status.CurrentVolumeClaimName))
	if err != nil || current == nil {
		return reconcilex.Observation{}, err
	}

	// TODO: SyncPVCSize patches the PVC through the deprecated
	// reconcilex.Session. Split it into a pure expansion plan and a write
	// in this phase when the Workspace controller moves off it (T3/T10 of
	// the reconcile redesign).
	session := reconcilex.NewSession(pass, pass.Kube())

	capacity, condition, err := workspaceobj.SyncPVCSize(session, current, env.Spec.Storage.Size)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	workspaceobj.ApplyEnvironmentStorageResizeStatus(env, capacity, condition)

	if env.Status.DraftVolumeClaimName == "" {
		return reconcilex.Observation{}, nil
	}

	draft, err := pass.Get[corev1.PersistentVolumeClaim](pass.key(env.Status.DraftVolumeClaimName))
	if err != nil || !environmentclaims.IsBound(draft) {
		return reconcilex.Observation{}, err
	}

	_, _, err = workspaceobj.SyncPVCSize(session, draft, env.Spec.Storage.Size)

	return reconcilex.Observation{}, err
}
