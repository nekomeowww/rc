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

package managerconfig

import (
	"slices"

	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/pkg/cfval"
	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
)

// Origin identifies a manager input. The order is declared when publishing a snapshot.
type Origin string

const (
	Builtin     Origin = "builtin"
	Document    Origin = "document"
	Environment Origin = "environment"
	Explicit    Origin = "explicit"
)

// Sources returns assignments in low-to-high order for manager and domain default
// leaves. The defaults.rules list, each rollouts.<key> and rollouts.features.<name>
// are replaced atomically. Matching those rules is a separate per-target decision.
func (s *Snapshot) Sources(path string) []Origin {
	return slices.Clone(s.sources[path])
}

// Merge returns an independent configuration with supplied higher fields taking precedence.
func Merge(base, higher ManagerConfig) ManagerConfig {
	return resolveManagerConfig(cfval.Cascade(
		cfval.From(Builtin, base),
		cfval.From(Explicit, higher),
	))
}

// Claims replace the list. Requests and limits inherit independently per resource name.
func resolveResources[S any](layers cfval.Resolver[S, corev1.ResourceRequirements]) corev1.ResourceRequirements {
	var out corev1.ResourceRequirements
	layers.ForEach(func(resources corev1.ResourceRequirements, record func(string)) {
		if resources.Claims != nil {
			out.Claims = slices.Clone(resources.Claims)

			record("claims")
		}

		mergeResources(&out.Requests, resources.Requests, "requests.", record)
		mergeResources(&out.Limits, resources.Limits, "limits.", record)
	})

	return out
}

func mergeResources(dst *corev1.ResourceList, src corev1.ResourceList, prefix string, record func(string)) {
	if *dst == nil && src != nil {
		*dst = make(corev1.ResourceList, len(src))
	}

	for key, value := range src {
		(*dst)[key] = value.DeepCopy()
		record(prefix + string(key))
	}
}

func cloneObjects[T any, PT interface {
	*T
	DeepCopy() *T
}](v []T) []T {
	// An explicit empty list removes inherited entries.
	if len(v) == 0 {
		return slices.Clone(v)
	}

	return k8sutils.DeepCopySlice[T, PT](v)
}

func clonePtr[T any](value *T) *T {
	return cfval.PatchFromPtr(value).ToPtr()
}
