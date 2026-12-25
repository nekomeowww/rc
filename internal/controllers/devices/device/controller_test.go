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
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestDeviceTable(t *testing.T) {
	t.Parallel()

	ctl, err := newController(new(DeviceReconciler))
	require.NoError(t, err)
	require.NoError(t, ctl.Validate())
}

func condition(dev *devicesv1alpha1.Device, condType string) *metav1.Condition {
	return meta.FindStatusCondition(dev.Status.Conditions, condType)
}

func TestDeviceReconcilerColdBoot(t *testing.T) {
	t.Parallel()

	t.Run("provisions Pod, PVC, Service, Secrets, and Workspace attachment while isolating internal port", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-1")
		dev.Spec.Attachments = []devicesv1alpha1.DeviceWorkspaceAttachment{
			{
				WorkspaceName: "ws-dev",
				Alias:         "primary-duo",
			},
		}
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), dev})

		h.mustReconcile(dev.Name)

		updated := h.device(dev.Name)
		assert.Equal(t, devicesv1alpha1.DevicePhaseProvisioning, updated.Status.Phase)
		assert.Equal(t, devicedef.DriverKindX86Sim, updated.Status.DriverKind)
		assert.Equal(t, deviceobj.DeviceServiceName(dev.Name), updated.Status.ServiceName)
		assert.Equal(t, deviceobj.DeviceTokenSecretName(dev.Name), updated.Status.AccessTokenSecretName)
		assert.Equal(t, deviceobj.DeviceStatePVCName(dev.Name), updated.Status.StateVolumeClaimName)
		assert.True(t, controllerutil.ContainsFinalizer(updated, deviceFinalizer))

		require.NotEmpty(t, updated.Status.Endpoints)

		for _, ep := range updated.Status.Endpoints {
			assert.NotEqual(t, int32(podmanifest.DefaultInternalLifecyclePort), ep.Port)
			assert.False(t, ep.Ready)
		}

		var svc corev1.Service
		require.NoError(t, h.base.Get(h.ctx, types.NamespacedName{Namespace: testNamespace, Name: deviceobj.DeviceServiceName(dev.Name)}, &svc))
		require.Len(t, svc.Spec.Ports, 2)

		for _, port := range svc.Spec.Ports {
			assert.NotEqual(t, int32(podmanifest.DefaultInternalLifecyclePort), port.Port)
		}

		var wsSecret corev1.Secret
		require.NoError(t, h.base.Get(h.ctx, types.NamespacedName{Namespace: testNamespace, Name: deviceobj.WorkspaceDevicesSecretName("ws-dev")}, &wsSecret))
		assert.NotEmpty(t, wsSecret.Data["token-primary-duo"])

		var manifest deviceobj.WorkspaceManifest
		require.NoError(t, json.Unmarshal(wsSecret.Data[deviceobj.WorkspaceDevicesManifestKey], &manifest))
		require.Len(t, manifest.Devices, 1)
		assert.Equal(t, "primary-duo", manifest.Devices[0].Alias)

		pod := h.pod(updated.Status.RuntimePodName)

		hasImageVol := false
		for _, vol := range pod.Spec.Volumes {
			if vol.Image != nil && vol.Image.Reference == "registry.example.com/apple/applesim:27.3" {
				hasImageVol = true
			}
		}

		assert.True(t, hasImageVol, "Pod should mount OCI ImageVolume asset")

		ready := condition(updated, devicesv1alpha1.DeviceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, reasonPodNotReady, ready.Reason)
	})

	t.Run("fails fast on cross-driver override", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-bad-driver")
		dev.Spec.DriverOverride = &devicedef.DriverConfig{
			Android: &devicedef.AndroidDriverConfig{
				ADBPort: 5555,
			},
		}
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), dev})

		h.mustReconcile(dev.Name)

		updated := h.device(dev.Name)
		assert.Equal(t, devicesv1alpha1.DevicePhaseFailed, updated.Status.Phase)

		resolved := condition(updated, devicesv1alpha1.DeviceConditionRuntimeResolved)
		require.NotNil(t, resolved)
		assert.Equal(t, metav1.ConditionFalse, resolved.Status)
		assert.Equal(t, deviceobj.ReasonDriverMismatch, resolved.Reason)

		ready := condition(updated, devicesv1alpha1.DeviceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, deviceobj.ReasonDriverMismatch, ready.Reason)
		assert.Empty(t, updated.Status.RuntimePodName, "a Device that cannot be planned gets no Pod")
	})

	t.Run("fails a Device whose DeviceDefinition does not exist", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-no-def")
		h := newHarness(t, []client.Object{dev})

		h.mustReconcile(dev.Name)

		updated := h.device(dev.Name)
		assert.Equal(t, devicesv1alpha1.DevicePhaseFailed, updated.Status.Phase)

		ready := condition(updated, devicesv1alpha1.DeviceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, deviceobj.ReasonDefinitionNotFound, ready.Reason)

		blocked := condition(updated, devicesv1alpha1.DeviceConditionRuntimeResolved)
		require.NotNil(t, blocked)
		assert.Equal(t, reconcilex.ReasonBlocked, blocked.Reason)
	})

	t.Run("preserves running Pod when DeviceDefinition is deleted", func(t *testing.T) {
		t.Parallel()

		def := sampleDeviceDefinition()
		dev := sampleDevice("duo-orphan-def")
		dev.Spec.Pod = &runtimedef.PodRequirements{
			HostUsers: ptr.To(false),
		}
		h := newHarness(t, []client.Object{def, dev})

		h.mustReconcile(dev.Name)
		podName := h.device(dev.Name).Status.RuntimePodName

		require.NoError(t, h.base.Delete(h.ctx, def))
		h.mustReconcile(dev.Name)

		updated := h.device(dev.Name)
		assert.NotEqual(t, devicesv1alpha1.DevicePhaseFailed, updated.Status.Phase)
		assert.Equal(t, podName, updated.Status.RuntimePodName)
		h.pod(podName)

		defCond := condition(updated, devicesv1alpha1.DeviceConditionDefinitionResolved)
		require.NotNil(t, defCond)
		assert.Equal(t, metav1.ConditionFalse, defCond.Status)
		assert.Equal(t, deviceobj.ReasonDefinitionNotFound, defCond.Reason)
	})

	// ROOT CAUSE:
	//
	// ensureSecretToken previously fell through to r.Create when an existing
	// Secret had an empty token key, failing with AlreadyExists on every
	// reconcile.
	//
	// The credentials phase now patches the existing Secret in place.
	t.Run("populates existing empty token Secret", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-empty-sec")
		emptySec := &corev1.Secret{
			Name:      deviceobj.DeviceTokenSecretName(dev.Name),
			Namespace: testNamespace,
			Type:      corev1.SecretTypeOpaque,
		}
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), dev, emptySec})

		h.mustReconcile(dev.Name)

		var updatedSec corev1.Secret
		require.NoError(t, h.base.Get(h.ctx, client.ObjectKeyFromObject(emptySec), &updatedSec))
		assert.NotEmpty(t, updatedSec.Data[deviceobj.DeviceTokenSecretKey])
		assert.True(t, metav1.IsControlledBy(&updatedSec, dev))
	})

	t.Run("refuses a token Secret controlled by another owner", func(t *testing.T) {
		t.Parallel()

		other := sampleDevice("duo-other")
		dev := sampleDevice("duo-foreign-sec")
		foreign := &corev1.Secret{
			Name:      deviceobj.DeviceTokenSecretName(dev.Name),
			Namespace: testNamespace,
			Data: map[string][]byte{
				deviceobj.DeviceTokenSecretKey: []byte("theirs"),
			},
		}
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), dev, other})
		require.NoError(t, controllerutil.SetControllerReference(other, foreign, h.base.Scheme()))
		require.NoError(t, h.base.Create(h.ctx, foreign))

		_, err := h.reconcile(dev.Name)
		require.ErrorContains(t, err, "controlled by")

		var kept corev1.Secret
		require.NoError(t, h.base.Get(h.ctx, client.ObjectKeyFromObject(foreign), &kept))
		assert.Equal(t, []byte("theirs"), kept.Data[deviceobj.DeviceTokenSecretKey])
	})

	t.Run("waits for a terminating state PVC without creating a Pod", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-pvc-term")
		pvc := &corev1.PersistentVolumeClaim{
			Name:       deviceobj.DeviceStatePVCName(dev.Name),
			Namespace:  testNamespace,
			Finalizers: []string{"kubernetes.io/pvc-protection"},
		}
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), dev})
		require.NoError(t, controllerutil.SetControllerReference(dev, pvc, h.base.Scheme()))
		require.NoError(t, h.base.Create(h.ctx, pvc))
		require.NoError(t, h.base.Delete(h.ctx, pvc))

		res := h.mustReconcile(dev.Name)
		assert.Zero(t, res.RequeueAfter, "the PVC deletion event wakes the next pass")

		updated := h.device(dev.Name)
		storage := condition(updated, devicesv1alpha1.DeviceConditionStorageReady)
		require.NotNil(t, storage)
		assert.Equal(t, reasonStorageTerminating, storage.Reason)
		assert.Empty(t, updated.Status.RuntimePodName)
	})
}

