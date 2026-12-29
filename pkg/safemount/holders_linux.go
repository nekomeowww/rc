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

		found, err := findProcessHolders(filepath.Join(o.procRoot, entry.Name()), pid, device)
		if err != nil {
			return nil, err
		}

		holders = append(holders, found...)
	}

	return holders, nil
}

// findProcessHolders inspects one /proc/<pid> directory.
func findProcessHolders(dir string, pid int, device uint64) ([]Holder, error) {
	kinds := make([]string, 0, 4)

	for _, link := range []string{"cwd", "root"} {
		on, err := linkOnDevice(filepath.Join(dir, link), device)
		if err != nil {
			return nil, err
		}
		if on {
			kinds = append(kinds, link)
		}
	}

	on, err := fdOnDevice(filepath.Join(dir, "fd"), device)
	if err != nil {
		return nil, err
	}
	if on {
		kinds = append(kinds, "fd")
	}

	on, err = mapOnDevice(filepath.Join(dir, "maps"), device)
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

// linkOnDevice reports whether the file that the /proc magic link refers to
// is on device.
func linkOnDevice(link string, device uint64) (bool, error) {
	var st unix.Stat_t

	err := unix.Stat(link, &st)
	if err != nil {
		return false, ignoreGone(link, err)
	}

	return uint64(st.Dev) == device, nil //nolint:unconvert // st.Dev is uint32 on some GOARCH values.
}

func fdOnDevice(dir string, device uint64) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, ignoreGone(dir, err)
	}

	for _, entry := range entries {
		on, err := linkOnDevice(filepath.Join(dir, entry.Name()), device)
		if err != nil || on {
			return on, err
		}
	}

	return false, nil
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
