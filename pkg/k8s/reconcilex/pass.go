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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"golang.org/x/exp/collection/set"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// Object is a pointer to a Kubernetes object struct, such as *corev1.Pod for
// T = corev1.Pod. The pointer constraint lets Pass.Get return nil for an
// object that does not exist.
type Object[T any] interface {
	*T
	client.Object
}

// ObjectList is a pointer to a Kubernetes list struct, such as
// *corev1.PodList.
type ObjectList[T any] interface {
	*T
	client.ObjectList
}

type pendingEvent struct {
	related   client.Object
	eventType string
	reason    string
	action    string
	message   string
}

// Pass is one reconcile pass over one object. It carries the request context,
// the object as fetched from the cache, the pass clock, and typed Kubernetes
// access that reads this controller's own writes.
//
// Phases change status by mutating Object() in memory. The runner writes the
// status once, at the end of the pass. Changes to metadata or spec go through
// PatchObject; the runner rejects any other change to them.
type Pass[T client.Object] struct {
	context.Context

	kube     *Kube
	exp      *expectations
	recorder events.EventRecorder
	// hooks is nil when the Reconciler has none.
	hooks *hookSet

	obj T
	// read is the object as the pass read it. Unlike before, writes of the
	// pass never replace it.
	read       T
	before     T
	generation int64
	now        time.Time
	// serial tells this pass from the earlier passes of the Reconciler, so
	// expectations know which writes this pass made itself.
	serial uint64

	requeueAt  time.Time
	events     []pendingEvent
	superseded []string

	// observing names the phase whose Observe or Blocked step runs now, and
	// is empty while no such step runs. The write methods fail while it is
	// set.
	observing string

	// checkOwnership fails, and undoes, a change the running phase made to
	// a condition another phase owns. It is nil outside a phase.
	checkOwnership func() error

	// What the hooks report about the pass.
	apiCalls      int
	statusWritten bool
	conflict      bool
	outcome       Outcome
}

// NewPass returns a Pass over obj that no Reconciler runs, so a test can call
// the steps of a phase Handler directly. obj is the object as the pass read
// it; the steps change it in memory. Reads and writes go through kube, and
// the Pass reads its own writes as a Reconciler pass does, for as long as it
// lives.
//
// Nothing ends the Pass: it writes no status, emits no Event, and runs no
// hook. NewPass reads WithClock for Pass.Now and ignores the other options.
// Use reconcilextest.NewPass in tests instead of calling NewPass directly.
func NewPass[T client.Object](ctx context.Context, kube *Kube, obj T, opts ...Option) (*Pass[T], error) {
	if kube == nil || kube.cached == nil {
		return nil, errors.New("new pass: Kube has no client")
	}

	before, ok := obj.DeepCopyObject().(T)
	if !ok {
		return nil, fmt.Errorf("deep copy %T for pass", obj)
	}

	var cfg options
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	return &Pass[T]{
		Context:    ctx,
		kube:       kube,
		exp:        new(expectations),
		obj:        obj,
		read:       before,
		before:     before,
		generation: obj.GetGeneration(),
		now:        ClockOrReal(cfg.clock).Now(),
		serial:     1,
		outcome:    OutcomeSkipped,
	}, nil
}

// endOnConflict marks a pass that a conflict ended before it derived Ready.
func (p *Pass[T]) endOnConflict() {
	p.conflict = true
	p.outcome = OutcomeUnknown
}

// Object returns the reconciled object. Mutate its status in place.
func (p *Pass[T]) Object() T {
	return p.obj
}

// Key returns the namespace and name of the reconciled object.
func (p *Pass[T]) Key() client.ObjectKey {
	return client.ObjectKeyFromObject(p.obj)
}

// Generation returns the generation the pass observes. Conditions set in this
// pass carry it as their observedGeneration.
func (p *Pass[T]) Generation() int64 {
	return p.generation
}

