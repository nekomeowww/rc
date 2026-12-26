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
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// widgetsResource is the GroupResource that test API errors name.
var widgetsResource = schema.GroupResource{Group: "example.com", Resource: "widgets"}

// runningPod is the running Pod of the Widget "w".
func runningPod(image string) *corev1.Pod {
	return &corev1.Pod{
		Namespace: testNamespace, Name: "w",
		Spec:   corev1.PodSpec{Containers: []corev1.Container{{Name: containerMain, Image: image}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
}

func TestReconcilerPass(t *testing.T) {
	t.Parallel()

	t.Run("acts and writes status once at the end of the pass", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"))
		r := h.reconciler(newWidgetController(widgetPhases(), reconcilex.WithObservedGeneration(widgetObservedGeneration)))

		res, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Zero(t, res)
		assert.Equal(t, 1, h.calls.get("create"))
		assert.Equal(t, 1, h.calls.get("status"))

		w := h.widget()
		assert.Equal(t, "w", w.Status.PodName)
		assert.Equal(t, int64(1), w.Status.ObservedGeneration)
		pod := condition(t, w, condPodReady)
		assert.Equal(t, metav1.ConditionFalse, pod.Status)
		assert.Equal(t, reasonPodPending, pod.Reason)
		assert.Equal(t, "Created Pod w", pod.Message)
		ready := condition(t, w, condReady)
		assert.Equal(t, reasonPodPending, ready.Reason)
		assert.Equal(t, metav1.ConditionFalse, condition(t, w, condOutdated).Status)
	})

	t.Run("makes no write and no requeue in the steady state", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"), runningPod("busybox"))
		r := h.reconciler(newWidgetController(widgetPhases()))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		require.Equal(t, metav1.ConditionTrue, condition(t, h.widget(), condReady).Status)

		writes := h.calls.writes()
		res, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Zero(t, res)
		assert.Equal(t, writes, h.calls.writes())
	})

	t.Run("reports a blocked phase on the condition it needs and does not act", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", ""))
		r := h.reconciler(newWidgetController(widgetPhases()))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Zero(t, h.calls.get("create"))

		w := h.widget()
		pod := condition(t, w, condPodReady)
		assert.Equal(t, metav1.ConditionFalse, pod.Status)
		assert.Equal(t, reconcilex.ReasonBlocked, pod.Reason)
		assert.Equal(t, "Waiting for ImageResolved: spec.image is empty", pod.Message)
		assert.Equal(t, reasonNoImage, condition(t, w, condReady).Reason)
	})

	t.Run("keeps a healthy observation while a need is not healthy", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", ""), runningPod("busybox"))
		r := h.reconciler(newWidgetController(widgetPhases()))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		w := h.widget()
		assert.Equal(t, metav1.ConditionTrue, condition(t, w, condPodReady).Status)
		assert.Equal(t, reasonPodRunning, condition(t, w, condPodReady).Reason)
		assert.Equal(t, reasonNoImage, condition(t, w, condReady).Reason)
	})

	t.Run("lets a custom Blocked step choose the report", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", ""))
		podReady := podReadyPhase()
		podReady.Handler = withBlocked(podReady.Handler, func(_ *widgetPass, need metav1.Condition) reconcilex.Observation {
			return reconcilex.Unhealthy("NoImageYet", "No image (%s)", need.Reason)
		})
		ctl := newWidgetController([]*reconcilex.Phase[*widgetPass]{imageResolvedPhase(), podReady, outdatedPhase()})
		r := h.reconciler(ctl)

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, "No image (NoImage)", condition(t, h.widget(), condPodReady).Message)
	})

	t.Run("runs a housekeeping phase only when its needs are healthy", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", ""))
		ran := 0
		pruneHistory := &reconcilex.Phase[*widgetPass]{
			Name:  "PruneHistory",
			Needs: []string{condImageResolved},
			Handler: reconcilex.ActFunc[*widgetPass](func(*widgetPass) (reconcilex.Observation, error) {
				ran++
				return reconcilex.Observation{}, nil
			}),
		}
		ctl := newWidgetController(widgetPhases(pruneHistory))
		r := h.reconciler(ctl)

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Zero(t, ran)
	})

	t.Run("runs Act when an After phase was blocked", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", ""))

		var seenPod *corev1.Pod

		ran := 0
		outdated := outdatedPhase()
		outdated.After = []string{condPodReady}
		report := &reconcilex.Phase[*widgetPass]{
			Name:  "Report",
			After: []string{condPodReady},
			Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
				ran++
				seenPod = s.pod

				return reconcilex.Observation{}, nil
			}),
		}
		ctl := newWidgetController([]*reconcilex.Phase[*widgetPass]{imageResolvedPhase(), podReadyPhase(), outdated, report})
		r := h.reconciler(ctl)

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, 1, ran, "After orders the phases and never gates Act")
		assert.Nil(t, seenPod, "a blocked writer leaves the zero value")

		w := h.widget()
		require.Equal(t, reconcilex.ReasonBlocked, condition(t, w, condPodReady).Reason)
		assert.Equal(t, reasonUpToDate, condition(t, w, condOutdated).Reason, "After never turns an observation into Blocked")
	})

	t.Run("returns the earliest future deadline as the requeue", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"), runningPod("busybox"))
		idle := &reconcilex.Phase[*widgetPass]{
			Name: "Idle",
			Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
				s.RequeueAt(s.Now().Add(time.Hour))
				s.RequeueAt(s.Now().Add(time.Minute))
				s.RequeueAt(s.Now().Add(-time.Minute))
				s.RequeueAt(time.Time{})

				return reconcilex.Observation{}, nil
			}),
		}
		ctl := newWidgetController(widgetPhases(idle))
		r := h.reconciler(ctl)

		res, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, time.Minute, res.RequeueAfter)
	})

	// ROOT CAUSE:
	//
	// RequeueAfter was the deadline minus the pass start time. Time the pass
	// spent after setting the deadline was added on top, so the next pass ran
	// that much after the deadline.
	//
	// RequeueAfter is now measured from the end of the pass.
	t.Run("measures the requeue from the end of the pass", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"), runningPod("busybox"))
		slow := &reconcilex.Phase[*widgetPass]{
			Name: "Slow",
			Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
				s.RequeueAt(s.Now().Add(30 * time.Second))
				h.clock.SetTime(s.Now().Add(25 * time.Second))

				return reconcilex.Observation{}, nil
			}),
		}
		ctl := newWidgetController(widgetPhases(slow))
		r := h.reconciler(ctl)

		res, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, 5*time.Second, res.RequeueAfter)
	})

	t.Run("requeues at once for a deadline the pass outlasted", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"), runningPod("busybox"))
		slower := &reconcilex.Phase[*widgetPass]{
			Name: "Slower",
			Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
				s.RequeueAt(s.Now().Add(time.Second))
				h.clock.SetTime(s.Now().Add(time.Minute))

				return reconcilex.Observation{}, nil
			}),
		}
		ctl := newWidgetController(widgetPhases(slower))
		r := h.reconciler(ctl)

		res, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Positive(t, res.RequeueAfter, "a zero RequeueAfter would not requeue at all")
		assert.LessOrEqual(t, res.RequeueAfter, time.Millisecond)
	})

	t.Run("rejects an in-memory metadata change that bypasses PatchObject", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"))
		label := &reconcilex.Phase[*widgetPass]{
			Name: "Label",
			Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
				s.Object().Labels = map[string]string{"a": "b"}
				return reconcilex.Observation{}, nil
			}),
		}
		ctl := newWidgetController(widgetPhases(label))
		r := h.reconciler(ctl)

		_, err := reconcileWidget(t, r)
		require.ErrorContains(t, err, "write it with PatchObject")
		assert.Zero(t, h.calls.get("status"))
	})

	t.Run("patches metadata with PatchObject and still writes status once", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"))
		label := &reconcilex.Phase[*widgetPass]{
			Name: "Label",
			Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
				return reconcilex.Observation{}, s.PatchObject(func(w *Widget) { w.Labels = map[string]string{"a": "b"} })
			}),
		}
		ctl := newWidgetController(widgetPhases(label))
		r := h.reconciler(ctl)

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, 1, h.calls.get("patch"))
		assert.Equal(t, 1, h.calls.get("status"))

		w := h.widget()
		assert.Equal(t, "b", w.Labels["a"])
		assert.Equal(t, "w", w.Status.PodName)
	})

	t.Run("writes a named status record ahead of the end of the pass", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"))

		var seen string

		record := &reconcilex.Phase[*widgetPass]{
			Name: "Record",
			Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
				s.Object().Status.PodName = "adopted"
				err := s.WriteAhead("adopted Pod")
				seen = h.widget().Status.PodName

				return reconcilex.Observation{}, err
			}),
		}
		ctl := newWidgetController(widgetPhases(record))
		r := h.reconciler(ctl)

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, "adopted", seen)
		assert.Equal(t, 2, h.calls.get("status"))
	})
}

