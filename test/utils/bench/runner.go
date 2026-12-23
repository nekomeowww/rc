package bench

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/yaml"
)

// Config selects what the benchmark runs. Every count has a default, and
// ConfigFromEnv reads the overrides the Makefile targets pass through.
type Config struct {
	// Environment names the cluster kind in the report, such as "kwok".
	Environment string `json:"environment"`
	// Namespace holds the benchmark Workspaces.
	Namespace string `json:"namespace"`
	// Cycles is the number of create, suspend, wake, delete loops per variant.
	Cycles int `json:"cycles"`
	// Concurrency is the number of Workspaces of the concurrent variant.
	Concurrency int `json:"concurrency"`
	// SteadyCount Ready Workspaces sit idle for SteadyWindow.
	SteadyCount  int           `json:"steadyCount"`
	SteadyWindow time.Duration `json:"steadyWindow"`
	// OpTimeout bounds each wait for an observed state.
	OpTimeout time.Duration `json:"opTimeout"`

	ManagerNamespace  string `json:"managerNamespace"`
	ManagerDeployment string `json:"managerDeployment"`
	MetricsService    string `json:"metricsService"`
	MetricsPort       int    `json:"metricsPort"`

	// AuditNode is the Kind control plane container that holds the audit
	// log. Empty disables audit counting.
	AuditNode string `json:"auditNode,omitempty"`
}

// ConfigFromEnv returns the default Config with the BENCH_* environment
// overrides applied.
func ConfigFromEnv(environment, namespace string) (Config, error) {
	cfg := Config{
		Environment:       environment,
		Namespace:         namespace,
		Cycles:            5,
		Concurrency:       5,
		SteadyCount:       3,
		SteadyWindow:      60 * time.Second,
		OpTimeout:         3 * time.Minute,
		ManagerNamespace:  "rc-system",
		ManagerDeployment: "rc-controller-manager",
		MetricsService:    "rc-controller-manager-metrics-service",
		MetricsPort:       8443,
		AuditNode:         os.Getenv("BENCH_AUDIT_NODE"),
	}

	for name, target := range map[string]*int{
		"BENCH_CYCLES":       &cfg.Cycles,
		"BENCH_CONCURRENCY":  &cfg.Concurrency,
		"BENCH_STEADY_COUNT": &cfg.SteadyCount,
	} {
		value := os.Getenv(name)
		if value == "" {
			continue
		}

		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 {
			return Config{}, fmt.Errorf("%s must be a positive integer, got %q", name, value)
		}

		*target = parsed
	}

	if value := os.Getenv("BENCH_STEADY_SECONDS"); value != "" {
		seconds, err := strconv.Atoi(value)
		if err != nil || seconds < 1 {
			return Config{}, fmt.Errorf("BENCH_STEADY_SECONDS must be a positive integer, got %q", value)
		}

		cfg.SteadyWindow = time.Duration(seconds) * time.Second
	}

	return cfg, nil
}

// Workload renders the Workspace manifest for name.
type Workload func(name string) string

// Hook runs before a phase starts, outside its measured window.
type Hook func(ctx context.Context) error

// Bench drives Workspace lifecycles and records the results.
type Bench struct {
	cfg     Config
	dynamic dynamic.Interface
	core    kubernetes.Interface
	audit   *AuditLog
	tracker *Tracker
	report  Report
	mu      sync.Mutex
}

// New connects to the cluster of restConfig and starts the Workspace tracker.
// The tracker stops when ctx ends.
func New(ctx context.Context, restConfig *rest.Config, cfg Config) (*Bench, error) {
	dynamicClient, err := dynamic.NewForConfig(restConfig)
	if err != nil {
		return nil, fmt.Errorf("create dynamic client: %w", err)
	}

	core, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return nil, fmt.Errorf("create clientset: %w", err)
	}

	tracker, err := StartTracker(ctx, dynamicClient, cfg.Namespace)
	if err != nil {
		return nil, err
	}

	bench := &Bench{
		cfg:     cfg,
		dynamic: dynamicClient,
		core:    core,
		tracker: tracker,
		report: Report{
			Environment: cfg.Environment,
			StartedAt:   time.Now().UTC(),
			Config:      cfg,
		},
	}

	if cfg.AuditNode != "" {
		docker := os.Getenv("DOCKER")
		if docker == "" {
			docker = "docker"
		}

		bench.audit = NewAuditLog(docker, cfg.AuditNode, DefaultAuditLogPath)
	}

	return bench, nil
}