func TestDeviceReconcilerLifecycle(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// reconcileSuspended previously deleted the Pod and immediately marked
	// Phase=Suspended in the same pass, and never cleared SuspendedAt on
	// resume.
	//
	// Suspend now calls Stop, deletes the Pod, reports Suspending, and marks
	// Suspended only once the Pod is gone; it clears SuspendedAt when the
	// Device runs again. Since ADR 0017 the Pod deletion event, not a
	// 2-second poll, starts the pass that sees the Pod gone.
	t.Run("handles pause, resume, suspend, and resume clearing SuspendedAt", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 12, 18, 3, 0, 0, 0, time.UTC)
		dev := sampleDevice("duo-life")
		dev.Spec.IdleTimeout = &metav1.Duration{Duration: 10 * time.Minute}
		lc := &fakeLifecycleClient{
			statusResp: &devicev1alpha1.GetStatusResponse{
				State:            devicev1alpha1.GuestState_GUEST_STATE_RUNNING,
				LastActivityTime: timestamppb.New(now),
				ActiveStreams:    1,
			},
		}
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), dev}, withLifecycle(lc), withClock(clocktesting.NewFakeClock(now)))

		h.mustReconcile(dev.Name)
		h.markPodReady(h.device(dev.Name).Status.RuntimePodName, "10.0.0.42")

		// Paused calls the internal Pause RPC.
		h.updateSpec(dev.Name, func(d *devicesv1alpha1.Device) { d.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStatePaused })
		h.mustReconcile(dev.Name)
		assert.Equal(t, 1, lc.pauseCalls)
		assert.Equal(t, 1, lc.openCalls)
		assert.Equal(t, 1, lc.closeCalls)
		assert.NotEmpty(t, lc.lastAuthTok)

		paused := h.device(dev.Name)
		assert.Equal(t, devicesv1alpha1.DevicePhasePaused, paused.Status.Phase)
		assert.True(t, meta.IsStatusConditionTrue(paused.Status.Conditions, devicesv1alpha1.DeviceConditionReady), "a Paused Device is Ready")
		assert.False(t, meta.IsStatusConditionTrue(paused.Status.Conditions, devicesv1alpha1.DeviceConditionEndpointsReady))

		// Running again calls Resume.
		h.updateSpec(dev.Name, func(d *devicesv1alpha1.Device) { d.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStateRunning })
		h.mustReconcile(dev.Name)
		assert.Equal(t, 1, lc.resumeCalls)
		assert.Equal(t, 1, lc.statusCalls)
		assert.Equal(t, 2, lc.openCalls, "Resume and GetStatus share the same Pod connection")
		assert.Equal(t, 2, lc.closeCalls)

		// Suspended: Stop, delete the Pod, report Suspending.
		running := h.device(dev.Name)
		pvcName := running.Status.StateVolumeClaimName
		podName := running.Status.RuntimePodName

		h.updateSpec(dev.Name, func(d *devicesv1alpha1.Device) { d.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStateSuspended })

		res := h.mustReconcile(dev.Name)
		assert.Zero(t, res.RequeueAfter, "the Pod deletion event wakes the next pass")
		assert.Equal(t, 1, lc.stopCalls)

		suspending := h.device(dev.Name)
		assert.Equal(t, devicesv1alpha1.DevicePhaseSuspending, suspending.Status.Phase)
		assert.Nil(t, suspending.Status.SuspendedAt)

		err := h.base.Get(h.ctx, types.NamespacedName{Namespace: testNamespace, Name: podName}, new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "Pod should be deleted on Suspended")

		// The Pod is gone: Suspended, PVC kept.
		res = h.mustReconcile(dev.Name)
		assert.Zero(t, res.RequeueAfter)

		suspended := h.device(dev.Name)
		assert.Equal(t, devicesv1alpha1.DevicePhaseSuspended, suspended.Status.Phase)
		assert.Empty(t, suspended.Status.RuntimePodName)
		assert.Empty(t, suspended.Status.RuntimePodIP)
		assert.Empty(t, suspended.Status.Endpoints)
		assert.NotNil(t, suspended.Status.SuspendedAt)

		ready := condition(suspended, devicesv1alpha1.DeviceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, reasonSuspended, ready.Reason)

		require.NoError(t, h.base.Get(h.ctx, types.NamespacedName{Namespace: testNamespace, Name: pvcName}, new(corev1.PersistentVolumeClaim)))

		// Resume from Suspended clears SuspendedAt.
		h.updateSpec(dev.Name, func(d *devicesv1alpha1.Device) { d.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStateRunning })
		h.mustReconcile(dev.Name)

		resumed := h.device(dev.Name)
		assert.Equal(t, devicesv1alpha1.DevicePhaseProvisioning, resumed.Status.Phase)
		assert.Nil(t, resumed.Status.SuspendedAt)
		assert.Equal(t, pvcName, resumed.Status.StateVolumeClaimName)
	})

	// ROOT CAUSE:
	//
	// findActivePod previously returned terminal (PodFailed / PodSucceeded)
	// Pods, wedging a Device forever if its runtime Pod crashed.
	//
	// A terminal Pod is now deleted and replaced. Since ADR 0017 the
	// deletion event, not a 2-second poll, starts the replacing pass.
	t.Run("recycles terminal Device Pod instead of wedging", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-crash")
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), dev})

		h.mustReconcile(dev.Name)

		crashed := h.pod(h.device(dev.Name).Status.RuntimePodName)
		crashed.Status.Phase = corev1.PodFailed
		require.NoError(t, h.base.Status().Update(h.ctx, crashed))

		res := h.mustReconcile(dev.Name)
		assert.Zero(t, res.RequeueAfter)

		err := h.base.Get(h.ctx, client.ObjectKeyFromObject(crashed), new(corev1.Pod))
		assert.True(t, apierrors.IsNotFound(err), "terminal cold Pod should be deleted before replacement")

		h.mustReconcile(dev.Name)

		replacement := h.pod(deviceobj.DevicePodName(dev.Name))
		assert.NotEqual(t, corev1.PodFailed, replacement.Status.Phase)
	})

	// ROOT CAUSE:
	//
	// stepReconcileSuspended previously only awaited Pod deletion when it
	// found an active Pod. A Pod still held by a finalizer made the next
	// reconcile mark Phase=Suspended while the Pod was still terminating.
	//
	// A terminating Pod the Device controls now keeps the Device Suspending
	// until the Pod is gone.
	t.Run("keeps Device Suspending until terminating Pod with finalizer is gone", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-suspend-term")
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), dev})

		h.mustReconcile(dev.Name)
		podName := h.device(dev.Name).Status.RuntimePodName

		pod := h.pod(podName)
		pod.Finalizers = append(pod.Finalizers, "test.rc.ayaka.io/hold-pod")
		require.NoError(t, h.base.Update(h.ctx, pod))

		h.updateSpec(dev.Name, func(d *devicesv1alpha1.Device) { d.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStateSuspended })

		res := h.mustReconcile(dev.Name)
		assert.Zero(t, res.RequeueAfter)
		assert.False(t, h.pod(podName).DeletionTimestamp.IsZero(), "Pod should be terminating")

		res = h.mustReconcile(dev.Name)
		assert.Zero(t, res.RequeueAfter)

		suspending := h.device(dev.Name)
		assert.Equal(t, devicesv1alpha1.DevicePhaseSuspending, suspending.Status.Phase)
		assert.Equal(t, podName, suspending.Status.RuntimePodName)
		assert.Nil(t, suspending.Status.SuspendedAt)

		pod = h.pod(podName)
		pod.Finalizers = nil
		require.NoError(t, h.base.Update(h.ctx, pod))

		res = h.mustReconcile(dev.Name)
		assert.Zero(t, res.RequeueAfter)

		suspended := h.device(dev.Name)
		assert.Equal(t, devicesv1alpha1.DevicePhaseSuspended, suspended.Status.Phase)
		assert.Empty(t, suspended.Status.RuntimePodName)
		assert.NotNil(t, suspended.Status.SuspendedAt)
	})

	// Since ADR 0017 the spec patch's watch event starts the suspending
	// pass; before, the controller also requeued after one second.
	t.Run("auto-suspends idle Device through a spec patch", func(t *testing.T) {
		t.Parallel()

		start := time.Date(2026, 12, 18, 3, 0, 0, 0, time.UTC)
		clk := clocktesting.NewFakeClock(start)
		dev := sampleDevice("duo-idle")
		dev.Spec.IdleTimeout = &metav1.Duration{Duration: 5 * time.Minute}
		lc := &fakeLifecycleClient{
			statusResp: &devicev1alpha1.GetStatusResponse{
				State:            devicev1alpha1.GuestState_GUEST_STATE_RUNNING,
				LastActivityTime: timestamppb.New(start),
			},
		}
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), dev}, withLifecycle(lc), withClock(clk))

		h.mustReconcile(dev.Name)
		h.markPodReady(h.device(dev.Name).Status.RuntimePodName, "10.0.0.44")

		res := h.mustReconcile(dev.Name)
		assert.Equal(t, healthPollInterval, res.RequeueAfter)

		// Within the last health poll before the deadline, the requeue is
		// the deadline itself.
		clk.Step(5*time.Minute - 10*time.Second)

		res = h.mustReconcile(dev.Name)
		assert.Equal(t, 10*time.Second, res.RequeueAfter)

		clk.Step(10 * time.Second)

		res = h.mustReconcile(dev.Name)
		assert.Zero(t, res.RequeueAfter)
		assert.Equal(t, devicesv1alpha1.DeviceDesiredStateSuspended, h.device(dev.Name).Spec.DesiredState)
	})
}

