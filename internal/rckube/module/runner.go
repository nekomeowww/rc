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
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/util/sets"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
)

// DefaultStopTimeout is the stop share of a Module whose Registration sets
// no StopTimeout.
const DefaultStopTimeout = time.Second

// RequiredModuleError says which required Module ended the container run.
type RequiredModuleError struct {
	Name    Name
	State   podmanifest.ModuleState
	Reason  podmanifest.ModuleReason
	Message string
}

func (e *RequiredModuleError) Error() string {
	return fmt.Sprintf("required Module %s is %s (%s): %s", e.Name, e.State, e.Reason, e.Message)
}

// RunnerOption configures NewRunner.
type RunnerOption func(*runnerOptions)

type runnerOptions struct {
	host            *Host
	terminationPath string
	stopTimeout     time.Duration
	logger          *slog.Logger
	now             func() time.Time
}

// WithProbeHost sets the Host the Probes read. The default is NewHost().
func WithProbeHost(host *Host) RunnerOption {
	return func(o *runnerOptions) { o.host = host }
}

// WithTerminationMessagePath makes the Runner rewrite the compact Module
// table to path on every state change. The file must exist, as the kubelet
// creates it; a missing file turns the writes off.
func WithTerminationMessagePath(path string) RunnerOption {
	return func(o *runnerOptions) { o.terminationPath = path }
}

// WithStopTimeout bounds the stop of all Modules of the container. NewRunner
// fails when the stop shares of the container's Modules add up to more. The
// default is the sum of the shares.
//
// NOTICE: the kubelet kills every container of a Pod once the Pod's
// terminationGracePeriodSeconds, counted from the start of preStop, ends,
// and Native Sidecars stop after the runtime container, in reverse order,
// within the same period. So the runtime Runner, the docker Runner, and one
// unmount per mount sidecar must fit together in the grace period; rc-kube
// passes the budgets in podmanifest (RuntimeStopBudget, DockerStopBudget,
// BlockUnmountBudget, TerminationGracePeriod). The Supervisor's share covers
// its two stop phases, services then processes, each up to its stop grace.
// TestStopBudget in cmd/rc-kube enforces the arithmetic.
func WithStopTimeout(timeout time.Duration) RunnerOption {
	return func(o *runnerOptions) { o.stopTimeout = timeout }
}

// WithLogger sets the logger for Module failures. The default is
// slog.Default().
func WithLogger(logger *slog.Logger) RunnerOption {
	return func(o *runnerOptions) { o.logger = logger }
}

// WithClock replaces time.Now for the Since column.
func WithClock(now func() time.Time) RunnerOption {
	return func(o *runnerOptions) { o.now = now }
}

// Runner checks, starts, reports, and stops the Modules of one container. It
// starts Modules one at a time in dependency order, each only after its
// dependencies are Running, and stops them in reverse order.
//
// NOTICE: the Runner orders Modules itself instead of using
// github.com/nekomeowww/bo. bo v1.1.1 runs every start hook and every stop
// hook in its own goroutine, so it keeps neither start order nor reverse stop
// order (design section 3, "Ordering"; research section 6).
//
// The name Runner keeps Host for the Probe boundary: a Host is what the
// Probes read, a Runner is what runs the Modules.
type Runner struct {
	container string
	manifest  *podmanifest.Manifest
	host      *Host
	writer    *terminationWriter
	stop      time.Duration
	logger    *slog.Logger
	now       func() time.Time

	// entries are this container's Modules in start order.
	entries []*entry

	mu    sync.Mutex
	cause Name
	// fatal is the error that ended the run; ended is closed when it is set.
	fatal error
	ended chan struct{}

	// testHookBeforeRunning, when set, runs after a Module's Ready returned
	// and before the Runner publishes the Module Running or Failed.
	//
	// NOTICE: test-only seam, like the testHook variables of net/http, so a
	// test can send a health report at exactly that point.
	testHookBeforeRunning func()
}

