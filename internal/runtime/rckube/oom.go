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

package rckube

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultOOMPollInterval = 5 * time.Second
	maxOOMEvents           = 32
	maxOOMProcesses        = 5
)

// OOMProcess describes a process attributed to a cgroup OOM kill event.
type OOMProcess struct {
	PID      int    `json:"pid"`
	PPID     int    `json:"ppid"`
	Comm     string `json:"comm"`
	RSSBytes int64  `json:"rssBytes"`
}

// OOMKill records one observed increase in the cgroup OOM kill counter.
type OOMKill struct {
	Timestamp time.Time    `json:"timestamp"`
	Count     uint64       `json:"count"`
	Processes []OOMProcess `json:"processes,omitempty"`
}

// OOMSnapshot summarizes cgroup OOM kills observed by the supervisor.
type OOMSnapshot struct {
	TotalKills uint64    `json:"totalKills"`
	Kills      []OOMKill `json:"kills,omitempty"`
}

// Diagnostics combines managed service health and cgroup OOM telemetry.
type Diagnostics struct {
	Services []ServiceStatus `json:"services,omitempty"`
	OOM      OOMSnapshot     `json:"oom"`
}

// oomReader reads cgroup OOM kill counters and process snapshots.
type oomReader interface {
	ReadOOMKillCount() (uint64, error)
	SnapshotProcesses() (map[int]OOMProcess, error)
}

// WithOOMPollInterval overrides how often the supervisor polls cgroupfs for OOM kills.
func WithOOMPollInterval(interval time.Duration) SupervisorOption {
	return func(supervisor *Supervisor) {
		if interval > 0 {
			supervisor.oomPollInterval = interval
		}
	}
}

func withOOMReader(reader oomReader) SupervisorOption {
	return func(supervisor *Supervisor) {
		supervisor.oomReader = reader
	}
}

// OOMSnapshot returns a deep-copied snapshot of observed cgroup OOM kills.
func (supervisor *Supervisor) OOMSnapshot() OOMSnapshot {
	supervisor.oomMu.RLock()
	defer supervisor.oomMu.RUnlock()

	snapshot := OOMSnapshot{
		TotalKills: supervisor.oomTotalKills,
	}

	if len(supervisor.oomKills) > 0 {
		snapshot.Kills = make([]OOMKill, len(supervisor.oomKills))
		for index, event := range supervisor.oomKills {
			snapshot.Kills[index] = OOMKill{
				Timestamp: event.Timestamp,
				Count:     event.Count,
				Processes: slices.Clone(event.Processes),
			}
		}
	}

	return snapshot
}

// Diagnostics returns a snapshot of managed service health and cgroup OOM kills.
func (supervisor *Supervisor) Diagnostics() Diagnostics {
	return Diagnostics{
		Services: supervisor.ServiceStatuses(),
		OOM:      supervisor.OOMSnapshot(),
	}
}

// runOOMWatcher polls cgroupfs for OOM kill increases until ctx is cancelled.
// The returned function waits until the watcher goroutine has exited.
func (supervisor *Supervisor) runOOMWatcher(ctx context.Context) func() {
	reader := supervisor.oomReader
	if reader == nil {
		return func() {}
	}

	interval := supervisor.oomPollInterval
	if interval <= 0 {
		interval = defaultOOMPollInterval
	}

	var running sync.WaitGroup
	running.Go(func() {
		supervisor.watchOOM(ctx, reader, interval)
	})

	return running.Wait
}

func (supervisor *Supervisor) watchOOM(ctx context.Context, reader oomReader, interval time.Duration) {
	var (
		initialized bool
		prevCount   uint64
		prevProcs   map[int]OOMProcess
	)

	poll := func() {
		count, err := reader.ReadOOMKillCount()
		if err != nil {
			return
		}

		curProcs, procErr := reader.SnapshotProcesses()
		if procErr != nil {
			curProcs = nil
		}

		if !initialized {
			initialized = true
			prevCount = count
			prevProcs = curProcs

			if count > 0 {
				supervisor.oomMu.Lock()
				supervisor.oomTotalKills = count
				supervisor.oomMu.Unlock()
			}

			return
		}

		if count < prevCount {
			prevCount = count
			prevProcs = curProcs

			return
		}

		if count > prevCount {
			delta := count - prevCount
			candidates := diffOOMProcesses(prevProcs, curProcs)
			supervisor.recordOOMKill(delta, count, candidates, time.Now())
			prevCount = count
		}

		if curProcs != nil {
			prevProcs = curProcs
		}
	}

	poll()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			poll()
		}
	}
}

