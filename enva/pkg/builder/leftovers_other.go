//go:build unix && !linux

package builder

func becomeSubreaper() {}

// stopLeftovers stops the step's process group. Without /proc and a child
// subreaper it cannot find processes that left the group; build Pods run
// on Linux.
func stopLeftovers(pgid int) []string {
	return stopProcessGroup(pgid)
}
