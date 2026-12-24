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

package runtimedefinitionctrl

import (
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
)

// ResolverInputChanged passes the RuntimeDefinition events that can change
// how a workload resolves its runtime: create, delete, a spec change, and a
// change to the Accepted condition (its status, observed generation, reason,
// or message). Controllers of workloads that resolve RuntimeDefinitions use
// it on their RuntimeDefinition watch.
//
// NOTICE: predicate.GenerationChangedPredicate alone is not enough. A new or
// edited definition becomes a candidate only when this controller writes
// Accepted=True, which is a status-only update with no generation change.
func ResolverInputChanged() predicate.Predicate {
	return predicate.Or[client.Object](
		predicate.GenerationChangedPredicate{},
		predicate.Funcs{UpdateFunc: func(e event.UpdateEvent) bool {
			return acceptedOf(e.ObjectOld) != acceptedOf(e.ObjectNew)
		}},
	)
}

// acceptance is the part of the Accepted condition the resolver reads.
type acceptance struct {
	found              bool
	status             metav1.ConditionStatus
	observedGeneration int64
	reason             string
	message            string
}

func acceptedOf(obj client.Object) acceptance {
	def, ok := obj.(*configsv1alpha1.RuntimeDefinition)
	if !ok {
		return acceptance{}
	}

	cond := meta.FindStatusCondition(def.Status.Conditions, configsv1alpha1.RuntimeDefinitionConditionAccepted)
	if cond == nil {
		return acceptance{}
	}

	return acceptance{
		found:              true,
		status:             cond.Status,
		observedGeneration: cond.ObservedGeneration,
		reason:             cond.Reason,
		message:            cond.Message,
	}
}
