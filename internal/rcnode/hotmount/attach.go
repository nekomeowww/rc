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
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/rcnode/nodestate"
)

// wantedAttachment is an attachment the desired hot mounts need, with the
// first mount it serves, which names the carrier to attach from.
type wantedAttachment struct {
	nodestate.Attachment

	mount hotmount.Mount
}

// wantedAttachments lists the attachments the mounts without Detach need:
// the visible mount of each, and one Worktree root per Worktree that a
// mount with a SubPath exposes. conflicts names the mounts that cannot be
// attached, by signature.
func wantedAttachments(desired hotmount.Desired) (map[string]wantedAttachment, map[string]string) {
	wanted := make(map[string]wantedAttachment)
	conflicts := make(map[string]string)

	for _, mount := range desired.Mounts {
		if mount.Detach {
			continue
		}

		sig := mount.Signature()

		if mount.SubPath != "" {
			key := nodestate.AttachmentKey(hotmount.RoleRoots, mount.Worktree)
			root, exists := wanted[key]

			switch {
			case exists && root.ClaimName != mount.ClaimName:
				conflicts[sig] = "Worktree " + mount.Worktree + " is already mounted from claim " + root.ClaimName

				continue
			case exists:
				root.Users = append(root.Users, sig)
				// NOTICE: a Worktree root shared by several mounts is
				// read-only only while every one of them is read-only.
				// sameIdentity keeps an attached read-only root for a
				// writable want, and replaces a writable one for a
				// read-only want.
				root.ReadOnly = root.ReadOnly && mount.ReadOnly
			default:
				root = wantedAttachment{
					Role:      hotmount.RoleRoots,
					Rel:       mount.Worktree,
					ClaimName: mount.ClaimName,
					ReadOnly:  mount.ReadOnly,
					Users:     []string{sig},
					mount:     mount,
				}
			}

			wanted[key] = root
		}

		wanted[nodestate.AttachmentKey(hotmount.RoleWorkspace, mount.Path)] = wantedAttachment{
			Role:      hotmount.RoleWorkspace,
			Rel:       mount.Path,
			ClaimName: mount.ClaimName,
			SubPath:   mount.SubPath,
			ReadOnly:  mount.ReadOnly,
			Users:     []string{sig},
			mount:     mount,
		}
	}

	return wanted, conflicts
}

// sameIdentity reports whether a recorded attachment serves the wanted
// one. A visible mount keeps its claim, sub path, and mode. A Worktree root
// keeps its claim, and serves a read-only want only while it is read-only
// itself: the manager admits Worktree writers by the desired mode, so a
// writable root left behind would give this Workspace a second write path.
// A read-only root kept for a writable want only loses function, and is not
// remounted under the processes that use it.
func sameIdentity(a, w *nodestate.Attachment) bool {
	if a.ClaimName != w.ClaimName {
		return false
	}

	if a.Role == hotmount.RoleRoots {
		return a.ReadOnly || !w.ReadOnly
	}

	return a.SubPath == w.SubPath && a.ReadOnly == w.ReadOnly
}

// overlapping returns a recorded attachment of the same bus whose mount
// point contains, or is contained in, the wanted one.
func overlapping(record *nodestate.PodRecord, w *wantedAttachment) *nodestate.Attachment {
	for _, a := range record.Attachments {
		if a.Role == w.Role && (strings.HasPrefix(a.Rel, w.Rel+"/") || strings.HasPrefix(w.Rel, a.Rel+"/")) {
			return a
		}
	}

	return nil
}

// detachKeys lists, in order, the recorded attachments a pass takes out:
// every one that is not wanted as it is. A wanted attachment that is
// already detaching finishes first and is attached again afterwards.
func detachKeys(record *nodestate.PodRecord, wanted map[string]wantedAttachment) []string {
	var keys []string

	for _, key := range sortedKeys(record.Attachments) {
		a := record.Attachments[key]

		w, ok := wanted[key]
		if ok && sameIdentity(a, &w.Attachment) && a.State != nodestate.StateDetached {
			continue
		}

		keys = append(keys, key)
	}

	return keys
}