func TestReconcilerErrors(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// The old runner classified every *ConditionError as a control signal,
	// even one that wrapped a failed API call, so the failure was retried on
	// the condition's timer instead of the work queue's backoff.
	//
	// A phase now reports the reason on its condition with Fail and still
	// returns the error, so the queue backs off.
	t.Run("reports Fail on the condition and keeps backoff for the wrapped error", func(t *testing.T) {
		t.Parallel()

		apiErr := apierrors.NewServiceUnavailable("etcd is down")
		h := newHarness(t, newWidget("w", "busybox"))
		h.faults = interceptor.Funcs{
			Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
				return apiErr
			},
		}
		podReady := podReadyPhase()
		podReady.Handler = withAct(podReady.Handler, func(s *widgetPass) (reconcilex.Observation, error) {
			_, err := startPod(s)
			return reconcilex.Observation{}, reconcilex.Fail("PodCreateFailed", err)
		})
		ctl := newWidgetController([]*reconcilex.Phase[*widgetPass]{imageResolvedPhase(), podReady, outdatedPhase()})
		r := h.reconciler(ctl)

		res, err := reconcileWidget(t, r)
		require.ErrorIs(t, err, apiErr)
		assert.Zero(t, res)

		w := h.widget()
		pod := condition(t, w, condPodReady)
		assert.Equal(t, "PodCreateFailed", pod.Reason)
		assert.Contains(t, pod.Message, "etcd is down")
		assert.Equal(t, "PodCreateFailed", condition(t, w, condReady).Reason)
		assert.Equal(t, 1, h.calls.get("status"))
	})

	// ROOT CAUSE:
	//
	// When Act failed with Fail after Observe reported healthy, the runner
	// first set the condition True from the observation and then False from
	// the failure. Both were status changes, so each moved
	// LastTransitionTime to the pass time, and every retry of the same
	// failure wrote status again. Its watch event started the next pass at
	// once, around the error backoff.
	//
	// A Fail now replaces the observation instead of following it.
	t.Run("writes no status when Act fails again the same way", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"), runningPod("busybox"))
		podReady := podReadyPhase()
		podReady.Handler = withAct(podReady.Handler, func(*widgetPass) (reconcilex.Observation, error) {
			return reconcilex.Observation{}, reconcilex.Fail("SyncFailed", errors.New("sync Pod labels: connection refused"))
		})
		ctl := newWidgetController([]*reconcilex.Phase[*widgetPass]{imageResolvedPhase(), podReady, outdatedPhase()})
		r := h.reconciler(ctl)

		_, err := reconcileWidget(t, r)
		require.Error(t, err)
		require.Equal(t, 1, h.calls.get("status"))
		require.Equal(t, "SyncFailed", condition(t, h.widget(), condPodReady).Reason)

		h.clock.SetTime(h.clock.Now().Add(time.Minute))

		_, err = reconcileWidget(t, r)
		require.Error(t, err)
		assert.Equal(t, 1, h.calls.get("status"), "the same failure changes no status")
	})

	t.Run("ends the pass at a plain error and keeps Ready from turning True", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"), runningPod("busybox"))
		r := h.reconciler(newWidgetController(widgetPhases()))
		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		require.Equal(t, metav1.ConditionTrue, condition(t, h.widget(), condReady).Status)

		// Outdated fails to observe, and a later housekeeping phase records
		// whether it ran.
		laterRan := false
		outdated := outdatedPhase()
		outdated.Handler = withObserve(outdated.Handler, func(*widgetPass) (reconcilex.Observation, error) {
			return reconcilex.Observation{}, errors.New("supervisor did not answer")
		})
		later := &reconcilex.Phase[*widgetPass]{
			Name: "Later",
			Handler: reconcilex.ActFunc[*widgetPass](func(*widgetPass) (reconcilex.Observation, error) {
				laterRan = true
				return reconcilex.Observation{}, nil
			}),
		}
		failing := h.reconciler(newWidgetController([]*reconcilex.Phase[*widgetPass]{imageResolvedPhase(), podReadyPhase(), outdated, later}))

		_, err = reconcileWidget(t, failing)
		require.ErrorContains(t, err, "phase Outdated: supervisor did not answer")
		assert.False(t, laterRan)

		ready := condition(t, h.widget(), condReady)
		assert.Equal(t, metav1.ConditionUnknown, ready.Status)
		assert.Equal(t, reconcilex.ReasonReconcileError, ready.Reason)
	})

	// ROOT CAUSE:
	//
	// PatchObject ran mutate on the in-memory object before it sent the
	// patch, and kept that change when the patch failed with an error other
	// than a conflict, such as a 500 or an admission denial. The status write
	// at the end of the pass then found a metadata change in memory and
	// failed with "metadata or spec changed in memory", so neither
	// Ready=ReconcileError nor the conditions of earlier phases were recorded.
	//
	// PatchObject now changes the in-memory object only after the patch
	// succeeds, so the pass still writes status after a failed patch.
	t.Run("writes status after a failed PatchObject", func(t *testing.T) {
		t.Parallel()

		patchErr := apierrors.NewForbidden(widgetsResource, "w", errors.New("denied by admission"))
		h := newHarness(t, newWidget("w", "busybox"), runningPod("busybox"))
		h.faults = interceptor.Funcs{
			Patch: func(context.Context, client.WithWatch, client.Object, client.Patch, ...client.PatchOption) error {
				return patchErr
			},
		}
		label := &reconcilex.Phase[*widgetPass]{
			Name: phaseLabel,
			Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
				return reconcilex.Observation{}, s.PatchObject(func(w *Widget) { w.Labels = map[string]string{"a": "b"} })
			}),
		}
		r := h.reconciler(newWidgetController(widgetPhases(label)))

		_, err := reconcileWidget(t, r)
		require.ErrorIs(t, err, patchErr)
		assert.NotContains(t, err.Error(), "changed in memory")
		assert.Equal(t, 1, h.calls.get("status"))

		w := h.widget()
		assert.Empty(t, w.Labels)
		assert.Equal(t, reasonResolved, condition(t, w, condImageResolved).Reason)
		assert.Equal(t, reasonPodRunning, condition(t, w, condPodReady).Reason)
		assert.Equal(t, reasonUpToDate, condition(t, w, condOutdated).Reason)

		ready := condition(t, w, condReady)
		assert.Equal(t, metav1.ConditionUnknown, ready.Status)
		assert.Equal(t, reconcilex.ReasonReconcileError, ready.Reason)
	})

	// ROOT CAUSE:
	//
	// An Act that records its owned condition and writes it ahead, then
	// fails, returned the zero Observation. runPhase then reported the
	// Observe result from before the record, so the end of the pass replaced
	// the written-ahead condition with a stale one.
	//
	// A zero Observation now keeps a condition that Act set itself.
	t.Run("keeps a condition that Act wrote ahead when Act then fails", func(t *testing.T) {
		t.Parallel()

		createErr := apierrors.NewServiceUnavailable("etcd is down")
		h := newHarness(t, newWidget("w", "busybox"))
		h.faults = interceptor.Funcs{
			Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
				return createErr
			},
		}
		podReady := podReadyPhase()
		podReady.Handler = withAct(podReady.Handler, func(s *widgetPass) (reconcilex.Observation, error) {
			meta.SetStatusCondition(&s.Object().Status.Conditions, metav1.Condition{
				Type:    condPodReady,
				Status:  metav1.ConditionUnknown,
				Reason:  "PodScheduled",
				Message: "Pod is recorded before it is created",
			})

			err := s.WriteAhead("scheduled Pod")
			if err != nil {
				return reconcilex.Observation{}, err
			}

			_, err = startPod(s)

			return reconcilex.Observation{}, err
		})
		ctl := newWidgetController([]*reconcilex.Phase[*widgetPass]{imageResolvedPhase(), podReady, outdatedPhase()})
		r := h.reconciler(ctl)

		_, err := reconcileWidget(t, r)
		require.ErrorIs(t, err, createErr)
		assert.Equal(t, "PodScheduled", condition(t, h.widget(), condPodReady).Reason)
	})

	t.Run("rejects an Observe step that returns no observation", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"))
		image := imageResolvedPhase()
		image.Handler = withObserve(image.Handler, func(*widgetPass) (reconcilex.Observation, error) { return reconcilex.Observation{}, nil })
		ctl := newWidgetController([]*reconcilex.Phase[*widgetPass]{image, podReadyPhase(), outdatedPhase()})
		r := h.reconciler(ctl)

		_, err := reconcileWidget(t, r)
		require.ErrorContains(t, err, "zero Observation")
	})

	// ROOT CAUSE:
	//
	// After a 409 on an optimistic status patch, a runner that retries from
	// the same snapshot sends a second patch that must conflict again.
	//
	// The runner now ends the pass without error or requeue. The watch event
	// of the competing write starts the next pass.
	t.Run("sends no second patch after a status conflict", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"))
		h.faults = interceptor.Funcs{
			SubResourcePatch: func(context.Context, client.Client, string, client.Object, client.Patch, ...client.SubResourcePatchOption) error {
				return apierrors.NewConflict(widgetsResource, "w", errors.New("stale"))
			},
		}
		recorder := events.NewFakeRecorder(4)
		announce := &reconcilex.Phase[*widgetPass]{
			Name: "Announce",
			Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
				s.Eventf(nil, corev1.EventTypeNormal, "Started", "Start", "Started Pod")
				return reconcilex.Observation{}, nil
			}),
		}
		ctl := newWidgetController(widgetPhases(announce))
		r := h.reconciler(ctl, reconcilex.WithEventRecorder(recorder))

		res, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Zero(t, res)
		assert.Equal(t, 1, h.calls.get("status"))
		assert.Empty(t, recorder.Events, "an Event must not describe an unrecorded decision")
	})

	// ROOT CAUSE:
	//
	// isOnlyConflict called errors.As before it looked for a joined error,
	// and errors.As walks into joined errors. A phase error that joined an
	// object patch conflict with an independent failure counted as only a
	// conflict, so the pass ended with no error and the failure lost its
	// backoff.
	//
	// A joined error is now never only a conflict.
	t.Run("returns a failure joined to an object patch conflict", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"))
		h.faults = interceptor.Funcs{
			Patch: func(context.Context, client.WithWatch, client.Object, client.Patch, ...client.PatchOption) error {
				return apierrors.NewConflict(widgetsResource, "w", errors.New("stale"))
			},
		}
		failure := errors.New("delete Service: connection refused")
		joinedLabel := &reconcilex.Phase[*widgetPass]{
			Name: "JoinedLabel",
			Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
				err := s.PatchObject(func(w *Widget) { w.Labels = map[string]string{"a": "b"} })
				return reconcilex.Observation{}, errors.Join(err, failure)
			}),
		}
		ctl := newWidgetController(widgetPhases(joinedLabel))
		r := h.reconciler(ctl)

		_, err := reconcileWidget(t, r)
		require.ErrorIs(t, err, failure)
	})

	// ROOT CAUSE:
	//
	// The test checked only that one matching Event was recorded after the
	// pass, so emitting the Events before the status write passed it too.
	//
	// The recorder now reads the Widget when the Event is emitted, and the
	// test checks that the status the pass wrote was already there.
	t.Run("emits queued Events after the status write", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"))
		recorder := &statusAtEvent{h: h}
		announce := &reconcilex.Phase[*widgetPass]{
			Name: "Announce",
			Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
				s.Eventf(nil, corev1.EventTypeNormal, "Started", "Start", "Started Pod %s", "w")
				return reconcilex.Observation{}, nil
			}),
		}
		ctl := newWidgetController(widgetPhases(announce))
		r := h.reconciler(ctl, reconcilex.WithEventRecorder(recorder))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		require.Equal(t, []string{"Started Pod w"}, recorder.notes)
		assert.Equal(t, []string{"w"}, recorder.podNames, "the status write came before the Event")
	})
}

