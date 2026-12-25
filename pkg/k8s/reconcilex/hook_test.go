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

package reconcilex_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// hookLog records what the hooks of a test saw, one line per call.
type hookLog struct {
	mu     sync.Mutex
	lines  []string
	passes []reconcilex.PassResult
	steps  map[string]reconcilex.PhaseResult
}

func (l *hookLog) add(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.lines = append(l.lines, line)
}

func (l *hookLog) calls() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return append([]string(nil), l.lines...)
}

// hook returns a Hook that logs each call prefixed with name.
func (l *hookLog) hook(name string) *reconcilex.Hook {
	return &reconcilex.Hook{
		PassStart: func(ctx context.Context, pass reconcilex.PassInfo) context.Context {
			l.add(name + " PassStart " + pass.Controller)
			return ctx
		},
		PassEnd: func(_ context.Context, _ reconcilex.PassInfo, _ reconcilex.PassResult) {
			l.add(name + " PassEnd")
		},
		PhaseStart: func(ctx context.Context, phase reconcilex.PhaseInfo) context.Context {
			l.add(fmt.Sprintf("%s PhaseStart %s %s", name, phase.Phase, phase.Step))
			return ctx
		},
		PhaseEnd: func(_ context.Context, phase reconcilex.PhaseInfo, _ reconcilex.PhaseResult) {
			l.add(fmt.Sprintf("%s PhaseEnd %s %s", name, phase.Phase, phase.Step))
		},
	}
}

// results returns a Hook that keeps every PassResult and the last
// PhaseResult of each step, keyed "Phase Step".
func (l *hookLog) results() *reconcilex.Hook {
	return &reconcilex.Hook{
		PassEnd: func(_ context.Context, _ reconcilex.PassInfo, res reconcilex.PassResult) {
			l.mu.Lock()
			defer l.mu.Unlock()

			l.passes = append(l.passes, res)
		},
		PhaseEnd: func(_ context.Context, phase reconcilex.PhaseInfo, res reconcilex.PhaseResult) {
			l.mu.Lock()
			defer l.mu.Unlock()

			if l.steps == nil {
				l.steps = map[string]reconcilex.PhaseResult{}
			}

			l.steps[phase.Phase+" "+phase.Step.String()] = res
		},
	}
}

func (l *hookLog) lastPass(t *testing.T) reconcilex.PassResult {
	t.Helper()

	l.mu.Lock()
	defer l.mu.Unlock()

	require.NotEmpty(t, l.passes)

	return l.passes[len(l.passes)-1]
}

func (l *hookLog) step(t *testing.T, key string) reconcilex.PhaseResult {
	t.Helper()

	l.mu.Lock()
	defer l.mu.Unlock()

	res, ok := l.steps[key]
	require.True(t, ok, "step %s was not reported", key)

	return res
}

func (l *hookLog) outcomes() map[string]reconcilex.Outcome {
	l.mu.Lock()
	defer l.mu.Unlock()

	out := make(map[string]reconcilex.Outcome, len(l.steps))
	for key, res := range l.steps {
		out[key] = res.Outcome
	}

	return out
}

// Keys of hookLog.steps for the widget phases.
const (
	stepImageObserve    = "ImageResolved Observe"
	stepPodObserve      = "PodReady Observe"
	stepPodAct          = "PodReady Act"
	stepOutdatedObserve = "Outdated Observe"

	phaseLabel = "Label"
)

type hookCtxKey string

// withValue returns a Start func that adds key=value to the context.
func withValue(key hookCtxKey, value string) func(context.Context, reconcilex.PassInfo) context.Context {
	return func(ctx context.Context, _ reconcilex.PassInfo) context.Context {
		return context.WithValue(ctx, key, value)
	}
}

func valueOf(ctx context.Context, key hookCtxKey) string {
	v, _ := ctx.Value(key).(string)
	return v
}