type entry struct {
	reg      Registration
	enabled  bool
	required bool
	status   podmanifest.ModuleStatus

	module Module
	// ctx ends when the Runner stops the Module.
	ctx    context.Context
	cancel context.CancelFunc
	// serveDone is closed when Serve returns; nil for a Module that does not
	// serve or never started.
	serveDone chan struct{}
	serveErr  error
	started   bool
	// pending holds the start result of a Module whose start timed out or
	// was cut short by shutdown, so stopAll waits for it before reading the
	// fields start sets.
	pending <-chan error
	// healthErr is the last ReportHealth error, nil while the daemon serves.
	// downByHealth says the Module is Failed because of it, so an up report
	// may move it back to Running. serveExited records that Serve returned
	// unexpectedly so late health reports cannot revive the Module. All three
	// are guarded by Runner.mu.
	healthErr    error
	downByHealth bool
	serveExited  bool
}

// NewRunner checks table and returns a Runner for the Modules of container.
// It fails on an empty or duplicate name, a missing constructor, a Requires
// edge to an unknown Module or across containers, and a cycle. The table may
// hold Modules of other containers; they are checked too.
func NewRunner(container string, manifest *podmanifest.Manifest, table []Registration, opts ...RunnerOption) (*Runner, error) {
	var options runnerOptions
	for _, opt := range opts {
		opt(&options)
	}

	if options.host == nil {
		options.host = NewHost()
	}

	if options.logger == nil {
		options.logger = slog.Default()
	}

	if options.now == nil {
		options.now = time.Now
	}

	if manifest == nil {
		manifest = &podmanifest.Manifest{APIVersion: podmanifest.APIVersion}
	}

	err := validateTable(table)
	if err != nil {
		return nil, err
	}

	ordered := orderContainer(container, table)
	if len(ordered) == 0 {
		return nil, fmt.Errorf("module table has no Modules for container %q", container)
	}

	// Every Module of the container counts, enabled or not, so the check
	// does not depend on the manifest.
	shares := lo.SumBy(ordered, Registration.stopShare)
	if options.stopTimeout == 0 {
		options.stopTimeout = shares
	}

	if shares > options.stopTimeout {
		return nil, fmt.Errorf("stop shares of container %s add up to %s, over the stop timeout %s", container, shares, options.stopTimeout)
	}

	runner := &Runner{
		container: container,
		manifest:  manifest,
		host:      options.host,
		writer:    newTerminationWriter(options.terminationPath),
		stop:      options.stopTimeout,
		logger:    options.logger,
		now:       options.now,
		ended:     make(chan struct{}),
	}

	now := runner.now()
	for _, reg := range ordered {
		e := &entry{
			reg:      reg,
			enabled:  reg.Enabled == nil || reg.Enabled(manifest),
			required: !reg.Core || reg.Required,
		}
		e.status = podmanifest.ModuleStatus{
			Name:      string(reg.Name),
			Container: reg.Container,
			Required:  e.required,
			State:     podmanifest.ModuleStarting,
			Since:     now,
		}

		if !e.enabled {
			e.status.State = podmanifest.ModuleDisabled
			e.status.Reason = lo.Ternary(reg.Core, podmanifest.ReasonNotConfigured, podmanifest.ReasonNotInManifest)
		}

		runner.entries = append(runner.entries, e)
	}

	return runner, nil
}

func validateTable(table []Registration) error {
	byName := make(map[Name]Registration, len(table))

	for _, reg := range table {
		switch {
		case reg.Name == "":
			return errors.New("module table has a Module without a name")
		case reg.Container == "":
			return fmt.Errorf("module %s names no container", reg.Name)
		case reg.New == nil:
			return fmt.Errorf("module %s has no constructor", reg.Name)
		case !reg.Core && reg.Enabled == nil:
			return fmt.Errorf("module %s is not Core and has no Enabled check", reg.Name)
		}

		if _, found := byName[reg.Name]; found {
			return fmt.Errorf("module %s is registered twice", reg.Name)
		}

		byName[reg.Name] = reg
	}

	for _, reg := range table {
		for _, dep := range reg.Requires {
			target, found := byName[dep]

			switch {
			case !found:
				return fmt.Errorf("module %s requires unknown Module %s", reg.Name, dep)
			case dep == reg.Name:
				return fmt.Errorf("module %s requires itself", reg.Name)
			case target.Container != reg.Container:
				return fmt.Errorf("module %s in container %s requires %s in container %s", reg.Name, reg.Container, dep, target.Container)
			}
		}
	}

	// Depth-first search; a node met again while on the stack closes a cycle.
	const (
		unvisited = iota
		visiting
		visited
	)

	marks := make(map[Name]int, len(table))

	var visit func(name Name, path []Name) error

	visit = func(name Name, path []Name) error {
		switch marks[name] {
		case visiting:
			cycle := slices.Concat(path[slices.Index(path, name):], []Name{name})

			return fmt.Errorf("module table has a cycle: %s", strings.Join(lo.Map(cycle, func(n Name, _ int) string { return string(n) }), " -> "))
		case visited:
			return nil
		}

		marks[name] = visiting
		for _, dep := range byName[name].Requires {
			err := visit(dep, append(path, name))
			if err != nil {
				return err
			}
		}

		marks[name] = visited

		return nil
	}

	for _, reg := range table {
		err := visit(reg.Name, nil)
		if err != nil {
			return err
		}
	}

	return nil
}