// Report returns the results recorded so far.
func (b *Bench) Report() Report {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.report
}

// SetRevision records the source revision the manager image was built from.
func (b *Bench) SetRevision(revision string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.report.Revision = revision
}

// insecureMetricsFlag serves the manager metrics over plain HTTP.
// NOTICE: the default secure endpoint authenticates each scrape with a
// TokenReview and a SubjectAccessReview from the manager itself, which the
// benchmark would then count as manager traffic. Plain HTTP through the API
// server's Service proxy adds no manager requests.
const insecureMetricsFlag = "--metrics-secure=false"

// PrepareManager restarts the manager with insecure metrics, waits for the
// rollout, and waits until the new Pod leads and serves metrics.
func (b *Bench) PrepareManager(ctx context.Context) error {
	deployments := b.core.AppsV1().Deployments(b.cfg.ManagerNamespace)

	deployment, err := deployments.Get(ctx, b.cfg.ManagerDeployment, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("get manager Deployment: %w", err)
	}

	if !slices.Contains(deployment.Spec.Template.Spec.Containers[0].Args, insecureMetricsFlag) {
		patch, err := json.Marshal([]map[string]any{{
			"op":    "add",
			"path":  "/spec/template/spec/containers/0/args/-",
			"value": insecureMetricsFlag,
		}})
		if err != nil {
			return fmt.Errorf("marshal manager patch: %w", err)
		}

		_, err = deployments.Patch(ctx, b.cfg.ManagerDeployment, types.JSONPatchType, patch, metav1.PatchOptions{})
		if err != nil {
			return fmt.Errorf("patch manager Deployment: %w", err)
		}
	}

	err = wait.PollUntilContextTimeout(ctx, time.Second, 3*time.Minute, true, func(ctx context.Context) (bool, error) {
		current, err := deployments.Get(ctx, b.cfg.ManagerDeployment, metav1.GetOptions{})
		if err != nil {
			return false, nil //nolint:nilerr // Retry transient errors until the timeout.
		}

		return rolledOut(current), nil
	})
	if err != nil {
		return fmt.Errorf("wait for manager rollout: %w", err)
	}

	err = wait.PollUntilContextTimeout(ctx, time.Second, 2*time.Minute, true, func(ctx context.Context) (bool, error) {
		families, err := Scrape(ctx, b.core.CoreV1().RESTClient(), b.managerMetricsPath())
		if err != nil {
			return false, nil //nolint:nilerr // The new Pod may not serve yet.
		}

		return sumValues(families.SumBy(metricLeaderStatus)) >= 1, nil
	})
	if err != nil {
		return fmt.Errorf("wait for the manager to lead: %w", err)
	}

	return nil
}

func rolledOut(deployment *appsv1.Deployment) bool {
	replicas := int32(1)
	if deployment.Spec.Replicas != nil {
		replicas = *deployment.Spec.Replicas
	}

	status := deployment.Status

	return status.ObservedGeneration >= deployment.Generation &&
		status.UpdatedReplicas == replicas &&
		status.Replicas == replicas &&
		status.AvailableReplicas == replicas
}

// TakeSnapshot scrapes the manager and the API server and records the audit
// log size.
func (b *Bench) TakeSnapshot(ctx context.Context) (Snapshot, error) {
	snapshot := Snapshot{At: time.Now()}

	var err error

	snapshot.Manager, err = Scrape(ctx, b.core.CoreV1().RESTClient(), b.managerMetricsPath())
	if err != nil {
		return Snapshot{}, fmt.Errorf("scrape manager: %w", err)
	}

	snapshot.APIServer, err = Scrape(ctx, b.core.Discovery().RESTClient(), "/metrics")
	if err != nil {
		return Snapshot{}, fmt.Errorf("scrape API server: %w", err)
	}

	if b.audit != nil {
		snapshot.AuditSize, err = b.audit.MeasureSize(ctx)
		if err != nil {
			return Snapshot{}, err
		}
	}

	return snapshot, nil
}

