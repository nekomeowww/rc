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

package rckube

import (
	"bytes"
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	processruntime "github.com/nekomeowww/rc/internal/execution"
)

const (
	testServiceName         = "agent"
	testServiceEndpoint     = "/run/rc/test.sock"
	testServiceHelper       = "RC_TEST_SERVICE"
	testServiceTouch        = "touch"
	testServiceVariable     = "MODE"
	testServiceValue        = "service"
	testServiceSleepCommand = "exec sleep 30"
)

// lockedBuffer is a service log that tests read while services write.
type lockedBuffer struct {
	mu   sync.Mutex
	data bytes.Buffer
}

func (buffer *lockedBuffer) Write(data []byte) (int, error) {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()

	return buffer.data.Write(data)
}

func (buffer *lockedBuffer) String() string {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()

	return buffer.data.String()
}

// serviceRuns returns the recorded runs of one service, newest first.
func serviceRuns(t *testing.T, supervisor *Supervisor) []processruntime.HistoryEntry {
	t.Helper()

	entries, err := supervisor.List()
	require.NoError(t, err)

	runs := make([]processruntime.HistoryEntry, 0, len(entries))

	for _, entry := range entries {
		if strings.HasPrefix(entry.ID, serviceIDPrefix+testServiceName+"_") {
			runs = append(runs, entry)
		}
	}

	return runs
}

func newServiceSupervisor(t *testing.T, log *lockedBuffer, services ...processruntime.Service) *Supervisor {
	t.Helper()
	supervisor := newTestSupervisor(t, t.TempDir(), 100*time.Millisecond, WithRoots(t.TempDir(), t.TempDir(), t.TempDir()), WithServices(services, log))
	supervisor.serviceBackoff = serviceBackoff{
		initial: 20 * time.Millisecond,
		max:     80 * time.Millisecond,
		reset:   time.Hour,
	}

	return supervisor
}

func TestServiceRestartsWithCappedBackoffWithoutActivity(t *testing.T) {
	t.Parallel()

	log := new(lockedBuffer)
	supervisor := newServiceSupervisor(t, log, processruntime.Service{
		Name:    testServiceName,
		Command: []string{"sh", "-c", "printf run; exit 3"},
	})
	ctx, cancel := context.WithCancel(t.Context())
	wait := supervisor.runServices(ctx, testServiceEndpoint)

	require.Eventually(t, func() bool {
		return strings.Count(log.String(), "restarting in") >= 5
	}, 5*time.Second, 10*time.Millisecond, "restart the service each time it exits")
	cancel()
	wait()

	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	assert.Equal(t, []string{
		"rc-kube: service agent exited with code 3; restarting in 20ms",
		"rc-kube: service agent exited with code 3; restarting in 40ms",
		"rc-kube: service agent exited with code 3; restarting in 80ms",
		"rc-kube: service agent exited with code 3; restarting in 80ms",
	}, lines[:4], "double the delay up to the cap")
	assert.True(t, supervisor.LastActivity().IsZero(), "starting or restarting a service is not activity")
	runs := serviceRuns(t, supervisor)
	assert.LessOrEqual(t, len(runs), serviceRunHistory+1, "bound the runs kept per service")

	var transcript bytes.Buffer

	require.NoError(t, supervisor.Logs(runs[0].ID, &transcript))
	assert.Equal(t, "run", transcript.String(), "service output stays inspectable as a process transcript")
}

func TestServiceBackoffResetsAfterALongRun(t *testing.T) {
	t.Parallel()

	log := new(lockedBuffer)
	supervisor := newServiceSupervisor(t, log, processruntime.Service{
		Name:    testServiceName,
		Command: []string{"sh", "-c", "exit 1"},
	})
	supervisor.serviceBackoff.reset = 0
	ctx, cancel := context.WithCancel(t.Context())
	wait := supervisor.runServices(ctx, testServiceEndpoint)

	require.Eventually(t, func() bool {
		return strings.Count(log.String(), "restarting in") >= 3
	}, 5*time.Second, 10*time.Millisecond)
	cancel()
	wait()

	assert.NotContains(t, log.String(), "restarting in 40ms", "a run that lasted long enough restarts at the initial delay")
}

func TestServiceRestartsWithJitteredBackoff(t *testing.T) {
	t.Parallel()

	log := new(lockedBuffer)
	supervisor := newServiceSupervisor(t, log, processruntime.Service{
		Name:    testServiceName,
		Command: []string{"sh", "-c", "exit 2"},
	})
	supervisor.serviceBackoff.jitterFactor = 0.2

	ctx, cancel := context.WithCancel(t.Context())
	wait := supervisor.runServices(ctx, testServiceEndpoint)

	require.Eventually(t, func() bool {
		return strings.Count(log.String(), "restarting in") >= 3
	}, 5*time.Second, 10*time.Millisecond)
	cancel()
	wait()

	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	require.GreaterOrEqual(t, len(lines), 3)

	for _, line := range lines[:3] {
		_, delayText, found := strings.Cut(line, "restarting in ")
		require.True(t, found)

		delay, err := time.ParseDuration(delayText)
		require.NoError(t, err)
		assert.GreaterOrEqual(t, delay, 16*time.Millisecond)
		assert.LessOrEqual(t, delay, 96*time.Millisecond)
	}
}