// Now returns the time the pass started. It does not move during the pass,
// so every phase sees the same deadlines.
func (p *Pass[T]) Now() time.Time {
	return p.now
}

// Kube returns the controller's Kubernetes handle, for reads that Pass does
// not cover. Writes made through it bypass expectations.
func (p *Pass[T]) Kube() *Kube {
	return p.kube
}

// RequeueAt asks for another pass at deadline. It does not stop the pass, and
// the earliest deadline wins. A deadline that is not after Now is ignored: a
// phase acts on a deadline that has passed instead of waiting for it.
//
// Use it only for a real deadline, such as an idle timeout or a grace period,
// or for a system that cannot be watched, and put a NOTICE: comment at the
// call that names which one. Wait for everything else with a watch.
func (p *Pass[T]) RequeueAt(deadline time.Time) {
	if !deadline.After(p.now) {
		return
	}

	if p.requeueAt.IsZero() || deadline.Before(p.requeueAt) {
		p.requeueAt = deadline
	}
}

// Eventf queues an Event about the reconciled object, and about related when
// it is not nil. Queued Events are emitted after the status write succeeds or
// when status did not change, and dropped when the write fails or conflicts,
// so an Event never describes a decision that was not recorded.
func (p *Pass[T]) Eventf(related client.Object, eventType, reason, action, note string, args ...any) {
	p.events = append(p.events, pendingEvent{
		related:   related,
		eventType: eventType,
		reason:    reason,
		action:    action,
		message:   fmt.Sprintf(note, args...),
	})
}

// Get reads key from the cache and returns nil when it does not exist. It
// reads this controller's own writes: a child created by Create in this pass
// that the cache does not show yet is returned as created, and a child
// deleted by Delete that the cache still shows is returned with a deletion
// timestamp.
//
// A child an earlier pass created that the cache still does not show is
// read once from the API server: someone else may have deleted it before
// the cache saw it. That read happens only while the cache lags a create.
func (p *Pass[T]) Get[U any, P Object[U]](key client.ObjectKey) (P, error) {
	obj := P(new(U))

	expKey, err := p.expectationKey(obj, key)
	if err != nil {
		return nil, err
	}

	var cached client.Object

	err = p.kube.cached.Get(p, key, obj)

	switch {
	case err == nil:
		cached = obj
	case !apierrors.IsNotFound(err):
		return nil, fmt.Errorf("get cached %T %s: %w", obj, key, err)
	}

	if seq, unconfirmed := p.exp.unconfirmedCreate(expKey, cached, p.serial, p.now); unconfirmed {
		return p.confirmCreate(expKey, seq, key, obj)
	}

	seen, ok := p.exp.overlay(expKey, cached, p.now).(P)
	if !ok {
		return nil, nil
	}

	return seen, nil
}

// confirmCreate reads a created child the cache does not show from the API
// server into obj, and records what it found.
func (p *Pass[T]) confirmCreate[P client.Object](expKey expectationKey, seq uint64, key client.ObjectKey, obj P) (P, error) {
	var zero P

	p.apiCalls++

	err := p.kube.live.Get(p, key, obj)
	if err != nil {
		if apierrors.IsNotFound(err) {
			p.exp.confirmCreate(expKey, seq, nil, p.serial)
			return zero, nil
		}

		return zero, fmt.Errorf("confirm created %T %s: %w", obj, key, err)
	}

	p.exp.confirmCreate(expKey, seq, obj, p.serial)

	return obj, nil
}

// confirmListedCreate reads a created child that neither the list nor the
// cache shows from the API server, and records what it found. It returns nil
// when the child is gone.
func (p *Pass[T]) confirmListedCreate(expKey expectationKey, seq uint64) (client.Object, error) {
	created, err := p.kube.scheme.New(expKey.gvk)
	if err != nil {
		return nil, fmt.Errorf("new %s: %w", expKey.gvk, err)
	}

	obj, ok := created.(client.Object)
	if !ok {
		return nil, fmt.Errorf("%s is not a client.Object", expKey.gvk)
	}

	confirmed, err := p.confirmCreate(expKey, seq, expKey.key, obj)
	if err != nil || confirmed == nil {
		return nil, err
	}

	return confirmed, nil
}

