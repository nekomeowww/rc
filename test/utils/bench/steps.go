package bench

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/yaml"
)

// Workspace spec.desiredState values.
const (
	desiredSuspended = "Suspended"
	desiredRunning   = "Running"
)

// Action is one write the benchmark makes to a Workspace.
type Action string

// Actions, each with the state it converges to.
const (
	// ActionCreate creates the Workspace; it converges to Ready.
	ActionCreate Action = "create"
	// ActionSuspend sets desiredState Suspended; it converges to Suspended.
	ActionSuspend Action = "suspend"
	// ActionWake sets desiredState Running; it converges to Ready.
	ActionWake Action = "wake"
	// ActionDelete deletes the Workspace; it converges to gone.
	ActionDelete Action = "delete"
)

// Segment names. Each is one part of an operation's latency as the bench
// host observes it through its Workspace and Pod watches, so a segment shows
// what the controller adds on top of the Pod's own start or stop time.
const (
	// SegmentToPodCreated is from the write to the new runtime Pod appearing.
	SegmentToPodCreated      = "write->pod created"
	SegmentPodCreatedToBound = "pod created->bound"
	SegmentPodBoundToReady   = "pod bound->pod ready"
	// SegmentPodReadyToReady is from the Pod turning Ready to the Workspace
	// reporting Ready.
	SegmentPodReadyToReady = "pod ready->ready"
	// SegmentToPodDeleting is from the write to the runtime Pod getting a
	// deletion timestamp.
	SegmentToPodDeleting = "write->pod deleting"
	// SegmentPodGoneToSettled is from the runtime Pod being gone to the
	// Workspace reporting Suspended, or being gone itself.
	SegmentPodGoneToSettled = "pod gone->settled"
)

// Step is one action of a Scenario. When Wait is false, the next step starts
// right after this step's write is accepted, so it interrupts the transition
// this step started. The last step of a Scenario always waits.
type Step struct {
	Action Action
	Wait   bool
	// Delay sleeps after this step, before the next one starts.
	Delay time.Duration
}

// Scenario is a sequence of steps that each Workspace of a round runs. If the
// last step is not a delete, the benchmark deletes the Workspace afterwards
// in the same window and waits until it is gone.
type Scenario struct {
	Name  string
	Steps []Step
}

// RaceScenarios interleave writes so that each one lands while the previous
// transition is still in progress.
func RaceScenarios() []Scenario {
	return []Scenario{
		{Name: "suspend while starting", Steps: []Step{
			{Action: ActionCreate},
			{Action: ActionSuspend, Wait: true},
			{Action: ActionWake, Wait: true},
		}},
		{Name: "wake while suspending", Steps: []Step{
			{Action: ActionCreate, Wait: true},
			{Action: ActionSuspend},
			{Action: ActionWake, Wait: true},
		}},
		{Name: "delete while starting", Steps: []Step{
			{Action: ActionCreate},
			{Action: ActionDelete, Wait: true},
		}},
		{Name: "delete while suspending", Steps: []Step{
			{Action: ActionCreate, Wait: true},
			{Action: ActionSuspend},
			{Action: ActionDelete, Wait: true},
		}},
		{Name: "delete while waking", Steps: []Step{
			{Action: ActionCreate, Wait: true},
			{Action: ActionSuspend, Wait: true},
			{Action: ActionWake},
			{Action: ActionDelete, Wait: true},
		}},
		{Name: "rapid toggles", Steps: []Step{
			{Action: ActionCreate, Wait: true},
			{Action: ActionSuspend, Delay: 50 * time.Millisecond},
			{Action: ActionWake, Delay: 50 * time.Millisecond},
			{Action: ActionSuspend, Delay: 50 * time.Millisecond},
			{Action: ActionWake, Delay: 50 * time.Millisecond},
			{Action: ActionSuspend, Delay: 50 * time.Millisecond},
			{Action: ActionWake, Wait: true},
		}},
	}
}

