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

package devicewarmpoolctrl

import (
	"cmp"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// recycle deletes the idle warm Pods the pool should no longer keep:
// terminal ones, ones whose required device Module failed, ones whose pool
// key or Pod Manifest drifted from the current plan, and the surplus over
// spec.replicas, newest first. While the runtime is rejected
// there is no current plan, so healthy idle Pods are kept unless they are
// surplus.
//
// NOTICE: a RuntimeDefinition updatePolicy of Pin keeps Pods that Devices
// already run. Claimed Pods belong to their Device, which applies the
// policy. An idle warm Pod has no workload to protect, so the pool recycles
// it under either policy, and a Device never claims a Pod of an older plan.
func recycle(run *pass) (reconcilex.Observation, error) {
	keep := make([]corev1.Pod, 0, len(run.available))

	for i := range run.available {
		pod := &run.available[i]

		reason := ""

		switch {
		case conditions.IsPodTerminal(pod):
			reason = "terminal"
		case deviceobj.DescribeModuleFailure(pod) != "":
			// The required device Module that failed its Start fails again
			// on the next container restart; a new replica may land on a
			// node that has what the Module needs (design decision R10).
			reason = "module-failed"
		case run.plan != nil && !deviceobj.WarmPodMatchesPlan(pod, run.plan):
			reason = "outdated"
		}

		if reason == "" {
			keep = append(keep, *pod)
			continue
		}

		// A Pod that a Device claimed meanwhile is no longer the pool's
		// either way, so it never counts again.
		_, err := run.deleteReplica(pod, reason)
		if err != nil {
			return reconcilex.Observation{}, err
		}
	}

	slices.SortFunc(keep, func(a, b corev1.Pod) int {
		return cmp.Or(a.CreationTimestamp.Compare(b.CreationTimestamp.Time), cmp.Compare(a.Name, b.Name))
	})

	desired := int(max(run.Object().Spec.Replicas, 0))
	for i := len(keep) - 1; i >= desired; i-- {
		gone, err := run.deleteReplica(&keep[i], "surplus")
		if err != nil {
			return reconcilex.Observation{}, err
		}

		// A Pod that changed since the read is still counted; its watch
		// event starts the next pass, which retries.
		if gone {
			keep = slices.Delete(keep, i, i+1)
		}
	}

	run.available = keep

	return reconcilex.Observation{}, nil
}

// deleteReplica deletes an idle warm Pod and then its state PVC and
// internal-token Secret while the pool still controls them. The Pod delete
// is locked on the resourceVersion the pass read, so a Device that claimed
// the Pod between the read and the delete keeps it. It reports whether the
// Pod is gone or going.
func (s *pass) deleteReplica(pod *corev1.Pod, reason string) (bool, error) {
	pool := s.Object()

	gone, err := s.DeleteUnchanged(pod)
	if err != nil || !gone {
		return false, err
	}

	log.FromContext(s).Info("Deleted warm Pod", "pool", pool.Name, "pod", pod.Name, "reason", reason)

	if name := deviceobj.WarmPodPVCName(pod); name != "" {
		pvc, err := s.Get[corev1.PersistentVolumeClaim](client.ObjectKey{Namespace: pod.Namespace, Name: name})
		if err != nil {
			return true, fmt.Errorf("get warm PVC %s: %w", name, err)
		}

		if pvc != nil {
			err = s.deleteCompanion(pvc)
			if err != nil {
				return true, err
			}
		}
	}

	if name := deviceobj.WarmPodInternalTokenSecretName(pod); name != "" {
		sec, err := s.Get[corev1.Secret](client.ObjectKey{Namespace: pod.Namespace, Name: name})
		if err != nil {
			return true, fmt.Errorf("get warm Secret %s: %w", name, err)
		}

		if sec != nil {
			err = s.deleteCompanion(sec)
			if err != nil {
				return true, err
			}
		}
	}

	return true, nil
}

// deleteCompanion deletes obj when the pool controls it.
//
// NOTICE: the delete is locked on the UID only, not on the resourceVersion.
// A Device moves the companions only after it claimed their Pod, and the Pod
// delete before this one succeeded, so no claim can follow. A PVC binder can
// still update a companion after the read; a resourceVersion lock would then
// skip it, and no later pass would find it again, because the terminating
// Pod is no longer listed.
func (s *pass) deleteCompanion(obj client.Object) error {
	if !metav1.IsControlledBy(obj, s.Object()) {
		return nil
	}

	err := s.Delete(obj)
	if err != nil {
		return fmt.Errorf("delete warm companion %s: %w", obj.GetName(), err)
	}

	return nil
}