func TestHookOrder(t *testing.T) {
	t.Parallel()

	t.Run("runs Start hooks in list order and End hooks in reverse", func(t *testing.T) {
		t.Parallel()

		log := new(hookLog)
		h := newHarness(t, newWidget("w", "busybox"))
		r := h.reconciler(reconcilex.NewController(reachableConditions(), widgetConditionsOf, passAsState, reachablePhases(new(int))), reconcilex.WithHooks(log.hook("a"), log.hook("b")))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		assert.Equal(t, []string{
			"a PassStart widget",
			"b PassStart widget",
			"a PhaseStart Reachable Observe",
			"b PhaseStart Reachable Observe",
			"b PhaseEnd Reachable Observe",
			"a PhaseEnd Reachable Observe",
			"b PassEnd",
			"a PassEnd",
		}, log.calls())
	})

	t.Run("reports Observe before Act for each phase in table order", func(t *testing.T) {
		t.Parallel()

		log := new(hookLog)
		h := newHarness(t, newWidget("w", "busybox"))
		r := h.reconciler(newWidgetController(widgetPhases()), reconcilex.WithHooks(log.hook("a")))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		assert.Equal(t, []string{
			"a PassStart widget",
			"a PhaseStart ImageResolved Observe",
			"a PhaseEnd ImageResolved Observe",
			"a PhaseStart PodReady Observe",
			"a PhaseEnd PodReady Observe",
			"a PhaseStart PodReady Act",
			"a PhaseEnd PodReady Act",
			"a PhaseStart Outdated Observe",
			"a PhaseEnd Outdated Observe",
			"a PassEnd",
		}, log.calls())
	})

	t.Run("ignores nil hooks and hooks without funcs", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"))
		r := h.reconciler(newWidgetController(widgetPhases()), reconcilex.WithHooks(nil, &reconcilex.Hook{}))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, metav1.ConditionFalse, condition(t, h.widget(), condReady).Status)
	})
}

