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

package supervisor

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

type linuxOOMReader struct {
	cgroupRoot string
	procRoot   string
	pageSize   int64
}

func newPlatformOOMReader() oomReader {
	return &linuxOOMReader{
		cgroupRoot: "/sys/fs/cgroup",
		procRoot:   "/proc",
		pageSize:   int64(os.Getpagesize()),
	}
}

func (reader *linuxOOMReader) ReadOOMKillCount() (uint64, error) {
	cgroupInfo, _ := os.ReadFile(filepath.Join(reader.procRoot, "self", "cgroup"))
	candidates := reader.oomFileCandidates(string(cgroupInfo))

	var lastErr error

	for _, path := range candidates {
		data, err := os.ReadFile(path)
		if err != nil {
			lastErr = err
			continue
		}

		count, found, err := parseOOMKillCount(string(data))
		if err != nil {
			lastErr = err
			continue
		}

		if found {
			return count, nil
		}
	}

	if lastErr != nil {
		return 0, fmt.Errorf("read cgroup oom_kill count: %w", lastErr)
	}

	return 0, errors.New("cgroup oom_kill counter not found")
}

func (reader *linuxOOMReader) SnapshotProcesses() (map[int]OOMProcess, error) {
	entries, err := os.ReadDir(reader.procRoot)
	if err != nil {
		return nil, fmt.Errorf("read proc root: %w", err)
	}

	procs := make(map[int]OOMProcess)

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		_, err = strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}

		data, err := os.ReadFile(filepath.Join(reader.procRoot, entry.Name(), "stat"))
		if err != nil {
			continue
		}

		proc, err := parseProcStat(string(data), reader.pageSize)
		if err != nil {
			continue
		}

		procs[proc.PID] = proc
	}

	return procs, nil
}

func (reader *linuxOOMReader) oomFileCandidates(cgroupInfo string) []string {
	var paths []string

	if relV2 := parseProcSelfCgroupV2Path(cgroupInfo); relV2 != "" {
		paths = append(paths, filepath.Join(reader.cgroupRoot, relV2, "memory.events"))
	}

	paths = append(paths, filepath.Join(reader.cgroupRoot, "memory.events"))

	if relV1 := parseProcSelfCgroupV1MemoryPath(cgroupInfo); relV1 != "" {
		paths = append(paths, filepath.Join(reader.cgroupRoot, "memory", relV1, "memory.oom_control"))
	}

	paths = append(paths, filepath.Join(reader.cgroupRoot, "memory", "memory.oom_control"))

	return paths
}