func TestServiceReceivesWorkspaceEnvironmentAndEndpoint(t *testing.T) {
	t.Parallel()
	supervisor := newServiceSupervisor(t, new(lockedBuffer), processruntime.Service{
		Name:        testServiceName,
		Command:     []string{"sh", "-c", `printf '%s|%s|%s' "$RC_KUBE_SOCKET" "$MODE" "$(pwd -P)"; exec sleep 30`},
		Environment: map[string]string{testServiceVariable: testServiceValue},
	})
	ctx, cancel := context.WithCancel(t.Context())
	wait := supervisor.runServices(ctx, testServiceEndpoint)

	defer func() {
		cancel()
		wait()
	}()

	workspace, err := os.Stat(supervisor.workspaceDir)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		runs := serviceRuns(t, supervisor)
		if len(runs) != 1 {
			return false
		}

		var transcript bytes.Buffer
		if supervisor.Logs(runs[0].ID, &transcript) != nil {
			return false
		}

		parts := strings.Split(transcript.String(), "|")
		if len(parts) != 3 || parts[0] != testServiceEndpoint || parts[1] != testServiceValue {
			return false
		}

		directory, err := os.Stat(parts[2])

		return err == nil && os.SameFile(workspace, directory)
	}, 3*time.Second, 10*time.Millisecond, "the service runs in the Workspace directory with its env and the endpoint")
}

func TestServicesStopOnShutdownAndAreNotRestarted(t *testing.T) {
	t.Parallel()

	log := new(lockedBuffer)
	supervisor := newServiceSupervisor(t, log, processruntime.Service{
		Name:    testServiceName,
		Command: []string{"sh", "-c", testServiceSleepCommand},
	})
	ctx, cancel := context.WithCancel(t.Context())
	wait := supervisor.runServices(ctx, testServiceEndpoint)

	require.Eventually(t, func() bool {
		runs := serviceRuns(t, supervisor)
		return len(runs) == 1 && runs[0].Phase == phaseRunning
	}, 3*time.Second, 10*time.Millisecond)

	cancel()

	stopped := make(chan struct{})

	go func() {
		wait()
		close(stopped)
	}()

	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("services did not stop within the stop grace")
	}

	runs := serviceRuns(t, supervisor)
	require.Len(t, runs, 1, "a stopped service is not started again")
	assert.Equal(t, phaseStopped, runs[0].Phase)
	assert.Empty(t, log.String(), "shutdown is not a restart")
}

func TestServeStartsServicesThatReportWork(t *testing.T) {
	t.Parallel()

	executable, err := os.Executable()
	require.NoError(t, err)
	supervisor, client := startTestServer(t, WithServices([]processruntime.Service{
		{
			Name:        testServiceName,
			Command:     []string{executable, "-test.run=^TestServiceHelperProcess$"},
			Environment: map[string]string{testServiceHelper: testServiceTouch},
		},
	}, nil))

	require.Eventually(t, func() bool {
		last, err := client.LastActivity(t.Context())
		return err == nil && !last.IsZero()
	}, 5*time.Second, 20*time.Millisecond, "a service reports work through RC_KUBE_SOCKET")

	runs := serviceRuns(t, supervisor)
	require.NotEmpty(t, runs)
	assert.Equal(t, phaseRunning, runs[0].Phase, "the service keeps running after it reports work")
}

// TestServiceHelperProcess is a resident service started by
// TestServeStartsServicesThatReportWork. It reports work, then waits to be
// stopped.
func TestServiceHelperProcess(t *testing.T) {
	t.Parallel()

	if os.Getenv(testServiceHelper) != testServiceTouch {
		t.Skip("helper process for TestServeStartsServicesThatReportWork")
	}

	require.NoError(t, NewClient(os.Getenv(EndpointVariable)).Touch(context.Background()))
	time.Sleep(time.Minute)
}

func TestPrepareServicesResolvesAndRemovesContainerVariables(t *testing.T) {
	source := processruntime.ServiceEnvironmentPrefix + "0"
	t.Setenv(source, "synthetic-token")
	t.Setenv(processruntime.ServiceEnvironmentPrefix+"1", "unused")
	encoded, err := processruntime.EncodeServices([]processruntime.Service{
		{
			Name:            testServiceName,
			Command:         []string{"device-agent"},
			Environment:     map[string]string{testServiceVariable: testServiceValue},
			EnvironmentFrom: map[string]string{"TOKEN": source, "OPTIONAL": processruntime.ServiceEnvironmentPrefix + "9"},
		},
	})
	require.NoError(t, err)

	services, err := PrepareServices(encoded)
	require.NoError(t, err)

	require.Len(t, services, 1)
	assert.Equal(t, map[string]string{testServiceVariable: testServiceValue, "TOKEN": "synthetic-token"}, services[0].Environment, "an unset optional reference stays unset")
	assert.Nil(t, services[0].EnvironmentFrom)

	_, found := os.LookupEnv(source)
	assert.False(t, found, "no other process inherits a service value")
	_, found = os.LookupEnv(processruntime.ServiceEnvironmentPrefix + "1")
	assert.False(t, found)

	empty, err := PrepareServices("")
	require.NoError(t, err)
	assert.Empty(t, empty)
}

