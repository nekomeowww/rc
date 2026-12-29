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

package worktreeexecctrl

import (
	"fmt"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// releaseWriter releases the writer of a terminal exec. It costs no API
// call once the cached Worktree no longer shows the holder.
func releaseWriter(req *pass) (reconcilex.Observation, error) {
	if req.record.Terminal() == nil {
		return reconcilex.Observation{}, nil
	}

	return reconcilex.Observation{}, release(req)
}

// release drops this exec's writer holder from the Worktree. It reads the
// hold set from the cache first: a holder the cache does not show yet is
// released on the pass that the Worktree's update event starts.
func release(req *pass) error {
	if req.worktree == nil || !worktreeobj.Holds(req.worktree, req.holder) {
		return nil
	}

	if jobName := req.Object().Status.JobName; jobName != "" {
		pods, err := req.List[corev1.PodList](
			client.InNamespace(req.Object().Namespace),
			client.MatchingLabels{
				batchv1.JobNameLabel:         jobName,
				repoobj.WorktreeExecUIDLabel: string(req.Object().UID),
			},
		)
		if err != nil {
			return err
		}

		for index := range pods.Items {
			if !conditions.IsPodTerminal(&pods.Items[index]) {
				return nil
			}
		}
	}

	// NOTICE: releasing the Worktree writer opens the RWO volume to another
	// consumer on another node. Confirm outside the cache that no
	// VolumeAttachment remains on the child PV before dropping the holder.
	if req.worktree.Status.VolumeClaimName != "" {
		attached, err := volumeclaim.ClaimNameHasVolumeAttachment(req, req.Kube().LiveReader(), req.worktree.Namespace, req.worktree.Status.VolumeClaimName)
		if err != nil || attached {
			return err
		}
	}

	err := req.access().Release(req, client.ObjectKeyFromObject(req.worktree), "", req.holder.Key())
	if err != nil {
		return fmt.Errorf("release Worktree writer: %w", err)
	}

	return nil
}
