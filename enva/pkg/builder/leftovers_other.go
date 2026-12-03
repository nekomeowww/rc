//go:build unix && !linux

package builder

import (
	"strconv"
	"syscall"
	"time"
)

func becomeSubreaper() {}

// stopLeftovers stops the step's process group: SIGTERM, leftoverGrace to
// exit, then SIGKILL. Without /proc and a child subreaper it cannot find
// processes that left the group; build Pods run on Linux.
func stopLeftovers(pgid int) []string {
	if syscall.Kill(-pgid, 0) != nil {
		return nil
	}
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	deadline := time.Now().Add(leftoverGrace)
	for syscall.Kill(-pgid, 0) == nil {
		if time.Now().After(deadline) {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	return []string{"process group " + strconv.Itoa(pgid)}
}
