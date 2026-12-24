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

package envdserver

import (
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
	"github.com/nekomeowww/rc/pkg/echox"
)

// unlimitedCgroupMemoryBytes treats cgroup v1 sentinel limits (>= 1 EiB) as
// unlimited so we fall back to host /proc/meminfo MemTotal.
const unlimitedCgroupMemoryBytes uint64 = 1 << 60

// MetricsResponse is the E2B-compatible JSON payload returned by GET /metrics.
//
// NOTICE: Keep this wire payload aligned with upstream E2B envd (host/metrics.go)
// without rc-specific fields such as managed service statuses. rc-kube's own
// diagnostics remain available via `rc-kube diagnostics` over the local unix
// socket regardless of whether the Data Plane (datad/envd) is enabled.
type MetricsResponse struct {
	Timestamp int64                  `json:"ts"`
	CPUCount  int                    `json:"cpu_count"`           //nolint:tagliatelle // E2B envd /metrics wire format uses snake_case.
	MemTotal  uint64                 `json:"mem_total"`           //nolint:tagliatelle // E2B envd /metrics wire format uses snake_case.
	MemUsed   uint64                 `json:"mem_used"`            //nolint:tagliatelle // E2B envd /metrics wire format uses snake_case.
	DiskUsed  uint64                 `json:"disk_used"`           //nolint:tagliatelle // E2B envd /metrics wire format uses snake_case.
	DiskTotal uint64                 `json:"disk_total"`          //nolint:tagliatelle // E2B envd /metrics wire format uses snake_case.
	OOMKills  []rcsupervisor.OOMKill `json:"oom_kills,omitempty"` //nolint:tagliatelle // E2B envd /metrics wire format uses snake_case.
}

func (s *Server) handleMetrics(_ *echo.Context) (echox.Response, error) {
	memTotal, memUsed := readMemoryUsage()
	diskTotal, diskUsed := readDiskUsage(s.env.HomeDir)

	var oomKills []rcsupervisor.OOMKill
	if s.supervisor != nil {
		oomKills = s.supervisor.OOMSnapshot().Kills
	}

	return echox.JSON(http.StatusOK, MetricsResponse{
		Timestamp: time.Now().Unix(),
		CPUCount:  runtime.NumCPU(),
		MemTotal:  memTotal,
		MemUsed:   memUsed,
		DiskUsed:  diskUsed,
		DiskTotal: diskTotal,
		OOMKills:  oomKills,
	}), nil
}

// parseCgroupMemoryLimit parses a cgroup memory limit file (memory.max or
// memory.limit_in_bytes). Returns ok=false for "max" or sentinel unlimited values.
func parseCgroupMemoryLimit(raw string) (uint64, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "max" {
		return 0, false
	}

	value, err := strconv.ParseUint(trimmed, 10, 64)
	if err != nil || value == 0 || value >= unlimitedCgroupMemoryBytes {
		return 0, false
	}

	return value, true
}

// parseCgroupMemoryCurrent parses a cgroup memory usage file (memory.current or
// memory.usage_in_bytes).
func parseCgroupMemoryCurrent(raw string) (uint64, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}

	value, err := strconv.ParseUint(trimmed, 10, 64)
	if err != nil {
		return 0, false
	}

	return value, true
}

// parseMeminfo parses MemTotal and MemAvailable (falling back to MemFree) from
// Linux /proc/meminfo content, returning total and used bytes.
func parseMeminfo(content string) (uint64, uint64) {
	var (
		memTotalKiB     uint64
		memAvailableKiB uint64
		memFreeKiB      uint64
		hasAvailable    bool
	)

	for line := range strings.SplitSeq(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}

		value, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}

		switch fields[0] {
		case "MemTotal:":
			memTotalKiB = value
		case "MemAvailable:":
			memAvailableKiB = value
			hasAvailable = true
		case "MemFree:":
			memFreeKiB = value
		}
	}

	if memTotalKiB == 0 {
		return 0, 0
	}

	availableKiB := memFreeKiB
	if hasAvailable {
		availableKiB = memAvailableKiB
	}

	total := memTotalKiB * 1024
	if availableKiB >= memTotalKiB {
		return total, 0
	}

	return total, (memTotalKiB - availableKiB) * 1024
}
