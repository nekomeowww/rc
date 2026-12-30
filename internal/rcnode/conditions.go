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

package rcnode

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/rcnode/nodestate"
)

// fieldManager is the field manager of rc-node's Pod status patches.
const fieldManager = "rc-node"

// writeConditions writes one condition per desired mount on the Workspace
// Pod and removes the conditions of mounts no longer desired.
func (p *pass) writeConditions(desired hotmount.Desired) error {
	want := make([]corev1.PodCondition, 0, len(desired.Mounts))
	for _, m := range desired.Mounts {
		want = append(want, p.mountCondition(m))
	}

	patch, failed := conditionPatch(p.pod.Status.Conditions, want, metav1.Now())
	if patch == nil {
		return nil
	}

	ctx, cancel := context.WithTimeout(p.ctx, apiTimeout)
	defer cancel()

	_, err := p.client.CoreV1().Pods(p.pod.Namespace).Patch(ctx, p.pod.Name, types.StrategicMergePatchType, patch, metav1.PatchOptions{FieldManager: fieldManager}, "status")
	if err != nil {
		return fmt.Errorf("patch hot-mount conditions of Pod %s/%s: %w", p.pod.Namespace, p.pod.Name, err)
	}

	for _, condition := range failed {
		p.recorder.Eventf(p.pod, nil, corev1.EventTypeWarning, "HotMountFailed", "Attach", "Could not attach hot mount: %s", condition.Message)
	}

	return nil
}

// mountCondition derives the condition of one desired mount from the
// attachments that serve it and what this pass found.
func (p *pass) mountCondition(mount hotmount.Mount) corev1.PodCondition {
	sig := mount.Signature()
	condition := corev1.PodCondition{
		Type:   corev1.PodConditionType(mount.ConditionType()),
		Status: corev1.ConditionFalse,
	}

	if mount.Detach {
		condition.Reason = hotmount.ReasonReleased
		condition.Message = "The mount is detached and released"

		for _, key := range slices.Sorted(maps.Keys(p.record.Attachments)) {
			if slices.Contains(p.record.Attachments[key].Users, sig) {
				condition.Reason = hotmount.ReasonBusy
				condition.Message = p.busy[key]

				if condition.Message == "" {
					condition.Message = "The mount is being detached"
				}

				break
			}
		}

		return condition
	}

	if reason, ok := p.failed[sig]; ok {
		condition.Reason = hotmount.ReasonFailed
		condition.Message = reason

		return condition
	}

	keys := []string{nodestate.AttachmentKey(hotmount.RoleWorkspace, mount.Path)}
	if mount.SubPath != "" {
		keys = append(keys, nodestate.AttachmentKey(hotmount.RoleRoots, mount.Worktree))
	}

	attached := !slices.ContainsFunc(keys, func(key string) bool {
		a, ok := p.record.Attachments[key]

		return !ok || a.State != nodestate.StateAttached || !slices.Contains(a.Users, sig)
	})
	if attached {
		condition.Status = corev1.ConditionTrue
		condition.Reason = hotmount.ReasonAttached
		condition.Message = "The mount is attached"

		return condition
	}

	condition.Reason = hotmount.ReasonAttaching
	condition.Message = p.waiting[sig]

	if condition.Message == "" {
		condition.Message = "The mount is being attached"
	}

	return condition
}

// conditionPatch builds a strategic merge patch of the Pod status that sets
// the changed conditions of want and deletes the hot-mount conditions not in
// want. It returns nil when nothing changes, and the conditions that newly
// report ReasonFailed.
func conditionPatch(current, want []corev1.PodCondition, now metav1.Time) ([]byte, []corev1.PodCondition) {
	existing := make(map[corev1.PodConditionType]corev1.PodCondition)

	for _, condition := range current {
		if hotmount.IsConditionType(string(condition.Type)) {
			existing[condition.Type] = condition
		}
	}

	var (
		items  []any
		failed []corev1.PodCondition
	)

	for _, condition := range want {
		old, ok := existing[condition.Type]
		delete(existing, condition.Type)

		if ok && old.Status == condition.Status && old.Reason == condition.Reason && old.Message == condition.Message {
			continue
		}

		condition.LastTransitionTime = now
		if ok && old.Status == condition.Status {
			condition.LastTransitionTime = old.LastTransitionTime
		}

		if condition.Reason == hotmount.ReasonFailed {
			failed = append(failed, condition)
		}

		items = append(items, condition)
	}

	for _, conditionType := range slices.Sorted(maps.Keys(existing)) {
		items = append(items, map[string]string{
			"type":   string(conditionType),
			"$patch": "delete",
		})
	}

	if len(items) == 0 {
		return nil, nil
	}

	patch, err := json.Marshal(map[string]any{
		"status": map[string]any{
			"conditions": items,
		},
	})
	if err != nil {
		// A map of strings and PodConditions always encodes.
		panic(err)
	}

	return patch, failed
}
