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

package devicectrl

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"google.golang.org/protobuf/types/known/timestamppb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clocktesting "k8s.io/utils/clock/testing"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestDeviceReconcilerSteadyState(t *testing.T) {
	t.Parallel()

	t.Run("a Running Device makes no writes and no live reads", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 12, 18, 3, 0, 0, 0, time.UTC)
		dev := gvisorDevice("duo-steady")
		dev.Spec.Attachments = []devicesv1alpha1.DeviceWorkspaceAttachment{
			{
				WorkspaceName: "ws-steady",
				Alias:         "duo",
			},
		}
		lc := &fakeLifecycleClient{
			statusResp: &devicev1alpha1.GetStatusResponse{
				State:            devicev1alpha1.GuestState_GUEST_STATE_RUNNING,
				LastActivityTime: timestamppb.New(now),
			},
		}
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), sampleRuntimeDefinition("gvisor-a"), dev}, withLifecycle(lc), withClock(clocktesting.NewFakeClock(now)))
		runningDevice(t, h, dev.Name)

		// One more pass settles anything the boot passes left for the cache
		// to confirm.
		h.mustReconcile(dev.Name)
		before := h.device(dev.Name)
		h.cached.Reset()
		h.live.Reset()

		res := h.mustReconcile(dev.Name)

		// NOTICE: the guest lifecycle service cannot be watched, so a
		// Running Device polls it at the health interval.
		assert.Equal(t, healthPollInterval, res.RequeueAfter)
		assert.Equal(t, k8stest.CallCounts{}, h.live.Snapshot(), "no live reads in steady state")
		assert.Equal(t, k8stest.CallCounts{
			// Device, DeviceDefinition, runtime Pod by status name, internal
			// token Secret, state PVC, access token Secret, Service, and the
			// Workspace devices Secret.
			Gets: 8,
			// RuntimeDefinitions.
			Lists: 1,
		}, h.cached.Snapshot())
		assert.Equal(t, before.ResourceVersion, h.device(dev.Name).ResourceVersion, "status is unchanged")
	})
}

func TestRuntimeDefinitionMapper(t *testing.T) {
	t.Parallel()

	recorded := func(name, ns, def string) *devicesv1alpha1.Device {
		dev := sampleDevice(name)
		dev.Namespace = ns
		if def != "" {
			dev.Status.Runtime = &runtimedef.ResolvedRuntime{
				Definition: &runtimedef.AppliedDefinition{
					Name: def,
				},
			}
		}

		return dev
	}

	newReader := func(t *testing.T, devs ...client.Object) client.Reader {
		t.Helper()

		return k8stest.NewFakeClientBuilder(t, devs...).
			WithStatusSubresource().
			WithIndex(new(devicesv1alpha1.Device), runtimeDefinitionIndex.Field, func(obj client.Object) []string {
				dev, _ := obj.(*devicesv1alpha1.Device)
				return runtimeDefinitionIndex.Extract(dev)
			}).
			Build()
	}

	names := func(reqs []ctrl.Request) []string {
		out := make([]string, 0, len(reqs))
		for _, req := range reqs {
			out = append(out, req.Namespace+"/"+req.Name)
		}

		return out
	}

	// devs returns fresh objects per subtest: the fake client builder
	// writes resourceVersion into the objects it is given.
	devs := func() []client.Object {
		return []client.Object{
			recorded("applied", "team-a", "rdef"),
			recorded("other", "team-b", "unrelated"),
			recorded("fresh", "team-b", ""),
			recorded("far", "team-c", "unrelated"),
		}
	}

	t.Run("enqueues recorded Devices and Devices in literal namespaces", func(t *testing.T) {
		t.Parallel()

		def := sampleRuntimeDefinition("rdef")
		def.Spec.Match.Namespaces = []string{
			"team-b",
		}

		reqs := runtimeDefinitionMapper(newReader(t, devs()...))(t.Context(), def)
		assert.ElementsMatch(t, []string{
			"team-a/applied",
			"team-b/other",
			"team-b/fresh",
		}, names(reqs))
	})

	t.Run("filters by glob namespaces", func(t *testing.T) {
		t.Parallel()

		def := sampleRuntimeDefinition("none")
		def.Spec.Match.Namespaces = []string{
			"team-[ac]",
		}

		reqs := runtimeDefinitionMapper(newReader(t, devs()...))(t.Context(), def)
		assert.ElementsMatch(t, []string{
			"team-a/applied",
			"team-c/far",
		}, names(reqs))
	})

	t.Run("enqueues every Device without a namespace selector", func(t *testing.T) {
		t.Parallel()

		reqs := runtimeDefinitionMapper(newReader(t, devs()...))(t.Context(), sampleRuntimeDefinition("none"))
		assert.Len(t, reqs, len(devs()))
	})
}

func TestRuntimeDefinitionChanged(t *testing.T) {
	t.Parallel()

	accepted := func(generation int64, status metav1.ConditionStatus) *configsv1alpha1.RuntimeDefinition {
		def := sampleRuntimeDefinition("rdef")
		def.Generation = generation
		def.Status.Conditions = []metav1.Condition{
			{
				Type:   configsv1alpha1.RuntimeDefinitionConditionAccepted,
				Status: status,
			},
		}

		return def
	}

	for _, tc := range []struct {
		name     string
		old, new *configsv1alpha1.RuntimeDefinition
		want     bool
	}{
		{
			name: "fires on a spec change",
			old:  accepted(1, metav1.ConditionTrue),
			new:  accepted(2, metav1.ConditionTrue),
			want: true,
		},
		{
			name: "fires on an Accepted change",
			old:  accepted(1, metav1.ConditionUnknown),
			new:  accepted(1, metav1.ConditionTrue),
			want: true,
		},
		{
			name: "ignores a resync",
			old:  accepted(1, metav1.ConditionTrue),
			new:  accepted(1, metav1.ConditionTrue),
			want: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, runtimeDefinitionChanged.Update(event.UpdateEvent{ObjectOld: tc.old, ObjectNew: tc.new}))
		})
	}
}
