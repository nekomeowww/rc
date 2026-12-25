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
// NOTICE: an expectation that the cache never confirms expires after this
// long so the controller does not trust its own write forever. A created
// child that someone else deleted before the cache saw it does not wait for
// this: the next pass confirms the create with an uncached read.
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
	// pass is the serial of the pass that created written or last confirmed
	// it from the API server. That pass trusts it without a read.
	pass uint64
	// deleted is the UID this controller deleted, or empty.
	deleted types.UID
	at      time.Time
	// seq tells this entry from a later one for the same key, so a read
	// from the API server settles only the entry it was made for.
	seq uint64
}

// expectations remember the children this controller created, adopted, or
// deleted until the cache shows the write. Pass.Get and Pass.List read
// through them, so a pass that starts before the informer catches up
// neither creates a child twice, nor claims a second one, nor deletes one
// twice. A create stays trusted without a read only in the pass that made
// it; a later pass that still misses it in the cache reads it from the API
// server (see unconfirmedCreate).
type expectations struct {
	mu      sync.Mutex
	entries map[expectationKey]expectation
	seq     uint64
}

func (e *expectations) expectCreate(k expectationKey, obj client.Object, pass uint64, now time.Time) {
	written, _ := obj.DeepCopyObject().(client.Object)
	e.put(k, expectation{
		written: written,
		pass:    pass,
		at:      now,
	})
}

// unconfirmedCreate reports whether k holds a create, made by a pass other
// than pass, that the cache did not show (cached is nil) and that has not
// expired. Only an uncached read can tell such a child from one someone else
// deleted before the cache saw it. It also returns the entry's seq for
// confirmCreate.
func (e *expectations) unconfirmedCreate(k expectationKey, cached client.Object, pass uint64, now time.Time) (uint64, bool) {
	if cached != nil {
		return 0, false
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	exp, ok := e.entries[k]

	return exp.seq, ok && exp.written != nil && exp.replaced == "" && exp.pass != pass && now.Sub(exp.at) <= expectationTimeout
}

// current returns the seq of the entry k holds now, or 0, for a
// confirmCreate after an uncached read.
func (e *expectations) current(k expectationKey) uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()

	return e.entries[k].seq
}

// confirmCreate records that pass read the created or adopted child at k
// from the API server, so the rest of pass trusts that copy while the cache
// still lags. A nil live child is gone, and the expectation is dropped. A
// delete expectation is kept as it is for a live child.
//
// seq names the entry the read was made for. The read is network I/O
// without the lock, so another pass may have replaced the entry meanwhile,
// for example with a delete; such a newer entry is left alone.
func (e *expectations) confirmCreate(k expectationKey, seq uint64, live client.Object, pass uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()

	exp, ok := e.entries[k]
	if !ok || exp.seq != seq {
		return
	}

	if live == nil {
		delete(e.entries, k)
		return
	}

	if exp.written == nil {
		return
	}

	exp.written, _ = live.DeepCopyObject().(client.Object)
	exp.pass = pass
	e.entries[k] = exp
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
		e.entries = make(map[expectationKey]expectation)
	}

	// A pass drops an expectation when it reads the key again, but a child
	// whose parent is gone may never be read again. Dropping every expired
	// entry here bounds memory to the writes of the last timeout window.
	for key, old := range e.entries {
		if exp.at.Sub(old.at) > expectationTimeout {
			delete(e.entries, key)
		}
	}

	e.seq++
	exp.seq = e.seq
	e.entries[k] = exp
}

func (e *expectations) forget(k expectationKey) {
	e.mu.Lock()
	defer e.mu.Unlock()

	delete(e.entries, k)
}

// pending returns the object keys of kind gvk that still have an
// expectation and that keep accepts, so a List can read them through
// overlay. keep sees the child as this controller wrote it, or nil for a
// delete; it must not modify it.
func (e *expectations) pending(gvk schema.GroupVersionKind, keep func(key client.ObjectKey, written client.Object) bool) []client.ObjectKey {
	e.mu.Lock()
	defer e.mu.Unlock()

	var keys []client.ObjectKey

	for k, exp := range e.entries {
		if k.gvk == gvk && keep(k.key, exp.written) {
			keys = append(keys, k.key)
		}
	}

	return keys
}

// hasPending reports whether any expectation of kind gvk is pending.
func (e *expectations) hasPending(gvk schema.GroupVersionKind) bool {
	e.mu.Lock()
	defer e.mu.Unlock()

	for k := range e.entries {
		if k.gvk == gvk {
			return true
		}
	}

	return false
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
