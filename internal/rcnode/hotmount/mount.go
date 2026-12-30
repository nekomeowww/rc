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
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/rcnode/hostmount"
	"github.com/nekomeowww/rc/internal/rcnode/nodestate"
	"github.com/nekomeowww/rc/pkg/safemount"
	corev1 "k8s.io/api/core/v1"
)

// host does the mount work of the Controller on the node. It is the only
// part of the Controller that changes the host mount table, opens a
// container's namespaces, or runs a command in a container, and it never
// reads or writes the records: the pass orders its calls around the
// record writes.
type host struct {
	mounts  hostmount.Mounter
	runtime ContainerRuntime
	// procRoot is the node's /proc.
	procRoot string
	// busLock is shared with the CSI node service, which publishes and
	// unpublishes the buses. The pass holds it only around steps that read
	// or change the mounts below a bus, never across an API call or a CRI
	// exec, so kubelet's CSI calls do not wait for them.
	busLock *nodestate.BusLock
}

// preparedMount is a mount ready to attach: a detached clone of the source
// and its mount point below the bus, both open. Nothing a container sees
// has changed yet.
type preparedMount struct {
	tree       hostmount.Tree
	mountPoint hostmount.Dir
	// closers close what prepareAttach opened, in reverse order.
	closers []func() error
}

func (m *preparedMount) close() {
	for _, v := range slices.Backward(m.closers) {
		_ = v()
	}
}

// attach attaches the clone at the mount point. The tenant owns the mount
// point, so the caller checks with host.attached that it landed there.
func (m *preparedMount) attach() error {
	return m.tree.AttachTo(m.mountPoint)
}

// detachMoved lazily detaches the clone through its handle, wherever the
// tenant moved its mount point.
func (m *preparedMount) detachMoved() error {
	return m.tree.Detach()
}

// prepareAttach opens the source of added, sets added.Device and
// added.DeviceRoot when the source is its own file system, clones it, makes
// the clone read-only and ID-mapped as added asks, and creates the mount
// point below the bus.
func (h host) prepareAttach(added *nodestate.Attachment, src source, bus busVolume, userNamespace *os.File) (*preparedMount, error) {
	prepared := &preparedMount{}

	err := h.prepare(prepared, added, src, bus, userNamespace)
	if err != nil {
		prepared.close()

		return nil, err
	}

	return prepared, nil
}

func (h host) prepare(prepared *preparedMount, added *nodestate.Attachment, src source, bus busVolume, userNamespace *os.File) error {
	srcRoot, err := h.mounts.OpenRoot(src.path)
	if err != nil {
		return fmt.Errorf("open volume of claim %s: %w", added.ClaimName, err)
	}

	prepared.closers = append(prepared.closers, srcRoot.Close)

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

		prepared.closers = append(prepared.closers, srcDir.Close)
	}

	prepared.tree, err = h.mounts.CloneTree(srcDir)
	if err != nil {
		return fmt.Errorf("clone volume of claim %s: %w", added.ClaimName, err)
	}

	prepared.closers = append(prepared.closers, prepared.tree.Close)

	if added.ReadOnly {
		err = prepared.tree.SetReadOnly()
		if err != nil {
			return fmt.Errorf("make mount read-only: %w", err)
		}
	}

	if userNamespace != nil {
		err = prepared.tree.SetIDMap(userNamespace)
		if err != nil {
			return fmt.Errorf("idmap mount to the Workspace user namespace: %w", err)
		}
	}

	busRoot, err := h.mounts.OpenRoot(bus.target)
	if err != nil {
		return fmt.Errorf("open %s bus volume: %w", added.Role, err)
	}

	prepared.closers = append(prepared.closers, busRoot.Close)

	prepared.mountPoint, err = busRoot.MkdirAllBeneath(added.Rel, 0o755, bus.uid, bus.gid)
	if err != nil {
		return fmt.Errorf("create mount point %s: %w", added.ContainerPath(), err)
	}

	prepared.closers = append(prepared.closers, prepared.mountPoint.Close)

	return nil
}

// attached reports whether a mount is at the recorded mount point of a.
func (h host) attached(a *nodestate.Attachment) (bool, error) {
	return hostmount.IsMountPoint(h.mounts, filepath.Join(a.BusTarget, a.Rel))
}

// published reports whether kubelet published the bus volume.
func (h host) published(bus busVolume) (bool, error) {
	return hostmount.IsMountPoint(h.mounts, bus.target)
}

// openUserNamespace opens the user namespace of the Workspace runtime
// container when pod runs with hostUsers: false; otherwise it returns nil.
func (h host) openUserNamespace(ctx context.Context, pod *corev1.Pod) (*os.File, error) {
	if pod.Spec.HostUsers == nil || *pod.Spec.HostUsers {
		return nil, nil
	}

	containerID, running := runtimeContainer(pod)
	if !running {
		return nil, waitFor("waiting for the runtime container to start, for its user namespace")
	}

	pid, err := h.runtime.ContainerPID(ctx, containerID)
	if err != nil {
		return nil, err
	}

	userNamespace, err := os.Open(filepath.Join(h.procRoot, strconv.Itoa(pid), "ns", "user"))
	if err != nil {
		return nil, fmt.Errorf("open user namespace of the runtime container: %w", err)
	}

	return userNamespace, nil
}

// busVolume is a bus volume of a Workspace Pod.
type busVolume struct {
	// target is the host path kubelet publishes the volume at.
	target string
	uid    int
	gid    int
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

// detach takes an attachment out of the bus (ADR 0018 "Unmounting"): it
// detaches the mount, revalidates the mount point in the Workspace
// containers, and drops the attachment once nothing on the node holds its
// file system. It reports whether the attachment is gone.
func (p *pass) detach(key string, current *nodestate.Attachment) bool {
	if current.State != nodestate.StateDetached {
		err := p.host.detachMount(current)
		if err != nil {
			p.out.setBusy(key, err.Error())
			p.errs = append(p.errs, err)

			return false
		}

		current.State = nodestate.StateDetached

		p.save()
		p.ctrl.log.Info("Detached hot mount", "pod", p.record.Namespace+"/"+p.record.Name, "path", current.ContainerPath())
	}

	err := p.host.revalidate(p.ctx, p.pod, current)
	if err != nil {
		p.out.setBusy(key, "could not revalidate "+current.ContainerPath()+": "+err.Error())

		return false
	}

	if current.HasDevice && !p.ctrl.treeAttached(current) {
		holders, err := p.host.mounts.FindHolders(current.Device, current.DeviceRoot)
		if err != nil {
			p.out.setBusy(key, "could not scan for processes that use claim "+current.ClaimName+": "+err.Error())

			return false
		}

		if len(holders) > 0 {
			p.out.setBusy(key, "claim "+current.ClaimName+" is still used by "+summarizeHolders(holders))

			return false
		}
	}

	delete(p.record.Attachments, key)
	p.save()

	return true
}

// detachMount lazily detaches the mount when it is still in the mount
// table. A bus that kubelet already unpublished has no mounts left.
func (h host) detachMount(a *nodestate.Attachment) error {
	h.busLock.Lock()
	defer h.busLock.Unlock()

	mounted, err := h.attached(a)
	if err != nil || !mounted {
		return err
	}

	busRoot, err := h.mounts.OpenRoot(a.BusTarget)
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

// maxHolders bounds the holders a Busy condition names.
const maxHolders = 5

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
