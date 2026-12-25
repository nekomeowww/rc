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

package runtimedefinition

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"golang.org/x/exp/collection/set"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// mergeScheduling combines the definition's Pod requirements with the
// workload's own by one rule per field (ADR 0016):
//
//   - nodeSelector: join the keys; the same key with different values is a
//     conflict.
//   - tolerations: join and remove duplicates; never a conflict.
//   - affinity: whoever sets it owns it; set on both sides is a conflict.
//   - hostUsers: whoever sets it owns it; different values on both sides is a
//     conflict.
//
// source names the definition side in conflict messages.
func mergeScheduling(w Workload, def runtimedef.PodRequirements, source string) (*runtimedef.PodRequirements, *Rejection) {
	own := w.Scheduling
	root := w.SchedulingPath
	if root == nil {
		root = field.NewPath("spec")
	}

	kind := w.Kind
	if kind == "" {
		kind = "the workload"
	}

	conflict := func(path *field.Path, ownValue, defValue string) *Rejection {
		return &Rejection{
			Reason:  ReasonSchedulingConflict,
			Path:    path,
			Message: fmt.Sprintf("%s sets %s and %s sets %s", kind, ownValue, source, defValue),
		}
	}

	merged := new(runtimedef.PodRequirements)

	for _, key := range slices.Sorted(maps.Keys(def.NodeSelector)) {
		ownValue, ok := own.NodeSelector[key]
		if ok && ownValue != def.NodeSelector[key] {
			return nil, conflict(root.Child("nodeSelector").Key(key), fmt.Sprintf("%q", ownValue), fmt.Sprintf("%q", def.NodeSelector[key]))
		}
	}

	if len(def.NodeSelector)+len(own.NodeSelector) > 0 {
		merged.NodeSelector = make(map[string]string, len(def.NodeSelector)+len(own.NodeSelector))
		maps.Copy(merged.NodeSelector, def.NodeSelector)
		maps.Copy(merged.NodeSelector, own.NodeSelector)
	}

	merged.Tolerations = uniqueTolerations(slices.Concat(def.Tolerations, own.Tolerations))

	switch {
	case own.Affinity != nil && def.Affinity != nil:
		return nil, conflict(root.Child("affinity"), compactJSON(own.Affinity), compactJSON(def.Affinity))
	case own.Affinity != nil:
		merged.Affinity = own.Affinity.DeepCopy()
	case def.Affinity != nil:
		merged.Affinity = def.Affinity.DeepCopy()
	}

	switch {
	case own.HostUsers != nil && def.HostUsers != nil && *own.HostUsers != *def.HostUsers:
		return nil, conflict(root.Child("hostUsers"), strconv.FormatBool(*own.HostUsers), strconv.FormatBool(*def.HostUsers))
	case own.HostUsers != nil:
		merged.HostUsers = ptr.To(*own.HostUsers)
	case def.HostUsers != nil:
		merged.HostUsers = ptr.To(*def.HostUsers)
	}

	if merged.HostUsers == nil && merged.NodeSelector == nil && merged.Affinity == nil && len(merged.Tolerations) == 0 {
		return nil, nil
	}

	return merged, nil
}

// compactJSON renders v for a conflict message.
func compactJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}

	return string(raw)
}

// uniqueTolerations keeps the first of equal tolerations, in order.
func uniqueTolerations(tolerations []corev1.Toleration) []corev1.Toleration {
	type key struct {
		corev1.Toleration

		seconds    int64
		hasSeconds bool
	}

	seen := make(set.Set[key], len(tolerations))
	out := make([]corev1.Toleration, 0, len(tolerations))

	for _, toleration := range tolerations {
		k := key{Toleration: toleration}
		k.TolerationSeconds = nil
		if toleration.TolerationSeconds != nil {
			k.seconds, k.hasSeconds = *toleration.TolerationSeconds, true
		}

		if seen.Contains(k) {
			continue
		}

		seen.Insert(k)

		out = append(out, *toleration.DeepCopy())
	}

	if len(out) == 0 {
		return nil
	}

	return out
}