// GetLive reads key from the API server, uncached, and returns nil when it
// does not exist. A child this controller created or adopted stays expected
// until the cache shows it, so a cached read after GetLive still finds it.
// Use it only right before an irreversible act, such as confirming that no
// Pod exists before creating one that mounts a ReadWriteOnce volume, and say
// so in a NOTICE: comment.
//
// Live means uncached: the read goes to the API server through the reader that
// controller-runtime calls the API reader (mgr.GetAPIReader()). Pass that
// reader with WithLiveReader; without it, live reads use the cache.
func (p *Pass[T]) GetLive[U any, P Object[U]](key client.ObjectKey) (P, error) {
	obj := P(new(U))

	expKey, err := p.expectationKey(obj, key)
	if err != nil {
		return nil, err
	}

	seq := p.exp.current(expKey)

	p.apiCalls++

	err = p.kube.live.Get(p, key, obj)
	if err != nil {
		if apierrors.IsNotFound(err) {
			p.exp.confirmCreate(expKey, seq, nil, p.serial)
			return nil, nil
		}

		return nil, fmt.Errorf("get live %T %s: %w", obj, key, err)
	}

	// The API server holds the child, but the cache may still lag it, so a
	// created or adopted child stays expected, now as the server holds it.
	p.exp.confirmCreate(expKey, seq, obj, p.serial)

	return obj, nil
}

// List lists objects from the cache and reads this controller's own writes,
// as Get does: a child it created or adopted that the cache does not show
// yet is in the list when it matches the namespace and label selector, and a
// child it deleted is in the list with a deletion timestamp. A count of
// children taken from List therefore never misses a create the cache lags,
// so a scale-up does not create the same replica twice.
//
// NOTICE: a field selector cannot be evaluated outside the cache index, so
// with one List does not add a created or adopted child the cache lacks. It
// still replaces and marks the children the cache returned.
func (p *Pass[T]) List[U any, P ObjectList[U]](opts ...client.ListOption) (P, error) {
	list := P(new(U))

	err := p.kube.cached.List(p, list, opts...)
	if err != nil {
		return nil, fmt.Errorf("list cached %T: %w", list, err)
	}

	err = p.overlayList(list, opts)
	if err != nil {
		return nil, fmt.Errorf("list cached %T: %w", list, err)
	}

	return list, nil
}

