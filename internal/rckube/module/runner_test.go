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

package module

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
)

const testContainer = "rc-kube"

// eventLog records Module calls in order across goroutines.
type eventLog struct {
	mu     sync.Mutex
	events []string
}

// testDaemonModule names the fake Module that reports daemon health.
const testDaemonModule = "daemon"

func (l *eventLog) add(event string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.events = append(l.events, event)
}

func (l *eventLog) list() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return append([]string(nil), l.events...)
}

// fakeModule implements every optional interface; nil hooks succeed.
type fakeModule struct {
	name  Name
	log   *eventLog
	probe error
	start func(ctx context.Context) error
	serve func(ctx context.Context) error
	stop  func(ctx context.Context) error
}

func (m *fakeModule) Name() Name { return m.name }

func (m *fakeModule) Probe(context.Context, *Host) (Facts, error) {
	return Facts{}, m.probe
}

func (m *fakeModule) Start(ctx context.Context) error {
	m.log.add("start " + string(m.name))

	if m.start != nil {
		return m.start(ctx)
	}

	return nil
}

func (m *fakeModule) Serve(ctx context.Context) error {
	if m.serve != nil {
		return m.serve(ctx)
	}

	<-ctx.Done()

	return nil
}

func (m *fakeModule) Stop(ctx context.Context) error {
	m.log.add("stop " + string(m.name))

	if m.stop != nil {
		return m.stop(ctx)
	}

	return nil
}

// reg returns a Core required Registration of a fakeModule changed by mutate.
func reg(log *eventLog, name Name, requires []Name, mutate ...func(*fakeModule)) Registration {
	return Registration{
		Name:      name,
		Container: testContainer,
		Requires:  requires,
		Core:      true,
		Required:  true,
		New: func(Env) (Module, error) {
			m := &fakeModule{name: name, log: log}
			for _, f := range mutate {
				f(m)
			}

			return m, nil
		},
	}
}

func quietLogger() RunnerOption {
	return WithLogger(slog.New(slog.DiscardHandler))
}

func newTestRunner(t *testing.T, table []Registration, opts ...RunnerOption) *Runner {
	t.Helper()

	runner, err := NewRunner(testContainer, nil, table, append([]RunnerOption{quietLogger()}, opts...)...)
	require.NoError(t, err)

	return runner
}

// runUntilReady runs the Runner until every Module left Starting, then
// cancels it and returns the Run error.
func runUntilSettled(t *testing.T, runner *Runner) error {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() { done <- runner.Run(ctx) }()

	select {
	case err := <-done:
		cancel()

		return err
	case <-waitSettled(runner):
	}

	cancel()

	return <-done
}

func waitSettled(runner *Runner) <-chan struct{} {
	settled := make(chan struct{})

	go func() {
		defer close(settled)

		for !lo.NoneBy(runner.Report().Modules, func(s podmanifest.ModuleStatus) bool {
			return s.State == podmanifest.ModuleStarting
		}) {
			time.Sleep(time.Millisecond)
		}
	}()

	return settled
}

func states(runner *Runner) map[string]podmanifest.ModuleState {
	return lo.SliceToMap(runner.Report().Modules, func(s podmanifest.ModuleStatus) (string, podmanifest.ModuleState) {
		return s.Name, s.State
	})
}

func status(runner *Runner, name string) podmanifest.ModuleStatus {
	found, _ := lo.Find(runner.Report().Modules, func(s podmanifest.ModuleStatus) bool { return s.Name == name })

	return found
}

// readyModule waits in Ready until its context ends.
type readyModule struct{ *fakeModule }

func (m readyModule) Ready(ctx context.Context) error {
	<-ctx.Done()

	return ctx.Err()
}

