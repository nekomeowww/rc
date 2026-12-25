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

package dockerd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/samber/lo"
)

// cgroupFS reads and writes the cgroup v2 interface files. Paths are
// absolute in-Pod paths such as "/sys/fs/cgroup/cgroup.procs".
//
// NOTICE: an interface because cgroupfs moves a process when its PID is
// written to cgroup.procs and fails single writes with ESRCH or EBUSY,
// which a plain directory cannot do; tests replace it with a fake.
type cgroupFS interface {
	ReadFile(name string) ([]byte, error)
	Mkdir(name string) error
	// Write opens name for writing, writes data in one write(2), and
	// closes it: cgroupfs handles every write on its own.
	Write(name string, data string) error
}

const (
	cgroupRoot        = "/sys/fs/cgroup"
	cgroupControllers = cgroupRoot + "/cgroup.controllers"
	cgroupSubtree     = cgroupRoot + "/cgroup.subtree_control"
	cgroupProcs       = cgroupRoot + "/cgroup.procs"
	cgroupInit        = cgroupRoot + "/init"
	cgroupInitProcs   = cgroupInit + "/cgroup.procs"
	procSelfCgroup    = "/proc/self/cgroup"
	procSelfMountInfo = "/proc/self/mountinfo"

	// maxNestAttempts bounds the rounds of moving processes and enabling
	// controllers. A process that joins the root cgroup between the two,
	// for example a `kubectl exec`, makes enabling fail with EBUSY.
	maxNestAttempts = 3
)

// cgroupNesting is what nestCgroup changed.
type cgroupNesting struct {
	// Moved counts the processes moved into the init cgroup.
	Moved int
	// Enabled lists the controllers enabled in cgroup.subtree_control.
	Enabled []string
}

// nestCgroup is a Go port of the cgroup v2 nesting step of the dind script,
// which dockerd-entrypoint.sh runs and the Docker sidecar skips in every
// mode: it starts `docker-init -- dockerd` directly. It moves every
// process of the root cgroup into an init cgroup and then enables, one by
// one, the controllers of cgroup.controllers that cgroup.subtree_control
// lacks, so dockerd can delegate them to the cgroups of its containers.
// The kernel refuses to enable a domain controller in a cgroup that still
// has processes ("no internal process" rule).
//
// It does nothing without cgroup v2, when every controller is enabled, when
// this process is not in the root of its cgroup namespace, or when
// /sys/fs/cgroup is not a cgroup2 mount rooted at that namespace root: in
// the last two cases /sys/fs/cgroup can show the cgroups of the whole node,
// which are not this container's to change. Running it again, or running the dind script after
// it, changes nothing. A process that exits before it is moved is skipped;
// the error lists the controllers that could not be enabled.
//
// Source: https://github.com/moby/moby/blob/8d9e3502aba39127e4d12196dae16d306f76993d/hack/dind#L61-L79
// Reference: https://github.com/torvalds/linux/blob/v6.12/Documentation/admin-guide/cgroup-v2.rst
// ("Top-down Constraint", "No Internal Process Constraint").
// NOTICE: unlike the dind script, it checks the own cgroup first, writes the
// controllers one by one so one failing controller does not block the
// others, and retries a bounded number of times instead of forever.
func nestCgroup(fs cgroupFS) (cgroupNesting, error) {
	var nesting cgroupNesting

	controllers, err := fs.ReadFile(cgroupControllers)
	if errors.Is(err, os.ErrNotExist) {
		return nesting, nil
	}

	if err != nil {
		return nesting, fmt.Errorf("read %s: %w", cgroupControllers, err)
	}

	own, err := fs.ReadFile(procSelfCgroup)
	if err != nil {
		return nesting, fmt.Errorf("read %s: %w", procSelfCgroup, err)
	}

	// NOTICE: on cgroup v2, /proc/self/cgroup is the one line "0::PATH",
	// with PATH relative to the root of the cgroup namespace.
	if strings.TrimSpace(string(own)) != "0::/" {
		return nesting, nil
	}

	// A private cgroup namespace does not make /sys/fs/cgroup private: a
	// bind mount of the node's hierarchy there passes the check above.
	mount, found, err := findCgroupMount(fs)
	if err != nil {
		return nesting, err
	}

	if !found || mount.root != "/" || mount.fsType != "cgroup2" {
		return nesting, nil
	}

	var failures []error

	for range maxNestAttempts {
		missing, err := missingControllers(fs, strings.Fields(string(controllers)))
		if err != nil {
			return nesting, err
		}

		if len(missing) == 0 {
			return nesting, nil
		}

		moved, err := moveProcesses(fs)
		nesting.Moved += moved

		if err != nil {
			return nesting, err
		}

		failures = failures[:0]
		busy := false

		for _, controller := range missing {
			err := fs.Write(cgroupSubtree, "+"+controller)
			if err != nil {
				busy = busy || errors.Is(err, syscall.EBUSY)
				failures = append(failures, fmt.Errorf("enable cgroup controller %s: %w", controller, err))

				continue
			}

			nesting.Enabled = append(nesting.Enabled, controller)
		}

		if !busy {
			break
		}
	}

	return nesting, errors.Join(failures...)
}