func TestReconcilerStaleReads(t *testing.T) {
	t.Parallel()

	t.Run("skips a pass over a cached object older than its own write", func(t *testing.T) {
		t.Parallel()

		var stale *Widget

		h := newHarness(t, newWidget("w", "busybox"))
		h.faults = interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if w, ok := obj.(*Widget); ok && stale != nil {
					*w = *stale.DeepCopyObject().(*Widget)
					return nil
				}

				return c.Get(ctx, key, obj, opts...)
			},
		}
		r := h.reconciler(newWidgetController(widgetPhases()))

		// The first pass creates the Pod and writes status.
		before := h.widget()
		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		// The cache returns the Widget from before that write: the pass
		// ends after reading it.
		stale = before
		writes, gets := h.calls.writes(), h.calls.get("get")
		_, err = reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, writes, h.calls.writes(), "the pass over the stale copy writes nothing")
		assert.Equal(t, gets+1, h.calls.get("get"), "the pass reads only the Widget")

		// The cache catches up: the pass runs the phases again.
		stale = nil
		gets = h.calls.get("get")
		_, err = reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, gets+2, h.calls.get("get"), "the pass reads the Widget and its Pod")
	})

	t.Run("does not create a child twice while the cache lags its create", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"))
		h.faults = interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*corev1.Pod); ok {
					return apierrors.NewNotFound(schema.GroupResource{Resource: testPodsResource}, key.Name)
				}

				return c.Get(ctx, key, obj, opts...)
			},
		}
		r := h.reconciler(newWidgetController(widgetPhases()))

		for range 3 {
			_, err := reconcileWidget(t, r)
			require.NoError(t, err)
		}

		assert.Equal(t, 1, h.calls.get("create"))
		assert.Equal(t, 2, h.calls.get("live-get"), "each later pass confirms the create the cache lags")
		assert.Equal(t, reasonPodPending, condition(t, h.widget(), condPodReady).Reason)
	})

	// ROOT CAUSE:
	//
	// A create expectation was dropped only when a pass read the key and
	// the cache showed the object. A child that someone else deleted before
	// any pass saw it in the cache never showed there, so Pass.Get kept
	// returning the created copy for the whole expectation timeout. The
	// passes the child's own watch events started could not see the delete,
	// and the stale-read guard skips the pass a lagging parent read starts,
	// so the controller kept waiting on a child that did not exist, and
	// nothing started a pass when the expectation expired.
	//
	// A pass after the creating one now confirms a create the cache does not
	// show with one uncached read: a child that is gone is forgotten, and a
	// child that exists is returned as the API server holds it.
	t.Run("forgets a created child that was deleted before the cache showed it", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"))
		r := h.reconciler(newWidgetController(widgetPhases()))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		require.Equal(t, 1, h.calls.get("create"))

		pod := new(corev1.Pod)
		require.NoError(t, h.client.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "w"}, pod))
		require.NoError(t, h.client.Delete(context.Background(), pod))

		_, err = reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, 2, h.calls.get("create"), "the deleted child is created again")
		assert.Equal(t, 1, h.calls.get("live-get"), "one uncached read confirms the unconfirmed create")

		_, err = reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, 2, h.calls.get("create"))
		assert.Equal(t, 1, h.calls.get("live-get"), "a pass reads the cache once it shows the child")
	})

	// ROOT CAUSE:
	//
	// GetLive dropped the expectation of a child it found, as if the API
	// server answer also meant the cache had caught up. A later cached read
	// that the cache still lagged then reported the child absent, and the
	// phase created it a second time.
	//
	// GetLive now keeps a create expectation and records the live copy in
	// it; only a child the API server does not have is forgotten.
	t.Run("keeps a create expectation after an uncached read finds the child", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"))
		h.faults = interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*corev1.Pod); ok {
					return apierrors.NewNotFound(schema.GroupResource{Resource: testPodsResource}, key.Name)
				}

				return c.Get(ctx, key, obj, opts...)
			},
		}
		confirm := &reconcilex.Phase[*widgetPass]{
			Name: "Confirm",
			Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
				_, err := s.GetLive[corev1.Pod](s.Key())
				return reconcilex.Observation{}, err
			}),
		}
		ctl := newWidgetController(widgetPhases(confirm))
		r := h.reconciler(ctl)

		for range 3 {
			_, err := reconcileWidget(t, r)
			require.NoError(t, err)
		}

		assert.Equal(t, 1, h.calls.get("create"))
	})

	t.Run("trusts the cache again once an expectation expires", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"))
		h.faults = interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*corev1.Pod); ok {
					return apierrors.NewNotFound(schema.GroupResource{Resource: testPodsResource}, key.Name)
				}

				return c.Get(ctx, key, obj, opts...)
			},
		}
		r := h.reconciler(newWidgetController(widgetPhases()))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		h.clock.SetTime(h.clock.Now().Add(6 * time.Minute))

		_, err = reconcileWidget(t, r)
		require.ErrorContains(t, err, "already exists")
		assert.Equal(t, 2, h.calls.get("create"))
	})

	// ROOT CAUSE:
	//
	// An expectation was dropped only when a pass read its key again. A
	// child whose parent was deleted before the cache showed it was never
	// read again, so its expectation, with a deep copy of the child, stayed
	// in memory past its timeout for as long as the controller ran.
	//
	// Recording an expectation now drops every expired one.
	t.Run("drops expired expectations no pass reads again", func(t *testing.T) {
		t.Parallel()

		cache := new(staleCache)
		h := newHarness(t, newWidget("a", "busybox"), newWidget("w", "busybox"))
		h.faults = cache.funcs()
		r := h.reconciler(newWidgetController(widgetPhases()))

		cache.freeze(t, h.client)

		_, err := r.Reconcile(context.Background(), reconcileRequest("a"))
		require.NoError(t, err)
		require.Equal(t, 1, reconcilex.PendingExpectations(r))

		require.NoError(t, h.client.Delete(context.Background(), newWidget("a", "busybox")))
		h.clock.SetTime(h.clock.Now().Add(6 * time.Minute))

		_, err = reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, 1, reconcilex.PendingExpectations(r), "only the create of w is expected")
	})

	t.Run("does not delete a child twice while the cache lags its delete", func(t *testing.T) {
		t.Parallel()

		cachedPod := runningPod("old")
		cachedPod.UID = "pod-uid"
		h := newHarness(t, newWidget("w", "busybox"), cachedPod.DeepCopy())
		h.faults = interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if pod, ok := obj.(*corev1.Pod); ok {
					cachedPod.DeepCopyInto(pod)
					return nil
				}

				return c.Get(ctx, key, obj, opts...)
			},
		}

		var terminating []bool

		replace := &reconcilex.Phase[*widgetPass]{
			Name:  "Replace",
			Needs: []string{condImageResolved},
			Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
				terminating = append(terminating, s.pod.DeletionTimestamp != nil)
				return reconcilex.Observation{}, s.Delete(s.pod)
			}),
		}
		ctl := newWidgetController(widgetPhases(replace))
		r := h.reconciler(ctl)

		for range 3 {
			_, err := reconcileWidget(t, r)
			require.NoError(t, err)
		}

		assert.Equal(t, 1, h.calls.get("delete"))
		assert.Equal(t, []bool{false, true, true}, terminating)
	})
}

