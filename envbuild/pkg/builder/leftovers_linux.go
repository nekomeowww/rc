package builder

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

var subreaperOnce sync.Once

// becomeSubreaper makes processes orphaned below envbuild reparent to it
// instead of to PID 1, so stopLeftovers also finds daemons that called
// setsid. In the build container envbuild is PID 1 and already gets them.
func becomeSubreaper() {
	subreaperOnce.Do(func() {
		_ = unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0)
	})
}

// stopLeftovers stops every process below envbuild after a step finished:
// SIGTERM, leftoverGrace to exit, then SIGKILL, reaping them as they exit.
// It returns the names of the processes it found. Steps run one at a time,
// so every process below envbuild at this point belongs to the step.
func stopLeftovers(int) []string {
	initial := descendants()
	if len(initial) == 0 {
		return nil
	}
	names := make([]string, 0, len(initial))
	for _, p := range initial {
		names = append(names, p.name)
	}
	signalAll(initial, syscall.SIGTERM)
	if waitGone(leftoverGrace) {
		return names
	}
	signalAll(descendants(), syscall.SIGKILL)
	waitGone(leftoverGrace)

	return names
}

type proc struct {
	pid  int
	ppid int
	name string
}

func signalAll(procs []proc, sig syscall.Signal) {
	for _, p := range procs {
		_ = syscall.Kill(p.pid, sig)
	}
}

// waitGone reaps exited children until no process is left below envbuild,
// or timeout passes.
func waitGone(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		alive := descendants()
		if len(alive) == 0 {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// descendants lists the live processes below this one, reaping the exited
// children it finds on the way.
func descendants() []proc {
	self := os.Getpid()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	children := map[int][]proc{}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		p, state, ok := readStat(pid)
		if !ok {
			continue
		}
		if state == 'Z' {
			if p.ppid == self {
				var status syscall.WaitStatus
				_, _ = syscall.Wait4(pid, &status, syscall.WNOHANG, nil)
			}
			continue
		}
		children[p.ppid] = append(children[p.ppid], p)
	}
	var out []proc
	queue := []int{self}
	for len(queue) > 0 {
		parent := queue[0]
		queue = queue[1:]
		for _, child := range children[parent] {
			out = append(out, child)
			queue = append(queue, child.pid)
		}
	}

	return out
}

// readStat parses pid, state, ppid, and the command name from
// /proc/<pid>/stat (`man 5 proc`). The name is in parentheses and may hold
// spaces or parentheses itself, so fields are read after the last ')'.
func readStat(pid int) (proc, byte, bool) {
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return proc{}, 0, false
	}
	s := string(raw)
	open := strings.IndexByte(s, '(')
	closing := strings.LastIndexByte(s, ')')
	if open < 0 || closing < open {
		return proc{}, 0, false
	}
	fields := strings.Fields(s[closing+1:])
	if len(fields) < 2 || len(fields[0]) != 1 {
		return proc{}, 0, false
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return proc{}, 0, false
	}

	return proc{
		pid:  pid,
		ppid: ppid,
		name: s[open+1 : closing],
	}, fields[0][0], true
}