// orderContainer returns the Modules of container in start order: each
// after every Module it Requires, and otherwise in table order. The table is
// already checked to be acyclic.
func orderContainer(container string, table []Registration) []Registration {
	pending := lo.Filter(table, func(reg Registration, _ int) bool { return reg.Container == container })
	placed := make(sets.Set[Name], len(pending))
	ordered := make([]Registration, 0, len(pending))

	for len(pending) > 0 {
		next := slices.IndexFunc(pending, func(reg Registration) bool {
			return lo.EveryBy(reg.Requires, placed.Has)
		})

		placed.Insert(pending[next].Name)
		ordered = append(ordered, pending[next])
		pending = slices.Delete(pending, next, next+1)
	}

	return ordered
}

// Report returns the current Module table.
func (r *Runner) Report() podmanifest.ModuleReport {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.reportLocked()
}

// Ready reports whether every enabled required Module is Running.
func (r *Runner) Ready() bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	return lo.EveryBy(r.entries, func(e *entry) bool {
		return !e.enabled || !e.required || e.status.State == podmanifest.ModuleRunning
	})
}

// Run starts the Modules and blocks until ctx ends, then stops them in
// reverse order. A required Module that fails its Probe or Start ends the
// run early with a *RequiredModuleError; an optional one is only reported.
// A failure after Running marks the Module Failed and, for a required
// Module, ends the run too unless its registration says FailureReported:
// then restarting belongs to the Module.
func (r *Runner) Run(ctx context.Context) error {
	r.publish()

	for _, current := range r.entries {
		if !current.enabled {
			continue
		}

		if ctx.Err() != nil {
			break
		}

		if cause := r.causeEntry(); cause != nil {
			r.skipRest(cause)

			break
		}

		failedState, failed := r.start(ctx, current)

		if cause := r.causeEntry(); cause != nil {
			r.skipRest(cause)

			break
		}

		if current.required && failed {
			r.endRun(current, failedState)
			r.skipRest(current)

			break
		}
	}

	select {
	case <-ctx.Done():
	case <-r.ended:
	}

	r.stopAll()
	r.publish()

	r.mu.Lock()
	defer r.mu.Unlock()

	return r.fatal
}

// endRun records the first required failure as the cause of the run and
// wakes Run. Later failures keep their state but do not replace the cause.
func (r *Runner) endRun(e *entry, state podmanifest.ModuleStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.fatal != nil {
		return
	}

	r.cause = e.reg.Name
	r.fatal = &RequiredModuleError{Name: e.reg.Name, State: state.State, Reason: state.Reason, Message: state.Message}
	close(r.ended)
}

func (r *Runner) hasEnded() bool {
	select {
	case <-r.ended:
		return true
	default:
		return false
	}
}

func (r *Runner) causeEntry() *entry {
	r.mu.Lock()
	cause := r.cause
	r.mu.Unlock()

	if cause == "" {
		return nil
	}

	return r.entry(cause)
}

// skipRest marks the enabled Modules after cause that never started: the
// required Module cause ended the container run before their turn.
func (r *Runner) skipRest(cause *entry) {
	rest := r.entries[slices.Index(r.entries, cause)+1:]
	for _, e := range rest {
		if e.enabled && e.module == nil {
			r.set(e, podmanifest.ModuleUnavailable, podmanifest.ReasonDependencyUnavailable,
				fmt.Sprintf("not started: required Module %s ended the container run", cause.reg.Name))
		}
	}
}

func (r *Runner) state(e *entry) podmanifest.ModuleStatus {
	r.mu.Lock()
	defer r.mu.Unlock()

	return e.status
}