// MeasureWindow diffs two snapshots and counts the audit events between them.
func (b *Bench) MeasureWindow(ctx context.Context, start, end Snapshot) (WindowMetrics, error) {
	window := DiffSnapshots(start, end)

	if b.audit != nil {
		events, err := b.audit.ReadRange(ctx, start.AuditSize, end.AuditSize)
		if err != nil {
			return WindowMetrics{}, err
		}

		counts := CountAuditEvents(events)
		window.Audit = &counts
	}

	return window, nil
}

// Phase names, in lifecycle order.
const (
	PhaseCreate  = "create"
	PhaseSuspend = "suspend"
	PhaseWake    = "wake"
	PhaseDelete  = "delete"
	PhaseSteady  = "steady"
)

// operation changes one Workspace and returns how long it took until the
// tracker observed the resulting state.
type operation func(ctx context.Context, name string) (time.Duration, error)

// RunLifecycle runs cfg.Cycles loops of create, suspend, wake, and delete over
// count Workspaces named "<prefix>-c<cycle>-<index>". All Workspaces move
// through each phase together, so each phase is one measured window. Names
// are never reused, so a home volume claim still being deleted from an
// earlier cycle cannot slow a later create.
func (b *Bench) RunLifecycle(ctx context.Context, variant, prefix string, count int, workload Workload, beforeCreate Hook) (VariantResult, error) {
	result := VariantResult{Name: variant, Workspaces: count, Cycles: b.cfg.Cycles}

	for cycle := range b.cfg.Cycles {
		names := make([]string, count)
		for index := range names {
			names[index] = fmt.Sprintf("%s-c%d-%d", prefix, cycle, index)
		}

		if beforeCreate != nil {
			err := beforeCreate(ctx)
			if err != nil {
				return result, fmt.Errorf("cycle %d before create: %w", cycle, err)
			}
		}

		phases := []struct {
			name string
			op   operation
		}{
			{PhaseCreate, b.createOp(workload)},
			{PhaseSuspend, b.desiredStateOp("Suspended", SuspendedAt)},
			{PhaseWake, b.desiredStateOp("Running", ReadyAt)},
			{PhaseDelete, b.deleteOp},
		}

		for _, phase := range phases {
			measured, err := b.runPhase(ctx, phase.name, cycle, names, phase.op)
			if err != nil {
				return result, fmt.Errorf("cycle %d %s: %w", cycle, phase.name, err)
			}

			result.Phases = append(result.Phases, measured)
		}
	}

	result.Summarize()
	b.record(result)

	return result, nil
}

// RunSteadyState creates count Ready Workspaces, measures cfg.SteadyWindow in
// which nothing changes, and deletes them afterwards outside the window.
func (b *Bench) RunSteadyState(ctx context.Context, variant, prefix string, count int, workload Workload, beforeCreate Hook) (VariantResult, error) {
	result := VariantResult{Name: variant, Workspaces: count, Cycles: 1}

	names := make([]string, count)
	for index := range names {
		names[index] = fmt.Sprintf("%s-%d", prefix, index)
	}

	if beforeCreate != nil {
		err := beforeCreate(ctx)
		if err != nil {
			return result, fmt.Errorf("before create: %w", err)
		}
	}

	_, err := b.runPhase(ctx, PhaseCreate, 0, names, b.createOp(workload))
	if err != nil {
		return result, fmt.Errorf("create: %w", err)
	}

	start, err := b.TakeSnapshot(ctx)
	if err != nil {
		return result, err
	}

	select {
	case <-time.After(b.cfg.SteadyWindow):
	case <-ctx.Done():
		return result, fmt.Errorf("steady state window: %w", ctx.Err())
	}

	end, err := b.TakeSnapshot(ctx)
	if err != nil {
		return result, err
	}

	window, err := b.MeasureWindow(ctx, start, end)
	if err != nil {
		return result, err
	}

	result.Phases = append(result.Phases, PhaseResult{
		Phase:       PhaseSteady,
		Ops:         count,
		WallSeconds: window.Seconds,
		Metrics:     window,
	})

	_, err = b.runPhase(ctx, PhaseDelete, 0, names, b.deleteOp)
	if err != nil {
		return result, fmt.Errorf("delete: %w", err)
	}

	result.Summarize()
	b.record(result)

	return result, nil
}

