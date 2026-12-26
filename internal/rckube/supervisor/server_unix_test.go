//go:build !windows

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
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	processwire "github.com/nekomeowww/rc/internal/common/process"
)

func TestUnixServerKeepsProcessAfterClientDisconnect(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	socketFile, err := os.CreateTemp("/tmp", "rc-kube-*.sock")
	requirements.NoError(err, "reserve short Unix socket path")

	socketPath := socketFile.Name()
	requirements.NoError(socketFile.Close(), "close socket path placeholder")
	requirements.NoError(os.Remove(socketPath), "release socket path placeholder")
	t.Cleanup(func() { _ = os.Remove(socketPath) })
	server := NewServer(newTestSupervisor(t, t.TempDir(), 100*time.Millisecond))

	serverDone := make(chan error, 1)
	go func() { serverDone <- server.Serve(ctx, socketPath) }()

	requirements.Eventually(func() bool {
		client := NewClient(socketPath)
		_, err := client.Inspect(context.Background(), "missing")

		return errors.Is(err, processwire.ErrNotFound)
	}, time.Second, 10*time.Millisecond, "wait for Unix server")

	client := NewClient(socketPath)
	request := processwire.StartRequest{
		ID: "detached", UID: "detached-uid", Command: []string{"sh", "-c", "sleep 0.1; printf done"},
	}

	startContext, cancelStart := context.WithCancel(t.Context())
	defer cancelStart()

	_, err = client.Start(startContext, request)
	requirements.NoError(err, "start through Unix protocol")
	cancelStart()

	client = NewClient(socketPath)

	requirements.Eventually(func() bool {
		state, inspectErr := client.Inspect(context.Background(), request.ID)
		return inspectErr == nil && state.Phase == phaseExited
	}, 3*time.Second, 10*time.Millisecond, "detached process keeps running")

	var transcript bytes.Buffer
	requirements.NoError(client.Logs(context.Background(), request.ID, &transcript), "read logs through new client")
	assertions.Equal("done", transcript.String(), "new client sees detached output")

	_, err = client.Start(context.Background(), request)
	requirements.NoError(err, "a protocol replay returns the original process instead of starting again")

	cancel()

	select {
	case err := <-serverDone:
		requirements.NoError(err, "stop Unix server")
	case <-time.After(time.Second):
		requirements.Fail("Unix server did not stop")
	}
}

func TestSupervisorSupportsConcurrentReadOnlyAttaches(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	supervisor := newTestSupervisor(t, t.TempDir(), 100*time.Millisecond)
	request := processwire.StartRequest{ID: "shared", UID: "shared-uid", Command: []string{"sh", "-c", "sleep 0.1; printf shared"}}
	_, err := supervisor.Start(t.Context(), request)
	requirements.NoError(err, "start shared process")

	var (
		first  bytes.Buffer
		second bytes.Buffer
		wait   sync.WaitGroup
	)

	wait.Add(2)
	go func() {
		defer wait.Done()

		_ = supervisor.Attach(context.Background(), request.ID, "first", nil, &first, processwire.AttachOptions{})
	}()
	go func() {
		defer wait.Done()

		_ = supervisor.Attach(context.Background(), request.ID, "second", nil, &second, processwire.AttachOptions{})
	}()

	wait.Wait()
	assertions.Equal("shared", first.String(), "first client receives terminal output")
	assertions.Equal("shared", second.String(), "second client receives terminal output")
}

func TestUnixServerReportsMissingLogs(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	ctx := t.Context()
	socketFile, err := os.CreateTemp("/tmp", "rc-kube-*.sock")
	requirements.NoError(err, "reserve short Unix socket path")

	socketPath := socketFile.Name()
	requirements.NoError(socketFile.Close(), "close socket path placeholder")
	requirements.NoError(os.Remove(socketPath), "release socket path placeholder")
	t.Cleanup(func() { _ = os.Remove(socketPath) })

	server := NewServer(newTestSupervisor(t, t.TempDir(), 100*time.Millisecond))
	go func() { _ = server.Serve(ctx, socketPath) }()

	requirements.Eventually(func() bool {
		return errors.Is(NewClient(socketPath).Logs(context.Background(), "missing", &bytes.Buffer{}), processwire.ErrNotFound)
	}, time.Second, 10*time.Millisecond, "missing transcript is a protocol error")
}