// RunScenario runs rounds of scenario over count concurrent Workspaces named
// "<prefix>-r<round>-<index>". Each round is one measured window. The latency
// of an operation is the time from the last write of the scenario to its
// observed state; the segments come from every waited step.
func (b *Bench) RunScenario(ctx context.Context, variant, prefix string, count, rounds int, scenario Scenario, workload Workload, beforeCreate Hook) (VariantResult, error) {
	result := VariantResult{Name: variant, Workspaces: count, Cycles: rounds}
	checks := b.startChecks()

	steps := slices.Clone(scenario.Steps)
	steps[len(steps)-1].Wait = true
	// The latency of a round is the converge time of the scenario's last
	// step, the one that interrupted a transition. A trailing delete that
	// only cleans up is not measured.
	measured := len(steps) - 1

	if steps[measured].Action != ActionDelete {
		steps = append(steps, Step{Action: ActionDelete, Wait: true})
	}

	for round := range rounds {
		names := make([]string, count)
		for index := range names {
			names[index] = fmt.Sprintf("%s-r%d-%d", prefix, round, index)
		}

		if beforeCreate != nil {
			err := beforeCreate(ctx)
			if err != nil {
				return result, fmt.Errorf("round %d before create: %w", round, err)
			}
		}

		measured, err := b.runPhase(ctx, scenario.Name, round, names, b.scenarioOp(steps, measured, workload))
		if err != nil {
			return result, fmt.Errorf("round %d %s: %w", round, scenario.Name, err)
		}

		result.Phases = append(result.Phases, measured)
	}

	result.Summarize()
	result.Violations = b.finishChecks(ctx, checks, result)
	b.record(result)

	return result, nil
}

// scenarioOp runs steps on one Workspace and returns the latency of the
// step at index measured.
func (b *Bench) scenarioOp(steps []Step, measured int, workload Workload) operation {
	return func(ctx context.Context, name string) (opResult, error) {
		out := opResult{segments: make(map[string]float64)}

		for index, step := range steps {
			started, predicate, err := b.write(ctx, step.Action, name, workload)
			if err != nil {
				return out, err
			}

			if step.Wait {
				settled, err := b.settle(ctx, step.Action, name, started, predicate)
				if err != nil {
					return out, fmt.Errorf("step %d %s: %w", index, step.Action, err)
				}

				for segment, value := range settled.segments {
					out.segments[string(step.Action)+" "+segment] = value
				}

				if index == measured {
					out.elapsed = settled.elapsed
				}
			}

			if step.Delay > 0 {
				select {
				case <-time.After(step.Delay):
				case <-ctx.Done():
					return out, ctx.Err()
				}
			}
		}

		return out, nil
	}
}

// stepOp writes action to one Workspace and waits until it settles.
func (b *Bench) stepOp(action Action, workload Workload) operation {
	return func(ctx context.Context, name string) (opResult, error) {
		started, predicate, err := b.write(ctx, action, name, workload)
		if err != nil {
			return opResult{}, err
		}

		return b.settle(ctx, action, name, started, predicate)
	}
}

// write makes the API write of action and returns when it was sent and the
// predicate of the state it converges to.
func (b *Bench) write(ctx context.Context, action Action, name string, workload Workload) (time.Time, Predicate, error) {
	switch action {
	case ActionCreate:
		obj := new(unstructured.Unstructured)

		err := yaml.Unmarshal([]byte(workload(name)), &obj.Object)
		if err != nil {
			return time.Time{}, nil, fmt.Errorf("decode Workspace manifest %s: %w", name, err)
		}

		started := time.Now()

		created, err := b.workspaces().Create(ctx, obj, metav1.CreateOptions{})
		if err != nil {
			return time.Time{}, nil, fmt.Errorf("create Workspace %s: %w", name, err)
		}

		return started, ReadyAt(created.GetGeneration()), nil
	case ActionSuspend, ActionWake:
		state, reached := desiredSuspended, SuspendedAt
		if action == ActionWake {
			state, reached = desiredRunning, ReadyAt
		}

		patch := fmt.Appendf(nil, `{"spec":{"desiredState":%q}}`, state)
		started := time.Now()

		patched, err := b.workspaces().Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{})
		if err != nil {
			return time.Time{}, nil, fmt.Errorf("set Workspace %s desiredState %s: %w", name, state, err)
		}

		return started, reached(patched.GetGeneration()), nil
	case ActionDelete:
		started := time.Now()

		err := b.workspaces().Delete(ctx, name, metav1.DeleteOptions{})
		if err != nil {
			return time.Time{}, nil, fmt.Errorf("delete Workspace %s: %w", name, err)
		}

		return started, Gone, nil
	default:
		return time.Time{}, nil, fmt.Errorf("unknown action %q", action)
	}
}

// podWatchGrace bounds how long settle waits for the Pod watch to catch up
// with the Workspace watch; the two are separate streams.
const podWatchGrace = 2 * time.Second