// overlayList applies the pending expectations of the list's item kind to
// list. An expected child that is not in the list is read from the cache by
// key, which tells a cache that lags the write from a child that no longer
// matches the selector.
func (p *Pass[T]) overlayList(list client.ObjectList, opts []client.ListOption) error {
	listGVK, err := apiutil.GVKForObject(list, p.kube.scheme)
	if err != nil {
		return fmt.Errorf("resolve kind of %T: %w", list, err)
	}

	itemGVK := listGVK.GroupVersion().WithKind(strings.TrimSuffix(listGVK.Kind, "List"))
	if !p.exp.hasPending(itemGVK) {
		return nil
	}

	items, err := apimeta.ExtractList(list)
	if err != nil {
		return fmt.Errorf("extract items: %w", err)
	}

	var listOpts client.ListOptions
	listOpts.ApplyOptions(opts)

	listed := make(set.Set[client.ObjectKey], len(items))
	for _, item := range items {
		if obj, ok := item.(client.Object); ok {
			listed.Insert(client.ObjectKeyFromObject(obj))
		}
	}

	// Expectations are shared by every parent of this controller. Read only
	// the ones this list can show, so a pass makes no read for the children
	// of another parent.
	keys := p.exp.pending(itemGVK, func(key client.ObjectKey, written client.Object) bool {
		if listed.Contains(key) {
			return true
		}

		if listOpts.Namespace != "" && key.Namespace != listOpts.Namespace {
			return false
		}

		return written == nil || listMatches(&listOpts, written)
	})
	if len(keys) == 0 {
		return nil
	}

	canAdd := listOpts.FieldSelector == nil || listOpts.FieldSelector.Empty()
	changed := false

	for _, key := range keys {
		index := slices.IndexFunc(items, func(item runtime.Object) bool {
			obj, ok := item.(client.Object)
			return ok && client.ObjectKeyFromObject(obj) == key
		})

		cached, err := p.cachedItem(itemGVK, key, items, index)
		if err != nil {
			return err
		}

		expKey := expectationKey{gvk: itemGVK, key: key}

		var seen client.Object
		if seq, unconfirmed := p.exp.unconfirmedCreate(expKey, cached, p.serial, p.now); unconfirmed {
			seen, err = p.confirmListedCreate(expKey, seq)
			if err != nil {
				return err
			}
		} else {
			seen = p.exp.overlay(expKey, cached, p.now)
		}

		if seen == cached && index >= 0 {
			// Unchanged, or marked as terminating in place.
			continue
		}

		changed = true

		if index >= 0 {
			items = slices.Delete(items, index, index+1)
		}

		if seen != nil && listMatches(&listOpts, seen) && (index >= 0 || canAdd) {
			items = append(items, seen)
		}
	}

	if !changed {
		return nil
	}

	err = apimeta.SetList(list, items)
	if err != nil {
		return fmt.Errorf("set items: %w", err)
	}

	return nil
}

// cachedItem returns the cached copy of key: the list item at index, or a
// cached Get when the list does not hold it. It returns nil when the cache
// has no such object.
func (p *Pass[T]) cachedItem(gvk schema.GroupVersionKind, key client.ObjectKey, items []runtime.Object, index int) (client.Object, error) {
	if index >= 0 {
		obj, _ := items[index].(client.Object)
		return obj, nil
	}

	raw, err := p.kube.scheme.New(gvk)
	if err != nil {
		return nil, fmt.Errorf("new %s: %w", gvk, err)
	}

	obj, ok := raw.(client.Object)
	if !ok {
		return nil, fmt.Errorf("%s is not a client.Object", gvk)
	}

	err = p.kube.cached.Get(p, key, obj)

	switch {
	case err == nil:
		return obj, nil
	case apierrors.IsNotFound(err):
		return nil, nil
	default:
		return nil, fmt.Errorf("get cached %s %s: %w", gvk.Kind, key, err)
	}
}

// listMatches reports whether obj passes the namespace and label selector of
// opts.
func listMatches(opts *client.ListOptions, obj client.Object) bool {
	if opts.Namespace != "" && obj.GetNamespace() != opts.Namespace {
		return false
	}

	return opts.LabelSelector == nil || opts.LabelSelector.Matches(labels.Set(obj.GetLabels()))
}

// ListLive lists objects from the API server, uncached. The same rule as
// GetLive applies.
func (p *Pass[T]) ListLive[U any, P ObjectList[U]](opts ...client.ListOption) (P, error) {
	list := P(new(U))

	p.apiCalls++

	err := p.kube.live.List(p, list, opts...)
	if err != nil {
		return nil, fmt.Errorf("list live %T: %w", list, err)
	}

	return list, nil
}

