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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const testRuntimeClass = "gvisor"

// sampleRuntimeDefinition returns an accepted RuntimeDefinition that matches
// testRuntimeClass.
func sampleRuntimeDefinition(name string) *configsv1alpha1.RuntimeDefinition {
	return k8stest.AcceptRuntimeDefinition(&configsv1alpha1.RuntimeDefinition{
		Name:       name,
		Generation: 1,
		Spec: configsv1alpha1.RuntimeDefinitionSpec{
			Match: configsv1alpha1.RuntimeDefinitionMatch{
				RuntimeClasses: []string{
					testRuntimeClass,
				},
			},
		},
	})
}

func gvisorDevice(name string) *devicesv1alpha1.Device {
	dev := sampleDevice(name)
	dev.Spec.RuntimeClassName = ptr.To(testRuntimeClass)

	return dev
}

// runningDevice boots dev to Phase Running with an idle guest.
func runningDevice(t *testing.T, h *harness, name string) *devicesv1alpha1.Device {
	t.Helper()

	h.mustReconcile(name)
	h.markPodReady(h.device(name).Status.RuntimePodName, "10.0.0.50")
	h.mustReconcile(name)

	dev := h.device(name)
	require.Equal(t, devicesv1alpha1.DevicePhaseRunning, dev.Status.Phase)

	return dev
}

// editRuntimeDefinition changes the Pod requirements of a RuntimeDefinition,
// which changes the plan fingerprint, and bumps its generation as the API
// server would.
func editRuntimeDefinition(t *testing.T, h *harness, name string, mutate func(*configsv1alpha1.RuntimeDefinition)) {
	t.Helper()

	var def configsv1alpha1.RuntimeDefinition
	require.NoError(t, h.base.Get(h.ctx, client.ObjectKey{Name: name}, &def))
	mutate(&def)
	def.Generation++
	require.NoError(t, h.base.Update(h.ctx, &def))
	// The RuntimeDefinition controller accepts the new generation.
	require.NoError(t, h.base.Status().Update(h.ctx, k8stest.AcceptRuntimeDefinition(&def)))
}

func disableHostUsers(def *configsv1alpha1.RuntimeDefinition) {
	def.Spec.Pod = &runtimedef.PodRequirements{
		HostUsers: ptr.To(false),
	}
}

func hasEvent(events []string, eventType, reason string) bool {
	prefix := eventType + " " + reason + " "

	for _, ev := range events {
		if strings.HasPrefix(ev, prefix) {
			return true
		}
	}

	return false
}

