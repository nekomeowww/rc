package fslayer

import (
	"bufio"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

// MountPoints returns the mount points listed in a /proc/self/mountinfo
// stream, except the root, sorted. Recording a root filesystem skips them:
// they hold kernel filesystems, Kubernetes-managed files, and volumes, not
// what a setup installed.
//
// See https://man7.org/linux/man-pages/man5/proc_pid_mountinfo.5.html
func MountPoints(r io.Reader) ([]string, error) {
	seen := map[string]struct{}{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		// The fifth field is the mount point.
		if len(fields) < 5 {
			continue
		}
		point := unescapeMountinfo(fields[4])
		if point == "/" {
			continue
		}
		seen[point] = struct{}{}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read mountinfo: %w", err)
	}

	return slices.Sorted(maps.Keys(seen)), nil
}

// unescapeMountinfo decodes the octal escapes (\040 for space, \011, \012,
// \134) the kernel writes in mountinfo paths.
func unescapeMountinfo(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}

	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) && isOctal(s[i+1]) && isOctal(s[i+2]) && isOctal(s[i+3]) {
			b.WriteByte((s[i+1]-'0')<<6 | (s[i+2]-'0')<<3 | (s[i+3] - '0'))
			i += 3
			continue
		}
		b.WriteByte(s[i])
	}

	return b.String()
}

func isOctal(c byte) bool {
	return c >= '0' && c <= '7'
}
