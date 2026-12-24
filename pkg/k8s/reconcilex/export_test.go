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

package reconcilex

import "sigs.k8s.io/controller-runtime/pkg/client"

// PendingExpectations returns how many expectations r holds, so a test can
// check that they do not outlive their timeout in memory.
func PendingExpectations[T client.Object](r *Reconciler[T]) int {
	r.exp.mu.Lock()
	defer r.exp.mu.Unlock()

	return len(r.exp.entries)
}