func TestServiceStatusTrackingLifecycle(t *testing.T) {
	t.Parallel()

	t.Run("tracks running state, deterministic ordering, deep copy, and shutdown", func(t *testing.T) {
		t.Parallel()

		supervisor := newServiceSupervisor(
			t,
			new(lockedBuffer),
			processruntime.Service{
				Name:    "zeta",
				Command: []string{"sh", "-c", testServiceSleepCommand},
			},
			processruntime.Service{
				Name:    "alpha",
				Command: []string{"sh", "-c", testServiceSleepCommand},
			},
		)

		initial := supervisor.ServiceStatuses()
		require.Len(t, initial, 2)
		assert.Equal(t, "alpha", initial[0].Name)
		assert.Equal(t, ServiceStateStarting, initial[0].State)
		assert.Equal(t, "zeta", initial[1].Name)
		assert.Equal(t, ServiceStateStarting, initial[1].State)

		ctx, cancel := context.WithCancel(t.Context())
		wait := supervisor.runServices(ctx, testServiceEndpoint)

		require.Eventually(t, func() bool {
			statuses := supervisor.ServiceStatuses()

			return len(statuses) == 2 &&
				statuses[0].State == ServiceStateRunning &&
				statuses[0].PID > 0 &&
				statuses[0].LastStartedAt != nil &&
				statuses[1].State == ServiceStateRunning &&
				statuses[1].PID > 0 &&
				statuses[1].LastStartedAt != nil
		}, 3*time.Second, 10*time.Millisecond)

		// Verify returned snapshot is a deep copy.
		snapshot := supervisor.ServiceStatuses()
		origStarted := *snapshot[0].LastStartedAt
		*snapshot[0].LastStartedAt = time.Time{}

		fresh := supervisor.ServiceStatuses()
		require.NotNil(t, fresh[0].LastStartedAt)
		assert.True(t, fresh[0].LastStartedAt.Equal(origStarted))

		cancel()
		wait()

		stopped := supervisor.ServiceStatuses()
		require.Len(t, stopped, 2)

		for _, status := range stopped {
			assert.Equal(t, ServiceStateStopped, status.State)
			assert.Zero(t, status.PID)
			assert.NotNil(t, status.LastExitedAt)
		}
	})

	t.Run("tracks crash-loop restarts, exit code, and consecutive failures", func(t *testing.T) {
		t.Parallel()

		supervisor := newServiceSupervisor(t, new(lockedBuffer), processruntime.Service{
			Name:    testServiceName,
			Command: []string{"sh", "-c", "exit 7"},
		})

		ctx, cancel := context.WithCancel(t.Context())
		wait := supervisor.runServices(ctx, testServiceEndpoint)

		var observed ServiceStatus

		require.Eventually(t, func() bool {
			statuses := supervisor.ServiceStatuses()
			if len(statuses) != 1 ||
				statuses[0].Restarts < 3 ||
				statuses[0].ConsecutiveFailures < 3 ||
				statuses[0].State != ServiceStateRestarting {
				return false
			}

			observed = statuses[0]

			return true
		}, 5*time.Second, 10*time.Millisecond)

		assert.Equal(t, ServiceStateRestarting, observed.State)
		assert.Zero(t, observed.PID)
		require.NotNil(t, observed.LastExitCode)
		assert.Equal(t, 7, *observed.LastExitCode)
		assert.Equal(t, "exited with code 7", observed.LastOutcome)
		assert.NotNil(t, observed.LastStartedAt)
		assert.NotNil(t, observed.LastExitedAt)

		cancel()
		wait()

		stopped := supervisor.ServiceStatuses()
		require.Len(t, stopped, 1)
		assert.Equal(t, ServiceStateStopped, stopped[0].State)
		assert.Zero(t, stopped[0].PID)
	})

	t.Run("resets consecutive failures when run exceeds backoff reset", func(t *testing.T) {
		t.Parallel()

		supervisor := newServiceSupervisor(t, new(lockedBuffer), processruntime.Service{
			Name:    testServiceName,
			Command: []string{"sh", "-c", "exit 2"},
		})
		supervisor.serviceBackoff.reset = 0

		ctx, cancel := context.WithCancel(t.Context())
		wait := supervisor.runServices(ctx, testServiceEndpoint)

		require.Eventually(t, func() bool {
			statuses := supervisor.ServiceStatuses()
			return len(statuses) == 1 && statuses[0].Restarts >= 3
		}, 5*time.Second, 10*time.Millisecond)

		statuses := supervisor.ServiceStatuses()
		require.Len(t, statuses, 1)
		assert.GreaterOrEqual(t, statuses[0].Restarts, uint64(3))
		assert.Equal(t, uint64(1), statuses[0].ConsecutiveFailures)

		cancel()
		wait()
	})
}