// keepOrder splits the wanted attachments into visible mounts and Worktree
// roots, each in order. A pass keeps the visible mounts first.
func keepOrder(wanted map[string]wantedAttachment) ([]string, []string) {
	var visible, roots []string

	for _, key := range sortedKeys(wanted) {
		if wanted[key].Role == hotmount.RoleWorkspace {
			visible = append(visible, key)
		} else {
			roots = append(roots, key)
		}
	}

	return visible, roots
}

// keepAction is what a pass does to keep one wanted attachment attached,
// decided from the record alone.
type keepAction int

const (
	// keepAttached: the attachment is attached for this want; the pass
	// updates its users and its carrier.
	keepAttached keepAction = iota
	// resumeAttaching: a restart interrupted the attach; the pass looks
	// whether the mount is there.
	resumeAttaching
	// waitForRelease: another attachment still holds the mount point, or a
	// mount point around it.
	waitForRelease
	// attachNew: nothing is recorded at or around the mount point.
	attachNew
)

// keepStep is the planned action for one wanted attachment. current is the
// recorded attachment it keeps or resumes; blocking is the one a
// waitForRelease waits for.
type keepStep struct {
	action   keepAction
	current  *nodestate.Attachment
	blocking *nodestate.Attachment
}

// planKeep decides how to keep the wanted attachment key attached.
func planKeep(record *nodestate.PodRecord, key string, want *wantedAttachment) keepStep {
	current, exists := record.Attachments[key]

	switch {
	case exists && current.State == nodestate.StateAttached && sameIdentity(current, &want.Attachment):
		return keepStep{action: keepAttached, current: current}
	case exists && current.State == nodestate.StateAttaching && sameIdentity(current, &want.Attachment):
		return keepStep{action: resumeAttaching, current: current}
	case exists:
		return keepStep{action: waitForRelease, blocking: current}
	}

	if other := overlapping(record, want); other != nil {
		return keepStep{action: waitForRelease, blocking: other}
	}

	return keepStep{action: attachNew}
}

// keep makes a wanted attachment attached, as planKeep decides: it attaches
// a new one, finishes one a restart interrupted, and moves an attached one
// to a new carrier.
func (p *pass) keep(key string, want *wantedAttachment) {
	step := planKeep(p.record, key, want)

	switch step.action {
	case keepAttached:
		if !slices.Equal(step.current.Users, want.Users) {
			step.current.Users = want.Users

			p.save()
		}

		p.moveCarrier(step.current, want)
	case resumeAttaching:
		p.resumeAttach(key, step.current, want)
	case waitForRelease:
		p.out.wait(want, "waiting for the previous mount at "+step.blocking.ContainerPath()+" to be released")
	case attachNew:
		p.attach(key, want)
	}
}

// moveCarrier points an attached attachment at the carrier the desired
// mount names now. The mount itself stays: it is a clone of the volume, and
// kubelet keeps the volume staged while any carrier publishes it.
func (p *pass) moveCarrier(current *nodestate.Attachment, want *wantedAttachment) {
	if current.Carrier == want.mount.Carrier {
		return
	}

	src, err := p.ctrl.resolveSource(p.ctx, p.record.Namespace, want.mount)
	if err != nil {
		// The old carrier is still recorded and still blocks its own
		// release, so the mount stays safe while the new one starts.
		if !isWait(err) {
			p.out.fail(want, err.Error())
		}

		return
	}

	if src.pvName != current.PVName {
		p.out.fail(want, "claim "+current.ClaimName+" now binds PersistentVolume "+src.pvName+", but the mount uses "+current.PVName)

		return
	}

	current.Carrier = src.carrier
	current.CarrierUID = src.carrierUID

	p.save()
}

// resumeAttach checks whether a recorded mount survived a restart.
func (p *pass) resumeAttach(key string, a *nodestate.Attachment, want *wantedAttachment) {
	mounted, err := p.host.attached(a)
	if err != nil {
		p.out.fail(want, err.Error())

		return
	}

	if mounted {
		a.State = nodestate.StateAttached
		a.Users = want.Users

		p.save()
		p.moveCarrier(a, want)

		return
	}

	// A new attach may have to wait for kubelet to publish the bus.
	delete(p.record.Attachments, key)
	p.save()
	p.attach(key, want)
}

