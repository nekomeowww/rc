package builder

import (
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/prometheus/procfs"
	"github.com/samber/lo"
	"golang.org/x/sys/unix"
)

var subreaperOnce sync.Once

// becomeSubreaper makes processes orphaned below enva reparent to it
// instead of to PID 1, so stopLeftovers also finds daemons that called
// setsid. In the build container enva is PID 1 and already gets them.
func becomeSubreaper() {
	subreaperOnce.Do(func() {
		_ = unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0)
	})
}

// stopLeftovers stops every process below enva after a step finished:
// SIGTERM, leftoverGrace to exit, then SIGKILL, reaping them as they exit.
// It returns the names of the processes it found. Steps run one at a time,
// so every process below enva at this point belongs to the step.
func stopLeftovers(int) []string {
	initial := descendants()
	if len(initial) == 0 {
		return nil
	}

	names := lo.Map(initial, func(p proc, _ int) string { return p.name })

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

// waitGone reaps exited children until no process is left below enva,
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

	procs, err := procfs.AllProcs()
	if err != nil {
		return nil
	}

	children := make(map[int][]proc, len(procs))

	for _, entry := range procs {
		// A process that exited since the listing, or a stat file missing
		// fields (gVisor), is skipped.
		stat, err := entry.Stat()
		if err != nil {
			continue
		}

		p := proc{
			pid:  stat.PID,
			ppid: stat.PPID,
			name: stat.Comm,
		}
		if stat.State == "Z" {
			if p.ppid == self {
				var status syscall.WaitStatus

				_, _ = syscall.Wait4(p.pid, &status, syscall.WNOHANG, nil)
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