// settle waits until the Workspace reached predicate, checks the runtime Pod
// against the reached state, and splits the latency into segments.
func (b *Bench) settle(ctx context.Context, action Action, name string, started time.Time, predicate Predicate) (opResult, error) {
	elapsed, err := b.waitSince(ctx, started, name, predicate)
	if err != nil {
		return opResult{}, err
	}

	settledAt := started.Add(elapsed)
	out := opResult{elapsed: elapsed, segments: make(map[string]float64)}

	switch action {
	case ActionCreate, ActionWake:
		// The Pod watch may lag the Workspace watch; wait briefly for it.
		var pod PodRecord

		_ = wait.PollUntilContextTimeout(ctx, 20*time.Millisecond, podWatchGrace, true, func(context.Context) (bool, error) {
			var found bool

			pod, found = latestCreatedSince(b.pods.Records(name), started)

			return found && !pod.Ready.IsZero(), nil
		})

		if pod.Name != "" {
			out.segments[SegmentToPodCreated] = pod.Created.Sub(started).Seconds()
		}

		if !pod.Bound.IsZero() {
			if pod.Bound.After(pod.Created) {
				out.segments[SegmentPodCreatedToBound] = pod.Bound.Sub(pod.Created).Seconds()
			}

			if pod.Ready.After(pod.Bound) {
				out.segments[SegmentPodBoundToReady] = pod.Ready.Sub(pod.Bound).Seconds()
			}
		}

		if !pod.Ready.IsZero() {
			out.segments[SegmentPodReadyToReady] = settledAt.Sub(pod.Ready).Seconds()
		}

		b.checkLivePod(ctx, name, true)
	case ActionSuspend, ActionDelete:
		var gone time.Time

		_ = wait.PollUntilContextTimeout(ctx, 20*time.Millisecond, podWatchGrace, true, func(context.Context) (bool, error) {
			gone = latestGoneSince(b.pods.Records(name), started)

			return !gone.IsZero(), nil
		})

		if deleting := firstDeletingSince(b.pods.Records(name), started); !deleting.IsZero() {
			out.segments[SegmentToPodDeleting] = deleting.Sub(started).Seconds()
		}

		if !gone.IsZero() {
			out.segments[SegmentPodGoneToSettled] = settledAt.Sub(gone).Seconds()
		}

		if action == ActionSuspend {
			b.checkLivePod(ctx, name, false)
		}
	}

	return out, nil
}

func latestCreatedSince(records []PodRecord, since time.Time) (PodRecord, bool) {
	for _, record := range slices.Backward(records) {
		if !record.Created.Before(since) {
			return record, true
		}
	}

	return PodRecord{}, false
}

func latestGoneSince(records []PodRecord, since time.Time) time.Time {
	var latest time.Time

	for _, record := range records {
		if !record.Gone.IsZero() && !record.Gone.Before(since) && record.Gone.After(latest) {
			latest = record.Gone
		}
	}

	return latest
}

func firstDeletingSince(records []PodRecord, since time.Time) time.Time {
	var first time.Time

	for _, record := range records {
		if !record.Deleting.IsZero() && !record.Deleting.Before(since) && (first.IsZero() || record.Deleting.Before(first)) {
			first = record.Deleting
		}
	}

	return first
}

// checkLivePod reads the runtime Pods of a settled Workspace from the API
// server. A Ready Workspace must have exactly one, not terminating, named by
// status.podName. A Suspended Workspace must have none: Suspended is
// published only after the manager saw its Pod gone.
func (b *Bench) checkLivePod(ctx context.Context, name string, wantRunning bool) {
	pods, err := b.core.CoreV1().Pods(b.cfg.Namespace).List(ctx, metav1.ListOptions{LabelSelector: workspaceLabel + "=" + name})
	if err != nil {
		b.violatef("%s: list runtime Pods: %v", name, err)
		return
	}

	var live []string

	for index := range pods.Items {
		pod := &pods.Items[index]
		if !isRuntimePod(pod) {
			continue
		}

		state := pod.Name
		if pod.DeletionTimestamp != nil {
			state += "(terminating)"
		}

		live = append(live, state)
	}

	if !wantRunning {
		if len(live) > 0 {
			b.violatef("%s: Suspended with runtime Pods %s", name, strings.Join(live, ","))
		}

		return
	}

	workspace, err := b.workspaces().Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		b.violatef("%s: get Ready Workspace: %v", name, err)
		return
	}

	podName, _, _ := unstructured.NestedString(workspace.Object, "status", "podName")
	if len(live) != 1 || live[0] != podName {
		b.violatef("%s: Ready with status.podName %q and runtime Pods %v", name, podName, live)
	}
}

