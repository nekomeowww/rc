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

package volumeclaim_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// eventSelectableFields builds the field set the API server matches an Event
// field selector against.
//
// Source: https://github.com/kubernetes/kubernetes/blob/v1.37.4/pkg/registry/core/event/strategy.go
// NOTICE: copied from ToSelectableFields in the source above, without the
// generic metadata fields, which no selector here uses.
func eventSelectableFields(ev *corev1.Event) fields.Set {
	return fields.Set{
		"metadata.name":                  ev.Name,
		"metadata.namespace":             ev.Namespace,
		"involvedObject.kind":            ev.InvolvedObject.Kind,
		"involvedObject.namespace":       ev.InvolvedObject.Namespace,
		"involvedObject.name":            ev.InvolvedObject.Name,
		"involvedObject.uid":             string(ev.InvolvedObject.UID),
		"involvedObject.apiVersion":      ev.InvolvedObject.APIVersion,
		"involvedObject.resourceVersion": ev.InvolvedObject.ResourceVersion,
		"involvedObject.fieldPath":       ev.InvolvedObject.FieldPath,
		"reason":                         ev.Reason,
		"reportingComponent":             ev.ReportingController,
		"source":                         ev.Source.Component,
		"type":                           ev.Type,
	}
}

const testOwnerName = "owner"

func newEvent(eventType, kind string) *corev1.Event {
	return &corev1.Event{
		Name:      "event",
		Namespace: testClaimNamespace,
		InvolvedObject: corev1.ObjectReference{
			Kind:      kind,
			Namespace: testClaimNamespace,
			Name:      testClaimName,
		},
		Type:   eventType,
		Reason: "ProvisioningFailed",
	}
}

func TestWarningEventCacheSelector(t *testing.T) {
	t.Parallel()

	selector := volumeclaim.WarningEventCacheSelector()

	t.Run("matches a Warning about a PVC", func(t *testing.T) {
		t.Parallel()

		assert.True(t, selector.Matches(eventSelectableFields(newEvent(corev1.EventTypeWarning, "PersistentVolumeClaim"))))
	})

	t.Run("rejects a Normal Event", func(t *testing.T) {
		t.Parallel()

		assert.False(t, selector.Matches(eventSelectableFields(newEvent(corev1.EventTypeNormal, "PersistentVolumeClaim"))))
	})

	t.Run("rejects a Warning about a Pod", func(t *testing.T) {
		t.Parallel()

		assert.False(t, selector.Matches(eventSelectableFields(newEvent(corev1.EventTypeWarning, "Pod"))))
	})
}

func TestWarningEvents(t *testing.T) {
	t.Parallel()

	predicate := volumeclaim.WarningEvents()

	t.Run("passes a Warning about a PVC", func(t *testing.T) {
		t.Parallel()

		ev := newEvent(corev1.EventTypeWarning, "PersistentVolumeClaim")
		assert.True(t, predicate.Create(event.CreateEvent{Object: ev}))
		assert.True(t, predicate.Update(event.UpdateEvent{ObjectOld: ev, ObjectNew: ev}))
	})

	t.Run("rejects a Normal Event", func(t *testing.T) {
		t.Parallel()

		assert.False(t, predicate.Create(event.CreateEvent{Object: newEvent(corev1.EventTypeNormal, "PersistentVolumeClaim")}))
	})

	t.Run("rejects a Warning about a Pod", func(t *testing.T) {
		t.Parallel()

		assert.False(t, predicate.Create(event.CreateEvent{Object: newEvent(corev1.EventTypeWarning, "Pod")}))
	})

	t.Run("rejects an object that is not an Event", func(t *testing.T) {
		t.Parallel()

		assert.False(t, predicate.Create(event.CreateEvent{Object: &corev1.PersistentVolumeClaim{}}))
	})
}