func TestUnixServerListsRecordedProcesses(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	ctx := t.Context()
	socketFile, err := os.CreateTemp("/tmp", "rc-kube-*.sock")
	requirements.NoError(err, "reserve short Unix socket path")

	socketPath := socketFile.Name()
	requirements.NoError(socketFile.Close(), "close socket path placeholder")
	requirements.NoError(os.Remove(socketPath), "release socket path placeholder")
	t.Cleanup(func() { _ = os.Remove(socketPath) })

	supervisor := newTestSupervisor(t, t.TempDir(), 100*time.Millisecond)
	go func() { _ = NewServer(supervisor).Serve(ctx, socketPath) }()

	client := NewClient(socketPath)

	requirements.Eventually(func() bool { return client.Ping(context.Background()) == nil }, time.Second, 10*time.Millisecond)

	request := processwire.StartRequest{ID: "listed", UID: testProcessUID, Command: []string{testTrueCommand}}
	_, err = client.Start(ctx, request)
	requirements.NoError(err)
	waitForExit(t, supervisor, request.ID)

	entries, err := client.List(ctx)
	requirements.NoError(err)
	requirements.Len(entries, 1)
	requirements.Equal(request.ID, entries[0].ID)
	requirements.Equal(request.Command, entries[0].Command)
	requirements.Equal(phaseExited, entries[0].Phase)

	requirements.NoError(client.PruneHistory(ctx, processwire.HistoryPolicy{MaxEntries: 1}), "keep the newest record")
	entries, err = client.List(ctx)
	requirements.NoError(err)
	requirements.Len(entries, 1)
	requirements.NoError(client.PruneHistory(ctx, processwire.HistoryPolicy{TTLAfterFinished: time.Nanosecond}))
	entries, err = client.List(ctx)
	requirements.NoError(err)
	requirements.Empty(entries, "prune through the protocol")
}

func TestClientCancellationInterruptsResponseRead(t *testing.T) {
	t.Parallel()

	socketFile, err := os.CreateTemp("/tmp", "rc-context-*.sock")
	require.NoError(t, err)

	address := socketFile.Name()
	require.NoError(t, socketFile.Close())
	require.NoError(t, os.Remove(address))
	listener, err := listenLocal(address)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close(); _ = os.Remove(address) })

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan error, 1)

	go func() {
		connection, acceptErr := listener.Accept()
		if acceptErr != nil {
			done <- acceptErr
			return
		}
		defer func() { _ = connection.Close() }()

		_, readErr := bufio.NewReader(connection).ReadBytes('\n')

		cancel()

		if readErr != nil {
			done <- readErr
			return
		}

		_ = connection.SetReadDeadline(time.Now().Add(time.Second))
		_, _ = connection.Read(make([]byte, 1))

		done <- nil
	}()

	err = NewClient(address).Ping(ctx)

	require.NoError(t, <-done, "complete the peer's request handling")
	require.ErrorIs(t, err, context.Canceled, "cancellation must interrupt reads after dialing")
}

func startTestServer(t *testing.T, options ...Option) (*Supervisor, *Client) {
	t.Helper()

	socketFile, err := os.CreateTemp("/tmp", "rc-kube-*.sock")
	require.NoError(t, err)

	socketPath := socketFile.Name()
	require.NoError(t, socketFile.Close())
	require.NoError(t, os.Remove(socketPath))
	t.Cleanup(func() { _ = os.Remove(socketPath) })
	supervisor := newTestSupervisor(t, t.TempDir(), 100*time.Millisecond, options...)

	served := make(chan struct{})
	go func() {
		defer close(served)

		_ = NewServer(supervisor).Serve(t.Context(), socketPath)
	}()
	// The test context ends before cleanups run. Wait for Serve to stop its
	// services and processes before the state directory is removed.
	t.Cleanup(func() { <-served })

	client := NewClient(socketPath)

	require.Eventually(t, func() bool { return client.Ping(context.Background()) == nil }, time.Second, 10*time.Millisecond)

	return supervisor, client
}

