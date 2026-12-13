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
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/failsafe-go/failsafe-go"
	"github.com/failsafe-go/failsafe-go/retrypolicy"

	processruntime "github.com/nekomeowww/rc/internal/execution"
)

const (
	// EndpointVariable gives a service the local endpoint, so it can run
	// `rc-kube process touch` to report work.
	EndpointVariable = "RC_KUBE_SOCKET"
	// serviceIDPrefix marks the process records of resident services. An
	// underscore never appears in a Kubernetes object name, so no WorkspaceExec
	// ID can collide with a service run.
	serviceIDPrefix = "service_"
	// serviceRunHistory bounds the finished runs kept per service, so a crash
	// loop cannot fill the home volume with records.
	serviceRunHistory = 5
)

// serviceBackoff is the capped exponential delay between service restarts. A
// run that lasted at least reset starts the next delay from initial again.
type serviceBackoff struct {
	initial, max, reset time.Duration
	jitterFactor        float64
}

var (
	defaultServiceBackoff = serviceBackoff{
		initial:      time.Second,
		max:          time.Minute,
		reset:        time.Minute,
		jitterFactor: 0.2,
	}
	errServiceExited = errors.New("service exited")
	errServiceReset  = errors.New("service backoff reset")
)

// ServiceState describes the lifecycle state of a managed resident service.
type ServiceState string

const (
	// ServiceStateStarting indicates the service has not yet started its first run.
	ServiceStateStarting ServiceState = "starting"
	// ServiceStateRunning indicates the service process is currently running.
	ServiceStateRunning ServiceState = "running"
	// ServiceStateRestarting indicates the service exited and is waiting to restart.
	ServiceStateRestarting ServiceState = "restarting"
	// ServiceStateStopped indicates the service was stopped on supervisor shutdown.
	ServiceStateStopped ServiceState = "stopped"
)

// ServiceStatus reports health and restart telemetry for one managed service.
type ServiceStatus struct {
	Name                string       `json:"name"`
	State               ServiceState `json:"state"`
	PID                 int          `json:"pid,omitempty"`
	Restarts            uint64       `json:"restarts"`
	ConsecutiveFailures uint64       `json:"consecutiveFailures"`
	LastExitCode        *int         `json:"lastExitCode,omitempty"`
	LastOutcome         string       `json:"lastOutcome,omitempty"`
	LastStartedAt       *time.Time   `json:"lastStartedAt,omitempty"`
	LastExitedAt        *time.Time   `json:"lastExitedAt,omitempty"`
}

// WithServices sets the resident processes that Serve starts once it listens
// and keeps running until it returns. Restart notices go to log.
func WithServices(services []processruntime.Service, log io.Writer) SupervisorOption {
	return func(supervisor *Supervisor) {
		supervisor.services = services
		if log != nil {
			supervisor.serviceLog = log
		}

		supervisor.serviceStatusMu.Lock()
		supervisor.serviceStatuses = make(map[string]*ServiceStatus, len(services))

		for _, service := range services {
			supervisor.serviceStatuses[service.Name] = &ServiceStatus{
				Name:  service.Name,
				State: ServiceStateStarting,
			}
		}

		supervisor.serviceStatusMu.Unlock()
	}
}

// ServiceStatuses returns a deterministic, deep-copied snapshot of all managed
// service statuses sorted by service name.
func (supervisor *Supervisor) ServiceStatuses() []ServiceStatus {
	supervisor.serviceStatusMu.RLock()
	defer supervisor.serviceStatusMu.RUnlock()

	if len(supervisor.serviceStatuses) == 0 {
		return nil
	}

	statuses := make([]ServiceStatus, 0, len(supervisor.serviceStatuses))
	for _, status := range supervisor.serviceStatuses {
		statuses = append(statuses, cloneServiceStatus(*status))
	}

	slices.SortFunc(statuses, func(first, second ServiceStatus) int {
		return cmp.Compare(first.Name, second.Name)
	})

	return statuses
}

func cloneServiceStatus(status ServiceStatus) ServiceStatus {
	if status.LastExitCode != nil {
		code := *status.LastExitCode
		status.LastExitCode = &code
	}

	if status.LastStartedAt != nil {
		startedAt := *status.LastStartedAt
		status.LastStartedAt = &startedAt
	}

	if status.LastExitedAt != nil {
		exitedAt := *status.LastExitedAt
		status.LastExitedAt = &exitedAt
	}

	return status
}