// Create creates child with the reconciled object as its controller owner and
// remembers it until the cache shows it.
//
// TODO: children that cannot carry an owner reference (cluster-scoped
// children of a namespaced object) have no Create variant yet. Add one when
// the first controller on this model needs it.
func (p *Pass[T]) Create(child client.Object) error {
	err := p.checkWritable("create")
	if err != nil {
		return err
	}

	expKey, err := p.expectationKey(child, client.ObjectKeyFromObject(child))
	if err != nil {
		return err
	}

	err = controllerutil.SetControllerReference(p.obj, child, p.kube.scheme)
	if err != nil {
		return fmt.Errorf("create %T %s: set controller reference: %w", child, client.ObjectKeyFromObject(child), err)
	}

	p.apiCalls++

	err = p.kube.cached.Create(p, child)
	if err != nil {
		return fmt.Errorf("create %T %s: %w", child, client.ObjectKeyFromObject(child), err)
	}

	expKey.key = client.ObjectKeyFromObject(child)
	p.exp.expectCreate(expKey, child, p.serial, p.now)

	return nil
}

// Delete deletes child, preconditioned on its UID so a replacement with the
// same name is never deleted, and remembers it until the cache shows it
// gone. A second Delete of the same child before then makes no API call. A
// child that is already gone is not an error.
//
// A child without a UID is deleted without a precondition and is not
// remembered, so a second Delete of it calls the API server again.
//
// Check that the reconciled object controls child (metav1.IsControlledBy)
// before deleting a child found by name.
func (p *Pass[T]) Delete(child client.Object) error {
	err := p.checkWritable("delete")
	if err != nil {
		return err
	}

	key := client.ObjectKeyFromObject(child)

	expKey, err := p.expectationKey(child, key)
	if err != nil {
		return err
	}

	uid := child.GetUID()
	if uid != "" && p.exp.isDeleting(expKey, uid, p.now) {
		return nil
	}

	var opts []client.DeleteOption
	if uid != "" {
		opts = append(opts, client.Preconditions{UID: &uid})
	}

	p.apiCalls++

	err = p.kube.cached.Delete(p, child, opts...)
	if err != nil {
		if apierrors.IsNotFound(err) {
			p.exp.forget(expKey)
			return nil
		}

		return fmt.Errorf("delete %T %s: %w", child, key, err)
	}

	if uid != "" {
		p.exp.expectDelete(expKey, uid, p.now)
	}

	return nil
}

// Adopt makes the reconciled object the controller of child, which another
// owner made. It replaces the owner references of child with one controller
// reference to the reconciled object, applies mutate (for example a state
// label), and updates child with an optimistic lock on the resourceVersion
// the pass read. Until the cache shows the update, Get and List return child
// as adopted, so the next pass does not claim a second one.
//
// A conflict means someone else wrote child first, such as a competing
// claim; check apierrors.IsConflict and try the next candidate. child holds
// the adopted object after a successful call.
//
// Adopt takes a child from another owner. This is not upstream adoption: a
// Kubernetes controller adopts only orphans that match its selector and never
// takes an object that another controller owns. Adopt removes every owner
// reference of child, also those that are not the controller, and writes the
// child with an Update.
//
// NOTICE: the update is the write-ahead record of a claim. The owner
// reference and labels it writes let a pass that crashed right after it
// find the child again, so no status write has to come first.
func (p *Pass[T]) Adopt[U any, P Object[U]](child P, mutate func(P)) error {
	err := p.checkWritable("adopt")
	if err != nil {
		return err
	}

	key := client.ObjectKeyFromObject(child)

	replaced := child.GetResourceVersion()
	if replaced == "" {
		return fmt.Errorf("adopt %T %s: the child has no resourceVersion to lock on", child, key)
	}

	expKey, err := p.expectationKey(child, key)
	if err != nil {
		return err
	}

	child.SetOwnerReferences(nil)

	err = controllerutil.SetControllerReference(p.obj, child, p.kube.scheme)
	if err != nil {
		return fmt.Errorf("adopt %T %s: set controller reference: %w", child, key, err)
	}

	if mutate != nil {
		mutate(child)
	}

	p.apiCalls++

	err = p.kube.cached.Update(p, child)
	if err != nil {
		return fmt.Errorf("adopt %T %s: %w", child, key, err)
	}

	p.exp.expectAdopt(expKey, child, replaced, p.now)

	return nil
}

