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

package rcnode

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/exp/collection/set"
	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/rcnode/hostmount"
	"github.com/nekomeowww/rc/internal/rcnode/nodestate"
	"github.com/nekomeowww/rc/pkg/cliargs"
	"github.com/nekomeowww/rc/pkg/safemount"
)

// maxHolders bounds the holders a Busy condition names.
const maxHolders = 5

// busVolume is a bus volume of a Workspace Pod.
type busVolume struct {
	// target is the host path kubelet publishes the volume at.
	target string
	uid    int
	gid    int
}

// wantedAttachment is an attachment the desired hot mounts need, with the
// first mount it serves, which names the carrier to attach from.
type wantedAttachment struct {
	nodestate.Attachment

	mount hotmount.Mount
}

// pass is one reconcile pass over the attachments of one Workspace Pod.
// pod is nil when the Pod is gone; then the pass only detaches.
type pass struct {
	*controller

	ctx    context.Context
	pod    *corev1.Pod
	record *nodestate.PodRecord
	buses  map[string]busVolume

	// Per mount signature: why the mount failed or what it waits for.
	failed  map[string]string
	waiting map[string]string
	// Per attachment key: why the detached mount is still busy.
	busy map[string]string
	// recheck is set when the pass waits for something no watch reports.
	recheck bool
	errs    []error
}

func (c *controller) newPass(ctx context.Context, pod *corev1.Pod, record *nodestate.PodRecord) *pass {
	return &pass{
		controller: c,
		ctx:        ctx,
		pod:        pod,
		record:     record,
		buses:      busVolumes(pod, c.kubeletDir),
		failed:     make(map[string]string),
		waiting:    make(map[string]string),
		busy:       make(map[string]string),
	}
}

// sync attaches the wanted attachments, detaches the rest, and writes the
// mount conditions.
func (p *pass) sync() error {
	desired, err := p.desired()
	if err != nil {
		// Keep every attachment as it is: a malformed annotation must not
		// detach mounts that running processes use.
		p.recorder.Eventf(p.pod, nil, corev1.EventTypeWarning, "InvalidHotMounts", "Decode", "Could not decode hot mounts: %v", err)

		return nil
	}

	if p.pod != nil && isTerminating(p.pod) && runtimeContainerRunning(p.pod) {
		// The Pod is going away; its processes still run until kubelet
		// stops them, and NodeUnpublishVolume then takes the mounts out.
		return nil
	}

	wanted, conflicts := wantedAttachments(desired)
	maps.Copy(p.failed, conflicts)

	dropped := false

	for _, key := range slices.Sorted(maps.Keys(p.record.Attachments)) {
		a := p.record.Attachments[key]
		// A wanted attachment that is already detaching finishes first and
		// is attached again afterwards.
		if w, ok := wanted[key]; ok && sameIdentity(a, &w.Attachment) && a.State != nodestate.StateDetached {
			continue
		}

		if p.detach(key, a) {
			dropped = true
		}
	}

	// Visible mounts first: a Worktree root is attached only for a mount
	// whose visible part did not fail.
	for _, key := range slices.Sorted(maps.Keys(wanted)) {
		if w := wanted[key]; w.Role == hotmount.RoleWorkspace {
			p.keep(key, &w)
		}
	}

	for _, key := range slices.Sorted(maps.Keys(wanted)) {
		if w := wanted[key]; w.Role == hotmount.RoleRoots && !p.allFailed(&w) {
			p.keep(key, &w)
		}
	}

	// A dropped attachment may let a terminating carrier go.
	if dropped {
		p.queue.Add(queueKey{kind: keyRelease, namespace: p.record.Namespace})
	}

	if p.pod != nil {
		p.errs = append(p.errs, p.writeConditions(desired))
	}

	if len(p.failed) > 0 {
		p.errs = append(p.errs, errors.New(strconv.Itoa(len(p.failed))+" hot mounts failed"))
	}

	if len(p.busy) > 0 || len(p.waiting) > 0 {
		p.recheck = true
	}

	return errors.Join(p.errs...)
}

// desired decodes the desired hot mounts. A Pod that is gone, terminating,
// or finished wants none.
func (p *pass) desired() (hotmount.Desired, error) {
	if p.pod == nil || isTerminating(p.pod) {
		return hotmount.Desired{}, nil
	}

	return hotmount.Decode(p.pod.Annotations[hotmount.DesiredAnnotation])
}