// attach mounts a new attachment (ADR 0018 "Mounting"). The record is
// written before the mount is attached.
func (p *pass) attach(key string, want *wantedAttachment) {
	bus, ok := p.buses[want.Role]
	if !ok {
		p.out.fail(want, "the Pod has no "+want.Role+" bus volume of driver "+hotmount.DriverName)

		return
	}

	if !p.busPublished(want, bus) {
		return
	}

	src, err := p.ctrl.resolveSource(p.ctx, p.record.Namespace, want.mount)
	if err != nil {
		p.out.failOrWait(want, err)

		return
	}

	userNamespace, err := p.host.openUserNamespace(p.ctx, p.pod)
	if err != nil {
		p.out.failOrWait(want, err)

		return
	}

	if userNamespace != nil {
		defer func() { _ = userNamespace.Close() }()
	}

	added := want.Attachment
	added.BusTarget = bus.target
	added.PVName = src.pvName
	added.Carrier = src.carrier
	added.CarrierUID = src.carrierUID
	added.HasDevice = src.ownFileSystem
	added.State = nodestate.StateAttaching

	// The API reads and the CRI call above ran without BusLock. Under it,
	// the bus is checked again, so an unpublish that ran meanwhile is seen
	// before anything is mounted below it.
	p.host.busLock.Lock()
	defer p.host.busLock.Unlock()

	if !p.busPublished(want, bus) {
		return
	}

	err = p.mountAttachment(key, &added, src, bus, userNamespace)
	if err != nil {
		p.out.fail(want, err.Error())
		p.ctrl.log.Error(err, "Could not attach hot mount", "pod", p.record.Namespace+"/"+p.record.Name, "path", added.ContainerPath())

		return
	}

	added.State = nodestate.StateAttached

	p.save()
	p.ctrl.log.Info("Attached hot mount", "pod", p.record.Namespace+"/"+p.record.Name, "path", added.ContainerPath(), "claim", added.ClaimName)
}

// busPublished reports whether kubelet has published the bus, and records
// why the attachment waits or fails when it has not.
func (p *pass) busPublished(want *wantedAttachment, bus busVolume) bool {
	published, err := p.host.published(bus)
	if err != nil {
		p.out.fail(want, err.Error())

		return false
	}

	if !published {
		p.out.wait(want, "waiting for the "+want.Role+" bus volume to be published")

		return false
	}

	return true
}

// mountAttachment prepares the mount, records it, attaches it, and checks
// where it landed. The record is written before the mount exists, so a
// restart finds every mount rc-node may have attached.
func (p *pass) mountAttachment(key string, added *nodestate.Attachment, src source, bus busVolume, userNamespace *os.File) error {
	prepared, err := p.host.prepareAttach(added, src, bus, userNamespace)
	if err != nil {
		return err
	}
	defer prepared.close()

	p.record.Attachments[key] = added

	err = p.ctrl.saveRecord(p.record)
	if err != nil {
		delete(p.record.Attachments, key)

		return err
	}

	err = prepared.attach()
	if err != nil {
		delete(p.record.Attachments, key)
		p.save()

		return fmt.Errorf("attach mount at %s: %w", added.ContainerPath(), err)
	}

	return p.verifyAttached(key, added, prepared)
}

// verifyAttached checks that the mount landed at the recorded mount point.
// The tenant owns the mount point and may rename it between
// MkdirAllBeneath and AttachTo; the mount then follows the renamed
// directory, and a detach of the recorded path would miss it while the
// carrier is released. Such a mount is detached through its handle.
func (p *pass) verifyAttached(key string, added *nodestate.Attachment, prepared *preparedMount) error {
	mounted, err := p.host.attached(added)
	if err != nil {
		// The record stays Attaching; the next pass resumes from it.
		return err
	}

	if mounted {
		return nil
	}

	detachErr := prepared.detachMoved()

	delete(p.record.Attachments, key)
	p.save()

	if detachErr != nil {
		// REVIEW: a failed handle detach leaves the moved mount in place
		// with no record, so its carriers can be released under it. Keeping
		// it needs a record state that names the mount by mount ID instead
		// of by path; umount2 on a handle rc-node holds is not expected to
		// fail.
		return fmt.Errorf("detach mount moved away from %s: %w", added.ContainerPath(), detachErr)
	}

	return errors.New("the mount point " + added.ContainerPath() + " was moved while the mount was attached")
}