// DeleteUnchanged deletes child as Delete does, preconditioned also on the
// resourceVersion the pass read. Use it for a child another controller can
// take over, such as a warm Pod that a Workspace can claim: a claim between
// the read and the delete makes the delete fail instead of removing the
// claimed child.
//
// It reports whether child is gone or going: true after the delete, when this
// controller already deleted it, or when it does not exist; false, with no
// error, when child changed since the pass read it. A child without a
// resourceVersion always counts as changed, so it is never deleted.
func (p *Pass[T]) DeleteUnchanged(child client.Object) (bool, error) {
	err := p.checkWritable("delete unchanged")
	if err != nil {
		return false, err
	}

	key := client.ObjectKeyFromObject(child)

	expKey, err := p.expectationKey(child, key)
	if err != nil {
		return false, err
	}

	uid := child.GetUID()
	if uid != "" && p.exp.isDeleting(expKey, uid, p.now) {
		return true, nil
	}

	rv := child.GetResourceVersion()
	precondition := client.Preconditions{ResourceVersion: &rv}

	if uid != "" {
		precondition.UID = &uid
	}

	p.apiCalls++

	err = p.kube.cached.Delete(p, child, precondition)

	switch {
	case err == nil:
	case apierrors.IsNotFound(err):
		p.exp.forget(expKey)
		return true, nil
	case apierrors.IsConflict(err):
		return false, nil
	default:
		return false, fmt.Errorf("delete %T %s: %w", child, key, err)
	}

	if uid != "" {
		p.exp.expectDelete(expKey, uid, p.now)
	}

	return true, nil
}

// Apply makes the cluster hold desired, a child of the reconciled object,
// and returns the child as the cluster now holds it. When actual is nil, it
// creates desired. Otherwise it merges the labels and annotations of desired
// into a copy of actual, sets the controller owner, and patches only when the
// copy differs. It fails when another controller owns actual.
//
// Apply is not server-side apply. It sends no apply configuration and no field
// manager. It syncs only the labels, annotations, and controller owner of an
// existing child, and never its spec. It adds and overwrites labels and
// annotations but never removes one.
//
// NOTICE: Apply never syncs spec. A change to the spec of a child, such as a
// Pod's containers, is a replace protocol that the phase runs on purpose.
//
// REVIEW: the patch path records no expectation, unlike Create. While the
// cache lags the patch, the next pass reads the copy from before it, sends a
// patch locked on that stale resourceVersion, and fails with a conflict that
// backs off. Decide whether the patch should be expected like an adoption.
func (p *Pass[T]) Apply[U any, P Object[U]](actual, desired P) (P, error) {
	err := p.checkWritable("apply")
	if err != nil {
		return nil, err
	}

	if actual == nil {
		err := p.Create(desired)
		if err != nil {
			return nil, err
		}

		return desired, nil
	}

	next, ok := actual.DeepCopyObject().(P)
	if !ok {
		return nil, fmt.Errorf("deep copy %T for apply", actual)
	}

	next.SetLabels(mergeStrings(next.GetLabels(), desired.GetLabels()))
	next.SetAnnotations(mergeStrings(next.GetAnnotations(), desired.GetAnnotations()))

	err = controllerutil.SetControllerReference(p.obj, next, p.kube.scheme)
	if err != nil {
		return nil, fmt.Errorf("apply %T %s: %w", next, client.ObjectKeyFromObject(next), err)
	}

	if equality.Semantic.DeepEqual(actual, next) {
		return actual, nil
	}

	p.apiCalls++

	err = p.kube.cached.Patch(p, next, client.MergeFromWithOptions(actual, client.MergeFromWithOptimisticLock{}))
	if err != nil {
		return nil, fmt.Errorf("apply %T %s: %w", next, client.ObjectKeyFromObject(next), err)
	}

	return next, nil
}