// start runs one Module from dependency check to Running and reports whether
// starting failed (along with the recorded failure status). It leaves the
// Module Starting only when ctx or the run ended meanwhile.
func (r *Runner) start(ctx context.Context, current *entry) (podmanifest.ModuleStatus, bool) {
	for _, dep := range current.reg.Requires {
		target := r.entry(dep)
		if !target.enabled {
			continue
		}

		if state := r.state(target); state.State != podmanifest.ModuleRunning {
			r.set(current, podmanifest.ModuleUnavailable, podmanifest.ReasonDependencyUnavailable,
				fmt.Sprintf("requires %s, which is %s", dep, state.State))

			return r.state(current), true
		}
	}

	built := make(map[Name]Module, len(r.entries))
	for _, other := range r.entries {
		if other.module != nil {
			built[other.reg.Name] = other.module
		}
	}

	env := Env{
		Manifest: r.manifest,
		built:    built,
		health:   func(err error) { r.reportHealth(current, err) },
	}

	module, err := current.reg.New(env)
	if err != nil {
		r.set(current, podmanifest.ModuleFailed, podmanifest.ReasonStartFailed, "build: "+err.Error())
		return r.state(current), true
	}

	current.module = module
	// NOTICE: the Module context does not end with ctx, so Modules stop in
	// reverse order in stopAll instead of all at once on a signal.
	modCtx, modCancel := context.WithCancel(context.WithoutCancel(ctx))

	r.mu.Lock()
	current.ctx = modCtx
	current.cancel = modCancel
	r.mu.Unlock()

	if prober, ok := module.(Prober); ok {
		_, err := prober.Probe(current.ctx, r.host)
		if err != nil {
			r.probeFailed(current, err)
			return r.state(current), true
		}
	}

	if ctx.Err() != nil || r.hasEnded() {
		current.cancel()

		return podmanifest.ModuleStatus{}, false
	}

	r.set(current, podmanifest.ModuleStarting, "", "")

	result := make(chan error, 1)

	go func() { result <- r.startAndReady(current) }()

	var timeout <-chan time.Time

	if current.reg.StartTimeout > 0 {
		timer := time.NewTimer(current.reg.StartTimeout)
		defer timer.Stop()

		timeout = timer.C
	}

	select {
	case err := <-result:
		if err != nil {
			if ctx.Err() != nil || r.hasEnded() {
				return podmanifest.ModuleStatus{}, false
			}

			reason := podmanifest.ReasonStartFailed
			if errors.Is(err, errExited) {
				reason = podmanifest.ReasonExited
			}

			r.set(current, podmanifest.ModuleFailed, reason, err.Error())

			return r.state(current), true
		}

		r.becomeRunning(current)
		r.watchServe(current)

		return podmanifest.ModuleStatus{}, false
	case <-timeout:
		current.cancel()
		current.pending = result
		r.set(current, podmanifest.ModuleFailed, podmanifest.ReasonStartTimeout,
			fmt.Sprintf("start did not finish in %s", current.reg.StartTimeout))

		return r.state(current), true
	case <-ctx.Done():
		// Shutdown during start: end the Module's context and let stopAll
		// wait for the start result within its stop share, since a Start
		// may ignore its context. The start result changes no state.
		current.cancel()
		current.pending = result

		return podmanifest.ModuleStatus{}, false
	case <-r.ended:
		// Another required Module ended the run while this one started:
		// cancel its start and let stopAll wait within its stop share.
		current.cancel()
		current.pending = result

		return podmanifest.ModuleStatus{}, false
	}
}

// becomeRunning moves a Module whose Ready returned to Running, or to Failed
// when it reported its daemon down while it started. It reads the report and
// sets the state in one critical section, so a report that arrives later sees
// the new state instead of Starting.
func (r *Runner) becomeRunning(current *entry) {
	if r.testHookBeforeRunning != nil {
		r.testHookBeforeRunning()
	}

	r.mu.Lock()

	down := current.healthErr
	current.downByHealth = down != nil

	state, reason, message := podmanifest.ModuleRunning, podmanifest.ModuleReason(""), ""
	if down != nil {
		state, reason, message = podmanifest.ModuleFailed, podmanifest.ReasonExited, down.Error()
	}

	r.setLocked(current, state, reason, message)
	status := current.status
	r.mu.Unlock()

	r.announce(current, state, reason, message)

	if down != nil {
		r.endOnDown(current, status)
	}
}