const testWorkspaceB = "ws-b"

func TestDeviceReconcilerWorkspaceAttachments(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// DeviceReconciler previously had no finalizer and never pruned removed
	// Workspace attachments from the shared Workspace devices Secret, leaving
	// stale entries and bearer tokens behind after detach or Device deletion.
	//
	// Reconcile now prunes detached Workspaces, and the finalizer cleans up all
	// AttachedWorkspaces on deletion.
	t.Run("prunes detached Workspace entries and cleans up on Device deletion via finalizer", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-attach")
		dev.Spec.Attachments = []devicesv1alpha1.DeviceWorkspaceAttachment{
			{
				WorkspaceName: "ws-a",
				Alias:         "alias-a",
			},
			{
				WorkspaceName: testWorkspaceB,
				Alias:         "alias-b",
			},
		}
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), dev})

		h.mustReconcile(dev.Name)

		h.updateSpec(dev.Name, func(d *devicesv1alpha1.Device) {
			d.Spec.Attachments = []devicesv1alpha1.DeviceWorkspaceAttachment{
				{
					WorkspaceName: testWorkspaceB,
					Alias:         "alias-b",
				},
			}
		})
		h.mustReconcile(dev.Name)

		var secA corev1.Secret
		require.NoError(t, h.base.Get(h.ctx, types.NamespacedName{Namespace: testNamespace, Name: deviceobj.WorkspaceDevicesSecretName("ws-a")}, &secA))
		assert.NotContains(t, secA.Data, "token-alias-a")

		var manifestA deviceobj.WorkspaceManifest
		require.NoError(t, json.Unmarshal(secA.Data[deviceobj.WorkspaceDevicesManifestKey], &manifestA))
		assert.Empty(t, manifestA.Devices)
		assert.Equal(t, []string{testWorkspaceB}, h.device(dev.Name).Status.AttachedWorkspaces)

		require.NoError(t, h.base.Delete(h.ctx, h.device(dev.Name)))
		h.mustReconcile(dev.Name)

		var secB corev1.Secret
		require.NoError(t, h.base.Get(h.ctx, types.NamespacedName{Namespace: testNamespace, Name: deviceobj.WorkspaceDevicesSecretName(testWorkspaceB)}, &secB))
		assert.NotContains(t, secB.Data, "token-alias-b")

		var manifestB deviceobj.WorkspaceManifest
		require.NoError(t, json.Unmarshal(secB.Data[deviceobj.WorkspaceDevicesManifestKey], &manifestB))
		assert.Empty(t, manifestB.Devices)

		err := h.base.Get(h.ctx, client.ObjectKeyFromObject(dev), new(devicesv1alpha1.Device))
		assert.True(t, apierrors.IsNotFound(err), "Device should be garbage collected after finalizer removal")
	})

	// ROOT CAUSE:
	//
	// reconcileWorkspaceAttachments previously ignored json.Unmarshal errors on
	// manifest.json, silently wiping out other Devices' entries if the Secret
	// was corrupted.
	//
	// Returning the unmarshal error prevents destructive overwrites.
	t.Run("returns error on corrupted Workspace devices manifest instead of overwriting", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-corrupt")
		dev.Spec.Attachments = []devicesv1alpha1.DeviceWorkspaceAttachment{
			{
				WorkspaceName: "ws-corrupt",
				Alias:         "duo",
			},
		}
		corrupt := &corev1.Secret{
			Name:      deviceobj.WorkspaceDevicesSecretName("ws-corrupt"),
			Namespace: testNamespace,
			Type:      corev1.SecretTypeOpaque,
			Data: map[string][]byte{
				deviceobj.WorkspaceDevicesManifestKey: []byte("{invalid-json"),
			},
		}
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), dev, corrupt})

		_, err := h.reconcile(dev.Name)
		require.ErrorContains(t, err, "unmarshal Workspace devices manifest")

		var kept corev1.Secret
		require.NoError(t, h.base.Get(h.ctx, client.ObjectKeyFromObject(corrupt), &kept))
		assert.Equal(t, []byte("{invalid-json"), kept.Data[deviceobj.WorkspaceDevicesManifestKey])
	})
}

