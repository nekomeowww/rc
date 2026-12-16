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
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	processruntime "github.com/nekomeowww/rc/internal/execution"
)

const testPOSIXShell = "/bin/sh"

func TestDataPlaneSubscription(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == runtimeOSWindows {
		t.Skip("POSIX shell test")
	}

	supervisor := NewSupervisor(
		t.TempDir(),
		2*time.Second,
		WithRoots(t.TempDir(), t.TempDir(), t.TempDir()),
	)
	t.Cleanup(supervisor.Shutdown)

	info, sub1, err := supervisor.StartDataPlaneProcess(t.Context(), DataPlaneProcessConfig{
		Cmd:   testPOSIXShell,
		Args:  []string{"-c", "printf 'first\\n'; read line; printf 'second:%s\\n' \"$line\""},
		Tag:   "fanout-test",
		Stdin: true,
	})
	require.NoError(t, err)

	defer sub1.Close()

	// Wait for the first chunk on subscriber 1 so the replay buffer is populated.
	var firstOutput strings.Builder

	require.Eventually(t, func() bool {
		for {
			select {
			case chunk := <-sub1.Chunks():
				firstOutput.Write(chunk.Data)
			default:
				return strings.Contains(firstOutput.String(), "first\n")
			}
		}
	}, 5*time.Second, 10*time.Millisecond)

	// Connect a second subscriber while the process is running.
	_, sub2, err := supervisor.ConnectDataPlaneProcess(info.PID, "")
	require.NoError(t, err)

	defer sub2.Close()

	var replayText strings.Builder
	for _, chunk := range sub2.Replay() {
		replayText.Write(chunk.Data)
	}

	require.Contains(t, replayText.String(), "first\n")

	// Unblock the process so both live subscribers receive the second line.
	require.NoError(t, supervisor.SendDataPlaneInput(info.PID, "", []byte("ok\n")))

	select {
	case <-sub1.Exit():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for data plane process to exit")
	}

	drainChunks := func(sub *DataPlaneSubscription) string {
		var out strings.Builder

		for {
			select {
			case chunk := <-sub.Chunks():
				out.Write(chunk.Data)
			default:
				return out.String()
			}
		}
	}

	require.Contains(t, firstOutput.String()+drainChunks(sub1), "second:ok\n")
	require.Contains(t, replayText.String()+drainChunks(sub2), "second:ok\n")

	// Close must be idempotent.
	sub1.Close()
	sub1.Close()
	sub2.Close()
	sub2.Close()

	// Connecting after exit returns replay and a nil live channel.
	exitedInfo, sub3, err := supervisor.ConnectDataPlaneProcess(0, "fanout-test")
	require.NoError(t, err)

	defer sub3.Close()

	require.True(t, exitedInfo.Exited)
	require.Nil(t, sub3.Chunks())

	var postExitReplay strings.Builder
	for _, chunk := range sub3.Replay() {
		postExitReplay.Write(chunk.Data)
	}

	require.Contains(t, postExitReplay.String(), "first\n")
	require.Contains(t, postExitReplay.String(), "second:ok\n")
}

