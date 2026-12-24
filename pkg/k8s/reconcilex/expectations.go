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

import (
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Source: https://github.com/kubernetes/kubernetes/blob/v1.33.0/pkg/controller/controller_utils.go#L60-L70
// Reference: ExpectationsTimeout of the Kubernetes controller manager.
// NOTICE: an expectation that the cache never confirms, for example because
// someone deleted a created child before the informer saw it, expires after
// this long so the controller does not trust its own write forever.
const expectationTimeout = 5 * time.Minute

type expectationKey struct {
	gvk schema.GroupVersionKind
	key client.ObjectKey
}

type expectation struct {
	// written is a copy of the object as this controller last wrote it, by
	// a create or an adoption, or nil.
	written client.Object
	// replaced is the resourceVersion an adoption wrote past. It is empty
	// for a create: then any cached copy confirms the write.
	replaced string
	// deleted is the UID this controller deleted, or empty.
	deleted types.UID
	at      time.Time
}

// expectations remember the children this controller created, adopted, or
// deleted until the cache shows the write. Pass.Get and Pass.List read
// through them, so a pass that starts before the informer catches up
// neither creates a child twice, nor claims a second one, nor deletes one
// twice.
type expectations struct {
	mu      sync.Mutex
	entries map[expectationKey]expectation
}

func (e *expectations) expectCreate(k expectationKey, obj client.Object, now time.Time) {
	written, _ := obj.DeepCopyObject().(client.Object)
	e.put(k, expectation{
		written: written,
		at:      now,
	})
}

// expectAdopt remembers obj as this controller wrote it over the
// resourceVersion replaced.
func (e *expectations) expectAdopt(k expectationKey, obj client.Object, replaced string, now time.Time) {
	written, _ := obj.DeepCopyObject().(client.Object)
	e.put(k, expectation{
		written:  written,
		replaced: replaced,
		at:       now,
	})
}

func (e *expectations) expectDelete(k expectationKey, uid types.UID, now time.Time) {
	e.put(k, expectation{
		deleted: uid,
		at:      now,
	})
}

func (e *expectations) put(k expectationKey, exp expectation) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.entries == nil {
		e.entries = map[expectationKey]expectation{}
	}

	e.entries[k] = exp
}

func (e *expectations) forget(k expectationKey) {
	e.mu.Lock()
	defer e.mu.Unlock()

	delete(e.entries, k)
}

// pending returns the object keys of kind gvk that still have an
// expectation, so a List can read them through overlay.
func (e *expectations) pending(gvk schema.GroupVersionKind) []client.ObjectKey {
	e.mu.Lock()
	defer e.mu.Unlock()

	var keys []client.ObjectKey

	for k := range e.entries {
		if k.gvk == gvk {
			keys = append(keys, k.key)
		}
	}

	return keys
}

// isDeleting reports whether this controller already deleted uid at k and
// the cache has not shown it yet.
func (e *expectations) isDeleting(k expectationKey, uid types.UID, now time.Time) bool {
	e.mu.Lock()
	defer e.mu.Unlock()

	exp, ok := e.entries[k]

	return ok && exp.deleted != "" && exp.deleted == uid && now.Sub(exp.at) <= expectationTimeout
}

// overlay returns what the controller should believe about k, given what the
// cache shows (nil when absent). It drops the expectation once the cache
// confirms the write or the expectation expires.
//
//   - A created child the cache does not show yet is returned as created.
//   - An adopted child the cache still shows at the replaced
//     resourceVersion is returned as adopted.
//   - A deleted child the cache still shows is returned marked as
//     terminating, so the phase waits instead of deleting it again or
//     creating a replacement next to it.
func (e *expectations) overlay(k expectationKey, cached client.Object, now time.Time) client.Object {
	e.mu.Lock()
	defer e.mu.Unlock()

	exp, ok := e.entries[k]
	if !ok {
		return cached
	}

	if now.Sub(exp.at) > expectationTimeout {
		delete(e.entries, k)
		return cached
	}

	switch {
	case exp.written != nil && exp.replaced == "" && cached == nil,
		exp.written != nil && exp.replaced != "" && cached != nil && cached.GetResourceVersion() == exp.replaced:
		written, _ := exp.written.DeepCopyObject().(client.Object)
		return written
	case exp.deleted != "" && cached != nil && cached.GetUID() == exp.deleted:
		if cached.GetDeletionTimestamp() == nil {
			at := metav1.NewTime(exp.at)
			cached.SetDeletionTimestamp(&at)
		}

		return cached
	default:
		delete(e.entries, k)
		return cached
	}
}