// reportHealth applies one Env.ReportHealth call; see its contract.
func (r *Runner) reportHealth(target *entry, err error) {
	r.mu.Lock()

	if target.ctx == nil || target.ctx.Err() != nil || target.serveExited {
		r.mu.Unlock()

		return
	}

	target.healthErr = err
	state := target.status.State

	var (
		next   podmanifest.ModuleState
		reason podmanifest.ModuleReason
		msg    string
	)

	switch {
	case err != nil && (state == podmanifest.ModuleRunning || target.downByHealth):
		target.downByHealth = true
		next, reason, msg = podmanifest.ModuleFailed, podmanifest.ReasonExited, err.Error()
	case err == nil && target.downByHealth:
		target.downByHealth = false
		next = podmanifest.ModuleRunning
	default:
		// Starting keeps the report for becomeRunning; any other state is
		// not the daemon's to change.
		r.mu.Unlock()

		return
	}

	r.setLocked(target, next, reason, msg)
	status := target.status

	r.mu.Unlock()

	r.announce(target, next, reason, msg)

	if next == podmanifest.ModuleFailed {
		r.endOnDown(target, status)
	}
}

// endOnDown ends the run for a required Module whose policy says a failure
// after Running ends it.
func (r *Runner) endOnDown(e *entry, state podmanifest.ModuleStatus) {
	if e.required && e.reg.AfterRunning == FailureEndsRun {
		r.endRun(e, state)
	}
}

var errExited = errors.New("serve returned before the Module was ready")

// startAndReady runs Start, launches Serve, and waits for Ready. Serve
// returning before Ready counts as a start failure.
func (r *Runner) startAndReady(current *entry) error {
	if starter, ok := current.module.(Starter); ok {
		err := starter.Start(current.ctx)
		if err != nil {
			return err
		}
	}

	current.started = true

	if server, ok := current.module.(Server); ok {
		current.serveDone = make(chan struct{})

		go func() {
			defer close(current.serveDone)

			current.serveErr = server.Serve(current.ctx)
		}()
	}

	readier, ok := current.module.(Readier)
	if !ok {
		return r.exitedEarly(current)
	}

	ready := make(chan error, 1)

	go func() { ready <- readier.Ready(current.ctx) }()

	select {
	case err := <-ready:
		if err != nil {
			return fmt.Errorf("ready: %w", err)
		}

		return r.exitedEarly(current)
	case <-current.serveDoneOrNil():
		return fmt.Errorf("%w: %w", errExited, describeServeResult(current.serveErr))
	}
}

// exitedEarly reports a Serve that already returned.
func (r *Runner) exitedEarly(e *entry) error {
	select {
	case <-e.serveDoneOrNil():
		return fmt.Errorf("%w: %w", errExited, describeServeResult(e.serveErr))
	default:
		return nil
	}
}

func (e *entry) serveDoneOrNil() <-chan struct{} {
	if e.serveDone == nil {
		return nil
	}

	return e.serveDone
}

func describeServeResult(err error) error {
	if err == nil {
		return errors.New("returned without error")
	}

	return err
}

// watchServe marks a Running Module Failed when its Serve returns before the
// Runner stops it, and ends the run when the Module is required and its
// AfterRunning policy says so.
func (r *Runner) watchServe(current *entry) {
	if current.serveDone == nil {
		return
	}

	go func() {
		<-current.serveDone

		r.mu.Lock()

		if current.ctx.Err() != nil {
			r.mu.Unlock()

			return
		}

		// A Serve that returned leaves nothing for an up report to revive.
		current.serveExited = true
		current.downByHealth = false
		msg := describeServeResult(current.serveErr).Error()
		r.setLocked(current, podmanifest.ModuleFailed, podmanifest.ReasonExited, msg)
		state := current.status

		r.mu.Unlock()

		r.announce(current, podmanifest.ModuleFailed, podmanifest.ReasonExited, msg)
		r.endOnDown(current, state)
	}()
}

func (r *Runner) probeFailed(e *entry, err error) {
	var missingErr *CapabilityMissingError

	switch {
	case errors.As(err, &missingErr):
		r.set(e, podmanifest.ModuleUnavailable, podmanifest.ReasonCapabilityMissing, err.Error())
	case errors.Is(err, ErrUnsupportedOS):
		r.set(e, podmanifest.ModuleUnavailable, podmanifest.ReasonUnsupportedOS, err.Error())
	default:
		r.set(e, podmanifest.ModuleFailed, podmanifest.ReasonStartFailed, "probe: "+err.Error())
	}
}