func (supervisor *Supervisor) recordOOMKill(delta, total uint64, candidates []OOMProcess, at time.Time) {
	event := OOMKill{
		Timestamp: at.UTC(),
		Count:     delta,
		Processes: slices.Clone(candidates),
	}

	supervisor.oomMu.Lock()
	supervisor.oomTotalKills = total
	supervisor.oomKills = append(supervisor.oomKills, event)

	if len(supervisor.oomKills) > maxOOMEvents {
		trimmed := make([]OOMKill, maxOOMEvents)
		copy(trimmed, supervisor.oomKills[len(supervisor.oomKills)-maxOOMEvents:])
		supervisor.oomKills = trimmed
	}

	supervisor.oomMu.Unlock()

	_, _ = fmt.Fprintf(
		supervisor.serviceLog,
		"rc-kube: detected %d cgroup OOM kill(s) (total=%d; candidates=[%s])\n",
		delta,
		total,
		formatOOMCandidates(candidates),
	)
}

func diffOOMProcesses(previous, current map[int]OOMProcess) []OOMProcess {
	if len(previous) == 0 {
		return nil
	}

	var candidates []OOMProcess

	for pid, proc := range previous {
		if _, stillRunning := current[pid]; !stillRunning {
			candidates = append(candidates, proc)
		}
	}

	if len(candidates) == 0 {
		return nil
	}

	slices.SortFunc(candidates, func(first, second OOMProcess) int {
		if first.RSSBytes != second.RSSBytes {
			return cmp.Compare(second.RSSBytes, first.RSSBytes)
		}

		return cmp.Compare(first.PID, second.PID)
	})

	if len(candidates) > maxOOMProcesses {
		candidates = candidates[:maxOOMProcesses]
	}

	return candidates
}

func formatOOMCandidates(candidates []OOMProcess) string {
	if len(candidates) == 0 {
		return "none"
	}

	parts := make([]string, len(candidates))
	for index, proc := range candidates {
		parts[index] = fmt.Sprintf("pid=%d comm=%s rss=%d", proc.PID, proc.Comm, proc.RSSBytes)
	}

	return strings.Join(parts, ", ")
}

// parseOOMKillCount parses the oom_kill field from cgroup v2 memory.events or
// cgroup v1 memory.oom_control content.
func parseOOMKillCount(content string) (uint64, bool, error) {
	for line := range strings.SplitSeq(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "oom_kill" {
			value, err := strconv.ParseUint(fields[1], 10, 64)
			if err != nil {
				return 0, false, fmt.Errorf("parse oom_kill value %q: %w", fields[1], err)
			}

			return value, true, nil
		}
	}

	return 0, false, nil
}

// parseProcSelfCgroupV2Path extracts the unified cgroup v2 hierarchy path from
// /proc/self/cgroup (line starting with "0::").
func parseProcSelfCgroupV2Path(content string) string {
	for line := range strings.SplitSeq(content, "\n") {
		if path, found := strings.CutPrefix(strings.TrimSpace(line), "0::"); found {
			return strings.TrimPrefix(path, "/")
		}
	}

	return ""
}

// parseProcSelfCgroupV1MemoryPath extracts the cgroup v1 memory controller path
// from /proc/self/cgroup.
func parseProcSelfCgroupV1MemoryPath(content string) string {
	for line := range strings.SplitSeq(content, "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), ":", 3)
		if len(parts) != 3 || parts[1] == "" {
			continue
		}

		for controller := range strings.SplitSeq(parts[1], ",") {
			if controller == "memory" {
				return strings.TrimPrefix(parts[2], "/")
			}
		}
	}

	return ""
}

// parseProcStat parses a /proc/<pid>/stat line into an OOMProcess.
// It handles comm values that contain spaces or parentheses by locating the
// first '(' and last ')'.
func parseProcStat(content string, pageSize int64) (OOMProcess, error) {
	openParen := strings.IndexByte(content, '(')
	closeParen := strings.LastIndexByte(content, ')')

	if openParen <= 0 || closeParen <= openParen {
		return OOMProcess{}, errors.New("invalid /proc stat format: missing comm delimiters")
	}

	pid, err := strconv.Atoi(strings.TrimSpace(content[:openParen]))
	if err != nil {
		return OOMProcess{}, fmt.Errorf("parse pid: %w", err)
	}

	comm := content[openParen+1 : closeParen]

	fields := strings.Fields(content[closeParen+1:])
	// After "(comm)", fields[0] is state (field 3), fields[1] is ppid (field 4),
	// and fields[21] is rss in pages (field 24).
	const (
		ppidFieldIndex = 1
		rssFieldIndex  = 21
	)

	if len(fields) <= rssFieldIndex {
		return OOMProcess{}, fmt.Errorf("invalid /proc stat format: expected at least %d fields after comm, got %d", rssFieldIndex+1, len(fields))
	}

	ppid, err := strconv.Atoi(fields[ppidFieldIndex])
	if err != nil {
		return OOMProcess{}, fmt.Errorf("parse ppid: %w", err)
	}

	rssPages, err := strconv.ParseInt(fields[rssFieldIndex], 10, 64)
	if err != nil {
		return OOMProcess{}, fmt.Errorf("parse rss: %w", err)
	}

	if rssPages < 0 {
		rssPages = 0
	}

	return OOMProcess{
		PID:      pid,
		PPID:     ppid,
		Comm:     comm,
		RSSBytes: rssPages * pageSize,
	}, nil
}
