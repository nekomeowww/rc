//go:build linux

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

package safemount

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// FindHolders returns the processes that use the file system with st_dev
// device through an open file descriptor, their working directory, their
// root directory, or a memory-mapped file. It reports at most one Holder per
// process and kind, includes the calling process (an open Dir is a holder),
// and skips processes that exit during the scan or that the caller may not
// inspect. Threads that changed their working directory alone
// (unshare(CLONE_FS)) are not inspected.
//
// Reference: https://man7.org/linux/man-pages/man5/proc_pid_fd.5.html
// Reference: https://man7.org/linux/man-pages/man5/proc_pid_maps.5.html
func FindHolders(device uint64, opts ...Option) ([]Holder, error) {
	o := options{procRoot: "/proc"}
	for _, opt := range opts {
		opt(&o)
	}

	entries, err := os.ReadDir(o.procRoot)
	if err != nil {
		return nil, fmt.Errorf("list processes: %w", err)
	}

	holders := make([]Holder, 0)
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}

		found, err := findProcessHolders(filepath.Join(o.procRoot, entry.Name()), pid, device, o.tree)
		if err != nil {
			return nil, err
		}

		holders = append(holders, found...)
	}

	return holders, nil
}

// findProcessHolders inspects one /proc/<pid> directory. A non-empty tree
// limits it to files at or below that path inside the file system.
func findProcessHolders(dir string, pid int, device uint64, tree string) ([]Holder, error) {
	scan := &processScan{dir: dir, device: device, tree: tree}
	kinds := make([]string, 0, 4)

	for _, link := range []string{"cwd", "root"} {
		on, err := scan.linkHeld(filepath.Join(dir, link))
		if err != nil {
			return nil, err
		}
		if on {
			kinds = append(kinds, link)
		}
	}

	on, err := scan.dirHeld(filepath.Join(dir, "fd"))
	if err != nil {
		return nil, err
	}
	if on {
		kinds = append(kinds, "fd")
	}

	on, err = scan.mapHeld()
	if err != nil {
		return nil, err
	}
	if on {
		kinds = append(kinds, "map")
	}

	if len(kinds) == 0 {
		return nil, nil
	}

	comm := ""

	data, err := os.ReadFile(filepath.Join(dir, "comm"))
	if err == nil {
		comm = strings.TrimSpace(string(data))
	}

	holders := make([]Holder, 0, len(kinds))
	for _, kind := range kinds {
		holders = append(holders, Holder{
			PID:  pid,
			Comm: comm,
			Kind: kind,
		})
	}

	return holders, nil
}

// processScan checks the files of one process against a device and, when
// tree is set, a tree inside its file system.
type processScan struct {
	dir    string
	device uint64
	tree   string
	// mounts is the mountinfo of the process, read on first use.
	mounts map[uint64]mountEntry
}

// linkHeld reports whether the file that the /proc magic link refers to is
// on the device and, with a tree, at or below it. A file whose path inside
// the file system cannot be read counts as held.
func (s *processScan) linkHeld(link string) (bool, error) {
	var st unix.Stat_t

	err := unix.Stat(link, &st)
	if err != nil {
		return false, ignoreGone(link, err)
	}

	if uint64(st.Dev) != s.device { //nolint:unconvert // st.Dev is uint32 on some GOARCH values.
		return false, nil
	}

	if s.tree == "" {
		return true, nil
	}

	if s.mounts == nil {
		s.mounts, err = readMountInfo(filepath.Join(s.dir, "mountinfo"))
		if err != nil {
			// NOTICE: a process whose mounts cannot be read is assumed to
			// hold the tree, so a busy claim is never reported idle.
			return ignoreGone(link, err) == nil, nil
		}
	}

	fsPath, ok, err := pathInFilesystem(link, s.mounts)
	if err != nil {
		return ignoreGone(link, err) == nil, nil
	}

	return !ok || inTree(fsPath, s.tree), nil
}

// dirHeld reports whether a magic link in a /proc directory such as fd or
// map_files is held.
func (s *processScan) dirHeld(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, ignoreGone(dir, err)
	}

	for _, entry := range entries {
		on, err := s.linkHeld(filepath.Join(dir, entry.Name()))
		if err != nil || on {
			return on, err
		}
	}

	return false, nil
}

// mapHeld reports whether the process maps a held file. With a tree it reads
// map_files, whose links carry the mount of each mapping; maps names only the
// device, so it is the fallback when map_files cannot be read (it needs
// CAP_SYS_ADMIN).
func (s *processScan) mapHeld() (bool, error) {
	maps := filepath.Join(s.dir, "maps")

	on, err := mapOnDevice(maps, s.device)
	if err != nil || !on || s.tree == "" {
		return on, err
	}

	mapFiles := filepath.Join(s.dir, "map_files")

	entries, err := os.ReadDir(mapFiles)
	if err != nil {
		return true, ignoreGone(mapFiles, err)
	}

	for _, entry := range entries {
		on, err := s.linkHeld(filepath.Join(mapFiles, entry.Name()))
		if err != nil || on {
			return on, err
		}
	}

	return false, nil
}