func TestHookContext(t *testing.T) {
	t.Parallel()

	t.Run("gives each End the context its own Start returned", func(t *testing.T) {
		t.Parallel()

		ends := map[string][2]string{}
		end := func(name string) func(context.Context, reconcilex.PassInfo, reconcilex.PassResult) {
			return func(ctx context.Context, _ reconcilex.PassInfo, _ reconcilex.PassResult) {
				ends[name] = [2]string{valueOf(ctx, "a"), valueOf(ctx, "b")}
			}
		}
		a := &reconcilex.Hook{PassStart: withValue("a", "1"), PassEnd: end("a")}
		b := &reconcilex.Hook{PassStart: withValue("b", "2"), PassEnd: end("b")}

		h := newHarness(t, newWidget("w", "busybox"))
		r := h.reconciler(newWidgetController(widgetPhases()), reconcilex.WithHooks(a, b))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		assert.Equal(t, [2]string{"1", ""}, ends["a"], "a ends with the context a started")
		assert.Equal(t, [2]string{"1", "2"}, ends["b"], "b started from the context a returned")
	})

	t.Run("keeps the context when a Start returns nil", func(t *testing.T) {
		t.Parallel()

		var seen string

		a := &reconcilex.Hook{PassStart: withValue("a", "1")}
		b := &reconcilex.Hook{
			PassStart: func(context.Context, reconcilex.PassInfo) context.Context { return nil },
			PassEnd: func(ctx context.Context, _ reconcilex.PassInfo, _ reconcilex.PassResult) {
				seen = valueOf(ctx, "a")
			},
		}

		h := newHarness(t, newWidget("w", "busybox"))
		r := h.reconciler(newWidgetController(widgetPhases()), reconcilex.WithHooks(a, b))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, "1", seen)
	})

	t.Run("runs the pass and each step with the context the Start hooks returned", func(t *testing.T) {
		t.Parallel()

		var inState, inObserve, inAct, afterStep string

		hook := &reconcilex.Hook{
			PassStart: withValue("pass", "p"),
			PhaseStart: func(ctx context.Context, phase reconcilex.PhaseInfo) context.Context {
				return context.WithValue(ctx, hookCtxKey("step"), phase.Phase+" "+phase.Step.String())
			},
		}
		phase := &reconcilex.Phase[*reconcilex.Pass[*Widget]]{
			Owns: condReachable,
			Handler: steps(func(p *reconcilex.Pass[*Widget]) (reconcilex.Observation, error) {
				inObserve = valueOf(p, "pass") + "/" + valueOf(p, "step")
				return reconcilex.Unhealthy("Unreachable", "Not yet"), nil
			}, func(p *reconcilex.Pass[*Widget]) (reconcilex.Observation, error) {
				inAct = valueOf(p, "pass") + "/" + valueOf(p, "step")
				return reconcilex.Observation{}, nil
			}, nil),
		}
		housekeeping := &reconcilex.Phase[*reconcilex.Pass[*Widget]]{
			Name: "After",
			Handler: reconcilex.ActFunc[*reconcilex.Pass[*Widget]](func(p *reconcilex.Pass[*Widget]) (reconcilex.Observation, error) {
				return reconcilex.Observation{}, nil
			}),
		}
		newState := func(p *reconcilex.Pass[*Widget]) (*reconcilex.Pass[*Widget], error) {
			inState = valueOf(p, "pass") + "/" + valueOf(p, "step")
			return p, nil
		}

		h := newHarness(t, newWidget("w", "busybox"))
		ctl := reconcilex.NewController(reachableConditions(), widgetConditionsOf, newState, []*reconcilex.Phase[*reconcilex.Pass[*Widget]]{phase, housekeeping},
			reconcilex.WithStatusWritten(func(p *reconcilex.Pass[*Widget], _, _ *Widget) {
				afterStep = valueOf(p, "pass") + "/" + valueOf(p, "step")
			}),
		)
		r := h.reconciler(ctl, reconcilex.WithHooks(hook))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		assert.Equal(t, "p/", inState, "newState runs with the pass context")
		assert.Equal(t, "p/Reachable Observe", inObserve)
		assert.Equal(t, "p/Reachable Act", inAct)
		assert.Equal(t, "p/", afterStep, "each step gives the pass its context back")
	})
}

