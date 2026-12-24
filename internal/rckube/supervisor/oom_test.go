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
	"bytes"
	"context"
	"fmt"
	"maps"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeOOMReader struct {
	mu    sync.Mutex
	count uint64
	procs map[int]OOMProcess
	reads int
}

func (reader *fakeOOMReader) ReadOOMKillCount() (uint64, error) {
	reader.mu.Lock()
	defer reader.mu.Unlock()

	reader.reads++

	return reader.count, nil
}

func (reader *fakeOOMReader) SnapshotProcesses() (map[int]OOMProcess, error) {
	reader.mu.Lock()
	defer reader.mu.Unlock()

	return maps.Clone(reader.procs), nil
}

func (reader *fakeOOMReader) setState(count uint64, procs map[int]OOMProcess) {
	reader.mu.Lock()
	defer reader.mu.Unlock()

	reader.count = count
	reader.procs = maps.Clone(procs)
}

func (reader *fakeOOMReader) readCount() int {
	reader.mu.Lock()
	defer reader.mu.Unlock()

	return reader.reads
}

func TestParseOOMKillCount(t *testing.T) {
	t.Parallel()

	t.Run("parses cgroup v2 memory.events", func(t *testing.T) {
		t.Parallel()

		content := "low 0\nhigh 0\nmax 4\noom 2\noom_kill 5\noom_group_kill 0\n"

		count, found, err := parseOOMKillCount(content)
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, uint64(5), count)
	})

	t.Run("parses cgroup v1 memory.oom_control", func(t *testing.T) {
		t.Parallel()

		content := "oom_kill_disable 0\nunder_oom 0\noom_kill 12\n"

		count, found, err := parseOOMKillCount(content)
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, uint64(12), count)
	})

	t.Run("returns not found when oom_kill is absent", func(t *testing.T) {
		t.Parallel()

		count, found, err := parseOOMKillCount("low 0\nhigh 0\n")
		require.NoError(t, err)
		assert.False(t, found)
		assert.Zero(t, count)
	})
}

func TestParseProcSelfCgroupPaths(t *testing.T) {
	t.Parallel()

	v2 := "0::/kubepods.slice/kubepods-burstable.slice/pod-1/container-1\n"
	assert.Equal(t, "kubepods.slice/kubepods-burstable.slice/pod-1/container-1", parseProcSelfCgroupV2Path(v2))
	assert.Empty(t, parseProcSelfCgroupV1MemoryPath(v2))

	v1 := "12:cpu,cpuacct:/kubepods/pod-1\n8:memory:/kubepods/pod-1/container-1\n"
	assert.Empty(t, parseProcSelfCgroupV2Path(v1))
	assert.Equal(t, "kubepods/pod-1/container-1", parseProcSelfCgroupV1MemoryPath(v1))
}

func TestParseProcStat(t *testing.T) {
	t.Parallel()

	t.Run("parses comm with spaces and parentheses", func(t *testing.T) {
		t.Parallel()

		// Fields: pid (comm) state(3) ppid(4) ... vsize(23) rss(24)
		line := "4242 (Web Content (1)) S 100 4242 100 0 -1 4194304 10 0 0 0 1 2 0 0 20 0 4 0 12345 104857600 2048 18446744073709551615"

		proc, err := parseProcStat(line, 4096)
		require.NoError(t, err)
		assert.Equal(t, OOMProcess{
			PID:      4242,
			PPID:     100,
			Comm:     "Web Content (1)",
			RSSBytes: 2048 * 4096,
		}, proc)
	})

	t.Run("rejects malformed stat line", func(t *testing.T) {
		t.Parallel()

		_, err := parseProcStat("4242 no-parens S 1", 4096)
		require.Error(t, err)

		_, err = parseProcStat("4242 (short) S 1 2 3", 4096)
		require.Error(t, err)
	})
}