// stopAll stops every started Module in reverse start order: it ends the
// Module's context, waits for a pending start, for Serve, and for Stop.
// Each Module gets its own share of the stop timeout, cut to what is left of
// it, so a Module that overruns does not take the share of the next one.
func (r *Runner) stopAll() {
	deadline := time.Now().Add(r.stop)

	for _, current := range slices.Backward(r.entries) {
		if current.cancel == nil {
			continue
		}

		stopCtx, cancel := context.WithTimeout(context.Background(), min(current.reg.stopShare(), time.Until(deadline)))
		r.stopEntry(stopCtx, current)
		cancel()
	}
}

// stopEntry stops one Module within ctx.
func (r *Runner) stopEntry(ctx context.Context, current *entry) {
	current.cancel()

	if current.pending != nil {
		select {
		case <-current.pending: //nolint:errcheck // the start result is recorded as StartTimeout or changes no state at shutdown.
		case <-ctx.Done():
			// The start still runs and owns the fields it sets, so neither
			// Serve nor Stop can be read.
			r.logger.Error("Module did not stop in time", "module", current.reg.Name)

			return
		}
	}

	if current.serveDone != nil {
		select {
		case <-current.serveDone:
		case <-ctx.Done():
			r.logger.Error("Module did not stop in time", "module", current.reg.Name)
		}
	}

	stopper, ok := current.module.(Stopper)
	if !ok || !current.started {
		return
	}

	// NOTICE: a Stop that ignores ctx keeps running in its goroutine after
	// the share ends. The goroutine leaks on purpose: the container is
	// shutting down and the process exits once stopAll returns, while
	// waiting would take the shares of the Modules stopped after this one.
	stopped := make(chan error, 1)

	go func() { stopped <- stopper.Stop(ctx) }()

	select {
	case err := <-stopped:
		if err != nil {
			r.logger.Error("Failed to stop Module", "module", current.reg.Name, "error", err)
		}
	case <-ctx.Done():
		r.logger.Error("Module did not stop in time", "module", current.reg.Name)
	}
}

func (r *Runner) entry(name Name) *entry {
	for _, e := range r.entries {
		if e.reg.Name == name {
			return e
		}
	}

	// validateTable rejects edges to unknown Modules and across containers.
	panic("module " + string(name) + " is not in container " + r.container)
}

// set moves e to state and rewrites the termination message.
func (r *Runner) set(e *entry, state podmanifest.ModuleState, reason podmanifest.ModuleReason, message string) {
	r.mu.Lock()
	r.setLocked(e, state, reason, message)
	r.mu.Unlock()

	r.announce(e, state, reason, message)
}

// setLocked moves e to state; r.mu must be held.
func (r *Runner) setLocked(e *entry, state podmanifest.ModuleState, reason podmanifest.ModuleReason, message string) {
	e.status.State = state
	e.status.Reason = reason
	e.status.Message = message
	e.status.Since = r.now()
}

// announce logs a state that is not running and rewrites the termination
// message after a state change; r.mu must not be held.
func (r *Runner) announce(e *entry, state podmanifest.ModuleState, reason podmanifest.ModuleReason, message string) {
	if state == podmanifest.ModuleFailed || state == podmanifest.ModuleUnavailable {
		r.logger.Error("Module is not running", "module", e.reg.Name, "state", state, "reason", reason, "message", message)
	}

	r.publish()
}

// publish rewrites the termination message from the current table.
func (r *Runner) publish() {
	r.mu.Lock()
	defer r.mu.Unlock()

	report := r.reportLocked()

	err := r.writer.write(report.EncodeTerminationMessage())
	if err != nil {
		r.logger.Error("Failed to write termination message", "error", err)
	}
}

func (r *Runner) reportLocked() podmanifest.ModuleReport {
	return podmanifest.ModuleReport{
		Fingerprint: r.manifest.Fingerprint,
		Cause:       string(r.cause),
		Modules:     lo.Map(r.entries, func(e *entry, _ int) podmanifest.ModuleStatus { return e.status }),
	}
}