// cgroupMount is the top mount at /sys/fs/cgroup.
type cgroupMount struct {
	// root is the mount's root relative to the cgroup namespace root of
	// this process: "/" for the namespace root, "/.." and up for an
	// ancestor, such as the node's root cgroup.
	root   string
	fsType string
}

// findCgroupMount returns the top mount at /sys/fs/cgroup from
// /proc/self/mountinfo, and whether there is one.
//
// Source: https://github.com/torvalds/linux/blob/v6.12/kernel/cgroup/cgroup.c
// (cgroup_show_path prints the mount root with kernfs_path_from_node,
// relative to the cgroup namespace root of the reader).
// Reference: proc_pid_mountinfo(5)
// (https://man7.org/linux/man-pages/man5/proc_pid_mountinfo.5.html) and
// cgroup_namespaces(7)
// (https://man7.org/linux/man-pages/man7/cgroup_namespaces.7.html).
// NOTICE: parsed here instead of with github.com/moby/sys/mountinfo, whose
// GetMountsFromReader builds only on Linux, while the tests of this package
// run the nesting step on every build machine with a fake cgroupFS. Root and
// mount point are octal-escaped in mountinfo, which changes neither "/" nor
// "/sys/fs/cgroup".
func findCgroupMount(fs cgroupFS) (cgroupMount, bool, error) {
	data, err := fs.ReadFile(procSelfMountInfo)
	if err != nil {
		return cgroupMount{}, false, fmt.Errorf("read %s: %w", procSelfMountInfo, err)
	}

	var (
		mount cgroupMount
		found bool
	)

	// "ID PARENT MAJOR:MINOR ROOT MOUNTPOINT OPTIONS [OPTIONAL...] - FSTYPE
	// SOURCE SUPEROPTIONS"; the last entry for a mount point is on top.
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)

		separator := slices.Index(fields, "-")
		if separator < 6 || separator+1 >= len(fields) || fields[4] != cgroupRoot {
			continue
		}

		mount, found = cgroupMount{root: fields[3], fsType: fields[separator+1]}, true
	}

	return mount, found, nil
}

// missingControllers returns the controllers that cgroup.subtree_control
// lacks, in the order of available.
func missingControllers(fs cgroupFS, available []string) ([]string, error) {
	data, err := fs.ReadFile(cgroupSubtree)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", cgroupSubtree, err)
	}

	enabled := strings.Fields(string(data))

	return lo.Without(available, enabled...), nil
}

// moveProcesses writes every PID of the root cgroup.procs to the init
// cgroup, one PID per write like `xargs -rn1`. A process that exited
// (ESRCH) is skipped.
func moveProcesses(fs cgroupFS) (int, error) {
	err := fs.Mkdir(cgroupInit)
	if err != nil {
		return 0, fmt.Errorf("create %s: %w", cgroupInit, err)
	}

	data, err := fs.ReadFile(cgroupProcs)
	if err != nil {
		return 0, fmt.Errorf("read %s: %w", cgroupProcs, err)
	}

	moved := 0

	var failures []error

	for pid := range strings.FieldsSeq(string(data)) {
		err := fs.Write(cgroupInitProcs, pid)

		switch {
		case err == nil:
			moved++
		case errors.Is(err, syscall.ESRCH):
		default:
			failures = append(failures, fmt.Errorf("move process %s to %s: %w", pid, cgroupInit, err))
		}
	}

	return moved, errors.Join(failures...)
}

// rootFS is cgroupFS on the filesystem under root ("/" in a Pod).
type rootFS struct{ root string }

func newRootFS(root string) rootFS { return rootFS{root: root} }

func (fs rootFS) ReadFile(name string) ([]byte, error) {
	data, err := os.ReadFile(fs.path(name))
	if err != nil {
		return nil, fmt.Errorf("read cgroup file: %w", err)
	}

	return data, nil
}

func (fs rootFS) Mkdir(name string) error {
	err := os.MkdirAll(fs.path(name), 0o755)
	if err != nil {
		return fmt.Errorf("create cgroup: %w", err)
	}

	return nil
}

func (fs rootFS) Write(name string, data string) error {
	// NOTICE: no O_CREATE: every cgroup interface file exists once its
	// cgroup directory does.
	file, err := os.OpenFile(fs.path(name), os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return fmt.Errorf("open cgroup file: %w", err)
	}

	_, err = file.WriteString(data)

	return errors.Join(err, file.Close())
}

func (fs rootFS) path(name string) string {
	return filepath.Join(fs.root, filepath.FromSlash(strings.TrimPrefix(name, "/")))
}