func (b *Bench) violatef(format string, args ...any) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.violations = append(b.violations, fmt.Sprintf(format, args...))
}

// checkpoint marks where a variant's checks start.
type checkpoint struct {
	violations int
	tracker    int
	overlaps   int
}

func (b *Bench) startChecks() checkpoint {
	b.mu.Lock()
	defer b.mu.Unlock()

	return checkpoint{
		violations: len(b.violations),
		tracker:    len(b.tracker.Violations()),
		overlaps:   len(b.pods.Overlaps()),
	}
}

// cleanTimeout bounds how long finishChecks waits for the namespace to drain.
const cleanTimeout = 2 * time.Minute

// finishChecks returns the invariant failures of a variant: the ones recorded
// while it ran, the inconsistent statuses and Pod overlaps the watches saw,
// Pods the manager deleted more often than they existed, and objects left in
// the namespace once every Workspace is gone.
func (b *Bench) finishChecks(ctx context.Context, from checkpoint, result VariantResult) []string {
	var violations []string

	err := wait.PollUntilContextTimeout(ctx, time.Second, cleanTimeout, true, func(ctx context.Context) (bool, error) {
		leftovers, err := b.listLeftovers(ctx)
		if err != nil {
			return false, nil //nolint:nilerr // Retry transient errors until the timeout.
		}

		return len(leftovers) == 0, nil
	})
	if err != nil {
		leftovers, _ := b.listLeftovers(ctx)
		violations = append(violations, fmt.Sprintf("namespace not clean after %s: %s", cleanTimeout, strings.Join(leftovers, ", ")))
	}

	b.mu.Lock()
	violations = append(violations, b.violations[from.violations:]...)
	b.mu.Unlock()

	violations = append(violations, b.tracker.Violations()[from.tracker:]...)

	for _, overlap := range b.pods.Overlaps()[from.overlaps:] {
		violations = append(violations, overlap.Workspace+" had two runtime Pods at once: "+strings.Join(overlap.Pods, ", "))
	}

	violations = append(violations, b.repeatedPodDeletes(result)...)

	return violations
}

// repeatedPodDeletes returns the Pods the manager deleted more often than the
// Pod watch saw a Pod of that name. Runtime Pods of one Workspace share its
// name across suspend and wake, so one delete per incarnation is allowed.
func (b *Bench) repeatedPodDeletes(result VariantResult) []string {
	if len(result.Summary) == 0 {
		return nil
	}

	total := result.Summary[len(result.Summary)-1]
	if total.Metrics.Audit == nil {
		return nil
	}

	var violations []string

	for _, key := range sortedKeys(total.Metrics.Audit.Deletes) {
		podName, ok := strings.CutPrefix(key, "pods/")
		if !ok {
			continue
		}

		incarnations := len(b.pods.Records(podName))
		if deletes := total.Metrics.Audit.Deletes[key]; deletes > float64(incarnations) {
			violations = append(violations, fmt.Sprintf("Pod %s deleted %.0f times for %d incarnations", podName, deletes, incarnations))
		}
	}

	return violations
}

// listLeftovers returns the Workspaces, Pods, and PersistentVolumeClaims that
// still exist in the benchmark namespace.
func (b *Bench) listLeftovers(ctx context.Context) ([]string, error) {
	var leftovers []string

	workspaces, err := b.workspaces().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list Workspaces: %w", err)
	}

	for _, item := range workspaces.Items {
		leftovers = append(leftovers, fmt.Sprintf("Workspace %s (finalizers %v)", item.GetName(), item.GetFinalizers()))
	}

	pods, err := b.core.CoreV1().Pods(b.cfg.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list Pods: %w", err)
	}

	for _, item := range pods.Items {
		leftovers = append(leftovers, "Pod "+item.Name)
	}

	claims, err := b.core.CoreV1().PersistentVolumeClaims(b.cfg.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list PersistentVolumeClaims: %w", err)
	}

	for _, item := range claims.Items {
		leftovers = append(leftovers, fmt.Sprintf("PersistentVolumeClaim %s (finalizers %v)", item.Name, item.Finalizers))
	}

	return leftovers, nil
}
