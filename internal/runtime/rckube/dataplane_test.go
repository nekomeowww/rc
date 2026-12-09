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
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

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
		Cmd:   "/bin/sh",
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
