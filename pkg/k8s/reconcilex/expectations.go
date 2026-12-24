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
	// created is a copy of the object this controller created, or nil.
	created client.Object
	// pass is the serial of the pass that created or last confirmed
	// created. That pass trusts its own write without a read.
	pass uint64
	// deleted is the UID this controller deleted, or empty.
	deleted types.UID
	at      time.Time
}

// expectations remember the children this controller created or deleted
// until the cache shows the write. Pass.Get reads through them, so a pass
// that starts before the informer catches up neither creates a child twice
// nor deletes it twice. A create stays trusted without a read only in the
// pass that made it; a later pass that still misses it in the cache reads
// it from the API server (see unconfirmedCreate).
type expectations struct {
	mu      sync.Mutex
	entries map[expectationKey]expectation
}

func (e *expectations) expectCreate(k expectationKey, obj client.Object, pass uint64, now time.Time) {
	created, _ := obj.DeepCopyObject().(client.Object)
	e.put(k, expectation{
		created: created,
		pass:    pass,
		at:      now,
	})
}

// unconfirmedCreate reports whether k holds a create, made by a pass other
// than pass, that the cache did not show (cached is nil) and that has not
// expired. Only an uncached read can tell such a child from one someone else
// deleted before the cache saw it.
func (e *expectations) unconfirmedCreate(k expectationKey, cached client.Object, pass uint64, now time.Time) bool {
	if cached != nil {
		return false
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	exp, ok := e.entries[k]

	return ok && exp.created != nil && exp.pass != pass && now.Sub(exp.at) <= expectationTimeout
}

// confirmCreate records that pass read the created child at k from the API
// server, so the rest of pass trusts that copy while the cache still lags. A
// nil live child is gone, and the expectation is dropped.
func (e *expectations) confirmCreate(k expectationKey, live client.Object, pass uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()

	exp, ok := e.entries[k]
	if !ok {
		return
	}

	if live == nil {
		delete(e.entries, k)
		return
	}

	exp.created, _ = live.DeepCopyObject().(client.Object)
	exp.pass = pass
	e.entries[k] = exp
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
	case exp.created != nil && cached == nil:
		created, _ := exp.created.DeepCopyObject().(client.Object)
		return created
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