func TestReconcilerFinalizer(t *testing.T) {
	t.Parallel()

	const finalizer = "example.com/cleanup"

	// withFinalizer is the widget Controller with a cleanup that clears
	// status.podName and reports done when *done is true.
	withFinalizer := func(done *bool) *reconcilex.Controller[*Widget, *widgetPass] {
		return newWidgetController(widgetPhases(), reconcilex.WithFinalizer(finalizer, func(p *reconcilex.Pass[*Widget]) (bool, error) {
			p.Object().Status.PodName = ""
			return *done, nil
		}))
	}

	t.Run("adds the finalizer before the phases run", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"))
		done := false
		r := h.reconciler(withFinalizer(&done))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		w := h.widget()
		assert.True(t, controllerutil.ContainsFinalizer(w, finalizer))
		assert.Equal(t, "w", w.Status.PodName)
	})

	// ROOT CAUSE:
	//
	// reconcileLive treated a NotFound from the finalizer patch as a pass
	// error. An object deleted right after it was created, before the cache
	// showed the deletion, ended its first pass in a reconcile error and a
	// backoff retry, and the status write reported "metadata or spec changed
	// in memory" because the finalizer was already added to the in-memory copy.
	//
	// A NotFound there now ends the pass: the object is gone, so there is
	// nothing to finalize or report.
	t.Run("ends the pass without an error when the object is gone before the finalizer is added", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"))
		h.faults = interceptor.Funcs{
			Patch: func(_ context.Context, _ client.WithWatch, obj client.Object, _ client.Patch, _ ...client.PatchOption) error {
				return apierrors.NewNotFound(widgetsResource, obj.GetName())
			},
		}
		done := false
		r := h.reconciler(withFinalizer(&done))

		res, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Zero(t, res)
		assert.Zero(t, h.calls.get("create"), "the phases do not run for a deleted object")
		assert.Zero(t, h.calls.get("status"), "a deleted object gets no status write")
	})

	t.Run("keeps the finalizer until Finalize reports done", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"))
		done := false
		r := h.reconciler(withFinalizer(&done))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		require.NoError(t, h.client.Delete(context.Background(), h.widget()))

		_, err = reconcileWidget(t, r)
		require.NoError(t, err)

		w := h.widget()
		assert.True(t, controllerutil.ContainsFinalizer(w, finalizer))
		assert.Empty(t, w.Status.PodName)

		done = true
		_, err = reconcileWidget(t, r)
		require.NoError(t, err)

		err = h.client.Get(context.Background(), client.ObjectKeyFromObject(w), &Widget{})
		assert.True(t, apierrors.IsNotFound(err))
	})

	// ROOT CAUSE:
	//
	// A Finalize step that patched the object with PatchObject and lost the
	// optimistic lock returned the conflict to reconcileDeletion, which still
	// wrote status. PatchObject had already changed metadata in memory, so
	// the write failed with "metadata or spec changed in memory" and the pass
	// went to backoff. The live path ends such a pass quietly.
	//
	// Deletion now ends a pass that conflicted the same way.
	t.Run("ends a deleting pass quietly when Finalize loses an object patch", func(t *testing.T) {
		t.Parallel()

		w := newWidget("w", "busybox")
		w.Finalizers = []string{finalizer}
		statusWrites := 0
		h := newHarness(t, w)
		h.faults = interceptor.Funcs{
			Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
				if obj.GetLabels()["fence"] == "closed" {
					return apierrors.NewConflict(widgetsResource, obj.GetName(), errors.New("stale"))
				}

				return c.Patch(ctx, obj, patch, opts...)
			},
			SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				statusWrites++
				return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
			},
		}
		ctl := newWidgetController(widgetPhases(), reconcilex.WithFinalizer(finalizer, func(p *reconcilex.Pass[*Widget]) (bool, error) {
			p.Object().Status.PodName = "closing"

			err := p.PatchObject(func(w *Widget) { w.SetLabels(map[string]string{"fence": "closed"}) })

			return false, err
		}))
		r := h.reconciler(ctl)
		require.NoError(t, h.client.Delete(context.Background(), h.widget()))

		result, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Zero(t, result.RequeueAfter)
		assert.Zero(t, statusWrites, "the competing write starts the next pass")
	})

	t.Run("reports deletion without holding a finalizer", func(t *testing.T) {
		t.Parallel()

		w := newWidget("w", "busybox")
		w.Finalizers = []string{"example.com/foreign"}
		h := newHarness(t, w)
		ctl := newWidgetController(widgetPhases(), reconcilex.WithObserveDeletion(func(p *reconcilex.Pass[*Widget]) error {
			p.Object().Status.PodName = "deleting"
			return nil
		}))
		r := h.reconciler(ctl)

		require.NoError(t, h.client.Delete(context.Background(), h.widget()))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, "deleting", h.widget().Status.PodName)
		assert.Equal(t, []string{"example.com/foreign"}, h.widget().Finalizers, "the runner adds no finalizer while deleting")
	})
}

