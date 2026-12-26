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
	"cmp"
	"context"
	"time"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
)

// Name identifies a Module, for example "supervisor" or "execd".
type Name string

// Module is one in-Pod part that the Runner can check, start, and report.
// Everything else is optional and found by type assertion: Prober, Starter,
// Server, Readier, and Stopper.
type Module interface {
	Name() Name
}

// Prober checks the host facts that the RuntimeDefinition claims for the
// Module. It must not change the host. A *CapabilityMissingError says which
// claim failed and makes the Module Unavailable.
type Prober interface {
	Probe(ctx context.Context, host *Host) (Facts, error)
}

// Starter acquires what the Module needs, for example a bound listener. It
// must not block on the Module's long-running work. ctx lives until the
// Runner stops the Module, so Start may hand it to background work.
type Starter interface {
	Start(ctx context.Context) error
}

// Server runs the Module's long-running loop until ctx ends. A return before
// ctx ends moves the Module to Failed with reason Exited.
type Server interface {
	Serve(ctx context.Context) error
}

// Readier returns when a started Module serves.
type Readier interface {
	Ready(ctx context.Context) error
}

// Stopper releases what Start acquired. The Runner calls it after Serve
// returned, in reverse start order, and waits for it only within the
// Module's stop share (Registration.StopTimeout).
type Stopper interface {
	Stop(ctx context.Context) error
}

// FailurePolicy says what a failure after Running does to the container
// run of a required Module. An optional Module's failure is always only
// reported.
type FailurePolicy string

const (
	// FailureEndsRun stops every Module in reverse order, writes the table,
	// and ends the run with an error, so the kubelet restarts the container.
	// It is the zero value: a core Module that fails means the container no
	// longer does its job.
	FailureEndsRun FailurePolicy = ""
	// FailureReported marks the Module Failed and keeps the run going. The
	// Module restarts its own daemon (design decision R7), so a Feature such
	// as Docker breaking does not end the user's shell. It reports the daemon
	// down and up again through Env.ReportHealth, which moves it between
	// Failed and Running.
	FailureReported FailurePolicy = "Reported"
)

// Registration describes one Module to the Runner. Requires is data, not a
// method, so the Runner checks the graph before anything runs.
type Registration struct {
	Name Name
	// Container is the Pod container the Module runs in, for example
	// podmanifest.RuntimeContainerName.
	Container string
	// Requires lists Modules of the same container that must be Running
	// before this one starts. An edge to a Module that is not enabled is
	// ignored.
	Requires []Name
	// Core Modules belong to no Feature. Required applies only to them; a
	// Module the manifest turns on is always required.
	Core     bool
	Required bool
	// AfterRunning is what a failure after Running does when the Module is
	// required. Probe and Start failures of a required Module always end the
	// run.
	AfterRunning FailurePolicy
	// StartTimeout bounds Start and Ready together. Zero means no bound, for
	// Modules whose start runs user work of unknown length.
	StartTimeout time.Duration
	// StopTimeout is the share of the Runner's stop timeout this Module
	// gets: it bounds the wait for a pending start, the wait for Serve, and
	// Stop together. Zero means DefaultStopTimeout.
	StopTimeout time.Duration
	// Enabled reports whether the Module runs. Nil means always, which only
	// a Core Module may use.
	Enabled func(m *podmanifest.Manifest) bool
	// New builds the Module. It runs in start order, only for an enabled
	// Module whose dependencies are Running.
	New func(env Env) (Module, error)
}

// stopShare returns StopTimeout, or DefaultStopTimeout when it is zero.
func (reg Registration) stopShare() time.Duration {
	return cmp.Or(reg.StopTimeout, DefaultStopTimeout)
}

// Env is what Registration.New receives: the manifest and the Modules
// already built for this container.
type Env struct {
	Manifest *podmanifest.Manifest

	built  map[Name]Module
	health func(err error)
}

// ReportHealth tells the Runner that the daemon of a Running Module went down
// (err is not nil) or serves again (err is nil). Down moves the Module to
// Failed with reason Exited and err as the message; up moves it back to
// Running. A report while the Module starts is kept and applied when it
// would become Running, and a report after the Runner stopped the Module is
// ignored. A required Module whose AfterRunning is FailureEndsRun ends the
// run on a down report, like a Serve that returned.
func (env Env) ReportHealth(err error) {
	if env.health != nil {
		env.health(err)
	}
}

// Dependency returns the built Module name as T. It reports false when the
// Module is not enabled or is not a T. A Module reads only Modules it
// Requires, which the Runner builds first.
func Dependency[T Module](env Env, name Name) (T, bool) {
	built, found := env.built[name]
	if !found {
		var zero T

		return zero, false
	}

	typed, ok := built.(T)

	return typed, ok
}