// PatchObject writes a change to the metadata or spec of the reconciled
// object right away, with an optimistic lock. mutate runs on the object and
// must not change status. The status changes the pass made so far stay in
// memory for the final write. A conflict ends the pass without a status
// write; the watch event of the competing write starts the next one. Any
// other failure leaves the object the phases see as it was, so the pass still
// writes status at its end.
//
// PatchObject always patches the reconciled object, never a child. mutate runs
// twice, once on the copy the patch is computed from and, after the patch
// succeeds, once on the object the phases see, so it must make the same
// change both times.
func (p *Pass[T]) PatchObject(mutate func(T)) error {
	err := p.checkWritable("patch object")
	if err != nil {
		return err
	}

	target, ok := p.before.DeepCopyObject().(T)
	if !ok {
		return fmt.Errorf("deep copy %T for object patch", p.before)
	}

	mutate(target)

	from := p.before.GetResourceVersion()

	p.apiCalls++

	err = p.kube.cached.Patch(p, target, client.MergeFromWithOptions(p.before, client.MergeFromWithOptimisticLock{}))
	if err != nil {
		patchErr := fmt.Errorf("patch %s: %w", p.Key(), err)
		if apierrors.IsConflict(err) {
			return &statusConflictError{patchErr}
		}

		return patchErr
	}

	// NOTICE: the API server answers a patch that changes nothing at the
	// same resourceVersion. Recording that one would make the stale-read
	// guard skip every pass over the current object.
	if target.GetResourceVersion() != from {
		p.superseded = append(p.superseded, from)
	}

	p.before = target

	// mutate runs on the object the phases see only now: after a failed
	// patch, a change kept in memory would fail the status write at the end
	// of the pass. Then copy what the server set so the final status diff
	// sees no metadata change. Spec already matches because mutate ran on
	// both copies.
	mutate(p.obj)
	p.obj.SetResourceVersion(target.GetResourceVersion())
	p.obj.SetGeneration(target.GetGeneration())
	p.obj.SetManagedFields(target.GetManagedFields())
	p.obj.SetLabels(target.GetLabels())
	p.obj.SetAnnotations(target.GetAnnotations())
	p.obj.SetFinalizers(target.GetFinalizers())
	p.obj.SetOwnerReferences(target.GetOwnerReferences())

	return nil
}

// WriteAhead writes the status as it stands now, before the end of the pass.
// record names the fact the write protects, for logs and errors.
//
// Use it only when the fact could not be found again from the cluster
// (through labels, owner references, or deterministic names) and a crash
// between two side effects would lose it. Put a NOTICE: comment at the call
// that names the crash it prevents. A conflict ends the pass, as with
// PatchObject.
//
// WriteAhead writes only status, not metadata or spec, and only the status as
// it stands now. The name comes from a write-ahead record: a note that is
// stored before the next side effect so that a crash between the two does not
// lose it. It is not a Kubernetes term.
func (p *Pass[T]) WriteAhead(record string) error {
	err := p.checkWritable("write ahead")
	if err != nil {
		return err
	}

	if p.checkOwnership != nil {
		err = p.checkOwnership()
		if err != nil {
			return fmt.Errorf("write %s ahead: %w", record, err)
		}
	}

	err = p.writeStatus()
	if err != nil {
		return fmt.Errorf("write %s ahead: %w", record, err)
	}

	return nil
}

// ErrWriteInObserve is the error of a write method called from an Observe or
// Blocked step. Those steps only read; the writes of a phase belong in Act.
var ErrWriteInObserve = errors.New("write from an observe step")

// checkWritable returns an error wrapping ErrWriteInObserve while an Observe
// or Blocked step runs.
//
// NOTICE: writes made through Kube() directly bypass this check. It covers the
// Pass write methods, which are the only writes the phase model expects.
func (p *Pass[T]) checkWritable(op string) error {
	if p.observing == "" {
		return nil
	}

	return fmt.Errorf("%s in phase %q: %w", op, p.observing, ErrWriteInObserve)
}