func TestReconcilerUndeclaredConditions(t *testing.T) {
	t.Parallel()

	const (
		condDegraded        = "Degraded"
		condDeletionBlocked = "DeletionBlocked"
	)

	withStale := func(types ...string) *Widget {
		w := newWidget("w", "busybox")
		for _, condType := range types {
			w.Status.Conditions = append(w.Status.Conditions, metav1.Condition{
				Type:               condType,
				Status:             metav1.ConditionFalse,
				Reason:             "AsExpected",
				LastTransitionTime: metav1.Now(),
			})
		}

		return w
	}

	// ROOT CAUSE:
	//
	// The runner wrote back every condition it found on the object. A
	// condition that an older controller version set, such as a Workspace's
	// Degraded=False from before the condition set changed, stayed in status
	// forever although nothing declares or updates it.
	//
	// The runner now removes every condition that is neither Ready, a
	// declared type, nor a retained type when it writes status.
	t.Run("removes a condition the condition set does not declare", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, withStale(condDegraded), runningPod("busybox"))
		r := h.reconciler(newWidgetController(widgetPhases()))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		w := h.widget()
		assert.Nil(t, meta.FindStatusCondition(w.Status.Conditions, condDegraded))
		assert.Equal(t, metav1.ConditionTrue, condition(t, w, condReady).Status)

		writes := h.calls.writes()
		_, err = reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, writes, h.calls.writes(), "a pass after the cleanup writes nothing")
	})

	t.Run("keeps a retained condition that no phase owns", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, withStale(condDegraded, condDeletionBlocked), runningPod("busybox"))
		conditions := widgetConditions()
		conditions.Retained = []string{condDeletionBlocked}
		r := h.reconciler(reconcilex.NewController(conditions, widgetConditionsOf, newWidgetPass, widgetPhases()))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)

		w := h.widget()
		assert.Nil(t, meta.FindStatusCondition(w.Status.Conditions, condDegraded))
		assert.Equal(t, metav1.ConditionFalse, condition(t, w, condDeletionBlocked).Status)
	})

	t.Run("removes an undeclared condition while the object is deleting", func(t *testing.T) {
		t.Parallel()

		const finalizer = "example.com/cleanup"

		w := withStale(condDegraded)
		w.Finalizers = []string{finalizer}
		h := newHarness(t, w)
		r := h.reconciler(newWidgetController(widgetPhases(),
			reconcilex.WithFinalizer(finalizer, func(*reconcilex.Pass[*Widget]) (bool, error) { return false, nil }),
		))
		require.NoError(t, h.client.Delete(context.Background(), h.widget()))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Nil(t, meta.FindStatusCondition(h.widget().Status.Conditions, condDegraded))
	})
}

