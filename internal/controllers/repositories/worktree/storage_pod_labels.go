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

package worktreectrl

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// labelPods labels the Pods that mount the child volume with the Worktree
// UID, so tools can find them. A Pod labelled for another Worktree is left
// alone.
func labelPods(req *pass) (reconcilex.Observation, error) {
	worktree := req.Object()
	if worktree.UID == "" {
		return reconcilex.Observation{}, nil
	}

	pods, err := req.List[corev1.PodList](client.InNamespace(worktree.Namespace))
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("list Worktree workload Pods: %w", err)
	}

	worktreeUID := string(worktree.UID)

	for index := range pods.Items {
		pod := &pods.Items[index]
		if !repoobj.PodUsesPersistentVolumeClaim(pod, worktree.Status.VolumeClaimName) {
			continue
		}

		currentUID := pod.Labels[repoobj.WorktreeUIDLabel]
		if currentUID == worktreeUID {
			continue
		}

		if currentUID != "" {
			logf.FromContext(req).Info("Skipped Worktree Pod with conflicting association label", "pod", pod.Name, "label", currentUID, "expected", worktreeUID)
			continue
		}

		next := pod.DeepCopy()
		if next.Labels == nil {
			next.Labels = make(map[string]string)
		}

		next.Labels[repoobj.WorktreeUIDLabel] = worktreeUID

		err := req.Kube().Client().Patch(req, next, client.MergeFrom(pod))
		if err != nil && !apierrors.IsNotFound(err) {
			return reconcilex.Observation{}, fmt.Errorf("label Worktree workload Pod %q: %w", pod.Name, err)
		}
	}

	return reconcilex.Observation{}, nil
}