// inTree reports whether fsPath is root or below it.
func inTree(fsPath, root string) bool {
	return root == "/" || fsPath == root || strings.HasPrefix(fsPath, root+"/")
}

// mountEntry is one line of /proc/<pid>/mountinfo: the path inside the file
// system that the mount exposes, and where the process sees it.
type mountEntry struct {
	root       string
	mountPoint string
}

// readMountInfo reads /proc/<pid>/mountinfo by mount ID. Each line reads
// "id parent major:minor root mount-point options ...", with spaces, tabs,
// newlines, and backslashes in paths escaped as octal.
//
// Reference: https://man7.org/linux/man-pages/man5/proc_pid_mountinfo.5.html
func readMountInfo(name string) (map[uint64]mountEntry, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}

	mounts := make(map[uint64]mountEntry)

	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}

		id, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			continue
		}

		mounts[id] = mountEntry{
			root:       unescapeMountInfo(fields[3]),
			mountPoint: unescapeMountInfo(fields[4]),
		}
	}

	return mounts, nil
}

// unescapeMountInfo decodes the \ooo octal escapes of a mountinfo path.
func unescapeMountInfo(field string) string {
	if !strings.Contains(field, `\`) {
		return field
	}

	var b strings.Builder

	for i := 0; i < len(field); i++ {
		if field[i] == '\\' && i+3 < len(field) {
			value, err := strconv.ParseUint(field[i+1:i+4], 8, 8)
			if err == nil {
				b.WriteByte(byte(value))

				i += 3

				continue
			}
		}

		b.WriteByte(field[i])
	}

	return b.String()
}

// pathInFilesystem returns the path inside its file system of the file that
// a /proc magic link refers to: the root of its mount (by statx mount ID),
// joined with the link target below the mount point. It reports false when
// the target is not a path that the mount table of the process explains,
// such as a file outside the root of the process.
func pathInFilesystem(link string, mounts map[uint64]mountEntry) (string, bool, error) {
	var stx unix.Statx_t

	err := unix.Statx(unix.AT_FDCWD, link, 0, unix.STATX_MNT_ID, &stx)
	if err != nil {
		return "", false, fmt.Errorf("statx %s: %w", link, err)
	}

	if stx.Mask&unix.STATX_MNT_ID == 0 {
		return "", false, nil
	}

	target, err := os.Readlink(link)
	if err != nil {
		return "", false, fmt.Errorf("read link %s: %w", link, err)
	}

	// NOTICE: the kernel appends " (deleted)" to the target of an unlinked
	// file (proc_pid_fd(5)); the rest of the path still places it.
	target = strings.TrimSuffix(target, " (deleted)")

	mount, found := mounts[stx.Mnt_id]
	if !found || !strings.HasPrefix(target, "/") {
		return "", false, nil
	}

	rel, ok := strings.CutPrefix(target, mount.mountPoint)
	if !ok || (rel != "" && mount.mountPoint != "/" && !strings.HasPrefix(rel, "/")) {
		return "", false, nil
	}

	return filepath.Join(mount.root, "/", rel), true, nil
}

// mapOnDevice reports whether a line of /proc/<pid>/maps maps a file on
// device. Each line reads "address perms offset major:minor inode path" with
// major and minor in hexadecimal; inode 0 marks an anonymous mapping.
func mapOnDevice(maps string, device uint64) (bool, error) {
	file, err := os.Open(maps)
	if err != nil {
		return false, ignoreGone(maps, err)
	}
	defer func() { _ = file.Close() }()

	major := uint64(unix.Major(device))
	minor := uint64(unix.Minor(device))

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 5 || fields[4] == "0" {
			continue
		}

		majorText, minorText, ok := strings.Cut(fields[3], ":")
		if !ok {
			continue
		}

		lineMajor, majorErr := strconv.ParseUint(majorText, 16, 32)
		lineMinor, minorErr := strconv.ParseUint(minorText, 16, 32)
		if majorErr == nil && minorErr == nil && lineMajor == major && lineMinor == minor {
			return true, nil
		}
	}

	err = scanner.Err()
	if err != nil {
		return false, ignoreGone(maps, err)
	}

	return false, nil
}

// ignoreGone drops the errors of a process that exited during the scan
// (ENOENT, ESRCH) or that the caller may not inspect (EACCES, EPERM).
func ignoreGone(name string, err error) error {
	for _, gone := range []syscall.Errno{unix.ENOENT, unix.ESRCH, unix.EACCES, unix.EPERM} {
		if errors.Is(err, gone) {
			return nil
		}
	}

	return fmt.Errorf("inspect %s: %w", name, err)
}