func TestEnqueueEventClaimController(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))

	workspaceKind := schema.GroupKind{Group: "workspaces.example.com", Kind: "Workspace"}

	newClaim := func(uid types.UID, apiVersion string) *corev1.PersistentVolumeClaim {
		return &corev1.PersistentVolumeClaim{
			Name:      testClaimName,
			Namespace: testClaimNamespace,
			UID:       uid,
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: apiVersion,
				Kind:       "Workspace",
				Name:       testOwnerName,
				UID:        "owner-uid",
				Controller: ptr.To(true),
			}},
		}
	}

	claimEvent := func(uid types.UID) *corev1.Event {
		ev := newEvent(corev1.EventTypeWarning, "PersistentVolumeClaim")
		ev.InvolvedObject.UID = uid

		return ev
	}

	t.Run("wakes the controller of the claim", func(t *testing.T) {
		t.Parallel()

		reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(newClaim("claim-uid", "workspaces.example.com/v1alpha1")).Build()

		requests := volumeclaim.EnqueueEventClaimController(reader, workspaceKind)(t.Context(), claimEvent("claim-uid"))
		assert.Equal(t, []reconcile.Request{{Namespace: testClaimNamespace, Name: testOwnerName}}, requests)
	})

	t.Run("wakes the controller when the Event records no claim UID", func(t *testing.T) {
		t.Parallel()

		reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(newClaim("claim-uid", "workspaces.example.com/v1alpha1")).Build()

		requests := volumeclaim.EnqueueEventClaimController(reader, workspaceKind)(t.Context(), claimEvent(""))
		assert.Equal(t, []reconcile.Request{{Namespace: testClaimNamespace, Name: testOwnerName}}, requests)
	})

	// ROOT CAUSE:
	//
	// The Workspace controller's Event mapper compared only the controller
	// reference's Kind with "Workspace" and ignored its API group, while the
	// WorkspaceEnvironment copy also compared the APIVersion. A claim that a
	// "Workspace" kind of another operator controls woke an rc Workspace of
	// the same name.
	//
	// The shared mapper compares the controller's GroupKind with the one the
	// caller passes, so both controllers ignore same-named kinds of other
	// groups.
	t.Run("ignores a claim controlled by a same-named kind in another group", func(t *testing.T) {
		t.Parallel()

		reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(newClaim("claim-uid", "other.example.org/v1")).Build()

		requests := volumeclaim.EnqueueEventClaimController(reader, workspaceKind)(t.Context(), claimEvent("claim-uid"))
		assert.Empty(t, requests)
	})

	t.Run("ignores an Event for a deleted claim", func(t *testing.T) {
		t.Parallel()

		reader := fake.NewClientBuilder().WithScheme(scheme).Build()

		requests := volumeclaim.EnqueueEventClaimController(reader, workspaceKind)(t.Context(), claimEvent("claim-uid"))
		assert.Empty(t, requests)
	})

	t.Run("ignores an Event for an earlier claim with the same name", func(t *testing.T) {
		t.Parallel()

		reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(newClaim("claim-uid-2", "workspaces.example.com/v1alpha1")).Build()

		requests := volumeclaim.EnqueueEventClaimController(reader, workspaceKind)(t.Context(), claimEvent("claim-uid-1"))
		assert.Empty(t, requests)
	})

	t.Run("ignores an object that is not an Event", func(t *testing.T) {
		t.Parallel()

		reader := fake.NewClientBuilder().WithScheme(scheme).Build()

		requests := volumeclaim.EnqueueEventClaimController(reader, workspaceKind)(t.Context(), newClaim("claim-uid", "workspaces.example.com/v1alpha1"))
		assert.Empty(t, requests)
	})
}

// ROOT CAUSE:
//
// WarningEventCacheSelector built its selector with fields.SelectorFromSet,
// which ranges over a map, so String() returned the two terms in either
// order. The Event cache integration test compares the fieldSelector query
// parameter with String() and failed on some runs.
//
// The selector now joins its terms with fields.AndSelectors in a fixed order.
func TestWarningEventCacheSelectorString(t *testing.T) {
	t.Parallel()

	t.Run("renders the same terms in the same order every time", func(t *testing.T) {
		t.Parallel()

		for range 50 {
			assert.Equal(t, "involvedObject.kind=PersistentVolumeClaim,type=Warning", volumeclaim.WarningEventCacheSelector().String())
		}
	})
}
