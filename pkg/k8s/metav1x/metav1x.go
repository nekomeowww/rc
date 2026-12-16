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

// Package metav1x provides thin convenience helpers over Kubernetes metav1
// types, delegating condition management to pkg/k8s/conditions.
package metav1x

import (
	"maps"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/pkg/k8s/conditions"
)

// NewControllerOwnerRef builds a standard controller OwnerReference with
// BlockOwnerDeletion enabled.
func NewControllerOwnerRef(owner metav1.Object, gvk schema.GroupVersionKind) metav1.OwnerReference {
	apiVersion, kind := gvk.ToAPIVersionAndKind()

	return metav1.OwnerReference{
		APIVersion:         apiVersion,
		Kind:               kind,
		Name:               owner.GetName(),
		UID:                owner.GetUID(),
		Controller:         ptr.To(true),
		BlockOwnerDeletion: ptr.To(true),
	}
}

// MergeStringMap merges maps left-to-right into a new map, returning nil when
// the merged result is empty.
func MergeStringMap(sources ...map[string]string) map[string]string {
	var out map[string]string

	for _, src := range sources {
		if len(src) == 0 {
			continue
		}

		if out == nil {
			out = make(map[string]string, len(src))
		}

		maps.Copy(out, src)
	}

	return out
}

// SetCondition updates or inserts a condition in list, delegating to pkg/k8s/conditions.
func SetCondition(
	list *[]metav1.Condition,
	generation int64,
	condType string,
	status metav1.ConditionStatus,
	reason string,
	message string,
) {
	conditions.Set(list, generation, condType, status, reason, message)
}

// FindCondition looks up a condition by type.
func FindCondition(list []metav1.Condition, condType string) *metav1.Condition {
	return meta.FindStatusCondition(list, condType)
}