// statusAtEvent records each Event with the status.podName the Widget "w"
// had on the fake API server when the Event was emitted.
type statusAtEvent struct {
	h        *harness
	notes    []string
	podNames []string
}

func (r *statusAtEvent) Eventf(_ runtime.Object, _ runtime.Object, _, _, _, note string, args ...any) {
	r.notes = append(r.notes, fmt.Sprintf(note, args...))
	r.podNames = append(r.podNames, r.h.widget().Status.PodName)
}

func TestReconcilerObserveWrites(t *testing.T) {
	t.Parallel()

	t.Run("fails a write from an Observe step", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"))
		podReady := podReadyPhase()
		podReady.Handler = steps(startPod, startPod, nil)
		r := h.reconciler(newWidgetController([]*reconcilex.Phase[*widgetPass]{imageResolvedPhase(), podReady, outdatedPhase()}))

		_, err := reconcileWidget(t, r)
		require.ErrorIs(t, err, reconcilex.ErrWriteInObserve)
		assert.Contains(t, err.Error(), condPodReady)
		assert.Zero(t, h.calls.get("create"))
	})

	t.Run("fails a write from a Blocked step", func(t *testing.T) {
		t.Parallel()

		var blockedErr error

		h := newHarness(t, newWidget("w", ""))
		podReady := podReadyPhase()
		podReady.Handler = steps(observePod, startPod, func(s *widgetPass, _ metav1.Condition) reconcilex.Observation {
			_, blockedErr = startPod(s)
			return reconcilex.Observation{}
		})
		r := h.reconciler(newWidgetController([]*reconcilex.Phase[*widgetPass]{imageResolvedPhase(), podReady, outdatedPhase()}))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		require.ErrorIs(t, blockedErr, reconcilex.ErrWriteInObserve)
		assert.Zero(t, h.calls.get("create"))
	})

	t.Run("lets the Act step of the same phase write", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"))
		r := h.reconciler(newWidgetController(widgetPhases()))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, 1, h.calls.get("create"))
	})
}