func TestHookPhaseOutcome(t *testing.T) {
	t.Parallel()

	t.Run("reports the health of each Observe step and a blocked Act", func(t *testing.T) {
		t.Parallel()

		log := new(hookLog)
		h := newHarness(t, newWidget("w", ""))
		r := h.reconciler(newWidgetController(widgetPhases()), reconcilex.WithHooks(log.results()))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		assert.Equal(t, map[string]reconcilex.Outcome{
			stepImageObserve:    reconcilex.OutcomeUnhealthy,
			stepPodObserve:      reconcilex.OutcomeUnhealthy,
			stepPodAct:          reconcilex.OutcomeBlocked,
			stepOutdatedObserve: reconcilex.OutcomeHealthy,
		}, log.outcomes())
		assert.Zero(t, log.step(t, stepPodAct).Duration, "a blocked step does not run")
	})

	t.Run("reports the observation an Act step returned and the API calls it made", func(t *testing.T) {
		t.Parallel()

		log := new(hookLog)
		h := newHarness(t, newWidget("w", "busybox"))
		r := h.reconciler(newWidgetController(widgetPhases()), reconcilex.WithHooks(log.results()))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		act := log.step(t, stepPodAct)
		assert.Equal(t, reconcilex.OutcomeUnhealthy, act.Outcome, "Act reported the Pod it created as pending")
		assert.Equal(t, 1, act.APICalls, "Act created one Pod")
		require.NoError(t, act.Err)
		assert.Zero(t, log.step(t, stepPodObserve).APICalls, "Observe reads the cache")
	})

	t.Run("reports the observed health for an Act step that returns nothing", func(t *testing.T) {
		t.Parallel()

		log := new(hookLog)
		h := newHarness(t, newWidget("w", "busybox"), runningPod("busybox"))
		r := h.reconciler(newWidgetController(widgetPhases()), reconcilex.WithHooks(log.results()))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		assert.Equal(t, reconcilex.OutcomeHealthy, log.step(t, stepPodAct).Outcome)
		assert.Zero(t, log.step(t, stepPodAct).APICalls)
	})

	t.Run("reports an Act step that set its condition itself by that condition", func(t *testing.T) {
		t.Parallel()

		log := new(hookLog)
		phase := &reconcilex.Phase[*reconcilex.Pass[*Widget]]{
			Owns: condReachable,
			Handler: steps(func(*reconcilex.Pass[*Widget]) (reconcilex.Observation, error) {
				return reconcilex.Unhealthy("Unreachable", "Not yet"), nil
			}, func(p *reconcilex.Pass[*Widget]) (reconcilex.Observation, error) {
				meta.SetStatusCondition(&p.Object().Status.Conditions, metav1.Condition{Type: condReachable, Status: metav1.ConditionUnknown, Reason: "Probing", ObservedGeneration: p.Generation()})

				return reconcilex.Observation{}, p.WriteAhead("probe")
			}, nil),
		}

		h := newHarness(t, newWidget("w", "busybox"))
		r := h.reconciler(reconcilex.NewController(reachableConditions(), widgetConditionsOf, passAsState, []*reconcilex.Phase[*reconcilex.Pass[*Widget]]{phase}), reconcilex.WithHooks(log.results()))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		act := log.step(t, "Reachable Act")
		assert.Equal(t, reconcilex.OutcomeUnknown, act.Outcome)
		assert.Equal(t, 1, act.APICalls, "WriteAhead wrote status once")
	})

	t.Run("reports a housekeeping Act step that succeeds as healthy", func(t *testing.T) {
		t.Parallel()

		log := new(hookLog)
		prune := &reconcilex.Phase[*widgetPass]{
			Name:    "PruneHistory",
			Handler: reconcilex.ActFunc[*widgetPass](func(*widgetPass) (reconcilex.Observation, error) { return reconcilex.Observation{}, nil }),
		}
		h := newHarness(t, newWidget("w", "busybox"))
		r := h.reconciler(newWidgetController(widgetPhases(prune)), reconcilex.WithHooks(log.results()))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		assert.Equal(t, reconcilex.OutcomeHealthy, log.step(t, "PruneHistory Act").Outcome)
	})

	t.Run("reports an Unknown observation as unknown", func(t *testing.T) {
		t.Parallel()

		log := new(hookLog)
		phase := &reconcilex.Phase[*reconcilex.Pass[*Widget]]{
			Owns: condReachable,
			Handler: reconcilex.ObserveFunc[*reconcilex.Pass[*Widget]](func(*reconcilex.Pass[*Widget]) (reconcilex.Observation, error) {
				return reconcilex.Unknown("NoAnswer", "The probe did not answer"), nil
			}),
		}

		h := newHarness(t, newWidget("w", "busybox"))
		r := h.reconciler(reconcilex.NewController(reachableConditions(), widgetConditionsOf, passAsState, []*reconcilex.Phase[*reconcilex.Pass[*Widget]]{phase}), reconcilex.WithHooks(log.results()))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		assert.Equal(t, reconcilex.OutcomeUnknown, log.step(t, "Reachable Observe").Outcome)
		assert.Equal(t, reconcilex.OutcomeUnknown, log.lastPass(t).Outcome, "Ready copies the Unknown condition")
	})

	t.Run("reports an Observe error and skips the rest of the pass", func(t *testing.T) {
		t.Parallel()

		log := new(hookLog)
		broken := errors.New("cache is not synced")
		podReady := podReadyPhase()
		podReady.Handler = withObserve(podReady.Handler, func(*widgetPass) (reconcilex.Observation, error) { return reconcilex.Observation{}, broken })

		h := newHarness(t, newWidget("w", "busybox"))
		r := h.reconciler(newWidgetController([]*reconcilex.Phase[*widgetPass]{imageResolvedPhase(), podReady, outdatedPhase()}), reconcilex.WithHooks(log.results()))

		_, err := reconcileWidget(t, r)
		require.ErrorIs(t, err, broken)

		assert.Equal(t, map[string]reconcilex.Outcome{
			stepImageObserve:    reconcilex.OutcomeHealthy,
			stepPodObserve:      reconcilex.OutcomeError,
			stepPodAct:          reconcilex.OutcomeSkipped,
			stepOutdatedObserve: reconcilex.OutcomeSkipped,
		}, log.outcomes())
		require.ErrorIs(t, log.step(t, stepPodObserve).Err, broken)
	})

	t.Run("reports an Act error with its Fail reason as an error", func(t *testing.T) {
		t.Parallel()

		log := new(hookLog)
		h := newHarness(t, newWidget("w", "busybox"))
		h.faults.Create = func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
			return apierrors.NewForbidden(widgetsResource, "w", errors.New("quota"))
		}
		podReady := podReadyPhase()
		podReady.Handler = withAct(podReady.Handler, func(s *widgetPass) (reconcilex.Observation, error) {
			o, err := startPod(s)
			return o, reconcilex.Fail("PodCreateFailed", err)
		})
		r := h.reconciler(newWidgetController([]*reconcilex.Phase[*widgetPass]{imageResolvedPhase(), podReady, outdatedPhase()}), reconcilex.WithHooks(log.results()))

		_, err := reconcileWidget(t, r)
		require.Error(t, err)

		act := log.step(t, stepPodAct)
		assert.Equal(t, reconcilex.OutcomeError, act.Outcome)
		assert.Equal(t, 1, act.APICalls, "the failed create was sent")
		assert.Equal(t, reconcilex.OutcomeSkipped, log.step(t, stepOutdatedObserve).Outcome)
	})

	t.Run("reports every phase as skipped when the pass state cannot be built", func(t *testing.T) {
		t.Parallel()

		log := new(hookLog)
		broken := errors.New("no state")
		h := newHarness(t, newWidget("w", "busybox"))
		ctl := reconcilex.NewController(widgetConditions(), widgetConditionsOf, func(*reconcilex.Pass[*Widget]) (*widgetPass, error) { return nil, broken }, widgetPhases())
		r := h.reconciler(ctl, reconcilex.WithHooks(log.results()))

		_, err := reconcileWidget(t, r)
		require.ErrorIs(t, err, broken)

		assert.Equal(t, map[string]reconcilex.Outcome{
			stepImageObserve:    reconcilex.OutcomeSkipped,
			stepPodObserve:      reconcilex.OutcomeSkipped,
			stepPodAct:          reconcilex.OutcomeSkipped,
			stepOutdatedObserve: reconcilex.OutcomeSkipped,
		}, log.outcomes())
	})
}

