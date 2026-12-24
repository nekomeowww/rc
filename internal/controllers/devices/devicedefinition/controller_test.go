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

package devicedefinitionctrl

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
)

func sampleDefinition(name string) *devicesv1alpha1.DeviceDefinition {
	return &devicesv1alpha1.DeviceDefinition{
		Name:       name,
		Generation: 1,
		Spec: devicesv1alpha1.DeviceDefinitionSpec{
			Platform: devicesv1alpha1.DevicePlatformAppleiOS,
			Driver: devicedef.DriverConfig{
				X86Sim: &devicedef.X86SimDriverConfig{
					Fidelity:    devicedef.FidelityFast,
					DisplayPort: 7380,
					NonRoot:     ptr.To(true),
				},
			},
			Model: "iphone-duo",
			Image: "registry.example.com/rc/x86sim:0.13.1",
			Endpoints: []devicedef.EndpointSpec{
				{
					Name:      "stream",
					Protocol:  devicedef.EndpointProtocolStream,
					Transport: devicedef.EndpointTransportWebSocket,
					Port:      7380,
				},
			},
		},
	}
}

type harness struct {
	counter *k8stest.CallCounter
	r       *DeviceDefinitionReconciler
	get     func(name string) *devicesv1alpha1.DeviceDefinition
}

func newHarness(t *testing.T, defs ...*devicesv1alpha1.DeviceDefinition) *harness {
	t.Helper()

	base := k8stest.NewFakeClient(t)
	for _, def := range defs {
		require.NoError(t, base.Create(context.Background(), def))
	}

	h := &harness{
		counter: k8stest.NewCallCounter(),
	}
	h.r = &DeviceDefinitionReconciler{
		Client: h.counter.Wrap(base),
		Scheme: base.Scheme(),
	}
	h.get = func(name string) *devicesv1alpha1.DeviceDefinition {
		var def devicesv1alpha1.DeviceDefinition
		require.NoError(t, base.Get(context.Background(), types.NamespacedName{Name: name}, &def))

		return &def
	}

	return h
}

func (h *harness) reconcile(t *testing.T, name string) ctrl.Result {
	t.Helper()

	res, err := h.r.Reconcile(context.Background(), ctrl.Request{Name: name})
	require.NoError(t, err)

	return res
}

func TestDeviceDefinitionReconciler(t *testing.T) {
	t.Parallel()

	t.Run("accepts a valid DeviceDefinition and derives Ready", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, sampleDefinition("valid"))

		res := h.reconcile(t, "valid")
		assert.Zero(t, res.RequeueAfter)

		def := h.get("valid")
		assert.Equal(t, int64(1), def.Status.ObservedGeneration)

		accepted := meta.FindStatusCondition(def.Status.Conditions, devicesv1alpha1.DeviceDefinitionConditionAccepted)
		require.NotNil(t, accepted)
		assert.Equal(t, metav1.ConditionTrue, accepted.Status)
		assert.Equal(t, "Valid", accepted.Reason)

		ready := meta.FindStatusCondition(def.Status.Conditions, devicesv1alpha1.DeviceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionTrue, ready.Status)
		assert.Equal(t, "Valid", ready.Reason)
	})

	t.Run("rejects an invalid DeviceDefinition without an error or requeue", func(t *testing.T) {
		t.Parallel()

		def := sampleDefinition("invalid")
		def.Spec.Endpoints = append(def.Spec.Endpoints, devicedef.EndpointSpec{
			Name:      "internal-conflict",
			Protocol:  devicedef.EndpointProtocolCustom,
			Transport: devicedef.EndpointTransportGRPC,
			Port:      44774,
		})
		h := newHarness(t, def)

		res := h.reconcile(t, "invalid")
		assert.Zero(t, res.RequeueAfter)

		updated := h.get("invalid")
		assert.Equal(t, int64(1), updated.Status.ObservedGeneration)

		ready := meta.FindStatusCondition(updated.Status.Conditions, devicesv1alpha1.DeviceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, deviceobj.ReasonInvalidDriverConfig, ready.Reason)
		assert.Contains(t, ready.Message, "44774")
	})

	t.Run("ignores a missing DeviceDefinition", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t)

		res := h.reconcile(t, "does-not-exist")
		assert.Zero(t, res.RequeueAfter)
	})

	t.Run("costs one cached read and nothing else in steady state", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, sampleDefinition("steady"))
		h.reconcile(t, "steady")

		h.counter.Reset()

		res := h.reconcile(t, "steady")
		assert.Zero(t, res.RequeueAfter)
		assert.Equal(t, k8stest.CallCounts{Gets: 1}, h.counter.Snapshot())
	})
}

func TestDeviceDefinitionTable(t *testing.T) {
	t.Parallel()

	require.NoError(t, controller.Validate())
}
