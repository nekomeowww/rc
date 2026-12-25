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

package volumeclaim

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// WarningEventCacheSelector selects the Events a manager cache keeps: the
// Warning Events about a PersistentVolumeClaim. A provisioner that fails
// reports it only in such an Event and leaves the claim unchanged.
//
// Source: https://github.com/kubernetes/kubernetes/blob/v1.37.4/pkg/registry/core/event/strategy.go
// Reference: https://kubernetes.io/docs/concepts/overview/working-with-objects/field-selectors/
// NOTICE: the API server accepts involvedObject.kind and type as Event field
// selectors (ToSelectableFields in the source above).
func WarningEventCacheSelector() fields.Selector {
	// NOTICE: fields.SelectorFromSet ranges over a map, so its String() order
	// changes between calls. AndSelectors keeps the terms in this order.
	return fields.AndSelectors(
		fields.OneTermEqualSelector("involvedObject.kind", persistentVolumeClaimKind),
		fields.OneTermEqualSelector("type", corev1.EventTypeWarning),
	)
}

// WarningEvents passes the Warning Events about a PersistentVolumeClaim, the
// same Events WarningEventCacheSelector keeps.
func WarningEvents() predicate.Predicate {
	return predicate.NewPredicateFuncs(func(obj client.Object) bool {
		ev, ok := obj.(*corev1.Event)

		return ok && ev.Type == corev1.EventTypeWarning && ev.InvolvedObject.Kind == persistentVolumeClaimKind
	})
}

// EnqueueEventClaimController returns a mapper that wakes the controller of
// the claim an Event is about, when that controller has the kind owner.
// The mapper reads the claim through reader. It enqueues nothing when the
// claim is gone, when the Event names a different claim UID (an earlier
// claim with the same name), or when the claim's controller is another kind,
// including a kind with the same name in another API group.
func EnqueueEventClaimController(reader client.Reader, owner schema.GroupKind) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		ev, ok := obj.(*corev1.Event)
		if !ok {
			return nil
		}

		claim := new(corev1.PersistentVolumeClaim)

		err := reader.Get(ctx, client.ObjectKey{Namespace: ev.InvolvedObject.Namespace, Name: ev.InvolvedObject.Name}, claim)
		if err != nil {
			return nil
		}

		if ev.InvolvedObject.UID != "" && ev.InvolvedObject.UID != claim.UID {
			return nil
		}

		ref := metav1.GetControllerOf(claim)
		if ref == nil || schema.FromAPIVersionAndKind(ref.APIVersion, ref.Kind).GroupKind() != owner {
			return nil
		}

		return []reconcile.Request{{Namespace: claim.Namespace, Name: ref.Name}}
	}
}
