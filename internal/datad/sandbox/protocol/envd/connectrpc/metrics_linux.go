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

package envdconnectrpc

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func readMemoryUsage() (uint64, uint64) {
	cgroupInfo, _ := os.ReadFile("/proc/self/cgroup")

	if total, used, ok := readCgroupV2Memory(string(cgroupInfo)); ok {
		return total, used
	}

	if total, used, ok := readCgroupV1Memory(string(cgroupInfo)); ok {
		return total, used
	}

	return readProcMeminfo()
}

func readCgroupV2Memory(cgroupInfo string) (uint64, uint64, bool) {
	var dirs []string

	for line := range strings.SplitSeq(cgroupInfo, "\n") {
		if rel, found := strings.CutPrefix(strings.TrimSpace(line), "0::"); found {
			rel = strings.TrimPrefix(rel, "/")
			if rel != "" {
				dirs = append(dirs, filepath.Join("/sys/fs/cgroup", rel))
			}

			break
		}
	}

	dirs = append(dirs, "/sys/fs/cgroup")

	for _, dir := range dirs {
		curBytes, err := os.ReadFile(filepath.Join(dir, "memory.current"))
		if err != nil {
			continue
		}

		used, ok := parseCgroupMemoryCurrent(string(curBytes))
		if !ok {
			continue
		}

		maxBytes, err := os.ReadFile(filepath.Join(dir, "memory.max"))
		if err == nil {
			if total, hasLimit := parseCgroupMemoryLimit(string(maxBytes)); hasLimit {
				return total, used, true
			}
		}

		memTotal, _ := readProcMeminfo()

		return memTotal, used, true
	}

	return 0, 0, false
}

func readCgroupV1Memory(cgroupInfo string) (uint64, uint64, bool) {
	var dirs []string

	for line := range strings.SplitSeq(cgroupInfo, "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), ":", 3)
		if len(parts) != 3 || parts[1] == "" {
			continue
		}

		for controller := range strings.SplitSeq(parts[1], ",") {
			if controller == "memory" {
				rel := strings.TrimPrefix(parts[2], "/")
				if rel != "" {
					dirs = append(dirs, filepath.Join("/sys/fs/cgroup/memory", rel))
				}

				break
			}
		}
	}

	dirs = append(dirs, "/sys/fs/cgroup/memory")

	for _, dir := range dirs {
		usageBytes, err := os.ReadFile(filepath.Join(dir, "memory.usage_in_bytes"))
		if err != nil {
			continue
		}

		used, ok := parseCgroupMemoryCurrent(string(usageBytes))
		if !ok {
			continue
		}

		limitBytes, err := os.ReadFile(filepath.Join(dir, "memory.limit_in_bytes"))
		if err == nil {
			if total, hasLimit := parseCgroupMemoryLimit(string(limitBytes)); hasLimit {
				return total, used, true
			}
		}

		memTotal, _ := readProcMeminfo()

		return memTotal, used, true
	}

	return 0, 0, false
}

func readProcMeminfo() (uint64, uint64) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0
	}

	return parseMeminfo(string(data))
}

func readDiskUsage(path string) (uint64, uint64) {
	if path == "" {
		path = "/"
	}

	var stat syscall.Statfs_t

	err := syscall.Statfs(path, &stat)
	if err != nil {
		return 0, 0
	}

	if stat.Bsize <= 0 {
		return 0, 0
	}

	blockSize := uint64(stat.Bsize)
	total := stat.Blocks * blockSize
	free := stat.Bfree * blockSize

	if free >= total {
		return total, 0
	}

	return total, total - free
}
