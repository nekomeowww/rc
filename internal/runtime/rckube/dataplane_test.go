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
	"bytes"
	"fmt"
	"os"
	"path/filepath"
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

func TestDataPlaneSubscriptionDirectHandleOperations(t *testing.T) {
	t.Parallel()

	var nilSub *DataPlaneSubscription
	require.ErrorIs(t, nilSub.WriteInput([]byte("x")), processruntime.ErrNotFound)
	require.ErrorIs(t, nilSub.CloseStdin(), processruntime.ErrNotFound)
	require.ErrorIs(t, nilSub.SendSignal(false), processruntime.ErrNotFound)
	require.ErrorIs(t, nilSub.ResizePTY(80, 24), processruntime.ErrNotFound)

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
		Cmd:   "/bin/cat",
		Stdin: true,
	})
	require.NoError(t, err)

	defer sub.Close()

	// Seed a synthetic colliding-PID entry and hold supervisor.mu.Lock to prove
	// WriteInput/CloseStdin bypass supervisor.mu and findDataPlaneProcess entirely.
	supervisor.mu.Lock()
	supervisor.processes["synthetic-collision"] = &supervisedProcess{
		isDataPlane: true,
		state: processruntime.State{
			ID:    "synthetic-collision",
			PID:   int(info.PID),
			Phase: phaseRunning,
		},
	}

	require.NoError(t, sub.WriteInput([]byte("direct-handle-ok\n")))
	require.NoError(t, sub.CloseStdin())
	delete(supervisor.processes, "synthetic-collision")
	supervisor.mu.Unlock()

	var received strings.Builder

	for {
		select {
		case chunk, ok := <-sub.Chunks():
			if !ok {
				goto donePipe
			}

			if chunk != nil {
				received.Write(chunk.Data)
			}
		case <-sub.Exit():
			for {
				select {
				case chunk, ok := <-sub.Chunks():
					if !ok {
						goto donePipe
					}

					if chunk != nil {
						received.Write(chunk.Data)
					}
				default:
					goto donePipe
				}
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for cat to exit after CloseStdin")
		}
	}

donePipe:
	require.Equal(t, "direct-handle-ok\n", received.String())

	// Verify direct ResizePTY and SendSignal on a PTY process.
	_, ptySub, err := supervisor.StartDataPlaneProcess(t.Context(), DataPlaneProcessConfig{
		Cmd:   testPOSIXShell,
		Args:  []string{"-c", "sleep 30"},
		PTY:   true,
		Cols:  80,
		Rows:  24,
		Stdin: true,
	})
	require.NoError(t, err)

	defer ptySub.Close()

	require.NoError(t, ptySub.ResizePTY(120, 40))
	require.NoError(t, ptySub.SendSignal(false))

	select {
	case <-ptySub.Exit():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for PTY process to exit after SendSignal")
	}
}

type lockCheckingWriter struct {
	proc    *supervisedProcess
	checked int
	buf     bytes.Buffer
}

func (w *lockCheckingWriter) Write(p []byte) (int, error) {
	// If LogsRange held proc.mu during disk I/O, this would deadlock.
	w.proc.mu.Lock()
	_ = w.proc.processID
	w.proc.mu.Unlock()

	w.checked++

	return w.buf.Write(p)
}