func TestDeviceReconcilerResolvedRuntime(t *testing.T) {
	t.Parallel()

	t.Run("records the Resolved Runtime when it creates the Pod", func(t *testing.T) {
		t.Parallel()

		dev := gvisorDevice("duo-rt-create")
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), sampleRuntimeDefinition("gvisor-a"), dev})

		h.mustReconcile(dev.Name)

		updated := h.device(dev.Name)
		require.NotNil(t, updated.Status.Runtime)
		require.NotNil(t, updated.Status.Runtime.Definition)
		assert.Equal(t, "gvisor-a", updated.Status.Runtime.Definition.Name)
		assert.Equal(t, int64(1), updated.Status.Runtime.Definition.Generation)
		assert.NotEmpty(t, updated.Status.Runtime.Fingerprint)
		assert.True(t, meta.IsStatusConditionTrue(updated.Status.Conditions, devicesv1alpha1.DeviceConditionRuntimeResolved))
		assert.True(t, hasEvent(h.drainEvents(), corev1.EventTypeNormal, "RuntimeResolved"))

		outdated := condition(updated, devicesv1alpha1.DeviceConditionOutdated)
		require.NotNil(t, outdated)
		assert.Equal(t, metav1.ConditionFalse, outdated.Status)
	})

	t.Run("records the GPU Feature a GPU Device requests", func(t *testing.T) {
		t.Parallel()

		dev := gvisorDevice("duo-rt-gpu")
		dev.Spec.GPU = &devicesv1alpha1.DeviceGPU{
			Count: 1,
		}
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), dev})

		h.mustReconcile(dev.Name)

		updated := h.device(dev.Name)
		require.NotNil(t, updated.Status.Runtime)
		assert.Equal(t, []runtimedef.EnabledFeature{
			{
				Name: runtimedef.FeatureGPU,
				Mode: "NVProxy",
			},
		}, updated.Status.Runtime.Features)
	})

	t.Run("fails a GPU Device whose RuntimeDefinition disables GPU", func(t *testing.T) {
		t.Parallel()

		def := sampleRuntimeDefinition("gvisor-no-gpu")
		def.Spec.Capabilities = &runtimedef.Capabilities{
			Resources: &runtimedef.ResourcesCapability{
				GPU: runtimedef.NewGPUCapabilityDisabled(),
			},
		}
		dev := gvisorDevice("duo-rt-no-gpu")
		dev.Spec.GPU = &devicesv1alpha1.DeviceGPU{
			Count: 1,
		}
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), def, dev})

		h.mustReconcile(dev.Name)

		updated := h.device(dev.Name)
		assert.Equal(t, devicesv1alpha1.DevicePhaseFailed, updated.Status.Phase)
		assert.Empty(t, updated.Status.RuntimePodName)

		resolved := condition(updated, devicesv1alpha1.DeviceConditionRuntimeResolved)
		require.NotNil(t, resolved)
		assert.Equal(t, runtimedefinition.ReasonIncompatibleCapabilities, resolved.Reason)
	})

	// Adopt: a Pod that has no recorded fingerprint, for example one created
	// before rc recorded status.runtime, is kept and its runtime recorded.
	t.Run("adopts a Pod without a recorded Resolved Runtime", func(t *testing.T) {
		t.Parallel()

		dev := gvisorDevice("duo-rt-adopt")
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), sampleRuntimeDefinition("gvisor-a"), dev})

		h.mustReconcile(dev.Name)
		podName := h.device(dev.Name).Status.RuntimePodName
		podUID := h.pod(podName).UID

		cleared := h.device(dev.Name)
		cleared.Status.Runtime = nil
		require.NoError(t, h.base.Status().Update(h.ctx, cleared))

		h.mustReconcile(dev.Name)

		updated := h.device(dev.Name)
		require.NotNil(t, updated.Status.Runtime)
		assert.Equal(t, "gvisor-a", updated.Status.Runtime.Definition.Name)
		assert.Equal(t, podUID, h.pod(podName).UID, "an adopted Pod is kept")
		assert.False(t, meta.IsStatusConditionTrue(updated.Status.Conditions, devicesv1alpha1.DeviceConditionOutdated))
	})

	t.Run("replaces an idle Outdated Pod under ReplaceWhenIdle", func(t *testing.T) {
		t.Parallel()

		dev := gvisorDevice("duo-rt-replace")
		lc := &fakeLifecycleClient{
			statusResp: &devicev1alpha1.GetStatusResponse{
				State:         devicev1alpha1.GuestState_GUEST_STATE_RUNNING,
				ActiveStreams: 1,
			},
		}
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), sampleRuntimeDefinition("gvisor-a"), dev}, withLifecycle(lc))
		running := runningDevice(t, h, dev.Name)
		recorded := running.Status.Runtime.Fingerprint

		editRuntimeDefinition(t, h, "gvisor-a", disableHostUsers)

		// A busy guest keeps its Pod and reports Outdated.
		h.mustReconcile(dev.Name)

		busy := h.device(dev.Name)
		outdated := condition(busy, devicesv1alpha1.DeviceConditionOutdated)
		require.NotNil(t, outdated)
		assert.Equal(t, metav1.ConditionTrue, outdated.Status)
		assert.Equal(t, deviceobj.ReasonRuntimeDefinitionAdvanced, outdated.Reason)
		assert.Equal(t, recorded, busy.Status.Runtime.Fingerprint, "an Outdated Pod keeps its recorded runtime")
		assert.True(t, meta.IsStatusConditionTrue(busy.Status.Conditions, devicesv1alpha1.DeviceConditionReady), "Outdated does not count toward Ready")
		h.pod(running.Status.RuntimePodName)

		// An idle guest gets its Pod replaced.
		lc.setStatus(&devicev1alpha1.GetStatusResponse{
			State: devicev1alpha1.GuestState_GUEST_STATE_RUNNING,
		})
		h.mustReconcile(dev.Name)

		err := h.base.Get(h.ctx, client.ObjectKey{Namespace: testNamespace, Name: running.Status.RuntimePodName}, new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "an idle Outdated Pod is deleted")

		h.mustReconcile(dev.Name)

		replaced := h.device(dev.Name)
		require.NotEmpty(t, replaced.Status.RuntimePodName)
		assert.NotEqual(t, recorded, replaced.Status.Runtime.Fingerprint)
		assert.Equal(t, int64(2), replaced.Status.Runtime.Definition.Generation)
		assert.False(t, ptr.Deref(h.pod(replaced.Status.RuntimePodName).Spec.HostUsers, true))
	})

	t.Run("keeps an Outdated Pod under Pin", func(t *testing.T) {
		t.Parallel()

		def := sampleRuntimeDefinition("gvisor-pin")
		def.Spec.UpdatePolicy = configsv1alpha1.RuntimeDefinitionUpdatePolicyPin
		dev := gvisorDevice("duo-rt-pin")
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), def, dev})
		running := runningDevice(t, h, dev.Name)

		editRuntimeDefinition(t, h, def.Name, disableHostUsers)
		h.mustReconcile(dev.Name)

		pinned := h.device(dev.Name)
		outdated := condition(pinned, devicesv1alpha1.DeviceConditionOutdated)
		require.NotNil(t, outdated)
		assert.Equal(t, metav1.ConditionTrue, outdated.Status)
		assert.Contains(t, outdated.Message, "Pin")
		assert.Equal(t, running.Status.Runtime.Fingerprint, pinned.Status.Runtime.Fingerprint)
		assert.Equal(t, running.Status.RuntimePodName, pinned.Status.RuntimePodName)
		h.pod(running.Status.RuntimePodName)
	})

	t.Run("holds a running Pod when resolution fails", func(t *testing.T) {
		t.Parallel()

		dev := gvisorDevice("duo-rt-hold")
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), sampleRuntimeDefinition("gvisor-a"), dev})
		running := runningDevice(t, h, dev.Name)

		// A second selecting definition at the same priority is a tie.
		require.NoError(t, h.base.Create(h.ctx, sampleRuntimeDefinition("gvisor-b")))
		h.mustReconcile(dev.Name)

		held := h.device(dev.Name)
		resolved := condition(held, devicesv1alpha1.DeviceConditionRuntimeResolved)
		require.NotNil(t, resolved)
		assert.Equal(t, metav1.ConditionFalse, resolved.Status)
		assert.Equal(t, runtimedefinition.ReasonDefinitionTie, resolved.Reason)
		assert.Equal(t, devicesv1alpha1.DevicePhaseRunning, held.Status.Phase, "Hold keeps the phase")
		assert.Equal(t, running.Status.Runtime, held.Status.Runtime, "Hold keeps the recorded runtime")
		assert.Equal(t, running.Status.RuntimePodName, held.Status.RuntimePodName)
		h.pod(running.Status.RuntimePodName)
	})

	t.Run("blocks a Device without a Pod when resolution fails", func(t *testing.T) {
		t.Parallel()

		dev := gvisorDevice("duo-rt-block")
		h := newHarness(t, []client.Object{
			sampleDeviceDefinition(),
			sampleRuntimeDefinition("gvisor-a"),
			sampleRuntimeDefinition("gvisor-b"),
			dev,
		})

		h.mustReconcile(dev.Name)

		blocked := h.device(dev.Name)
		assert.Equal(t, devicesv1alpha1.DevicePhaseFailed, blocked.Status.Phase)
		assert.Empty(t, blocked.Status.RuntimePodName)
		assert.Nil(t, blocked.Status.Runtime)

		var pods corev1.PodList
		require.NoError(t, h.base.List(h.ctx, &pods, client.InNamespace(testNamespace)))
		assert.Empty(t, pods.Items)

		ready := condition(blocked, devicesv1alpha1.DeviceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, runtimedefinition.ReasonDefinitionTie, ready.Reason)
	})

	t.Run("resolves fresh with a Warning when the recorded definition is deleted and no Pod exists", func(t *testing.T) {
		t.Parallel()

		dev := gvisorDevice("duo-rt-deleted")
		preferred := sampleRuntimeDefinition("gvisor-a")
		preferred.Spec.Priority = 10
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), preferred, sampleRuntimeDefinition("gvisor-z"), dev})

		h.mustReconcile(dev.Name)
		first := h.device(dev.Name)
		require.Equal(t, "gvisor-a", first.Status.Runtime.Definition.Name, "the higher priority definition applies")

		// NOTICE: this pass sees the created Pod in the cache, as an informer
		// would. Without it, the reconcilex create expectation would still
		// stand in for the Pod deleted below.
		h.mustReconcile(dev.Name)

		require.NoError(t, h.base.Delete(h.ctx, h.pod(first.Status.RuntimePodName)))
		require.NoError(t, h.base.Delete(h.ctx, sampleRuntimeDefinition("gvisor-a")))
		h.drainEvents()

		h.mustReconcile(dev.Name)

		updated := h.device(dev.Name)
		require.NotNil(t, updated.Status.Runtime)
		assert.Equal(t, "gvisor-z", updated.Status.Runtime.Definition.Name)
		assert.NotEmpty(t, updated.Status.RuntimePodName)
		assert.True(t, hasEvent(h.drainEvents(), corev1.EventTypeWarning, "RuntimeDefinitionDeleted"))
	})
}
