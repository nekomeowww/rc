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

package output

import (
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/util/duration"
)

// FormatAge renders the elapsed time between timestamp and now in a compact
// Kubernetes-style human duration (for example "5s", "3m", "36h", "4d"), or
// "-" when timestamp is zero.
func FormatAge(timestamp time.Time, now time.Time) string {
	if timestamp.IsZero() {
		return "-"
	}

	return duration.HumanDuration(now.Sub(timestamp))
}

// PtrOrDash returns "-" when ptr is nil, otherwise fmt.Sprint(*ptr).
func PtrOrDash[T any](ptr *T) string {
	if ptr == nil {
		return "-"
	}

	return fmt.Sprint(*ptr)
}