func (supervisor *Supervisor) ensureServiceStatusLocked(name string) *ServiceStatus {
	if supervisor.serviceStatuses == nil {
		supervisor.serviceStatuses = make(map[string]*ServiceStatus)
	}

	status, exists := supervisor.serviceStatuses[name]
	if !exists {
		status = &ServiceStatus{
			Name:  name,
			State: ServiceStateStarting,
		}
		supervisor.serviceStatuses[name] = status
	}

	return status
}

func (supervisor *Supervisor) recordServiceStarted(name string, pid int, startedAt time.Time) {
	started := startedAt.UTC()

	supervisor.serviceStatusMu.Lock()
	defer supervisor.serviceStatusMu.Unlock()

	status := supervisor.ensureServiceStatusLocked(name)
	status.State = ServiceStateRunning
	status.PID = pid
	status.LastStartedAt = &started
}

func (supervisor *Supervisor) recordServiceExited(name string, exitCode *int, outcome string, exitedAt time.Time, resetFailures bool) {
	exited := exitedAt.UTC()

	supervisor.serviceStatusMu.Lock()
	defer supervisor.serviceStatusMu.Unlock()

	status := supervisor.ensureServiceStatusLocked(name)
	status.State = ServiceStateRestarting
	status.PID = 0
	status.Restarts++

	if resetFailures {
		status.ConsecutiveFailures = 1
	} else {
		status.ConsecutiveFailures++
	}

	if exitCode != nil {
		code := *exitCode
		status.LastExitCode = &code
	} else {
		status.LastExitCode = nil
	}

	status.LastOutcome = outcome
	status.LastExitedAt = &exited
}

func (supervisor *Supervisor) recordServiceStopped(name string, exitedAt time.Time) {
	exited := exitedAt.UTC()

	supervisor.serviceStatusMu.Lock()
	defer supervisor.serviceStatusMu.Unlock()

	status := supervisor.ensureServiceStatusLocked(name)
	if status.State == ServiceStateStopped {
		return
	}

	if status.State == ServiceStateRunning || status.LastExitedAt == nil {
		status.LastExitedAt = &exited
	}

	status.State = ServiceStateStopped
	status.PID = 0
}

// PrepareServices decodes the services argument and resolves each value that
// Kubernetes placed in a ServiceEnvironmentPrefix variable. It then removes
// those variables from this process, so no other process inherits them.
func PrepareServices(encoded string) ([]processruntime.Service, error) {
	var services []processruntime.Service

	if encoded != "" {
		var err error

		services, err = processruntime.DecodeServices(encoded)
		if err != nil {
			return nil, err
		}
	}

	for index := range services {
		service := &services[index]
		for name, source := range service.EnvironmentFrom {
			if !strings.HasPrefix(source, processruntime.ServiceEnvironmentPrefix) {
				return nil, fmt.Errorf("service %s variable %s must come from a %s variable", service.Name, name, processruntime.ServiceEnvironmentPrefix)
			}

			value, found := os.LookupEnv(source)
			if !found {
				// Kubernetes leaves an optional reference to a missing key unset.
				continue
			}

			if service.Environment == nil {
				service.Environment = make(map[string]string)
			}

			service.Environment[name] = value
		}

		service.EnvironmentFrom = nil
	}

	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(strings.ToUpper(name), processruntime.ServiceEnvironmentPrefix) {
			err := os.Unsetenv(name)
			if err != nil {
				return nil, fmt.Errorf("remove service variable %s: %w", name, err)
			}
		}
	}

	return services, nil
}

// runServices starts every configured service and keeps it running until ctx
// ends. The returned function waits until every service has stopped.
func (supervisor *Supervisor) runServices(ctx context.Context, endpoint string) func() {
	var running sync.WaitGroup
	for _, service := range supervisor.services {
		running.Go(func() { supervisor.keepServiceRunning(ctx, service, endpoint) })
	}

	return running.Wait
}