func TestDeviceReconcilerGuestBootStates(t *testing.T) {
	t.Parallel()

	t.Run("tracks guest Stopped -> Start -> Booting -> Running -> Failed transitions", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-guest-states")
		lc := &fakeLifecycleClient{
			statusResp: &devicev1alpha1.GetStatusResponse{
				State: devicev1alpha1.GuestState_GUEST_STATE_STOPPED,
			},
		}
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), dev}, withLifecycle(lc), withClock(clocktesting.NewFakeClock(time.Now())))

		h.mustReconcile(dev.Name)
		h.markPodReady(h.device(dev.Name).Status.RuntimePodName, "10.0.0.77")

		// STOPPED: calls Start and reports Booting.
		res := h.mustReconcile(dev.Name)
		assert.Equal(t, bootPollInterval, res.RequeueAfter)
		assert.Equal(t, 1, lc.startCalls)

		updated := h.device(dev.Name)
		assert.Equal(t, devicesv1alpha1.DevicePhaseBooting, updated.Status.Phase)
		assert.False(t, meta.IsStatusConditionTrue(updated.Status.Conditions, devicesv1alpha1.DeviceConditionReady))

		// BOOTING: stays Booting with the progress message.
		lc.setStatus(&devicev1alpha1.GetStatusResponse{
			State:   devicev1alpha1.GuestState_GUEST_STATE_BOOTING,
			Message: "Fetching iOS simulator runtime 24B91016s",
		})

		res = h.mustReconcile(dev.Name)
		assert.Equal(t, bootPollInterval, res.RequeueAfter)

		updated = h.device(dev.Name)
		assert.Equal(t, devicesv1alpha1.DevicePhaseBooting, updated.Status.Phase)
		ready := condition(updated, devicesv1alpha1.DeviceConditionReady)
		require.NotNil(t, ready)
		assert.Contains(t, ready.Message, "Fetching iOS simulator runtime")

		// RUNNING: Running and Ready, health polling on without idleTimeout.
		lc.setStatus(&devicev1alpha1.GetStatusResponse{
			State: devicev1alpha1.GuestState_GUEST_STATE_RUNNING,
		})

		res = h.mustReconcile(dev.Name)
		assert.Equal(t, healthPollInterval, res.RequeueAfter)

		updated = h.device(dev.Name)
		assert.Equal(t, devicesv1alpha1.DevicePhaseRunning, updated.Status.Phase)
		assert.True(t, meta.IsStatusConditionTrue(updated.Status.Conditions, devicesv1alpha1.DeviceConditionReady))
		assert.True(t, meta.IsStatusConditionTrue(updated.Status.Conditions, devicesv1alpha1.DeviceConditionEndpointsReady))

		for _, ep := range updated.Status.Endpoints {
			assert.True(t, ep.Ready)
		}

		// FAILED with a 40 KiB error: Failed, bounded message keeping the tail.
		lc.setStatus(&devicev1alpha1.GetStatusResponse{
			State:   devicev1alpha1.GuestState_GUEST_STATE_FAILED,
			Message: strings.Repeat("A", 40*1024) + "guest process exited: exit status 1",
		})

		res = h.mustReconcile(dev.Name)
		assert.Zero(t, res.RequeueAfter)

		updated = h.device(dev.Name)
		assert.Equal(t, devicesv1alpha1.DevicePhaseFailed, updated.Status.Phase)
		ready = condition(updated, devicesv1alpha1.DeviceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, reasonGuestFailed, ready.Reason)
		assert.LessOrEqual(t, len([]rune(ready.Message)), deviceobj.MaxGuestMessageRunes)
		assert.Contains(t, ready.Message, "guest process exited: exit status 1")
	})

	// ROOT CAUSE:
	//
	// reconcileRunningGuestState previously marked the Device permanently Failed
	// on any Start RPC error, including transient client deadline or transport
	// errors while x86sim provisioning or auto-start held the driver lock.
	//
	// Transient Start RPC errors now keep the Device Booting and requeue, while
	// permanent errors continue to fail closed.
	t.Run("keeps Device Booting on transient Start RPC errors and fails closed on permanent errors", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-start-errors")
		lc := &fakeLifecycleClient{
			statusResp: &devicev1alpha1.GetStatusResponse{
				State: devicev1alpha1.GuestState_GUEST_STATE_STOPPED,
			},
		}
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), dev}, withLifecycle(lc), withClock(clocktesting.NewFakeClock(time.Now())))

		h.mustReconcile(dev.Name)
		h.markPodReady(h.device(dev.Name).Status.RuntimePodName, "10.0.0.78")

		for _, transientErr := range []error{
			status.Error(codes.DeadlineExceeded, "context deadline exceeded"),
			status.Error(codes.Unavailable, "transport is closing"),
			status.Error(codes.Canceled, "request canceled"),
			status.Error(codes.ResourceExhausted, "busy"),
			context.DeadlineExceeded,
		} {
			lc.mu.Lock()
			lc.startErr = transientErr
			lc.mu.Unlock()

			res := h.mustReconcile(dev.Name)
			assert.Equal(t, bootPollInterval, res.RequeueAfter, "transient Start error %v should requeue", transientErr)

			updated := h.device(dev.Name)
			assert.Equal(t, devicesv1alpha1.DevicePhaseBooting, updated.Status.Phase, "transient Start error %v must not fail Device", transientErr)

			ready := condition(updated, devicesv1alpha1.DeviceConditionReady)
			require.NotNil(t, ready)
			assert.Equal(t, metav1.ConditionFalse, ready.Status)
			assert.Equal(t, reasonBooting, ready.Reason)
		}

		lc.mu.Lock()
		lc.startErr = nil
		lc.startResp = &devicev1alpha1.StartResponse{
			State: devicev1alpha1.GuestState_GUEST_STATE_RUNNING,
		}
		lc.mu.Unlock()

		h.mustReconcile(dev.Name)
		assert.Equal(t, devicesv1alpha1.DevicePhaseRunning, h.device(dev.Name).Status.Phase)

		lc.mu.Lock()
		lc.startResp = nil
		lc.startErr = status.Error(codes.FailedPrecondition, "no installed simulator runtime")
		lc.mu.Unlock()

		res := h.mustReconcile(dev.Name)
		assert.Zero(t, res.RequeueAfter)

		updated := h.device(dev.Name)
		assert.Equal(t, devicesv1alpha1.DevicePhaseFailed, updated.Status.Phase)

		ready := condition(updated, devicesv1alpha1.DeviceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, reasonGuestFailed, ready.Reason)
		assert.Contains(t, ready.Message, "no installed simulator runtime")
	})
}
