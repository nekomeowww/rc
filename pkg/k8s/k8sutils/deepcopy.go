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

package k8sutils

import "github.com/samber/lo"

// DeepCopySlice returns a deep-copied slice for any Kubernetes value type whose
// pointer implements DeepCopy() *T (such as corev1.Toleration or
// corev1.PodResourceClaim).
func DeepCopySlice[T any, PT interface {
	*T
	DeepCopy() *T
}](in []T) []T {
	if len(in) == 0 {
		return nil
	}

	return lo.Map(in, func(item T, _ int) T {
		return *PT(&item).DeepCopy()
	})
}