func TestProcessWithoutStdinReadsEndOfFile(t *testing.T) {
	t.Parallel()
	supervisor, client := startTestServer(t)
	request := processwire.StartRequest{ID: "no-stdin", UID: testProcessUID, Command: []string{"sh", "-c", "cat; echo finished"}}
	_, err := client.Start(t.Context(), request)
	require.NoError(t, err)
	waitForExit(t, supervisor, request.ID)

	var transcript bytes.Buffer
	require.NoError(t, client.Logs(t.Context(), request.ID, &transcript))
	require.Equal(t, "finished\n", transcript.String(), "never wait on input no client will send")
}

func TestAttachClosesInputAtEndOfFile(t *testing.T) {
	t.Parallel()
	_, client := startTestServer(t)
	request := processwire.StartRequest{ID: "pipe", UID: testProcessUID, Command: []string{"sh", "-c", "cat; echo finished"}, Stdin: true}
	_, err := client.Start(t.Context(), request)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	input := bytes.Repeat([]byte("0123456789abcdef"), 1<<16)

	var output bytes.Buffer

	err = client.Attach(ctx, request.ID, "pipe", bytes.NewReader(input), &output, processwire.AttachOptions{Lossless: true, CloseInputOnEOF: true})
	require.NoError(t, err, "the process sees end of file and exits")
	require.Equal(t, string(input)+"finished\n", output.String(), "deliver every input byte before closing input")
}

type slowWriter struct {
	written int
}

func (writer *slowWriter) Write(data []byte) (int, error) {
	time.Sleep(time.Millisecond)

	writer.written += len(data)

	return len(data), nil
}

func TestLosslessAttachDeliversEveryByteToASlowReader(t *testing.T) {
	t.Parallel()
	_, client := startTestServer(t)

	const size = 20 << 20

	request := processwire.StartRequest{ID: "bulk", UID: testProcessUID, Command: []string{"sh", "-c", fmt.Sprintf("head -c %d /dev/zero", size)}}
	_, err := client.Start(t.Context(), request)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	reader := &slowWriter{}
	require.NoError(t, client.Attach(ctx, request.ID, "bulk", nil, reader, processwire.AttachOptions{Lossless: true}))
	require.Equal(t, size, reader.written, "a slow lossless client receives every byte")
}

// stallAfterExitWriter reads slowly, so the process waits on it, and stalls
// once the process has written its last byte, as a busy reader can.
type stallAfterExitWriter struct {
	slowWriter

	marker  string
	stall   time.Duration
	stalled bool
}

func (writer *stallAfterExitWriter) Write(data []byte) (int, error) {
	if !writer.stalled {
		_, err := os.Stat(writer.marker)
		if err == nil {
			writer.stalled = true
			time.Sleep(writer.stall)
		}
	}

	return writer.slowWriter.Write(data)
}

func TestLosslessAttachKeepsOutputWhenTheReaderStallsAfterExit(t *testing.T) {
	t.Parallel()

	const stopGrace = 100 * time.Millisecond

	_, client := startTestServer(t)

	const size = 8 << 20

	marker := filepath.Join(t.TempDir(), "written")
	// The marker appears after head has written its last byte into the pipe.
	// The reader is the bottleneck, so output is still waiting in the pipe.
	script := fmt.Sprintf("head -c %d /dev/zero && : > %s", size, marker)
	request := processwire.StartRequest{ID: "stall", UID: testProcessUID, Command: []string{"sh", "-c", script}}
	_, err := client.Start(t.Context(), request)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	reader := &stallAfterExitWriter{marker: marker, stall: 10 * stopGrace}
	require.NoError(t, client.Attach(ctx, request.ID, "stall", nil, reader, processwire.AttachOptions{Lossless: true}))
	require.True(t, reader.stalled, "the reader stalled after the process wrote its output")
	require.Equal(t, size, reader.written, "a lossless client that stalls longer than the stop grace still receives every byte")
}

func TestTruncatedReplayIsReportedNotSilent(t *testing.T) {
	t.Parallel()

	const limit = 1024

	supervisor, client := startTestServer(t, WithMaxTranscriptBytes(limit))
	request := processwire.StartRequest{ID: "flood", UID: testProcessUID, Command: []string{"sh", "-c", "head -c 4096 /dev/zero"}}
	_, err := client.Start(t.Context(), request)
	require.NoError(t, err)
	waitForExit(t, supervisor, request.ID)

	var attached bytes.Buffer

	err = client.Attach(t.Context(), request.ID, "late", nil, &attached, processwire.AttachOptions{Lossless: true})
	require.ErrorIs(t, err, processwire.ErrTranscriptTruncated, "a late client learns that output is missing")
	require.Equal(t, bytes.Repeat([]byte{0}, limit), attached.Bytes(), "the replay carries output only, never the truncation notice")

	var logs bytes.Buffer
	require.ErrorIs(t, client.Logs(t.Context(), request.ID, &logs), processwire.ErrTranscriptTruncated)
	require.Equal(t, limit, logs.Len())
}