func TestHookPassResult(t *testing.T) {
	t.Parallel()

	t.Run("reports the derived Ready and the status write", func(t *testing.T) {
		t.Parallel()

		log := new(hookLog)
		h := newHarness(t, newWidget("w", "busybox"), runningPod("busybox"))
		r := h.reconciler(newWidgetController(widgetPhases()), reconcilex.WithHooks(log.results()))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		res := log.lastPass(t)
		assert.Equal(t, reconcilex.OutcomeHealthy, res.Outcome)
		assert.True(t, res.StatusWritten)
		assert.False(t, res.Conflict)
		require.NoError(t, res.Err)

		_, err = reconcileWidget(t, r)
		require.NoError(t, err)

		res = log.lastPass(t)
		assert.Equal(t, reconcilex.OutcomeHealthy, res.Outcome)
		assert.False(t, res.StatusWritten, "the steady state writes nothing")
	})

	t.Run("reports an unhealthy Ready and the requeue", func(t *testing.T) {
		t.Parallel()

		log := new(hookLog)
		idle := &reconcilex.Phase[*widgetPass]{
			Name: "Idle",
			Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
				s.RequeueAt(s.Now().Add(time.Minute))
				return reconcilex.Observation{}, nil
			}),
		}
		h := newHarness(t, newWidget("w", ""))
		r := h.reconciler(newWidgetController(widgetPhases(idle)), reconcilex.WithHooks(log.results()))

		res, err := reconcileWidget(t, r)
		require.NoError(t, err)

		pass := log.lastPass(t)
		assert.Equal(t, reconcilex.OutcomeUnhealthy, pass.Outcome)
		assert.Equal(t, res.RequeueAfter, pass.RequeueAfter)
		assert.Equal(t, time.Minute, pass.RequeueAfter)
	})

	t.Run("reports a conflicting status write", func(t *testing.T) {
		t.Parallel()

		log := new(hookLog)
		h := newHarness(t, newWidget("w", "busybox"))
		h.faults.SubResourcePatch = func(context.Context, client.Client, string, client.Object, client.Patch, ...client.SubResourcePatchOption) error {
			return apierrors.NewConflict(widgetsResource, "w", errors.New("stale"))
		}
		r := h.reconciler(newWidgetController(widgetPhases()), reconcilex.WithHooks(log.results()))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		res := log.lastPass(t)
		assert.True(t, res.Conflict)
		assert.False(t, res.StatusWritten)
		require.NoError(t, res.Err)
	})

	t.Run("reports a failed status write as an error", func(t *testing.T) {
		t.Parallel()

		log := new(hookLog)
		h := newHarness(t, newWidget("w", "busybox"))
		h.faults.SubResourcePatch = func(context.Context, client.Client, string, client.Object, client.Patch, ...client.SubResourcePatchOption) error {
			return apierrors.NewInternalError(errors.New("etcd is down"))
		}
		r := h.reconciler(newWidgetController(widgetPhases()), reconcilex.WithHooks(log.results()))

		_, err := reconcileWidget(t, r)
		require.Error(t, err)

		res := log.lastPass(t)
		assert.Equal(t, reconcilex.OutcomeError, res.Outcome)
		assert.False(t, res.StatusWritten)
		require.Error(t, res.Err)
	})

	t.Run("reports a pass over a missing object as skipped", func(t *testing.T) {
		t.Parallel()

		log := new(hookLog)
		h := newHarness(t)
		r := h.reconciler(newWidgetController(widgetPhases()), reconcilex.WithHooks(log.results()))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		assert.Equal(t, reconcilex.OutcomeSkipped, log.lastPass(t).Outcome)
	})

	t.Run("reports a deletion that waits as blocked and a removed finalizer as healthy", func(t *testing.T) {
		t.Parallel()

		const finalizer = "example.com/cleanup"

		log := new(hookLog)
		done := false
		h := newHarness(t, newWidget("w", "busybox"))
		r := h.reconciler(reconcilex.NewController(reachableConditions(), widgetConditionsOf, passAsState, reachablePhases(new(int)),
			reconcilex.WithFinalizer(finalizer, func(*reconcilex.Pass[*Widget]) (bool, error) { return done, nil }),
		), reconcilex.WithHooks(log.results()))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		require.True(t, controllerutil.ContainsFinalizer(h.widget(), finalizer))
		require.NoError(t, h.client.Delete(context.Background(), h.widget()))

		_, err = reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, reconcilex.OutcomeBlocked, log.lastPass(t).Outcome)

		done = true

		_, err = reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, reconcilex.OutcomeHealthy, log.lastPass(t).Outcome)
	})
}

