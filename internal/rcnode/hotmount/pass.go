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
package hotmountctrl

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"

	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/rcnode/nodestate"
	corev1 "k8s.io/api/core/v1"
)

// pass is one reconcile pass over the attachments of one Workspace Pod.
// pod is nil when the Pod is gone; then the pass only detaches.
//
// A pass decides with the planner in attach.go, changes the node only through host,
// collects what it found in out, and writes out into the Pod conditions.
type pass struct {
	ctrl *Controller
	host host

	ctx    context.Context
	pod    *corev1.Pod
	record *nodestate.PodRecord
	buses  map[string]busVolume

	out  outcome
	errs []error
}

func (c *Controller) newPass(ctx context.Context, pod *corev1.Pod, record *nodestate.PodRecord) *pass {
	return &pass{
		ctrl:   c,
		host:   c.host,
		ctx:    ctx,
		pod:    pod,
		record: record,
		buses:  busVolumes(pod, c.kubeletDir),
		out:    newOutcome(),
	}
}

// sync attaches the wanted attachments, detaches the rest, and writes the
// mount conditions. It reports whether the pass waits for something no
// watch reports, so the Controller rechecks on its local timer.
func (p *pass) sync() (bool, error) {
	desired, err := p.desired()
	if err != nil {
		// Keep every attachment as it is: a malformed annotation must not
		// detach mounts that running processes use.
		p.ctrl.recorder.Eventf(p.pod, nil, corev1.EventTypeWarning, "InvalidHotMounts", "Decode", "Could not decode hot mounts: %v", err)

		return false, nil
	}

	if p.pod != nil && isTerminating(p.pod) && runtimeContainerRunning(p.pod) {
		// The Pod is going away; its processes still run until kubelet
		// stops them, and NodeUnpublishVolume then takes the mounts out.
		return false, nil
	}

	wanted, conflicts := wantedAttachments(desired)
	maps.Copy(p.out.failed, conflicts)

	dropped := false

	for _, key := range detachKeys(p.record, wanted) {
		if p.detach(key, p.record.Attachments[key]) {
			dropped = true
		}
	}

	// Visible mounts first: a Worktree root is attached only for a mount
	// whose visible part did not fail.
	visible, roots := keepOrder(wanted)

	for _, key := range visible {
		want := wanted[key]
		p.keep(key, &want)
	}

	for _, key := range roots {
		if want := wanted[key]; !p.out.allFailed(&want) {
			p.keep(key, &want)
		}
	}

	// A dropped attachment may let a terminating carrier go.
	if dropped {
		p.ctrl.queue.Add(queueKey{kind: keyRelease, namespace: p.record.Namespace})
	}

	if p.pod != nil {
		p.errs = append(p.errs, p.writeConditions(desired))
	}

	p.errs = append(p.errs, p.out.err())

	return p.out.pending(), errors.Join(p.errs...)
}

// desired decodes the desired hot mounts. A Pod that is gone, terminating,
// or finished wants none.
func (p *pass) desired() (hotmount.Desired, error) {
	if p.pod == nil || isTerminating(p.pod) {
		return hotmount.Desired{}, nil
	}

	return hotmount.Decode(p.pod.Annotations[hotmount.DesiredAnnotation])
}

// save writes the record, collecting a failure as an error of the pass.
func (p *pass) save() {
	err := p.ctrl.saveRecord(p.record)
	if err != nil {
		p.errs = append(p.errs, err)
	}
}

func runtimeContainerRunning(pod *corev1.Pod) bool {
	_, running := runtimeContainer(pod)

	return running
}

// isTerminating reports whether a Pod is being deleted or has finished.
func isTerminating(pod *corev1.Pod) bool {
	return pod.DeletionTimestamp != nil || pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed
}

// sortedKeys returns the keys of m in order, so a pass is deterministic.
func sortedKeys[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}