// keepServiceRunning runs one service, like a container with restartPolicy
// Always: every exit, successful or not, starts a new run after a delay.
func (supervisor *Supervisor) keepServiceRunning(ctx context.Context, service processruntime.Service, endpoint string) {
	backoff := supervisor.serviceBackoff
	logRestart := func(event failsafe.ExecutionScheduledEvent[string]) {
		_, _ = fmt.Fprintf(
			supervisor.serviceLog,
			"rc-kube: service %s %s; restarting in %s\n",
			service.Name,
			event.LastResult(),
			event.Delay,
		)
	}

	retryBuilder := retrypolicy.NewBuilder[string]().
		WithMaxRetries(-1).
		WithBackoff(backoff.initial, backoff.max).
		HandleErrors(errServiceExited).
		OnRetryScheduled(logRestart)
	if backoff.jitterFactor > 0 {
		retryBuilder = retryBuilder.WithJitterFactor(backoff.jitterFactor)
	}

	policy := retryBuilder.Build()

	resetBuilder := retrypolicy.NewBuilder[string]().
		WithMaxRetries(1).
		WithDelay(backoff.initial).
		HandleErrors(errServiceExited).
		OnRetryScheduled(logRestart)
	if backoff.jitterFactor > 0 {
		resetBuilder = resetBuilder.WithJitterFactor(backoff.jitterFactor)
	}

	resetPolicy := resetBuilder.Build()

	defer func() {
		if ctx.Err() != nil {
			supervisor.recordServiceStopped(service.Name, time.Now())
		}
	}()

	for ctx.Err() == nil {
		var resetOutcome string

		_, err := failsafe.With(policy).WithContext(ctx).Get(func() (string, error) {
			started := time.Now()

			outcome, exitCode := supervisor.runService(ctx, service, endpoint, started)
			if ctx.Err() != nil {
				supervisor.recordServiceStopped(service.Name, time.Now())
				return outcome, ctx.Err()
			}

			reset := time.Since(started) >= backoff.reset
			supervisor.recordServiceExited(service.Name, exitCode, outcome, time.Now(), reset)

			if reset {
				resetOutcome = outcome
				return outcome, errServiceReset
			}

			return outcome, errServiceExited
		})
		if ctx.Err() != nil || !errors.Is(err, errServiceReset) {
			return
		}

		// Wait one initial (jittered) delay before starting a fresh backoff
		// sequence from attempt 1.
		_, _ = failsafe.With(resetPolicy).WithContext(ctx).Get(func() (string, error) {
			if resetOutcome != "" {
				outcome := resetOutcome
				resetOutcome = ""

				return outcome, errServiceExited
			}

			return "", nil
		})
	}
}

// runService starts one run and waits for it to exit or for ctx to end, in
// which case it stops the run with the supervisor stop grace. It returns how
// the run ended along with the exit code when known.
func (supervisor *Supervisor) runService(ctx context.Context, service processruntime.Service, endpoint string, now time.Time) (string, *int) {
	id := serviceIDPrefix + service.Name + "_" + now.UTC().Format("20060102T150405.000000000Z")

	environment := maps.Clone(service.Environment)
	if environment == nil {
		environment = make(map[string]string)
	}

	if _, exists := environment[EndpointVariable]; !exists {
		environment[EndpointVariable] = endpoint
	}

	request := processruntime.StartRequest{
		ID:               id,
		UID:              id,
		Command:          service.Command,
		WorkingDirectory: service.WorkingDirectory,
		DefaultDirectory: processruntime.DefaultDirectoryWorkspace,
		Environment:      environment,
	}

	startedState, err := supervisor.start(ctx, request, false)
	if err != nil {
		return fmt.Sprintf("could not start: %v", err), nil
	}

	supervisor.recordServiceStarted(service.Name, startedState.PID, now)

	defer supervisor.pruneServiceRuns(service.Name)

	process, err := supervisor.process(id)
	if err != nil {
		return "was removed", nil
	}

	select {
	case <-process.exit:
	case <-ctx.Done():
		_, _ = supervisor.Stop(id)
		return "stopped", nil
	}

	state, err := supervisor.Inspect(id)
	if err != nil || state.ExitCode == nil {
		return "exited", nil
	}

	exitCode := int(*state.ExitCode)
	if state.Reason != "" && state.PID == 0 {
		return "could not start: " + state.Reason, &exitCode
	}

	return fmt.Sprintf("exited with code %d", *state.ExitCode), &exitCode
}

// pruneServiceRuns keeps the newest finished runs of one service.
func (supervisor *Supervisor) pruneServiceRuns(name string) {
	prefix := serviceIDPrefix + name + "_"
	policy := processruntime.HistoryPolicy{MaxEntries: serviceRunHistory}
	_, _ = supervisor.pruneHistory(policy, time.Now(), func(id string) bool { return strings.HasPrefix(id, prefix) })
}