func TestWithStatusWritten(t *testing.T) {
	t.Parallel()

	// written records the Ready reasons each call of the hook saw.
	type written struct {
		mu    sync.Mutex
		calls [][2]string
	}

	readyReason := func(w *Widget) string {
		if c := meta.FindStatusCondition(w.Status.Conditions, condReady); c != nil {
			return c.Reason
		}

		return ""
	}

	newRecorder := func() (*written, reconcilex.ControllerOption[*Widget]) {
		rec := new(written)

		return rec, reconcilex.WithStatusWritten(func(_ *reconcilex.Pass[*Widget], before, after *Widget) {
			rec.mu.Lock()
			defer rec.mu.Unlock()

			rec.calls = append(rec.calls, [2]string{readyReason(before), readyReason(after)})
		})
	}

	t.Run("runs with the object as read and as written after the write succeeds", func(t *testing.T) {
		t.Parallel()

		rec, opt := newRecorder()
		h := newHarness(t, newWidget("w", "busybox"))
		r := h.reconciler(newWidgetController(widgetPhases(), opt))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		assert.Equal(t, [][2]string{{"", reasonPodPending}}, rec.calls)
		assert.Equal(t, reasonPodPending, readyReason(h.widget()))
	})

	t.Run("does not run when status did not change", func(t *testing.T) {
		t.Parallel()

		rec, opt := newRecorder()
		h := newHarness(t, newWidget("w", "busybox"), runningPod("busybox"))
		r := h.reconciler(newWidgetController(widgetPhases(), opt))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		require.Len(t, rec.calls, 1)

		_, err = reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Len(t, rec.calls, 1, "the steady state writes nothing")
	})

	t.Run("does not run when the status write conflicts", func(t *testing.T) {
		t.Parallel()

		rec, opt := newRecorder()
		h := newHarness(t, newWidget("w", "busybox"))
		h.faults.SubResourcePatch = func(context.Context, client.Client, string, client.Object, client.Patch, ...client.SubResourcePatchOption) error {
			return apierrors.NewConflict(widgetsResource, "w", errors.New("stale"))
		}
		r := h.reconciler(newWidgetController(widgetPhases(), opt))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Empty(t, rec.calls)
	})

	t.Run("does not run when the status write fails", func(t *testing.T) {
		t.Parallel()

		rec, opt := newRecorder()
		h := newHarness(t, newWidget("w", "busybox"))
		h.faults.SubResourcePatch = func(context.Context, client.Client, string, client.Object, client.Patch, ...client.SubResourcePatchOption) error {
			return apierrors.NewInternalError(errors.New("etcd is down"))
		}
		r := h.reconciler(newWidgetController(widgetPhases(), opt))

		_, err := reconcileWidget(t, r)
		require.Error(t, err)
		assert.Empty(t, rec.calls)
	})

	t.Run("runs after a phase error once the status that reports it is written", func(t *testing.T) {
		t.Parallel()

		rec, opt := newRecorder()
		broken := errors.New("cache is not synced")
		podReady := podReadyPhase()
		podReady.Handler = withObserve(podReady.Handler, func(*widgetPass) (reconcilex.Observation, error) { return reconcilex.Observation{}, broken })
		h := newHarness(t, newWidget("w", "busybox"))
		r := h.reconciler(newWidgetController([]*reconcilex.Phase[*widgetPass]{imageResolvedPhase(), podReady, outdatedPhase()}, opt))

		_, err := reconcileWidget(t, r)
		require.ErrorIs(t, err, broken)
		// PodReady was never observed, so Ready names it.
		assert.Equal(t, [][2]string{{"", reconcilex.ReasonNotObserved}}, rec.calls, "Events follow the same rule")
	})

	t.Run("does not run when a PatchObject conflict ends the pass", func(t *testing.T) {
		t.Parallel()

		rec, opt := newRecorder()
		label := &reconcilex.Phase[*widgetPass]{
			Name: phaseLabel,
			Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
				return reconcilex.Observation{}, s.PatchObject(func(w *Widget) { w.Labels = map[string]string{"example.com/seen": "true"} })
			}),
		}
		h := newHarness(t, newWidget("w", "busybox"))
		h.faults.Patch = func(context.Context, client.WithWatch, client.Object, client.Patch, ...client.PatchOption) error {
			return apierrors.NewConflict(widgetsResource, "w", errors.New("stale"))
		}
		r := h.reconciler(newWidgetController(widgetPhases(label), opt))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Empty(t, rec.calls)
		assert.Zero(t, h.calls.get("status"))
	})
}