func (b *Bench) record(result VariantResult) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.report.Variants = append(b.report.Variants, result)
}

func (b *Bench) runPhase(ctx context.Context, phase string, cycle int, names []string, op operation) (PhaseResult, error) {
	start, err := b.TakeSnapshot(ctx)
	if err != nil {
		return PhaseResult{}, err
	}

	latencies := make([]float64, len(names))
	group, groupCtx := errgroup.WithContext(ctx)

	for index, name := range names {
		group.Go(func() error {
			elapsed, err := op(groupCtx, name)
			if err != nil {
				return err
			}

			latencies[index] = elapsed.Seconds()

			return nil
		})
	}

	err = group.Wait()
	if err != nil {
		return PhaseResult{}, fmt.Errorf("run %s operations: %w", phase, err)
	}

	end, err := b.TakeSnapshot(ctx)
	if err != nil {
		return PhaseResult{}, err
	}

	window, err := b.MeasureWindow(ctx, start, end)
	if err != nil {
		return PhaseResult{}, err
	}

	return PhaseResult{
		Phase:       phase,
		Cycle:       cycle,
		Ops:         len(names),
		WallSeconds: window.Seconds,
		Latencies:   latencies,
		Metrics:     window,
	}, nil
}

func (b *Bench) workspaces() dynamic.ResourceInterface {
	return b.dynamic.Resource(WorkspaceResource).Namespace(b.cfg.Namespace)
}

func (b *Bench) createOp(workload Workload) operation {
	return func(ctx context.Context, name string) (time.Duration, error) {
		obj := new(unstructured.Unstructured)

		err := yaml.Unmarshal([]byte(workload(name)), &obj.Object)
		if err != nil {
			return 0, fmt.Errorf("decode Workspace manifest %s: %w", name, err)
		}

		started := time.Now()

		created, err := b.workspaces().Create(ctx, obj, metav1.CreateOptions{})
		if err != nil {
			return 0, fmt.Errorf("create Workspace %s: %w", name, err)
		}

		return b.waitSince(ctx, started, name, ReadyAt(created.GetGeneration()))
	}
}

func (b *Bench) desiredStateOp(state string, reached func(int64) Predicate) operation {
	return func(ctx context.Context, name string) (time.Duration, error) {
		patch := fmt.Appendf(nil, `{"spec":{"desiredState":%q}}`, state)
		started := time.Now()

		patched, err := b.workspaces().Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{})
		if err != nil {
			return 0, fmt.Errorf("set Workspace %s desiredState %s: %w", name, state, err)
		}

		return b.waitSince(ctx, started, name, reached(patched.GetGeneration()))
	}
}

func (b *Bench) deleteOp(ctx context.Context, name string) (time.Duration, error) {
	started := time.Now()

	err := b.workspaces().Delete(ctx, name, metav1.DeleteOptions{})
	if err != nil {
		return 0, fmt.Errorf("delete Workspace %s: %w", name, err)
	}

	return b.waitSince(ctx, started, name, Gone)
}

func (b *Bench) waitSince(ctx context.Context, started time.Time, name string, predicate Predicate) (time.Duration, error) {
	waitCtx, cancel := context.WithTimeout(ctx, b.cfg.OpTimeout)
	defer cancel()

	at, err := b.tracker.Wait(waitCtx, name, predicate)
	if err != nil {
		return 0, err
	}

	return at.Sub(started), nil
}

func (b *Bench) managerMetricsPath() string {
	return fmt.Sprintf("/api/v1/namespaces/%s/services/http:%s:%d/proxy/metrics",
		b.cfg.ManagerNamespace, b.cfg.MetricsService, b.cfg.MetricsPort)
}
