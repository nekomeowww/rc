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

package warmpoolctrl

import (
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/models/warmpods"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// recycle deletes the idle warm Pods the pool should no longer keep:
// terminal ones, ones whose rc-kube reported a required Module failure, ones
// built from an older plan, and the surplus over
// spec.replicas, not-Ready ones first. While the runtime is rejected there is
// no current plan, so healthy idle Pods are kept unless they are surplus.
//
// NOTICE: a RuntimeDefinition updatePolicy of Pin keeps Pods that Workspaces
// already run. Claimed Pods belong to their Workspace, which applies the
// policy. An idle warm Pod has no workload to protect, so the pool recycles
// it under either policy, and a Workspace never claims a Pod of an older
// plan.
func recycle(run *pass) (reconcilex.Observation, error) {
	keep := make([]corev1.Pod, 0, len(run.available))

	for i := range run.available {
		pod := &run.available[i]

		reason := ""

		switch {
		case conditions.IsPodTerminal(pod):
			reason = "terminal"
		case requiredModuleFailed(pod):
			// A required Module that failed its Probe or Start fails again
			// on the next container restart; a new Pod may land on a node
			// that has what the Module needs (design decision R10).
			reason = "module-failed"
		case run.templateHash != "" && pod.Annotations[workspaceobj.WarmPoolTemplateHashAnnotation] != run.templateHash:
			reason = "outdated"
		}

		if reason == "" {
			keep = append(keep, *pod)
			continue
		}

		// A Pod that a Workspace claimed meanwhile is no longer the
		// pool's either way, so it never counts again.
		_, err := run.deleteReplica(pod, reason)
		if err != nil {
			return reconcilex.Observation{}, err
		}
	}

	desired := int(max(run.Object().Spec.Replicas, 0))
	if len(keep) > desired {
		// Delete not-Ready Pods first to keep Ready capacity.
		slices.SortStableFunc(keep, func(a, b corev1.Pod) int {
			return compareReady(&a, &b)
		})

		surplus := keep[:len(keep)-desired]
		keep = slices.Clone(keep[len(keep)-desired:])

		for i := range surplus {
			gone, err := run.deleteReplica(&surplus[i], "surplus")
			if err != nil {
				return reconcilex.Observation{}, err
			}

			// A Pod that changed since the read is still counted; its
			// watch event starts the next pass, which retries.
			if !gone {
				keep = append(keep, surplus[i])
			}
		}
	}

	run.available = keep

	return reconcilex.Observation{}, nil
}

// requiredModuleFailed reports whether a container of pod last exited
// non-zero with a Module table that names the required Module that ended the
// run. Init container statuses count too, because the Docker sidecar is a
// restartable init container. Termination messages that are not a Module
// table, such as a log tail, are ignored.
func requiredModuleFailed(pod *corev1.Pod) bool {
	statuses := slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses)

	return slices.ContainsFunc(statuses, func(status corev1.ContainerStatus) bool {
		terminated := status.State.Terminated
		if terminated == nil {
			terminated = status.LastTerminationState.Terminated
		}

		if terminated == nil || terminated.ExitCode == 0 {
			return false
		}

		report, err := podmanifest.DecodeTerminationMessage(terminated.Message)

		return err == nil && report.Cause != ""
	})
}

// compareReady orders not-Ready Pods before Ready ones.
func compareReady(a, b *corev1.Pod) int {
	aReady, bReady := conditions.IsPodReady(a), conditions.IsPodReady(b)

	switch {
	case aReady == bReady:
		return 0
	case !aReady:
		return -1
	default:
		return 1
	}
}

// deleteReplica deletes an idle warm Pod and then the Home and Docker PVCs
// the pool still controls. The Pod delete is locked on the resourceVersion
// the pass read, so a Workspace that claimed the Pod between the read and the
// delete keeps it. It reports whether the Pod is gone or going.
func (s *pass) deleteReplica(pod *corev1.Pod, reason string) (bool, error) {
	pool := s.Object()

	gone, err := s.DeleteUnchanged(pod)
	if err != nil || !gone {
		return false, err
	}

	logf.FromContext(s).Info("Deleted warm Pod", "pool", pool.Name, "pod", pod.Name, "reason", reason)

	for _, name := range []string{warmpods.HomeClaimName(pod), warmpods.DockerClaimName(pod)} {
		if name == "" {
			continue
		}

		pvc, err := s.Get[corev1.PersistentVolumeClaim](client.ObjectKey{Namespace: pod.Namespace, Name: name})
		if err != nil {
			return true, fmt.Errorf("get warm PVC %s: %w", name, err)
		}

		if pvc == nil || !metav1.IsControlledBy(pvc, pool) {
			continue
		}

		// NOTICE: the PVC delete is locked on the UID only. A Workspace
		// moves the PVCs only after it claimed their Pod, and the Pod delete
		// above succeeded, so no claim can follow. A PVC binder can still
		// update the PVC after the read; a resourceVersion lock would then
		// skip it, and no later pass would find it again, because the
		// terminating Pod is no longer listed.
		err = s.Delete(pvc)
		if err != nil {
			return true, fmt.Errorf("delete warm PVC %s: %w", name, err)
		}
	}

	return true, nil
}