// bareManager is a ctrl.Manager that implements nothing. AttachHooks and
// WithManagerHooks call none of its methods.
type bareManager struct{ ctrl.Manager }

func TestAttachHooks(t *testing.T) {
	t.Parallel()

	t.Run("hands the attached hooks to every Reconciler built with WithManagerHooks", func(t *testing.T) {
		t.Parallel()

		log := new(hookLog)
		mgr := reconcilex.AttachHooks(bareManager{}, log.hook("a"))
		mgr = reconcilex.AttachHooks(mgr, log.hook("b"))

		h := newHarness(t, newWidget("w", "busybox"))
		r := h.reconciler(reconcilex.NewController(reachableConditions(), widgetConditionsOf, passAsState, reachablePhases(new(int))), reconcilex.WithManagerHooks(mgr))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		calls := log.calls()
		require.NotEmpty(t, calls)
		assert.Equal(t, "a PassStart widget", calls[0])
		assert.Equal(t, "b PassStart widget", calls[1])
		assert.Equal(t, "a PassEnd", calls[len(calls)-1])
	})

	t.Run("adds no hook for a manager without attached hooks", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"))
		r := h.reconciler(newWidgetController(widgetPhases()), reconcilex.WithManagerHooks(bareManager{}))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
	})
}

// BenchmarkReconcileHooks runs one steady-state pass of the widget
// controller: every phase runs and the pass writes nothing. Compare
// allocs/op of the two cases with the pass before hooks existed.
func BenchmarkReconcileHooks(b *testing.B) {
	bench := func(b *testing.B, opts ...reconcilex.Option) {
		b.Helper()

		scheme := widgetScheme(b)
		cluster := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(&Widget{}).
			WithObjects(newWidget("w", "busybox"), runningPod("busybox")).
			Build()

		r, err := reconcilex.New("widget", reconcilex.NewKube(cluster, reconcilex.WithScheme(scheme)), newWidgetController(widgetPhases()), opts...)
		if err != nil {
			b.Fatal(err)
		}

		ctx := context.Background()
		req := reconcileRequest("w")

		// The first pass writes status; the rest are the steady state.
		_, err = r.Reconcile(ctx, req)
		if err != nil {
			b.Fatal(err)
		}

		b.ReportAllocs()

		for b.Loop() {
			_, err = r.Reconcile(ctx, req)
			if err != nil {
				b.Fatal(err)
			}
		}
	}

	b.Run("without hooks", func(b *testing.B) {
		bench(b)
	})

	b.Run("with two hooks", func(b *testing.B) {
		hook := &reconcilex.Hook{
			PassStart:  func(ctx context.Context, _ reconcilex.PassInfo) context.Context { return ctx },
			PassEnd:    func(context.Context, reconcilex.PassInfo, reconcilex.PassResult) {},
			PhaseStart: func(ctx context.Context, _ reconcilex.PhaseInfo) context.Context { return ctx },
			PhaseEnd:   func(context.Context, reconcilex.PhaseInfo, reconcilex.PhaseResult) {},
		}

		bench(b, reconcilex.WithHooks(hook, hook))
	})
}