// reasonOverwritten is the reason a test phase sets on a condition it does
// not own.
const reasonOverwritten = "Overwritten"

func TestReconcilerConditionOwnership(t *testing.T) {
	t.Parallel()

	t.Run("fails a phase that sets a condition another phase owns", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"), runningPod("busybox"))
		podReady := podReadyPhase()
		podReady.Handler = steps(func(s *widgetPass) (reconcilex.Observation, error) {
			meta.SetStatusCondition(&s.Object().Status.Conditions, metav1.Condition{
				Type:   condImageResolved,
				Status: metav1.ConditionFalse,
				Reason: reasonOverwritten,
			})

			return observePod(s)
		}, nil, nil)
		r := h.reconciler(newWidgetController([]*reconcilex.Phase[*widgetPass]{imageResolvedPhase(), podReady, outdatedPhase()}))

		_, err := reconcileWidget(t, r)
		require.ErrorIs(t, err, reconcilex.ErrConditionNotOwned)
		assert.Contains(t, err.Error(), condImageResolved)
		assert.NotEqual(t, reasonOverwritten, condition(t, h.widget(), condImageResolved).Reason, "the changed condition reached status")
	})

	// ROOT CAUSE:
	//
	// The ownership check ran only after the whole phase. An Observe step
	// that set a need of its own phase to healthy let Act run and write
	// before the check failed the phase.
	//
	// The check now also runs after Observe, before the needs are read.
	t.Run("does not run Act after Observe changes a need it does not own", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"), runningPod("busybox"))
		unresolved := &reconcilex.Phase[*widgetPass]{
			Owns: condImageResolved,
			Handler: reconcilex.ObserveFunc[*widgetPass](func(*widgetPass) (reconcilex.Observation, error) {
				return reconcilex.Unhealthy("NoImage", "No image"), nil
			}),
		}
		acted := false
		podReady := podReadyPhase()
		podReady.Handler = steps(func(s *widgetPass) (reconcilex.Observation, error) {
			meta.SetStatusCondition(&s.Object().Status.Conditions, metav1.Condition{
				Type:               condImageResolved,
				Status:             metav1.ConditionTrue,
				ObservedGeneration: s.Object().Generation,
				Reason:             "Forged",
			})

			return observePod(s)
		}, func(*widgetPass) (reconcilex.Observation, error) {
			acted = true

			return reconcilex.Observation{}, nil
		}, nil)
		r := h.reconciler(newWidgetController([]*reconcilex.Phase[*widgetPass]{unresolved, podReady, outdatedPhase()}))

		_, err := reconcileWidget(t, r)
		require.ErrorIs(t, err, reconcilex.ErrConditionNotOwned)
		assert.False(t, acted, "Act ran on a need that Observe forged")
		assert.Equal(t, "NoImage", condition(t, h.widget(), condImageResolved).Reason)
	})

	// ROOT CAUSE:
	//
	// The ownership check was skipped when the phase returned an error, so
	// a failing phase could change another phase's condition and the
	// status write at the end of the pass stored it.
	//
	// The check now runs whether or not the phase failed.
	t.Run("fails a failing phase that changed a condition it does not own", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"), runningPod("busybox"))
		podReady := podReadyPhase()
		podReady.Handler = steps(func(s *widgetPass) (reconcilex.Observation, error) {
			meta.SetStatusCondition(&s.Object().Status.Conditions, metav1.Condition{
				Type:   condImageResolved,
				Status: metav1.ConditionFalse,
				Reason: reasonOverwritten,
			})

			return reconcilex.Observation{}, errors.New("read Pod")
		}, nil, nil)
		r := h.reconciler(newWidgetController([]*reconcilex.Phase[*widgetPass]{imageResolvedPhase(), podReady, outdatedPhase()}))

		_, err := reconcileWidget(t, r)
		require.ErrorIs(t, err, reconcilex.ErrConditionNotOwned)
		assert.NotEqual(t, reasonOverwritten, condition(t, h.widget(), condImageResolved).Reason, "the changed condition reached status")
	})

	t.Run("fails a write ahead of a condition the phase does not own", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"), runningPod("busybox"))
		podReady := podReadyPhase()
		podReady.Handler = steps(observePod, func(s *widgetPass) (reconcilex.Observation, error) {
			meta.SetStatusCondition(&s.Object().Status.Conditions, metav1.Condition{
				Type:   condImageResolved,
				Status: metav1.ConditionFalse,
				Reason: reasonOverwritten,
			})

			return reconcilex.Observation{}, s.WriteAhead("test record")
		}, nil)
		r := h.reconciler(newWidgetController([]*reconcilex.Phase[*widgetPass]{imageResolvedPhase(), podReady, outdatedPhase()}))

		_, err := reconcileWidget(t, r)
		require.ErrorIs(t, err, reconcilex.ErrConditionNotOwned)
		assert.NotEqual(t, reasonOverwritten, condition(t, h.widget(), condImageResolved).Reason, "the changed condition reached status")
	})

	t.Run("lets a phase project Ready in memory", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"), runningPod("busybox"))
		podReady := podReadyPhase()
		podReady.Handler = steps(func(s *widgetPass) (reconcilex.Observation, error) {
			meta.SetStatusCondition(&s.Object().Status.Conditions, metav1.Condition{
				Type:   condReady,
				Status: metav1.ConditionFalse,
				Reason: "Projected",
			})

			return observePod(s)
		}, nil, nil)
		r := h.reconciler(newWidgetController([]*reconcilex.Phase[*widgetPass]{imageResolvedPhase(), podReady, outdatedPhase()}))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, metav1.ConditionTrue, condition(t, h.widget(), condReady).Status)
	})

	// ROOT CAUSE:
	//
	// A status write inside a phase replaces the object with the API
	// server's copy, whose condition times are whole seconds. The first
	// ownership check compared the times exactly and reported every
	// condition of the earlier phases as changed by the writing phase.
	//
	// The check now compares LastTransitionTime at second precision.
	t.Run("ignores the time rounding of a status write inside the phase", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"), runningPod("busybox"))
		h.clock.SetTime(time.Date(2026, 1, 2, 3, 4, 5, 600_000_000, time.UTC))

		podReady := podReadyPhase()
		podReady.Handler = steps(observePod, func(s *widgetPass) (reconcilex.Observation, error) {
			return reconcilex.Observation{}, s.WriteAhead("test record")
		}, nil)
		r := h.reconciler(newWidgetController([]*reconcilex.Phase[*widgetPass]{imageResolvedPhase(), podReady, outdatedPhase()}))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
	})
}

