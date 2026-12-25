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
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	rootProcs = "/sys/fs/cgroup/cgroup.procs"
	initProcs = "/sys/fs/cgroup/init/cgroup.procs"
	subtree   = "/sys/fs/cgroup/cgroup.subtree_control"

	controllerIO     = "io"
	controllerMemory = "memory"
)

// Lines in the proc_pid_mountinfo(5) format, with placeholder IDs.
const (
	mountInfoRoot = "22 1 0:21 / / rw,relatime - overlay rootfs rw\n"
	// mountInfoCgroup is the cgroup2 mount of a private cgroup namespace,
	// rooted at the root of that namespace.
	mountInfoCgroup = "30 22 0:26 / /sys/fs/cgroup rw,nosuid,nodev,noexec,relatime - cgroup2 cgroup rw\n"
)

// enables returns the cgroup.subtree_control writes that enable controllers.
func enables(controllers ...string) []string {
	return lo.Map(controllers, func(controller string, _ int) string { return "+" + controller })
}

// fakeCgroupFS behaves like cgroupfs where the nesting step needs it: a PID
// written to init/cgroup.procs leaves the root cgroup.procs, and writes can
// fail one by one.
type fakeCgroupFS struct {
	mu     sync.Mutex
	files  map[string]string
	dirs   map[string]bool
	writes map[string][]string
	// fail holds the errors the next writes of "name data" return, in order.
	fail map[string][]error
	// onWrite runs before every write.
	onWrite func()
}

// newFakeCgroupFS returns a cgroup v2 namespace root with controllers
// available, subtree enabled, and procs in the root cgroup.
func newFakeCgroupFS(controllers, subtreeControl string, procs ...string) *fakeCgroupFS {
	return &fakeCgroupFS{
		files: map[string]string{
			"/proc/self/cgroup":                 "0::/\n",
			"/proc/self/mountinfo":              mountInfoRoot + mountInfoCgroup,
			"/sys/fs/cgroup/cgroup.controllers": controllers + "\n",
			subtree:                             subtreeControl + "\n",
			rootProcs:                           strings.Join(procs, "\n") + "\n",
		},
		dirs:   map[string]bool{"/sys/fs/cgroup": true},
		writes: make(map[string][]string),
		fail:   make(map[string][]error),
	}
}

func (f *fakeCgroupFS) ReadFile(name string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	data, ok := f.files[name]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}

	return []byte(data), nil
}

func (f *fakeCgroupFS) Mkdir(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.dirs[name] = true

	return nil
}

func (f *fakeCgroupFS) Write(name string, data string) error {
	if f.onWrite != nil {
		f.onWrite()
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if !f.dirs[path.Dir(name)] {
		return &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}

	f.writes[name] = append(f.writes[name], data)

	if name == initProcs {
		// The process leaves the root cgroup, moved or exited.
		lines := strings.Fields(f.files[rootProcs])
		f.files[rootProcs] = strings.Join(slices.DeleteFunc(lines, func(pid string) bool { return pid == data }), "\n")
	}

	key := name + " " + data
	if errs := f.fail[key]; len(errs) > 0 {
		f.fail[key] = errs[1:]

		return &fs.PathError{Op: "write", Path: name, Err: errs[0]}
	}

	if name == subtree {
		f.files[subtree] = strings.TrimSpace(f.files[subtree]+" "+strings.TrimPrefix(data, "+")) + "\n"
	}

	return nil
}

func (f *fakeCgroupFS) failNext(name, data string, err error) {
	f.fail[name+" "+data] = append(f.fail[name+" "+data], err)
}

func (f *fakeCgroupFS) written(name string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.writes[name])
}