// keep makes a wanted attachment attached: it attaches a new one, finishes
// one a restart interrupted, and moves an attached one to a new carrier.
func (p *pass) keep(key string, want *wantedAttachment) {
	current, exists := p.record.Attachments[key]

	switch {
	case exists && current.State == nodestate.StateAttached && sameIdentity(current, &want.Attachment):
		if !slices.Equal(current.Users, want.Users) {
			current.Users = want.Users

			p.save()
		}

		p.moveCarrier(current, want)
	case exists && current.State == nodestate.StateAttaching && sameIdentity(current, &want.Attachment):
		p.resumeAttach(key, current, want)
	case exists:
		p.wait(want, "waiting for the previous mount at "+current.ContainerPath()+" to be released")
	default:
		if other := p.overlapping(want); other != nil {
			p.wait(want, "waiting for the previous mount at "+other.ContainerPath()+" to be released")

			return
		}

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

	src, err := p.resolveSource(p.ctx, p.record.Namespace, want.mount)
	if err != nil {
		// The old carrier is still recorded and still blocks its own
		// release, so the mount stays safe while the new one starts.
		if !isWait(err) {
			p.fail(want, err.Error())
		}

		return
	}

	if src.pvName != current.PVName {
		p.fail(want, "claim "+current.ClaimName+" now binds PersistentVolume "+src.pvName+", but the mount uses "+current.PVName)

		return
	}

	current.Carrier = src.carrier
	current.CarrierUID = src.carrierUID

	p.save()
}

// resumeAttach finishes an attachment whose record says Attaching: the
// mount is there if rc-node stopped after attaching it.
func (p *pass) resumeAttach(key string, a *nodestate.Attachment, w *wantedAttachment) {
	mounted, err := hostmount.IsMountPoint(p.mounts, filepath.Join(a.BusTarget, a.Rel))
	if err != nil {
		p.fail(w, err.Error())

		return
	}

	if mounted {
		a.State = nodestate.StateAttached
		a.Users = w.Users

		p.save()

		return
	}

	delete(p.record.Attachments, key)
	p.attach(key, w)
}

// attach mounts a new attachment (ADR 0018 "Mounting"). The record is
// written before the mount is attached.
func (p *pass) attach(key string, want *wantedAttachment) {
	bus, ok := p.buses[want.Role]
	if !ok {
		p.fail(want, "the Pod has no "+want.Role+" bus volume of driver "+hotmount.DriverName)

		return
	}

	published, err := hostmount.IsMountPoint(p.mounts, bus.target)
	if err != nil {
		p.fail(want, err.Error())

		return
	}

	if !published {
		p.wait(want, "waiting for the "+want.Role+" bus volume to be published")

		return
	}

	src, err := p.resolveSource(p.ctx, p.record.Namespace, want.mount)
	if err != nil {
		p.failOrWait(want, err)

		return
	}

	userNamespace, err := p.openUserNamespace()
	if err != nil {
		p.failOrWait(want, err)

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

	err = p.mountAttachment(key, &added, src, bus, userNamespace)
	if err != nil {
		p.fail(want, err.Error())
		p.log.Error(err, "Could not attach hot mount", "pod", p.record.Namespace+"/"+p.record.Name, "path", added.ContainerPath())

		return
	}

	added.State = nodestate.StateAttached

	p.save()
	p.log.Info("Attached hot mount", "pod", p.record.Namespace+"/"+p.record.Name, "path", added.ContainerPath(), "claim", added.ClaimName)
}

func (p *pass) mountAttachment(key string, added *nodestate.Attachment, src source, bus busVolume, userNamespace *os.File) error {
	srcRoot, err := p.mounts.OpenRoot(src.path)
	if err != nil {
		return fmt.Errorf("open volume of claim %s: %w", added.ClaimName, err)
	}
	defer func() { _ = srcRoot.Close() }()

	if added.HasDevice {
		added.Device, err = srcRoot.Device()
		if err != nil {
			return fmt.Errorf("read device of claim %s: %w", added.ClaimName, err)
		}

		added.DeviceRoot, err = srcRoot.PathInFilesystem()
		if err != nil {
			return fmt.Errorf("read the path of claim %s in its file system: %w", added.ClaimName, err)
		}
	}

	srcDir := srcRoot
	if added.SubPath != "" {
		srcDir, err = srcRoot.OpenBeneath(added.SubPath)
		if err != nil {
			return fmt.Errorf("open sub path %s of claim %s: %w", added.SubPath, added.ClaimName, err)
		}
		defer func() { _ = srcDir.Close() }()
	}

	tree, err := p.mounts.CloneTree(srcDir)
	if err != nil {
		return fmt.Errorf("clone volume of claim %s: %w", added.ClaimName, err)
	}
	defer func() { _ = tree.Close() }()

	if added.ReadOnly {
		err = tree.SetReadOnly()
		if err != nil {
			return fmt.Errorf("make mount read-only: %w", err)
		}
	}

	if userNamespace != nil {
		err = tree.SetIDMap(userNamespace)
		if err != nil {
			return fmt.Errorf("idmap mount to the Workspace user namespace: %w", err)
		}
	}

	busRoot, err := p.mounts.OpenRoot(bus.target)
	if err != nil {
		return fmt.Errorf("open %s bus volume: %w", added.Role, err)
	}
	defer func() { _ = busRoot.Close() }()

	mountPoint, err := busRoot.MkdirAllBeneath(added.Rel, 0o755, bus.uid, bus.gid)
	if err != nil {
		return fmt.Errorf("create mount point %s: %w", added.ContainerPath(), err)
	}
	defer func() { _ = mountPoint.Close() }()

	// The record is written before the mount exists, so a restart finds
	// every mount rc-node may have attached.
	p.record.Attachments[key] = added

	err = p.saveRecord(p.record)
	if err != nil {
		delete(p.record.Attachments, key)

		return err
	}

	err = tree.AttachTo(mountPoint)
	if err != nil {
		delete(p.record.Attachments, key)
		p.save()

		return fmt.Errorf("attach mount at %s: %w", added.ContainerPath(), err)
	}

	return p.verifyAttached(key, added, tree)
}

// verifyAttached checks that the mount landed at the recorded mount point.
// The tenant owns the mount point and may rename it between
// MkdirAllBeneath and AttachTo; the mount then follows the renamed
// directory, and a detach of the recorded path would miss it while the
// carrier is released. Such a mount is detached through its handle.
func (p *pass) verifyAttached(key string, added *nodestate.Attachment, tree hostmount.Tree) error {
	mounted, err := hostmount.IsMountPoint(p.mounts, filepath.Join(added.BusTarget, added.Rel))
	if err != nil {
		// The record stays Attaching; the next pass resumes from it.
		return err
	}

	if mounted {
		return nil
	}

	detachErr := tree.Detach()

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

// openUserNamespace opens the user namespace of the Workspace runtime
// container when the Pod runs with hostUsers: false; otherwise it returns
// nil.
func (p *pass) openUserNamespace() (*os.File, error) {
	if p.pod.Spec.HostUsers == nil || *p.pod.Spec.HostUsers {
		return nil, nil
	}

	containerID, running := runtimeContainer(p.pod)
	if !running {
		return nil, waitFor("waiting for the runtime container to start, for its user namespace")
	}

	pid, err := p.cri.ContainerPID(p.ctx, containerID)
	if err != nil {
		return nil, err
	}

	userNamespace, err := os.Open(filepath.Join(p.procRoot, strconv.Itoa(pid), "ns", "user"))
	if err != nil {
		return nil, fmt.Errorf("open user namespace of the runtime container: %w", err)
	}

	return userNamespace, nil
}

// detach takes an attachment out of the bus (ADR 0018 "Unmounting"): it
// detaches the mount, revalidates the mount point in the Workspace
// container, and drops the attachment once nothing on the node holds its
// file system. It reports whether the attachment is gone.
func (p *pass) detach(key string, current *nodestate.Attachment) bool {
	if current.State != nodestate.StateDetached {
		err := p.detachMount(current)
		if err != nil {
			p.busy[key] = err.Error()
			p.errs = append(p.errs, err)

			return false
		}

		current.State = nodestate.StateDetached

		p.save()
		p.log.Info("Detached hot mount", "pod", p.record.Namespace+"/"+p.record.Name, "path", current.ContainerPath())
	}

	err := p.revalidate(current)
	if err != nil {
		p.busy[key] = "could not revalidate " + current.ContainerPath() + ": " + err.Error()

		return false
	}

	if current.HasDevice && !p.treeAttached(current) {
		holders, err := p.mounts.FindHolders(current.Device, current.DeviceRoot)
		if err != nil {
			p.busy[key] = "could not scan for processes that use claim " + current.ClaimName + ": " + err.Error()

			return false
		}

		if len(holders) > 0 {
			p.busy[key] = "claim " + current.ClaimName + " is still used by " + summarizeHolders(holders)

			return false
		}
	}

	delete(p.record.Attachments, key)
	p.save()

	return true
}

// detachMount lazily detaches the mount when it is still in the mount
// table. A bus that kubelet already unpublished has no mounts left.
func (p *pass) detachMount(a *nodestate.Attachment) error {
	mounted, err := hostmount.IsMountPoint(p.mounts, filepath.Join(a.BusTarget, a.Rel))
	if err != nil || !mounted {
		return err
	}

	busRoot, err := p.mounts.OpenRoot(a.BusTarget)
	if err != nil {
		return fmt.Errorf("open %s bus volume: %w", a.Role, err)
	}
	defer func() { _ = busRoot.Close() }()

	err = busRoot.DetachBeneath(a.Rel)
	if err != nil && !errors.Is(err, safemount.ErrNotMountPoint) {
		return fmt.Errorf("detach mount at %s: %w", a.ContainerPath(), err)
	}

	return nil
}

// revalidate reads the detached mount point in every running container of
// the Workspace Pod that mounts the attachment's bus volume, so Kata and
// gVisor drop their view of the mount. A stopped container has no view left.
//
// NOTICE: under Kata, each container mounts its own virtiofs submount of a
// bus volume, so the runtime container and the Docker sidecar see the mount
// point through different guest superblocks. Each superblock caches its own
// dentry and inode of the mount point, and the guest sends FUSE FORGET for
// the detached file system only once every one of them is invalidated;
// until then virtiofsd keeps a file descriptor to it. The lookup only runs
// in the container whose superblock it invalidates, so every container
// that mounts the bus gets one.
// Source: https://github.com/torvalds/linux/blob/v6.18/fs/fuse/dir.c#L198-L284
// Source: https://github.com/torvalds/linux/blob/v6.18/fs/fuse/inode.c#L1755-L1765
// Reference: evidence note of ADR 0018, "Kata with Docker".
func (p *pass) revalidate(a *nodestate.Attachment) error {
	for _, target := range revalidationTargets(p.pod, a) {
		cmd := cliargs.New(target.rcKube, hotmount.RevalidateSubcommand).
			String(hotmount.RevalidateFlagPath, target.path).
			Strings()

		result, err := p.cri.ExecSync(p.ctx, target.containerID, cmd, execTimeout)
		if err != nil {
			return fmt.Errorf("container %s: %w", target.container, err)
		}

		if result.ExitCode != 0 {
			return errors.New("container " + target.container + ": exit code " + strconv.Itoa(int(result.ExitCode)) + ": " + strings.TrimSpace(string(result.Stderr)))
		}
	}

	return nil
}

// revalidationTarget is a running container that mounts a bus volume, and
// the mount point of an attachment inside it.
type revalidationTarget struct {
	container   string
	containerID string
	rcKube      string
	path        string
}

// revalidationTargets returns the running containers of pod, regular and
// restartable init containers, that mount the bus volume of the detached
// attachment's role without a sub path, with its mount point in each of
// them.
func revalidationTargets(pod *corev1.Pod, detached *nodestate.Attachment) []revalidationTarget {
	if pod == nil {
		return nil
	}

	volumes := set.Of[string]()
	for _, v := range pod.Spec.Volumes {
		if v.CSI != nil && v.CSI.Driver == hotmount.DriverName && v.CSI.VolumeAttributes[hotmount.AttributeRole] == detached.Role {
			volumes.Insert(v.Name)
		}
	}

	statuses := make(map[string]corev1.ContainerStatus)
	for _, status := range slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses) {
		statuses[status.Name] = status
	}

	var targets []revalidationTarget

	for _, container := range slices.Concat(pod.Spec.InitContainers, pod.Spec.Containers) {
		status, ok := statuses[container.Name]
		if !ok || status.State.Running == nil {
			continue
		}

		// The container ID is <runtime>://<id>.
		_, id, ok := strings.Cut(status.ContainerID, "://")
		if !ok || id == "" {
			continue
		}

		for _, mount := range container.VolumeMounts {
			if !volumes.Contains(mount.Name) || mount.SubPath != "" || mount.SubPathExpr != "" {
				continue
			}

			targets = append(targets, revalidationTarget{
				container:   container.Name,
				containerID: id,
				rcKube:      containerRCKube(container),
				path:        path.Join(mount.MountPath, detached.Rel),
			})
		}
	}

	return targets
}

// containerRCKube returns the rc-kube executable of container. The manager
// injects rc-kube outside PATH and runs the runtime container and the
// Docker sidecar with its absolute path, so an absolute rc-kube command is
// the one to run; otherwise the image provides rc-kube on PATH.
func containerRCKube(container corev1.Container) string {
	if len(container.Command) > 0 {
		executable := container.Command[0]
		if path.IsAbs(executable) && path.Base(executable) == podmanifest.BridgeCommand {
			return executable
		}
	}

	return podmanifest.BridgeCommand
}

// overlapping returns a recorded attachment of the same bus whose mount
// point contains, or is contained in, the wanted one.
func (p *pass) overlapping(w *wantedAttachment) *nodestate.Attachment {
	for _, a := range p.record.Attachments {
		if a.Role == w.Role && (strings.HasPrefix(a.Rel, w.Rel+"/") || strings.HasPrefix(w.Rel, a.Rel+"/")) {
			return a
		}
	}

	return nil
}

func (p *pass) save() {
	err := p.saveRecord(p.record)
	if err != nil {
		p.errs = append(p.errs, err)
	}
}

func (p *pass) fail(w *wantedAttachment, reason string) {
	for _, sig := range w.Users {
		p.failed[sig] = reason
	}
}

func (p *pass) allFailed(w *wantedAttachment) bool {
	return !slices.ContainsFunc(w.Users, func(sig string) bool {
		_, failed := p.failed[sig]

		return !failed
	})
}

func (p *pass) wait(w *wantedAttachment, reason string) {
	for _, sig := range w.Users {
		p.waiting[sig] = reason
	}
}

func (p *pass) failOrWait(w *wantedAttachment, err error) {
	if isWait(err) {
		p.wait(w, err.Error())

		return
	}

	p.fail(w, err.Error())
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

// busVolumes finds the bus volumes of a Pod and the host paths kubelet
// publishes them at.
func busVolumes(pod *corev1.Pod, kubeletDir string) map[string]busVolume {
	buses := make(map[string]busVolume)
	if pod == nil {
		return buses
	}

	for _, v := range pod.Spec.Volumes {
		if v.CSI == nil || v.CSI.Driver != hotmount.DriverName {
			continue
		}

		role := v.CSI.VolumeAttributes[hotmount.AttributeRole]

		uid, gid, err := hotmount.ParseOwner(v.CSI.VolumeAttributes)
		if !hotmount.IsRole(role) || err != nil || !hostmount.IsPathComponent(v.Name) {
			continue
		}

		buses[role] = busVolume{
			target: csiVolumePath(kubeletDir, pod.UID, v.Name),
			uid:    uid,
			gid:    gid,
		}
	}

	return buses
}

// runtimeContainer returns the CRI ID of the Workspace runtime container and
// whether it is running.
func runtimeContainer(pod *corev1.Pod) (string, bool) {
	for _, status := range pod.Status.ContainerStatuses {
		if status.Name != podmanifest.RuntimeContainerName {
			continue
		}

		// The container ID is <runtime>://<id>.
		_, id, ok := strings.Cut(status.ContainerID, "://")

		return id, ok && id != "" && status.State.Running != nil
	}

	return "", false
}

func runtimeContainerRunning(pod *corev1.Pod) bool {
	_, running := runtimeContainer(pod)

	return running
}

// isTerminating reports whether a Pod is being deleted or has finished.
func isTerminating(pod *corev1.Pod) bool {
	return pod.DeletionTimestamp != nil || pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed
}

func summarizeHolders(holders []hostmount.Holder) string {
	parts := make([]string, 0, min(len(holders), maxHolders))

	for _, h := range holders[:min(len(holders), maxHolders)] {
		parts = append(parts, "pid "+strconv.Itoa(h.PID)+" ("+h.Comm+", "+h.Kind+")")
	}

	summary := strings.Join(parts, ", ")
	if len(holders) > maxHolders {
		summary += " and " + strconv.Itoa(len(holders)-maxHolders) + " more"
	}

	return summary
}