// writeStatus patches the status subresource when it differs from the last
// write, with an optimistic lock. It returns a *statusConflictError on 409.
func (p *Pass[T]) writeStatus() error {
	objectChanged, statusChanged, err := diffObjectAndStatus(p.before, p.obj)
	if err != nil {
		return fmt.Errorf("compute status diff for %s: %w", p.Key(), err)
	}

	if objectChanged {
		return fmt.Errorf("%s: metadata or spec changed in memory; write it with PatchObject", p.Key())
	}

	if !statusChanged {
		return nil
	}

	from := p.before.GetResourceVersion()

	p.apiCalls++

	err = p.kube.cached.Status().Patch(p, p.obj, client.MergeFromWithOptions(p.before, client.MergeFromWithOptimisticLock{}))
	if err != nil {
		patchErr := fmt.Errorf("patch status %s: %w", p.Key(), err)
		if apierrors.IsConflict(err) {
			return &statusConflictError{patchErr}
		}

		return patchErr
	}

	p.statusWritten = true

	// NOTICE: see PatchObject; a status patch the API server normalizes to
	// no change keeps the resourceVersion.
	if p.obj.GetResourceVersion() != from {
		p.superseded = append(p.superseded, from)
	}

	before, ok := p.obj.DeepCopyObject().(T)
	if !ok {
		return fmt.Errorf("deep copy %T after status patch", p.obj)
	}

	p.before = before

	return nil
}

func (p *Pass[T]) emitEvents() {
	if p.recorder != nil {
		for _, ev := range p.events {
			p.recorder.Eventf(p.obj, ev.related, ev.eventType, ev.reason, ev.action, "%s", ev.message)
		}
	}

	p.events = nil
}

func (p *Pass[T]) expectationKey(obj client.Object, key client.ObjectKey) (expectationKey, error) {
	gvk, err := apiutil.GVKForObject(obj, p.kube.scheme)
	if err != nil {
		return expectationKey{}, fmt.Errorf("resolve kind of %T: %w", obj, err)
	}

	return expectationKey{
		gvk: gvk,
		key: key,
	}, nil
}

// isOnlyConflict reports whether err is a status or object conflict of this
// pass with nothing else joined to it.
func isOnlyConflict(err error) bool {
	// Walk the single-error chain by hand: errors.As would also walk into
	// joined errors and find a conflict next to an independent failure.
	for err != nil {
		if _, conflict := err.(*statusConflictError); conflict { //nolint:errorlint // the loop unwraps by hand; see above
			return true
		}

		if _, joined := err.(interface{ Unwrap() []error }); joined {
			return false
		}

		err = errors.Unwrap(err)
	}

	return false
}

func mergeStrings(dst, src map[string]string) map[string]string {
	if len(src) == 0 {
		return dst
	}

	out := maps.Clone(dst)
	if out == nil {
		out = make(map[string]string)
	}

	maps.Copy(out, src)

	return out
}

// statusConflictError is a 409 on a write the pass made with an optimistic
// lock. The pass ends quietly; the competing write's watch event starts the
// next one.
type statusConflictError struct{ error }

func (e *statusConflictError) Unwrap() error { return e.error }

// diffObjectAndStatus reports whether current differs from before outside
// status, and inside status.
func diffObjectAndStatus(before, current client.Object) (bool, bool, error) {
	data, err := client.MergeFrom(before).Data(current)
	if err != nil {
		return false, false, fmt.Errorf("build merge patch diff: %w", err)
	}

	var top map[string]json.RawMessage

	err = json.Unmarshal(data, &top)
	if err != nil {
		return false, false, fmt.Errorf("decode merge patch diff: %w", err)
	}

	var hasObjectChange, hasStatusChange bool

	for key := range top {
		if key == "status" {
			hasStatusChange = true
			continue
		}

		hasObjectChange = true
	}

	return hasObjectChange, hasStatusChange, nil
}