func TestSupervisorLogsRangeAndPathTraversal(t *testing.T) {
	t.Parallel()

	stateDir := t.TempDir()
	supervisor := NewSupervisor(
		stateDir,
		2*time.Second,
		WithRoots(t.TempDir(), t.TempDir(), t.TempDir()),
		WithMaxTranscriptBytes(16),
	)
	t.Cleanup(supervisor.Shutdown)

	// Place a decoy transcript outside stateDir to ensure traversal IDs never escape.
	outsideDir := filepath.Join(filepath.Dir(stateDir), "outside-secret")
	require.NoError(t, os.MkdirAll(outsideDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(outsideDir, "transcript.log"), []byte("top-secret"), 0o600))

	for _, badID := range []string{"", ".", "..", "../outside-secret", "a/b", `a\b`} {
		var buf bytes.Buffer
		require.ErrorIs(t, supervisor.Logs(badID, &buf), processruntime.ErrNotFound, "Logs must reject %q", badID)

		written, err := supervisor.LogsRange(badID, 0, 1024, &buf)
		require.ErrorIs(t, err, processruntime.ErrNotFound, "LogsRange must reject %q", badID)
		require.Zero(t, written)
		require.Empty(t, buf.Bytes())
	}

	var unused bytes.Buffer

	_, err := supervisor.LogsRange("valid-id", -1, 10, &unused)
	require.Error(t, err)
	_, err = supervisor.LogsRange("valid-id", 0, -1, &unused)
	require.Error(t, err)

	// Persisted transcript not tracked in supervisor.processes.
	persistedID := "persisted-range-test"
	persistedDir := filepath.Join(stateDir, persistedID)
	require.NoError(t, os.MkdirAll(persistedDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(persistedDir, "transcript.log"), []byte("abcdefghij"), 0o600))

	var persistedSlice bytes.Buffer

	written, err := supervisor.LogsRange(persistedID, 2, 5, &persistedSlice)
	require.NoError(t, err)
	require.Equal(t, int64(5), written)
	require.Equal(t, "cdefg", persistedSlice.String())

	var pastEOF bytes.Buffer

	written, err = supervisor.LogsRange(persistedID, 100, 10, &pastEOF)
	require.NoError(t, err)
	require.Zero(t, written)
	require.Empty(t, pastEOF.String())

	if runtime.GOOS == runtimeOSWindows {
		return
	}

	// Truncated process: LogsRange must never expose the "[rc-kube transcript truncated]" suffix
	// and must never hold process.mu while copying to output.
	info, sub, err := supervisor.StartDataPlaneProcess(t.Context(), DataPlaneProcessConfig{
		Cmd:  testPOSIXShell,
		Args: []string{"-c", "printf '0123456789abcdefghijklmnopqrstuvwxyz'"},
	})
	require.NoError(t, err)

	defer sub.Close()

	select {
	case <-sub.Exit():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for truncated process")
	}

	supervisor.mu.RLock()
	proc := supervisor.processes[info.ID]
	supervisor.mu.RUnlock()
	require.NotNil(t, proc)

	checker := &lockCheckingWriter{proc: proc}
	written, err = supervisor.LogsRange(info.ID, 4, 100, checker)
	require.NoError(t, err)
	require.Equal(t, int64(12), written)
	require.Equal(t, "456789abcdef", checker.buf.String())
	require.Positive(t, checker.checked)

	var beyondTrunc bytes.Buffer

	written, err = supervisor.LogsRange(info.ID, 16, 100, &beyondTrunc)
	require.NoError(t, err)
	require.Zero(t, written)
	require.Empty(t, beyondTrunc.String())
}

func BenchmarkDataPlaneSubscriptionWriteInputVsLookup(b *testing.B) {
	if runtime.GOOS == runtimeOSWindows {
		b.Skip("POSIX shell benchmark")
	}

	supervisor := NewSupervisor(
		b.TempDir(),
		2*time.Second,
		WithRoots(b.TempDir(), b.TempDir(), b.TempDir()),
	)
	b.Cleanup(supervisor.Shutdown)

	info, sub, err := supervisor.StartDataPlaneProcess(b.Context(), DataPlaneProcessConfig{
		Cmd:   testPOSIXShell,
		Args:  []string{"-c", "cat >/dev/null"},
		Stdin: true,
	})
	require.NoError(b, err)

	defer sub.Close()

	// Populate historical exited data-plane processes to emulate a long-running sandbox.
	supervisor.mu.Lock()
	for i := range 5000 {
		id := fmt.Sprintf("hist-%d", i)
		supervisor.processes[id] = &supervisedProcess{
			isDataPlane: true,
			processID:   id,
			state: processruntime.State{
				ID:    id,
				PID:   100000 + i,
				Phase: phaseExited,
			},
		}
	}
	supervisor.mu.Unlock()

	payload := []byte("a")

	b.Run("DirectHandle_WriteInput", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			err := sub.WriteInput(payload)
			if err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("LookupByPID_SendDataPlaneInput", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			err := supervisor.SendDataPlaneInput(info.PID, "", payload)
			if err != nil {
				b.Fatal(err)
			}
		}
	})

	_ = sub.CloseStdin()
}