func TestNestCgroup(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// In lazy mode the Docker sidecar runs `docker-init -- dockerd` and
	// skips dockerd-entrypoint.sh, and with it the cgroup v2 nesting step of
	// the dind script. In a Kata Containers guest every process of the
	// container stays in the root of its cgroup namespace, whose
	// cgroup.subtree_control lacks io and memory, so dockerd could not
	// enable them and `docker run --memory` failed with "cannot enter
	// cgroupv2 ... it is in threaded mode".
	//
	// The docker Module now moves the processes into an init cgroup and
	// enables the missing controllers before it starts dockerd.
	t.Run("moves the processes and enables the missing controllers", func(t *testing.T) {
		t.Parallel()

		cgroup := newFakeCgroupFS("cpuset cpu io memory hugetlb pids rdma", "cpuset cpu pids", "1", "7")

		nesting, err := nestCgroup(cgroup)
		require.NoError(t, err)

		assert.Equal(t, []string{"1", "7"}, cgroup.written(initProcs))
		assert.Equal(t, enables(controllerIO, controllerMemory, "hugetlb", "rdma"), cgroup.written(subtree))
		assert.Equal(t, cgroupNesting{Moved: 2, Enabled: []string{controllerIO, controllerMemory, "hugetlb", "rdma"}}, nesting)
	})

	t.Run("does nothing when every controller is enabled", func(t *testing.T) {
		t.Parallel()

		cgroup := newFakeCgroupFS("cpuset cpu io memory pids", "cpu cpuset io memory pids", "1")

		nesting, err := nestCgroup(cgroup)
		require.NoError(t, err)

		assert.Zero(t, nesting)
		assert.Empty(t, cgroup.writes)
		assert.NotContains(t, cgroup.dirs, "/sys/fs/cgroup/init")
	})

	t.Run("does nothing without cgroup v2", func(t *testing.T) {
		t.Parallel()

		cgroup := newFakeCgroupFS("", "", "1")
		delete(cgroup.files, "/sys/fs/cgroup/cgroup.controllers")

		nesting, err := nestCgroup(cgroup)
		require.NoError(t, err)

		assert.Zero(t, nesting)
		assert.Empty(t, cgroup.writes)
	})

	t.Run("does nothing outside the root of its cgroup namespace", func(t *testing.T) {
		t.Parallel()

		// Without a cgroup namespace, /sys/fs/cgroup is the root of the
		// node, and its processes are not this container's.
		cgroup := newFakeCgroupFS("cpuset cpu io memory hugetlb pids", "cpuset cpu io memory pids", "1")
		cgroup.files["/proc/self/cgroup"] = "0::/kubepods.slice/pod.slice/container.scope\n"

		nesting, err := nestCgroup(cgroup)
		require.NoError(t, err)

		assert.Zero(t, nesting)
		assert.Empty(t, cgroup.writes)
	})

	// ROOT CAUSE:
	//
	// nestCgroup checked only that this process is in the root of its
	// cgroup namespace. A container with a private cgroup namespace and a
	// bind mount of the node's cgroup hierarchy at /sys/fs/cgroup passed
	// that check, so the step created init and enabled controllers in the
	// node's cgroups instead of the container's.
	//
	// nestCgroup now also requires /sys/fs/cgroup to be a cgroup2 mount
	// rooted at the root of the cgroup namespace, which mountinfo shows as
	// "/"; an ancestor of the namespace root shows as "/..".
	for _, tc := range []struct {
		name      string
		mountInfo string
	}{
		{
			name:      "does nothing on a bind mount of the node's cgroup hierarchy",
			mountInfo: mountInfoRoot + "31 22 0:26 /../../.. /sys/fs/cgroup rw,relatime - cgroup2 cgroup rw\n",
		},
		{
			name:      "does nothing on a cgroup mount below the namespace root",
			mountInfo: mountInfoRoot + "31 22 0:26 /init /sys/fs/cgroup rw,relatime - cgroup2 cgroup rw\n",
		},
		{
			name:      "does nothing when the top mount at /sys/fs/cgroup is not cgroup2",
			mountInfo: mountInfoRoot + mountInfoCgroup + "32 30 0:27 / /sys/fs/cgroup rw,relatime - tmpfs none rw\n",
		},
		{
			name:      "does nothing without a mount at /sys/fs/cgroup",
			mountInfo: mountInfoRoot,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cgroup := newFakeCgroupFS("cpuset cpu io memory pids", "cpuset cpu", "1")
			cgroup.files["/proc/self/mountinfo"] = tc.mountInfo

			nesting, err := nestCgroup(cgroup)
			require.NoError(t, err)

			assert.Zero(t, nesting)
			assert.Empty(t, cgroup.writes)
			assert.NotContains(t, cgroup.dirs, "/sys/fs/cgroup/init")
		})
	}

	t.Run("skips a process that exited", func(t *testing.T) {
		t.Parallel()

		cgroup := newFakeCgroupFS("cpu memory", "cpu", "1", "7", "9")
		cgroup.failNext(initProcs, "7", syscall.ESRCH)

		nesting, err := nestCgroup(cgroup)
		require.NoError(t, err)

		assert.Equal(t, []string{"1", "7", "9"}, cgroup.written(initProcs))
		assert.Equal(t, cgroupNesting{Moved: 2, Enabled: []string{controllerMemory}}, nesting)
	})

	t.Run("enables the other controllers when one fails", func(t *testing.T) {
		t.Parallel()

		cgroup := newFakeCgroupFS("cpu io memory rdma", "cpu", "1")
		cgroup.failNext(subtree, "+"+controllerIO, syscall.EINVAL)

		nesting, err := nestCgroup(cgroup)
		require.ErrorIs(t, err, syscall.EINVAL)
		require.ErrorContains(t, err, "enable cgroup controller io")

		assert.Equal(t, enables(controllerIO, controllerMemory, "rdma"), cgroup.written(subtree))
		assert.Equal(t, cgroupNesting{Moved: 1, Enabled: []string{controllerMemory, "rdma"}}, nesting)
	})

	t.Run("moves new processes when a controller reports busy", func(t *testing.T) {
		t.Parallel()

		// A process that joined the root cgroup after the move, for
		// example a `kubectl exec`, makes the write fail with EBUSY.
		cgroup := newFakeCgroupFS("cpu memory", "cpu", "1")
		cgroup.failNext(subtree, "+"+controllerMemory, syscall.EBUSY)
		cgroup.onWrite = func() {
			cgroup.mu.Lock()
			defer cgroup.mu.Unlock()

			if len(cgroup.writes[initProcs]) == 1 && len(cgroup.writes[subtree]) == 0 {
				cgroup.files[rootProcs] += "\n12\n"
			}
		}

		nesting, err := nestCgroup(cgroup)
		require.NoError(t, err)

		assert.Equal(t, []string{"1", "12"}, cgroup.written(initProcs))
		assert.Equal(t, enables(controllerMemory, controllerMemory), cgroup.written(subtree))
		assert.Equal(t, cgroupNesting{Moved: 2, Enabled: []string{controllerMemory}}, nesting)
	})

	t.Run("gives up on a controller that stays busy", func(t *testing.T) {
		t.Parallel()

		cgroup := newFakeCgroupFS("cpu memory", "cpu", "1")
		for range maxNestAttempts {
			cgroup.failNext(subtree, "+"+controllerMemory, syscall.EBUSY)
		}

		nesting, err := nestCgroup(cgroup)
		require.ErrorIs(t, err, syscall.EBUSY)

		assert.Len(t, cgroup.written(subtree), maxNestAttempts)
		assert.Equal(t, cgroupNesting{Moved: 1}, nesting)
	})
}