func TestDiffOOMProcesses(t *testing.T) {
	t.Parallel()

	previous := map[int]OOMProcess{
		1: {PID: 1, PPID: 0, Comm: "init", RSSBytes: 1024},
		2: {PID: 2, PPID: 1, Comm: "small", RSSBytes: 100},
		3: {PID: 3, PPID: 1, Comm: "largest", RSSBytes: 9000},
		4: {PID: 4, PPID: 1, Comm: "runner-b", RSSBytes: 7000},
		5: {PID: 5, PPID: 1, Comm: "third", RSSBytes: 5000},
		6: {PID: 6, PPID: 1, Comm: "fourth", RSSBytes: 3000},
		7: {PID: 7, PPID: 1, Comm: "fifth", RSSBytes: 2000},
		8: {PID: 8, PPID: 1, Comm: "sixth", RSSBytes: 1000},
	}
	current := map[int]OOMProcess{
		1: previous[1],
	}

	candidates := diffOOMProcesses(previous, current)
	require.Len(t, candidates, maxOOMProcesses)
	assert.Equal(t, []int{3, 4, 5, 6, 7}, []int{
		candidates[0].PID,
		candidates[1].PID,
		candidates[2].PID,
		candidates[3].PID,
		candidates[4].PID,
	})
}

type oomLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *oomLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *oomLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

func TestOOMWatcherDetectsKillsAndLogsNotice(t *testing.T) {
	t.Parallel()

	log := new(oomLogBuffer)
	reader := &fakeOOMReader{
		count: 0,
		procs: map[int]OOMProcess{
			10: {PID: 10, PPID: 1, Comm: "shell", RSSBytes: 2 << 20},
			20: {PID: 20, PPID: 10, Comm: "python3", RSSBytes: 512 << 20},
		},
	}

	supervisor := newTestSupervisor(
		t,
		t.TempDir(),
		100*time.Millisecond,
		WithServices(nil, log),
		WithOOMPollInterval(10*time.Millisecond),
		withOOMReader(reader),
	)

	ctx, cancel := context.WithCancel(t.Context())
	wait := supervisor.runOOMWatcher(ctx)

	require.Eventually(t, func() bool {
		return reader.readCount() >= 1
	}, 2*time.Second, 5*time.Millisecond)

	// Simulate python3 being OOM killed.
	reader.setState(1, map[int]OOMProcess{
		10: {PID: 10, PPID: 1, Comm: "shell", RSSBytes: 2 << 20},
	})

	require.Eventually(t, func() bool {
		return supervisor.OOMSnapshot().TotalKills == 1
	}, 2*time.Second, 10*time.Millisecond)

	cancel()
	wait()

	snap := supervisor.OOMSnapshot()
	assert.Equal(t, uint64(1), snap.TotalKills)
	require.Len(t, snap.Kills, 1)
	assert.Equal(t, uint64(1), snap.Kills[0].Count)
	require.Len(t, snap.Kills[0].Processes, 1)
	assert.Equal(t, "python3", snap.Kills[0].Processes[0].Comm)
	assert.Equal(t, 20, snap.Kills[0].Processes[0].PID)

	assert.Contains(t, log.String(), "rc-kube: detected 1 cgroup OOM kill(s) (total=1; candidates=[pid=20 comm=python3 rss=536870912])")
}

func TestOOMRingBufferCapsAtMaxEvents(t *testing.T) {
	t.Parallel()

	log := new(oomLogBuffer)
	supervisor := newTestSupervisor(
		t,
		t.TempDir(),
		100*time.Millisecond,
		WithServices(nil, log),
	)

	const totalEvents = 40
	for index := 1; index <= totalEvents; index++ {
		supervisor.recordOOMKill(
			1,
			uint64(index),
			[]OOMProcess{
				{
					PID:      index,
					PPID:     1,
					Comm:     fmt.Sprintf("worker-%d", index),
					RSSBytes: int64(index) * 1024,
				},
			},
			time.Unix(int64(index), 0),
		)
	}

	snap := supervisor.OOMSnapshot()
	assert.Equal(t, uint64(totalEvents), snap.TotalKills)
	require.Len(t, snap.Kills, maxOOMEvents)
	assert.Equal(t, totalEvents-maxOOMEvents+1, snap.Kills[0].Processes[0].PID)
	assert.Equal(t, totalEvents, snap.Kills[maxOOMEvents-1].Processes[0].PID)

	// Verify deep copy isolation.
	snap.Kills[0].Processes[0].Comm = "mutated"
	assert.Equal(t, fmt.Sprintf("worker-%d", totalEvents-maxOOMEvents+1), supervisor.OOMSnapshot().Kills[0].Processes[0].Comm)
}