func TestUnixServerRecordsActivity(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	ctx := t.Context()
	socketFile, err := os.CreateTemp("/tmp", "rc-kube-*.sock")
	requirements.NoError(err, "reserve short Unix socket path")

	socketPath := socketFile.Name()
	requirements.NoError(socketFile.Close(), "close socket path placeholder")
	requirements.NoError(os.Remove(socketPath), "release socket path placeholder")
	t.Cleanup(func() { _ = os.Remove(socketPath) })

	supervisor := newTestSupervisor(t, t.TempDir(), 100*time.Millisecond)
	go func() { _ = NewServer(supervisor).Serve(ctx, socketPath) }()

	client := NewClient(socketPath)

	requirements.Eventually(func() bool { return client.Ping(context.Background()) == nil }, time.Second, 10*time.Millisecond)

	last, err := client.LastActivity(ctx)
	requirements.NoError(err)
	assertions.True(last.IsZero(), "a fresh supervisor has recorded no activity")

	before := time.Now()

	requirements.NoError(client.Touch(ctx), "report work through the protocol")
	last, err = client.LastActivity(ctx)
	requirements.NoError(err)
	assertions.False(last.Before(before), "the reported work is the last activity")

	touched := last
	request := processwire.StartRequest{ID: "active", UID: testProcessUID, Command: []string{testTrueCommand}}
	_, err = client.Start(ctx, request)
	requirements.NoError(err)
	waitForExit(t, supervisor, request.ID)

	last, err = client.LastActivity(ctx)
	requirements.NoError(err)
	assertions.False(last.Before(touched), "starting a process is activity")
}

func TestSupervisorActivityNeverMovesBackward(t *testing.T) {
	t.Parallel()
	supervisor := newTestSupervisor(t, t.TempDir(), 100*time.Millisecond)
	later := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)

	supervisor.Touch(later)
	supervisor.Touch(later.Add(-time.Hour))

	assert.True(t, supervisor.LastActivity().Equal(later), "an earlier report keeps the later activity")
}

func TestUnixServerDiagnosticsAction(t *testing.T) {
	t.Parallel()

	reader := &fakeOOMReader{
		count: 0,
		procs: map[int]OOMProcess{
			99: {PID: 99, PPID: 1, Comm: "hog", RSSBytes: 128 << 20},
		},
	}

	_, client := startTestServer(
		t,
		WithServices([]processwire.Service{
			{
				Name:    "worker",
				Command: []string{"sh", "-c", testServiceSleepCommand},
			},
		}, new(lockedBuffer)),
		WithOOMPollInterval(10*time.Millisecond),
		withOOMReader(reader),
	)

	require.Eventually(t, func() bool {
		return reader.readCount() >= 1
	}, 2*time.Second, 5*time.Millisecond)

	reader.setState(1, map[int]OOMProcess{})

	var diagnostics Diagnostics

	require.Eventually(t, func() bool {
		var err error

		diagnostics, err = client.Diagnostics(t.Context())
		if err != nil {
			return false
		}

		return len(diagnostics.Services) == 1 &&
			diagnostics.Services[0].Name == "worker" &&
			diagnostics.Services[0].State == ServiceStateRunning &&
			diagnostics.OOM.TotalKills == 1
	}, 3*time.Second, 15*time.Millisecond)

	assert.Positive(t, diagnostics.Services[0].PID)
	require.Len(t, diagnostics.OOM.Kills, 1)
	require.Len(t, diagnostics.OOM.Kills[0].Processes, 1)
	assert.Equal(t, "hog", diagnostics.OOM.Kills[0].Processes[0].Comm)
}