func TestDataPlaneSubscriptionDeliversEveryByteToSlowReader(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == runtimeOSWindows {
		t.Skip("POSIX shell test")
	}

	supervisor := NewSupervisor(
		t.TempDir(),
		2*time.Second,
		WithRoots(t.TempDir(), t.TempDir(), t.TempDir()),
	)
	t.Cleanup(supervisor.Shutdown)

	const (
		totalLines   = 400
		payloadWidth = 32 * 1024 // > 256 * 32 KiB read chunks (~12.8 MiB total)
	)

	// Emit >256 read chunks (~12.8 MiB) while the subscriber stalls, simulating
	// SSH/SSE/ConnectRPC backpressure on normal build/tar/cat bursts.
	_, sub, err := supervisor.StartDataPlaneProcess(t.Context(), DataPlaneProcessConfig{
		Cmd: testPOSIXShell,
		Args: []string{
			"-c",
			fmt.Sprintf(`awk 'BEGIN { pad = sprintf("%%0%dd", 0); for (i = 0; i < %d; i++) { printf "line-%%04d-%%s\n", i, pad } }'`, payloadWidth, totalLines),
		},
	})
	require.NoError(t, err)

	defer sub.Close()

	// Stall long enough for the child to flood past the 256-slot buffer.
	time.Sleep(250 * time.Millisecond)

	var out strings.Builder

	done := false
	for !done {
		select {
		case chunk := <-sub.Chunks():
			out.Write(chunk.Data)
		case <-sub.Exit():
			for {
				select {
				case chunk := <-sub.Chunks():
					out.Write(chunk.Data)
				default:
					done = true
				}

				if done {
					break
				}
			}
		case <-time.After(10 * time.Second):
			t.Fatal("timed out draining slow data plane subscriber")
		}
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	require.Len(t, lines, totalLines, "slow subscriber must not silently lose chunks under backpressure")
	require.True(t, strings.HasPrefix(lines[0], "line-0000-"))
	require.True(t, strings.HasPrefix(lines[len(lines)-1], fmt.Sprintf("line-%04d-", totalLines-1)))
}

func TestDataPlaneLogReleasesHeapAfterExitAndReplaysFromDisk(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == runtimeOSWindows {
		t.Skip("POSIX shell test")
	}

	supervisor := NewSupervisor(
		t.TempDir(),
		2*time.Second,
		WithRoots(t.TempDir(), t.TempDir(), t.TempDir()),
	)
	t.Cleanup(supervisor.Shutdown)

	info, sub, err := supervisor.StartDataPlaneProcess(t.Context(), DataPlaneProcessConfig{
		Cmd:  testPOSIXShell,
		Args: []string{"-c", `awk 'BEGIN { s = sprintf("%01024d", 0); for (i = 0; i < 64; i++) { print s; fflush() } }'; echo "err-marker" >&2`},
		Tag:  "heap-release-test",
	})
	require.NoError(t, err)

	// Drain live stream so the process completes cleanly.
	done := false
	for !done {
		select {
		case <-sub.Chunks():
		case <-sub.Exit():
			done = true
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for process exit")
		}
	}

	sub.Close()

	// Verify the exited process closed its log handle and persisted chunks to disk
	// instead of pinning output buffers in Go heap memory.
	supervisor.mu.RLock()
	proc := supervisor.processes[info.ID]
	supervisor.mu.RUnlock()
	require.NotNil(t, proc)

	proc.mu.Lock()
	logFile := proc.dataPlaneLogFile
	logPath := proc.dataPlaneLogPath
	proc.mu.Unlock()
	require.Nil(t, logFile, "exited Data Plane process must close its data plane log handle")
	require.NotEmpty(t, logPath)
	_, err = os.Stat(logPath)
	require.NoError(t, err, "data plane replay log must be persisted on disk")

	// Post-exit ConnectDataPlaneProcess must still replay typed stdout and stderr chunks.
	exitedInfo, subAfter, err := supervisor.ConnectDataPlaneProcess(0, "heap-release-test")
	require.NoError(t, err)

	defer subAfter.Close()

	require.True(t, exitedInfo.Exited)

	var stdoutBytes, stderrBytes strings.Builder

	for _, chunk := range subAfter.Replay() {
		switch chunk.Kind {
		case DataPlaneStreamStdout:
			stdoutBytes.Write(chunk.Data)
		case DataPlaneStreamStderr:
			stderrBytes.Write(chunk.Data)
		case DataPlaneStreamPTY:
		}
	}

	require.Greater(t, stdoutBytes.Len(), 60*1024)
	require.Contains(t, stderrBytes.String(), "err-marker")

	// PruneHistory TranscriptTTL must remove dataplane.log alongside transcript.log.
	_, err = supervisor.PruneHistory(processruntime.HistoryPolicy{
		TranscriptTTL: time.Nanosecond,
	}, time.Now().Add(time.Second))
	require.NoError(t, err)

	_, err = os.Stat(logPath)
	require.ErrorIs(t, err, os.ErrNotExist, "TranscriptTTL prune must remove persisted dataplane.log")

	_, subAfterPrune, err := supervisor.ConnectDataPlaneProcess(0, "heap-release-test")
	require.NoError(t, err)

	defer subAfterPrune.Close()

	require.Empty(t, subAfterPrune.Replay())
}

func TestDataPlaneSubscriptionCloseUnblocksSlowProducer(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == runtimeOSWindows {
		t.Skip("POSIX shell test")
	}

	supervisor := NewSupervisor(
		t.TempDir(),
		2*time.Second,
		WithRoots(t.TempDir(), t.TempDir(), t.TempDir()),
	)
	t.Cleanup(supervisor.Shutdown)

	// Produce >256 read chunks without reading from sub; closing sub must
	// immediately unblock output delivery so the child exits cleanly.
	_, sub, err := supervisor.StartDataPlaneProcess(t.Context(), DataPlaneProcessConfig{
		Cmd:  testPOSIXShell,
		Args: []string{"-c", `awk 'BEGIN { pad = sprintf("%032768d", 0); for (i = 0; i < 400; i++) print pad }'`},
	})
	require.NoError(t, err)

	time.Sleep(100 * time.Millisecond)
	sub.Close()

	select {
	case <-sub.Exit():
	case <-time.After(5 * time.Second):
		t.Fatal("closing a stalled Data Plane subscriber must unblock the producer")
	}
}