// outcome is what a pass found, kept apart from what it changed: why a
// mount failed or what it waits for, per mount signature, and why a
// detached attachment is still busy, per attachment key. The Pod
// conditions are derived from it.
type outcome struct {
	failed  map[string]string
	waiting map[string]string
	busy    map[string]string
}

func newOutcome() outcome {
	return outcome{
		failed:  make(map[string]string),
		waiting: make(map[string]string),
		busy:    make(map[string]string),
	}
}

// fail marks every mount the wanted attachment serves as failed.
func (o *outcome) fail(w *wantedAttachment, reason string) {
	for _, sig := range w.Users {
		o.failed[sig] = reason
	}
}

// wait marks every mount the wanted attachment serves as waiting.
func (o *outcome) wait(w *wantedAttachment, reason string) {
	for _, sig := range w.Users {
		o.waiting[sig] = reason
	}
}

// failOrWait waits on an error a later Pod event resolves, and fails on any
// other.
func (o *outcome) failOrWait(w *wantedAttachment, err error) {
	if isWait(err) {
		o.wait(w, err.Error())

		return
	}

	o.fail(w, err.Error())
}

// allFailed reports whether every mount the wanted attachment serves failed.
func (o *outcome) allFailed(w *wantedAttachment) bool {
	return !slices.ContainsFunc(w.Users, func(sig string) bool {
		_, failed := o.failed[sig]

		return !failed
	})
}

// setBusy records why the detached attachment key is still in use.
func (o *outcome) setBusy(key, reason string) {
	o.busy[key] = reason
}

// pending reports whether the pass waits for something: a busy detach or a
// waiting attach. Neither is reported by a watch in every case, so the
// Controller rechecks on its local timer.
func (o *outcome) pending() bool {
	return len(o.busy) > 0 || len(o.waiting) > 0
}

// err reports the failed mounts as an error of the pass, so the Controller
// retries it with backoff.
func (o *outcome) err() error {
	if len(o.failed) == 0 {
		return nil
	}

	return errors.New(strconv.Itoa(len(o.failed)) + " hot mounts failed")
}

// mountCondition derives the condition of one desired mount from the
// attachments of record that serve it and what the pass found.
func (o *outcome) mountCondition(mount hotmount.Mount, record *nodestate.PodRecord) corev1.PodCondition {
	sig := mount.Signature()
	condition := corev1.PodCondition{
		Type:   corev1.PodConditionType(mount.ConditionType()),
		Status: corev1.ConditionFalse,
	}

	if mount.Detach {
		condition.Reason = hotmount.ReasonReleased
		condition.Message = "The mount is detached and released"

		for _, key := range slices.Sorted(maps.Keys(record.Attachments)) {
			if slices.Contains(record.Attachments[key].Users, sig) {
				condition.Reason = hotmount.ReasonBusy
				condition.Message = o.busy[key]

				if condition.Message == "" {
					condition.Message = "The mount is being detached"
				}

				break
			}
		}

		return condition
	}

	if reason, ok := o.failed[sig]; ok {
		condition.Reason = hotmount.ReasonFailed
		condition.Message = reason

		return condition
	}

	keys := []string{nodestate.AttachmentKey(hotmount.RoleWorkspace, mount.Path)}
	if mount.SubPath != "" {
		keys = append(keys, nodestate.AttachmentKey(hotmount.RoleRoots, mount.Worktree))
	}

	attached := !slices.ContainsFunc(keys, func(key string) bool {
		a, ok := record.Attachments[key]

		return !ok || a.State != nodestate.StateAttached || !slices.Contains(a.Users, sig)
	})
	if attached {
		condition.Status = corev1.ConditionTrue
		condition.Reason = hotmount.ReasonAttached
		condition.Message = "The mount is attached"

		return condition
	}

	condition.Reason = hotmount.ReasonAttaching
	condition.Message = o.waiting[sig]

	if condition.Message == "" {
		condition.Message = "The mount is being attached"
	}

	return condition
}