func TestNewRunner(t *testing.T) {
	t.Parallel()

	log := new(eventLog)
	other := reg(log, "docker", nil)
	other.Container = "docker"

	shared := reg(log, "shared", nil)
	shared.StopTimeout = 2 * time.Second

	for _, tc := range []struct {
		name  string
		table []Registration
		opts  []RunnerOption
		want  string
	}{
		{
			name:  "rejects a cycle",
			table: []Registration{reg(log, "a", []Name{"c"}), reg(log, "b", []Name{"a"}), reg(log, "c", []Name{"b"})},
			want:  "cycle: a -> c -> b -> a",
		},
		{
			name:  "rejects an unknown dependency",
			table: []Registration{reg(log, "a", []Name{"missing"})},
			want:  "requires unknown Module missing",
		},
		{
			name:  "rejects a dependency across containers",
			table: []Registration{reg(log, "a", []Name{"docker"}), other},
			want:  "in container rc-kube requires docker in container docker",
		},
		{
			name:  "rejects a duplicate name",
			table: []Registration{reg(log, "a", nil), reg(log, "a", nil)},
			want:  "registered twice",
		},
		{
			name:  "rejects a self edge",
			table: []Registration{reg(log, "a", []Name{"a"})},
			want:  "requires itself",
		},
		{
			name:  "rejects a manifest Module without an Enabled check",
			table: []Registration{{Name: "a", Container: testContainer, New: func(Env) (Module, error) { return nil, nil }}},
			want:  "no Enabled check",
		},
		{
			name:  "rejects a container without Modules",
			table: []Registration{other},
			want:  `no Modules for container "rc-kube"`,
		},
		{
			name: "rejects stop shares over the stop timeout",
			table: []Registration{
				shared,
				reg(log, "b", nil),
			},
			opts: []RunnerOption{WithStopTimeout(2 * time.Second)},
			want: "stop shares of container rc-kube add up to 3s, over the stop timeout 2s",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := NewRunner(testContainer, nil, tc.table, tc.opts...)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestRunner(t *testing.T) {
	t.Parallel()

	t.Run("starts in dependency order and stops in reverse", func(t *testing.T) {
		t.Parallel()

		log := new(eventLog)
		runner := newTestRunner(t, []Registration{
			reg(log, "c", []Name{"b"}),
			reg(log, "a", nil),
			reg(log, "b", []Name{"a"}),
			reg(log, "d", nil),
		})

		require.NoError(t, runUntilSettled(t, runner))
		assert.Equal(t, []string{
			"start a",
			"start b",
			"start c",
			"start d",
			"stop d",
			"stop c",
			"stop b",
			"stop a",
		}, log.list())
	})

	t.Run("reports Ready only when every required Module is Running", func(t *testing.T) {
		t.Parallel()

		log := new(eventLog)
		release := make(chan struct{})
		runner := newTestRunner(t, []Registration{
			reg(log, "a", nil),
			reg(log, "b", nil, func(m *fakeModule) {
				m.start = func(context.Context) error { <-release; return nil }
			}),
		})

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)

		go func() { done <- runner.Run(ctx) }()

		require.Eventually(t, func() bool { return status(runner, "a").State == podmanifest.ModuleRunning }, time.Second, time.Millisecond)
		assert.False(t, runner.Ready())

		close(release)
		require.Eventually(t, runner.Ready, time.Second, time.Millisecond)

		cancel()
		require.NoError(t, <-done)
	})

	t.Run("stops started Modules in reverse when a required Module fails", func(t *testing.T) {
		t.Parallel()

		log := new(eventLog)
		path := filepath.Join(t.TempDir(), "termination-log")
		require.NoError(t, os.WriteFile(path, nil, 0o600))

		runner := newTestRunner(t, []Registration{
			reg(log, "a", nil),
			reg(log, "b", nil),
			reg(log, "c", nil, func(m *fakeModule) {
				m.start = func(context.Context) error { return errors.New("listen: address already in use") }
			}),
			reg(log, "d", nil),
		}, WithTerminationMessagePath(path))

		err := runner.Run(t.Context())

		var required *RequiredModuleError
		require.ErrorAs(t, err, &required)
		assert.Equal(t, Name("c"), required.Name)
		assert.Equal(t, []string{"start a", "start b", "start c", "stop b", "stop a"}, log.list())
		assert.Equal(t, map[string]podmanifest.ModuleState{
			"a": podmanifest.ModuleRunning,
			"b": podmanifest.ModuleRunning,
			"c": podmanifest.ModuleFailed,
			"d": podmanifest.ModuleUnavailable,
		}, states(runner))
		assert.Equal(t, podmanifest.ReasonStartFailed, status(runner, "c").Reason)

		data, err := os.ReadFile(path)
		require.NoError(t, err)

		report, err := podmanifest.DecodeTerminationMessage(string(data))
		require.NoError(t, err)
		assert.Equal(t, "c", report.Cause)
		assert.Equal(t, podmanifest.ModuleFailed, report.Modules[2].State)
	})

	t.Run("keeps running when an optional Module fails after Running", func(t *testing.T) {
		t.Parallel()

		log := new(eventLog)
		exited := make(chan struct{})
		optional := reg(log, "a", nil, func(m *fakeModule) {
			m.serve = func(context.Context) error { <-exited; return nil }
		})
		optional.Required = false

		runner := newTestRunner(t, []Registration{optional, reg(log, "b", nil)})

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)

		go func() { done <- runner.Run(ctx) }()

		require.Eventually(t, runner.Ready, time.Second, time.Millisecond)
		close(exited)
		require.Eventually(t, func() bool { return status(runner, "a").State == podmanifest.ModuleFailed }, time.Second, time.Millisecond)

		cancel()
		require.NoError(t, <-done)
	})

	t.Run("reports an optional failure and keeps running", func(t *testing.T) {
		t.Parallel()

		log := new(eventLog)
		optional := reg(log, "lxcfs", nil, func(m *fakeModule) {
			m.probe = &CapabilityMissingError{Path: "capabilities.storage.lxcfs", Fact: "no fuse.lxcfs mount"}
		})
		optional.Required = false

		runner := newTestRunner(t, []Registration{optional, reg(log, "a", nil)})

		require.NoError(t, runUntilSettled(t, runner))
		lxcfs := status(runner, "lxcfs")
		assert.Equal(t, podmanifest.ModuleUnavailable, lxcfs.State)
		assert.Equal(t, podmanifest.ReasonCapabilityMissing, lxcfs.Reason)
		assert.Equal(t, "capabilities.storage.lxcfs: no fuse.lxcfs mount", lxcfs.Message)
		assert.False(t, lxcfs.Required)
		assert.True(t, runner.Ready(), "an optional Module does not gate readiness")
		assert.Equal(t, podmanifest.ModuleRunning, status(runner, "a").State)
		assert.Empty(t, runner.Report().Cause)
	})

	t.Run("makes a Module Unavailable when a dependency is not Running", func(t *testing.T) {
		t.Parallel()

		log := new(eventLog)
		optional := reg(log, "a", nil, func(m *fakeModule) {
			m.start = func(context.Context) error { return errors.New("boom") }
		})
		optional.Required = false
		dependent := reg(log, "b", []Name{"a"})
		dependent.Required = false

		runner := newTestRunner(t, []Registration{optional, dependent, reg(log, "c", nil)})

		require.NoError(t, runUntilSettled(t, runner))
		assert.Equal(t, podmanifest.ModuleUnavailable, status(runner, "b").State)
		assert.Equal(t, podmanifest.ReasonDependencyUnavailable, status(runner, "b").Reason)
		assert.Equal(t, "requires a, which is Failed", status(runner, "b").Message)
		assert.Equal(t, podmanifest.ModuleRunning, status(runner, "c").State)
		assert.NotContains(t, log.list(), "start b")
	})

	t.Run("ignores a dependency that is not enabled", func(t *testing.T) {
		t.Parallel()

		log := new(eventLog)
		disabled := reg(log, "a", nil)
		disabled.Enabled = func(*podmanifest.Manifest) bool { return false }

		manifestModule := reg(log, "b", nil)
		manifestModule.Core = false
		manifestModule.Enabled = func(*podmanifest.Manifest) bool { return false }

		runner := newTestRunner(t, []Registration{disabled, manifestModule, reg(log, "c", []Name{"a", "b"})})

		require.NoError(t, runUntilSettled(t, runner))
		assert.Equal(t, podmanifest.ReasonNotConfigured, status(runner, "a").Reason)
		assert.Equal(t, podmanifest.ReasonNotInManifest, status(runner, "b").Reason)
		assert.True(t, status(runner, "b").Required, "a manifest Module is always required")
		assert.Equal(t, podmanifest.ModuleRunning, status(runner, "c").State)
	})

	t.Run("fails a Module whose start times out", func(t *testing.T) {
		t.Parallel()

		log := new(eventLog)
		slow := reg(log, "slow", nil, func(m *fakeModule) {
			m.start = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
		})
		slow.StartTimeout = 10 * time.Millisecond

		runner := newTestRunner(t, []Registration{slow})

		err := runner.Run(t.Context())
		require.ErrorContains(t, err, "required Module slow is Failed (StartTimeout)")
	})

	// ROOT CAUSE:
	//
	// When ctx ended while a Module started, start ended the Module's
	// context and then waited for the start result without a bound. A
	// Start that ignored its context, such as a baseline snapshot stuck on
	// storage, kept Run from reaching stopAll, so the stop timeout did not
	// bound the shutdown.
	//
	// start now leaves the pending result to stopAll, which waits for it
	// only within the stop timeout.
	t.Run("bounds a shutdown during a start that ignores its context", func(t *testing.T) {
		t.Parallel()

		log := new(eventLog)
		entered := make(chan struct{})
		release := make(chan struct{})

		t.Cleanup(func() { close(release) })

		stuck := reg(log, "stuck", nil, func(m *fakeModule) {
			m.start = func(context.Context) error {
				close(entered)
				<-release

				return nil
			}
		})

		stuck.StopTimeout = 10 * time.Millisecond

		runner := newTestRunner(t, []Registration{stuck})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)

		go func() { done <- runner.Run(ctx) }()

		<-entered
		cancel()

		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Fatal("Run waited for a Start that ignores its context past the stop timeout")
		}

		assert.Equal(t, []string{"start stuck"}, log.list(), "Stop ran on a Module whose Start never returned")
	})

	// ROOT CAUSE:
	//
	// stopAll gave all Modules one deadline. A Module whose Serve ignored its
	// context used up that deadline, so every Module stopped after it found
	// the deadline already past: the Runner did not wait for its Serve and
	// called its Stop with an ended context, and a Module whose start was
	// still pending was skipped.
	//
	// Each Module now gets its own share (Registration.StopTimeout) of the
	// stop timeout, and NewRunner checks that the shares fit in it.
	t.Run("gives a later Module its own stop share when an earlier one overruns", func(t *testing.T) {
		t.Parallel()

		const earlyName Name = "early"

		log := new(eventLog)
		release := make(chan struct{})

		t.Cleanup(func() { close(release) })

		served := make(chan struct{})
		stopErr := make(chan error, 1)

		early := reg(log, earlyName, nil, func(m *fakeModule) {
			m.serve = func(ctx context.Context) error {
				defer close(served)

				<-ctx.Done()
				time.Sleep(20 * time.Millisecond)

				return nil
			}
			m.stop = func(ctx context.Context) error {
				select {
				case <-served:
					stopErr <- ctx.Err()
				default:
					stopErr <- errors.New("stop ran before Serve returned")
				}

				return nil
			}
		})
		early.StopTimeout = time.Second

		overrun := reg(log, "overrun", []Name{earlyName}, func(m *fakeModule) {
			m.serve = func(context.Context) error {
				<-release

				return nil
			}
		})
		overrun.StopTimeout = 50 * time.Millisecond

		runner := newTestRunner(t, []Registration{early, overrun}, WithStopTimeout(2*time.Second))

		require.NoError(t, runUntilSettled(t, runner))
		require.NoError(t, <-stopErr, "the early Module did not get its own stop share")
	})

	// ROOT CAUSE:
	//
	// stopEntry bounded the waits for a pending start and for Serve but
	// called Stop synchronously. A Stop that ignored its context, such as
	// dataplane.IdentityModule closing its X.509 source, blocked stopAll:
	// the Modules stopped after it never got their share and Run did not
	// return.
	//
	// stopEntry now waits for Stop only within the Module's share and moves
	// on when it overruns.
	t.Run("moves on when a Module's Stop ignores its deadline", func(t *testing.T) {
		t.Parallel()

		const earlyName Name = "early"

		log := new(eventLog)
		release := make(chan struct{})

		t.Cleanup(func() { close(release) })

		stopErr := make(chan error, 1)

		early := reg(log, earlyName, nil, func(m *fakeModule) {
			m.stop = func(ctx context.Context) error {
				stopErr <- ctx.Err()

				return nil
			}
		})
		early.StopTimeout = time.Second

		blocking := reg(log, "blocking", []Name{earlyName}, func(m *fakeModule) {
			m.stop = func(context.Context) error {
				<-release

				return nil
			}
		})
		blocking.StopTimeout = 50 * time.Millisecond

		runner := newTestRunner(t, []Registration{early, blocking}, WithStopTimeout(2*time.Second))
		done := make(chan error, 1)

		go func() { done <- runUntilSettled(t, runner) }()

		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Fatal("Run waited for a Stop that ignores its context past its stop share")
		}

		require.NoError(t, <-stopErr, "the early Module did not get its own stop share")
	})

	t.Run("ends the run when a required Module fails after Running", func(t *testing.T) {
		t.Parallel()

		log := new(eventLog)
		path := filepath.Join(t.TempDir(), "termination-log")
		require.NoError(t, os.WriteFile(path, nil, 0o600))

		exited := make(chan struct{})
		runner := newTestRunner(t, []Registration{
			reg(log, "supervisor", nil, func(m *fakeModule) {
				m.serve = func(context.Context) error { <-exited; return errors.New("accept: closed") }
			}),
			reg(log, "execd", []Name{"supervisor"}),
		}, WithTerminationMessagePath(path))

		done := make(chan error, 1)

		go func() { done <- runner.Run(t.Context()) }()

		require.Eventually(t, runner.Ready, time.Second, time.Millisecond)
		close(exited)

		var required *RequiredModuleError
		require.ErrorAs(t, <-done, &required)
		assert.Equal(t, Name("supervisor"), required.Name)
		assert.Equal(t, podmanifest.ReasonExited, required.Reason)
		assert.Equal(t, []string{"start supervisor", "start execd", "stop execd", "stop supervisor"}, log.list())

		data, err := os.ReadFile(path)
		require.NoError(t, err)

		report, err := podmanifest.DecodeTerminationMessage(string(data))
		require.NoError(t, err)
		assert.Equal(t, "supervisor", report.Cause)
		assert.Equal(t, []podmanifest.ModuleState{podmanifest.ModuleFailed, podmanifest.ModuleRunning},
			[]podmanifest.ModuleState{report.Modules[0].State, report.Modules[1].State})
	})

	t.Run("keeps running when a Module that restarts itself fails after Running", func(t *testing.T) {
		t.Parallel()

		log := new(eventLog)
		exited := make(chan struct{})
		feature := reg(log, "a", nil, func(m *fakeModule) {
			m.serve = func(context.Context) error { <-exited; return errors.New("accept: closed") }
		})
		feature.Core = false
		feature.Enabled = func(*podmanifest.Manifest) bool { return true }
		feature.AfterRunning = FailureReported

		runner := newTestRunner(t, []Registration{feature})

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)

		go func() { done <- runner.Run(ctx) }()

		require.Eventually(t, runner.Ready, time.Second, time.Millisecond)
		close(exited)
		require.Eventually(t, func() bool { return status(runner, "a").State == podmanifest.ModuleFailed }, time.Second, time.Millisecond)
		assert.Equal(t, podmanifest.ReasonExited, status(runner, "a").Reason)
		assert.False(t, runner.Ready())

		select {
		case err := <-done:
			t.Fatalf("a failure after Running ended the run: %v", err)
		case <-time.After(20 * time.Millisecond):
		}

		cancel()
		require.NoError(t, <-done)
	})

	t.Run("moves a Module between Failed and Running on health reports", func(t *testing.T) {
		t.Parallel()

		log := new(eventLog)
		reports := make(chan func(error), 1)
		feature := Registration{
			Name:         testDaemonModule,
			Container:    testContainer,
			Enabled:      func(*podmanifest.Manifest) bool { return true },
			AfterRunning: FailureReported,
			New: func(env Env) (Module, error) {
				reports <- env.ReportHealth

				return &fakeModule{name: testDaemonModule, log: log}, nil
			},
		}

		runner := newTestRunner(t, []Registration{feature})

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)

		go func() { done <- runner.Run(ctx) }()

		report := <-reports

		require.Eventually(t, runner.Ready, time.Second, time.Millisecond)

		report(errors.New("dockerd exited: exit status 1"))
		assert.Equal(t, podmanifest.ModuleFailed, status(runner, testDaemonModule).State)
		assert.Equal(t, podmanifest.ReasonExited, status(runner, testDaemonModule).Reason)
		assert.Equal(t, "dockerd exited: exit status 1", status(runner, testDaemonModule).Message)
		assert.False(t, runner.Ready())

		report(nil)
		assert.Equal(t, podmanifest.ModuleRunning, status(runner, testDaemonModule).State)
		assert.Empty(t, status(runner, testDaemonModule).Message)
		assert.True(t, runner.Ready())

		select {
		case err := <-done:
			t.Fatalf("a health report ended the run: %v", err)
		default:
		}

		cancel()
		require.NoError(t, <-done)

		// A report after the Runner stopped the Module changes nothing.
		report(errors.New("late"))
		assert.Equal(t, podmanifest.ModuleRunning, status(runner, testDaemonModule).State)
	})

	t.Run("ends the run on a down report of a Module that does not restart itself", func(t *testing.T) {
		t.Parallel()

		log := new(eventLog)
		reports := make(chan func(error), 1)
		core := reg(log, "core", nil)
		build := core.New
		core.New = func(env Env) (Module, error) {
			reports <- env.ReportHealth

			return build(env)
		}

		runner := newTestRunner(t, []Registration{core})
		done := make(chan error, 1)

		go func() { done <- runner.Run(t.Context()) }()

		report := <-reports

		require.Eventually(t, runner.Ready, time.Second, time.Millisecond)
		report(errors.New("broke"))

		var required *RequiredModuleError
		require.ErrorAs(t, <-done, &required)
		assert.Equal(t, Name("core"), required.Name)
	})

	t.Run("applies a down report sent while the Module starts", func(t *testing.T) {
		t.Parallel()

		log := new(eventLog)
		feature := Registration{
			Name:         testDaemonModule,
			Container:    testContainer,
			Enabled:      func(*podmanifest.Manifest) bool { return true },
			AfterRunning: FailureReported,
			New: func(env Env) (Module, error) {
				return &fakeModule{name: testDaemonModule, log: log, start: func(context.Context) error {
					env.ReportHealth(errors.New("down during start"))

					return nil
				}}, nil
			},
		}

		runner := newTestRunner(t, []Registration{feature})

		require.NoError(t, runUntilSettled(t, runner))
		assert.Equal(t, podmanifest.ModuleFailed, status(runner, testDaemonModule).State)
		assert.Equal(t, "down during start", status(runner, testDaemonModule).Message)
	})

	// ROOT CAUSE:
	//
	// becomeRunning read the last health report under the lock, released
	// it, and then published Running. A down report that arrived in between
	// still saw Starting, so reportHealth only stored it for becomeRunning,
	// which had already read it. The Module was published Running while
	// its daemon was down (decision R7).
	//
	// becomeRunning now reads the report and publishes the state in one
	// critical section, so a later report sees Running and marks it Failed.
	t.Run("applies a down report sent while the Module becomes Running", func(t *testing.T) {
		t.Parallel()

		log := new(eventLog)

		var health func(error)

		feature := Registration{
			Name:         testDaemonModule,
			Container:    testContainer,
			Enabled:      func(*podmanifest.Manifest) bool { return true },
			AfterRunning: FailureReported,
			New: func(env Env) (Module, error) {
				health = env.ReportHealth

				return &fakeModule{name: testDaemonModule, log: log}, nil
			},
		}

		runner := newTestRunner(t, []Registration{feature})
		runner.testHookBeforeRunning = func() { health(errors.New("down after ready")) }

		require.NoError(t, runUntilSettled(t, runner))
		assert.Equal(t, podmanifest.ModuleFailed, status(runner, testDaemonModule).State)
		assert.Equal(t, "down after ready", status(runner, testDaemonModule).Message)
	})

	// ROOT CAUSE:
	//
	// start waited for startAndReady on result, timeout, and ctx.Done, but
	// did not select on r.ended. When an earlier required Module's Serve
	// returned (or reported down with FailureEndsRun) while a later Module
	// with no StartTimeout was still starting, Run blocked in start instead
	// of canceling the in-flight start, skipping the remaining Modules, and
	// stopping the container.
	//
	// start now selects on r.ended alongside ctx.Done, canceling the
	// in-flight start and letting stopAll wait for it within its stop share,
	// while Run marks unstarted Modules Unavailable before shutting down.
	t.Run("aborts an in-flight start when an earlier required Module fails after Running", func(t *testing.T) {
		t.Parallel()

		log := new(eventLog)
		exited := make(chan struct{})
		secondEntered := make(chan struct{})
		secondCanceled := make(chan struct{})

		runner := newTestRunner(t, []Registration{
			reg(log, "first", nil, func(m *fakeModule) {
				m.serve = func(context.Context) error {
					<-exited

					return errors.New("first crashed")
				}
			}),
			reg(log, "second", []Name{"first"}, func(m *fakeModule) {
				m.start = func(ctx context.Context) error {
					close(secondEntered)
					<-ctx.Done()
					close(secondCanceled)

					return ctx.Err()
				}
			}),
			reg(log, "third", nil),
		})

		done := make(chan error, 1)

		go func() { done <- runner.Run(t.Context()) }()

		<-secondEntered
		close(exited)

		select {
		case err := <-done:
			var required *RequiredModuleError
			require.ErrorAs(t, err, &required)
			assert.Equal(t, Name("first"), required.Name)
			assert.Equal(t, podmanifest.ReasonExited, required.Reason)
		case <-time.After(2 * time.Second):
			t.Fatal("Run hung in start after required Module first exited")
		}

		select {
		case <-secondCanceled:
		default:
			t.Fatal("in-flight Module second context was not canceled")
		}

		assert.Equal(t, podmanifest.ModuleFailed, status(runner, "first").State)
		assert.Equal(t, podmanifest.ModuleUnavailable, status(runner, "third").State)
		assert.Equal(t, podmanifest.ReasonDependencyUnavailable, status(runner, "third").Reason)
		assert.Contains(t, status(runner, "third").Message, "required Module first ended the container run")
		assert.Equal(t, []string{"start first", "start second", "stop first"}, log.list())
	})

	// ROOT CAUSE:
	//
	// 1. reportHealth and watchServe updated entry.downByHealth under r.mu,
	// released r.mu, and then called r.set to write entry.status. Concurrent
	// down/up health reports could therefore apply downByHealth and status
	// in opposite orders, leaving status Failed with downByHealth false so
	// future up reports could never restore Running. Similarly, an up report
	// racing with Serve exit could overwrite watchServe's Failed state back
	// to Running.
	// 2. Run inferred start failures after start returned by checking
	// state == Failed && !downByHealth. When a FailureReported Module's Serve
	// exited right after becomeRunning (before Run inspected state),
	// watchServe cleared downByHealth and Run wrongly treated the post-Running
	// exit as a fatal start failure.
	//
	// reportHealth and watchServe now update downByHealth and status in one
	// r.mu critical section, watchServe records serveExited so late health
	// reports cannot revive a Module whose Serve has returned, and start
	// returns whether starting failed directly.
	t.Run("keeps health state consistent under concurrent reports and Serve exit", func(t *testing.T) {
		t.Parallel()

		t.Run("concurrent down and up health reports never wedge Failed", func(t *testing.T) {
			t.Parallel()

			log := new(eventLog)
			reports := make(chan func(error), 1)
			feature := Registration{
				Name:         testDaemonModule,
				Container:    testContainer,
				Enabled:      func(*podmanifest.Manifest) bool { return true },
				AfterRunning: FailureReported,
				New: func(env Env) (Module, error) {
					reports <- env.ReportHealth

					return &fakeModule{name: testDaemonModule, log: log}, nil
				},
			}

			runner := newTestRunner(t, []Registration{feature})

			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)

			go func() { done <- runner.Run(ctx) }()

			report := <-reports

			require.Eventually(t, runner.Ready, time.Second, time.Millisecond)

			for range 200 {
				var wg sync.WaitGroup
				wg.Go(func() { report(errors.New("down")) })
				wg.Go(func() { report(nil) })
				wg.Wait()

				// A final up report must always restore Running.
				report(nil)
				require.Equal(t, podmanifest.ModuleRunning, status(runner, testDaemonModule).State)
			}

			cancel()
			require.NoError(t, <-done)
		})

		t.Run("up health report racing with Serve exit cannot revive a dead Module", func(t *testing.T) {
			t.Parallel()

			for range 50 {
				log := new(eventLog)
				reports := make(chan func(error), 1)
				exitServe := make(chan struct{})
				feature := Registration{
					Name:         testDaemonModule,
					Container:    testContainer,
					Enabled:      func(*podmanifest.Manifest) bool { return true },
					AfterRunning: FailureReported,
					New: func(env Env) (Module, error) {
						reports <- env.ReportHealth

						return &fakeModule{
							name: testDaemonModule,
							log:  log,
							serve: func(context.Context) error {
								<-exitServe
								return errors.New("serve crashed")
							},
						}, nil
					},
				}

				runner := newTestRunner(t, []Registration{feature})

				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan error, 1)

				go func() { done <- runner.Run(ctx) }()

				report := <-reports

				require.Eventually(t, runner.Ready, time.Second, time.Millisecond)
				report(errors.New("daemon down"))
				require.Equal(t, podmanifest.ModuleFailed, status(runner, testDaemonModule).State)

				var wg sync.WaitGroup
				wg.Go(func() { report(nil) })
				wg.Go(func() { close(exitServe) })
				wg.Wait()

				require.Eventually(t, func() bool {
					s := status(runner, testDaemonModule)
					return s.State == podmanifest.ModuleFailed && s.Message == "serve crashed"
				}, time.Second, time.Millisecond)

				// Any late up report after Serve exited must keep it Failed.
				report(nil)
				assert.Equal(t, podmanifest.ModuleFailed, status(runner, testDaemonModule).State)

				cancel()
				require.NoError(t, <-done)
			}
		})
	})

	t.Run("fails a required Module whose Serve returns before Ready", func(t *testing.T) {
		t.Parallel()

		log := new(eventLog)
		early := Registration{
			Name:      "early",
			Container: testContainer,
			Core:      true,
			Required:  true,
			New: func(Env) (Module, error) {
				return readyModule{&fakeModule{name: "early", log: log, serve: func(context.Context) error {
					return errors.New("bind: permission denied")
				}}}, nil
			},
		}

		runner := newTestRunner(t, []Registration{early})

		err := runner.Run(t.Context())
		require.ErrorContains(t, err, "required Module early is Failed (Exited)")
		assert.Contains(t, status(runner, "early").Message, "bind: permission denied")
		assert.Equal(t, []string{"start early", "stop early"}, log.list())
	})

	t.Run("does not change state when the container stops", func(t *testing.T) {
		t.Parallel()

		log := new(eventLog)
		runner := newTestRunner(t, []Registration{reg(log, "a", nil)})

		require.NoError(t, runUntilSettled(t, runner))
		assert.Equal(t, podmanifest.ModuleRunning, status(runner, "a").State)
	})

	t.Run("passes built dependencies to constructors", func(t *testing.T) {
		t.Parallel()

		log := new(eventLog)

		var got *fakeModule

		dependent := Registration{
			Name:      "b",
			Container: testContainer,
			Core:      true,
			Requires:  []Name{"a"},
			New: func(env Env) (Module, error) {
				got, _ = Dependency[*fakeModule](env, "a")

				return &fakeModule{name: "b", log: log}, nil
			},
		}

		runner := newTestRunner(t, []Registration{dependent, reg(log, "a", nil)})

		require.NoError(t, runUntilSettled(t, runner))
		require.NotNil(t, got)
		assert.Equal(t, Name("a"), got.Name())
	})
}