func TestServerReadyLifecycle(t *testing.T) {
	t.Parallel()

	socketFile, err := os.CreateTemp("/tmp", "rc-kube-ready-*.sock")
	require.NoError(t, err)

	socketPath := socketFile.Name()
	require.NoError(t, socketFile.Close())
	require.NoError(t, os.Remove(socketPath))
	t.Cleanup(func() { _ = os.Remove(socketPath) })

	supervisor := newTestSupervisor(t, t.TempDir(), 100*time.Millisecond)
	server := NewServer(supervisor)

	assert.False(t, server.Ready(), "server must not report ready before Serve binds the socket")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan error, 1)

	go func() {
		done <- server.Serve(ctx, socketPath)
	}()

	require.Eventually(t, server.Ready, 2*time.Second, 5*time.Millisecond, "server must report ready once socket is bound")
	require.NoError(t, NewClient(socketPath).Ping(ctx), "Ping must succeed once Ready() is true")

	cancel()

	require.NoError(t, <-done)
	assert.False(t, server.Ready(), "server must clear Ready() after shutdown")
}

func TestStopTimeout(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// The share of the Supervisor Module was 2 * stopGrace: one stop grace
	// for the resident services, one for the processes. A run that ignores
	// SIGTERM uses its whole stop grace before SIGKILL, and the Supervisor
	// then still waits for the killed tree to be reaped and writes its exit
	// state. With a service and a process that both ignore SIGTERM, Serve
	// returned after more than 2 * stopGrace, so the Runner stopped waiting
	// before the second phase recorded its exit state.
	//
	// StopTimeout now adds a headroom per phase for the kill, the reap, and
	// the durable writes.
	t.Run("covers a service and a process that both ignore SIGTERM", func(t *testing.T) {
		t.Parallel()

		// A short stop grace keeps the test fast; each phase still waits
		// all of it, because both runs ignore SIGTERM.
		const stopGrace = 200 * time.Millisecond

		const ignoreTerm = `trap '' TERM; touch "$READY"; exec sleep 30`

		ready := t.TempDir()
		serviceReady := filepath.Join(ready, "service")
		processReady := filepath.Join(ready, "process")
		stateDirectory := t.TempDir()
		supervisor := newTestSupervisor(t, stateDirectory, stopGrace,
			WithRoots(t.TempDir(), t.TempDir(), t.TempDir()),
			WithServices([]processwire.Service{
				{
					Name:        testServiceName,
					Command:     []string{"sh", "-c", ignoreTerm},
					Environment: map[string]string{"READY": serviceReady},
				},
			}, nil),
		)

		socketFile, err := os.CreateTemp("/tmp", "rc-kube-*.sock")
		require.NoError(t, err)

		socketPath := socketFile.Name()
		require.NoError(t, socketFile.Close())
		require.NoError(t, os.Remove(socketPath))
		t.Cleanup(func() { _ = os.Remove(socketPath) })

		listener, err := Listen(socketPath)
		require.NoError(t, err)

		ctx, cancel := context.WithCancel(t.Context())
		served := make(chan error, 1)

		go func() { served <- NewServer(supervisor).ServeListener(ctx, listener, socketPath) }()

		_, err = supervisor.Start(t.Context(), processwire.StartRequest{
			ID:          "ignores-term",
			UID:         testProcessUID,
			Command:     []string{"sh", "-c", ignoreTerm},
			Environment: map[string]string{"READY": processReady},
		})
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			_, serviceErr := os.Stat(serviceReady)
			_, processErr := os.Stat(processReady)

			return serviceErr == nil && processErr == nil
		}, 5*time.Second, 10*time.Millisecond, "both runs ignore SIGTERM before the stop")

		started := time.Now()

		cancel()

		select {
		case err := <-served:
			require.NoError(t, err)
		case <-time.After(10 * time.Second):
			t.Fatal("Serve did not return after its context ended")
		}

		elapsed := time.Since(started)
		assert.LessOrEqual(t, elapsed, supervisor.StopTimeout(), "the Supervisor stopped within its stop share")

		// A fresh Supervisor reads the exit states the stop wrote.
		entries, err := New(stateDirectory, stopGrace).List()
		require.NoError(t, err)
		require.Len(t, entries, 2)

		for _, entry := range entries {
			assert.Equal(t, phaseStopped, entry.Phase, "the exit state of %s was written", entry.ID)
			assert.NotNil(t, entry.ExitCode, "%s was reaped", entry.ID)
		}
	})
}
