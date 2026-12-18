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

package devices

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
)

func TestDeviceDefinitionReconciler(t *testing.T) {
	t.Parallel()

	t.Run("marks valid DeviceDefinition Ready", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		def := sampleDeviceDefinition()
		fakeClient := k8stest.NewFakeClient(t, def)

		reconciler := &DeviceDefinitionReconciler{
			Client: fakeClient,
			Scheme: fakeClient.Scheme(),
		}

		res, err := reconciler.Reconcile(ctx, ctrl.Request{
			Name: def.Name,
		})
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		var updated devicesv1alpha1.DeviceDefinition
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Name: def.Name}, &updated))
		assert.Equal(t, def.Generation, updated.Status.ObservedGeneration)

		readyCond := meta.FindStatusCondition(updated.Status.Conditions, devicesv1alpha1.DeviceConditionReady)
		require.NotNil(t, readyCond)
		assert.Equal(t, metav1.ConditionTrue, readyCond.Status)
		assert.Equal(t, "Valid", readyCond.Reason)
	})

	t.Run("marks invalid DeviceDefinition NotReady without requeue error", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		def := sampleDeviceDefinition()
		def.Name = "invalid-def"
		def.Spec.Endpoints = append(def.Spec.Endpoints, devicedef.EndpointSpec{
			Name:      "internal-conflict",
			Protocol:  devicedef.EndpointProtocolCustom,
			Transport: devicedef.EndpointTransportGRPC,
			Port:      44774,
		})

		fakeClient := k8stest.NewFakeClient(t, def)
		reconciler := &DeviceDefinitionReconciler{
			Client: fakeClient,
			Scheme: fakeClient.Scheme(),
		}

		res, err := reconciler.Reconcile(ctx, ctrl.Request{
			Name: def.Name,
		})
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		var updated devicesv1alpha1.DeviceDefinition
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Name: def.Name}, &updated))
		assert.Equal(t, def.Generation, updated.Status.ObservedGeneration)

		readyCond := meta.FindStatusCondition(updated.Status.Conditions, devicesv1alpha1.DeviceConditionReady)
		require.NotNil(t, readyCond)
		assert.Equal(t, metav1.ConditionFalse, readyCond.Status)
		assert.Equal(t, deviceobj.ReasonInvalidDriverConfig, readyCond.Reason)
		assert.Contains(t, readyCond.Message, "44774")
	})

	t.Run("ignores missing DeviceDefinition", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		fakeClient := k8stest.NewFakeClient(t)
		reconciler := &DeviceDefinitionReconciler{
			Client: fakeClient,
			Scheme: fakeClient.Scheme(),
		}

		res, err := reconciler.Reconcile(ctx, ctrl.Request{
			Name: "does-not-exist",
		})
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)
	})
}