func TestReconcilerConcurrentPasses(t *testing.T) {
	t.Parallel()

	const count = 12

	scheme := widgetScheme(t)

	objects := make([]client.Object, 0, count)
	for i := range count {
		objects = append(objects, newWidget(fmt.Sprintf("w-%02d", i), "busybox"))
	}

	kubeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&Widget{}).
		WithObjects(objects...).
		Build()

	var passCount atomic.Int64

	hook := &reconcilex.Hook{
		PassEnd: func(context.Context, reconcilex.PassInfo, reconcilex.PassResult) {
			passCount.Add(1)
		},
	}

	r, err := reconcilex.New(
		"widget",
		reconcilex.NewKube(kubeClient, reconcilex.WithLiveReader(kubeClient), reconcilex.WithScheme(scheme)),
		newWidgetController(
			widgetPhases(),
			reconcilex.WithObservedGeneration(widgetObservedGeneration),
			reconcilex.WithFinalizer("example.com/widget", func(p *reconcilex.Pass[*Widget]) (bool, error) {
				pod, getErr := p.Get[corev1.Pod](p.Key())
				if getErr != nil {
					return false, getErr
				}

				if pod != nil {
					delErr := p.Delete(pod)
					if delErr != nil {
						return false, delErr
					}

					return false, nil
				}

				return true, nil
			}),
		),
		reconcilex.WithEventRecorder(events.NewFakeRecorder(64)),
		reconcilex.WithHooks(hook),
	)
	require.NoError(t, err)

	ctx := t.Context()

	var wg sync.WaitGroup

	errs := make(chan error, count)

	for i := range count {
		name := fmt.Sprintf("w-%02d", i)
		key := client.ObjectKey{Namespace: testNamespace, Name: name}

		wg.Go(func() {
			// Pass 1: add finalizer, create Pod, write status.
			_, recErr := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			if recErr != nil {
				errs <- fmt.Errorf("%s create pass: %w", name, recErr)
				return
			}

			// Mark Pod Running and re-reconcile to Ready=True.
			pod := new(corev1.Pod)

			getErr := kubeClient.Get(ctx, key, pod)
			if getErr != nil {
				errs <- fmt.Errorf("%s get pod: %w", name, getErr)
				return
			}

			pod.Status.Phase = corev1.PodRunning

			updErr := kubeClient.Status().Update(ctx, pod)
			if updErr != nil {
				errs <- fmt.Errorf("%s update pod status: %w", name, updErr)
				return
			}

			_, recErr = r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			if recErr != nil {
				errs <- fmt.Errorf("%s ready pass: %w", name, recErr)
				return
			}

			widget := new(Widget)

			getErr = kubeClient.Get(ctx, key, widget)
			if getErr != nil {
				errs <- fmt.Errorf("%s get widget: %w", name, getErr)
				return
			}

			ready := meta.FindStatusCondition(widget.Status.Conditions, condReady)
			if ready == nil || ready.Status != metav1.ConditionTrue {
				errs <- fmt.Errorf("%s expected Ready=True, got %+v", name, ready)
				return
			}

			// Delete and finalize concurrently.
			delErr := kubeClient.Delete(ctx, widget)
			if delErr != nil {
				errs <- fmt.Errorf("%s delete widget: %w", name, delErr)
				return
			}

			for range 3 {
				_, recErr = r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
				if recErr != nil {
					errs <- fmt.Errorf("%s delete pass: %w", name, recErr)
					return
				}
			}

			getErr = kubeClient.Get(ctx, key, new(Widget))
			if !apierrors.IsNotFound(getErr) {
				errs <- fmt.Errorf("%s expected widget deleted, got err=%w", name, getErr)
			}
		})
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		require.NoError(t, err)
	}

	assert.GreaterOrEqual(t, passCount.Load(), int64(count*4))
}
