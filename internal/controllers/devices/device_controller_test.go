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
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	"github.com/nekomeowww/rc/internal/deviceclient"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	testNamespace     = "default"
	testDeviceOne     = "duo-1"
	testDeviceBad     = "duo-bad-driver"
	testWarmPoolName  = "duo-warm"
	testDeviceFast    = "duo-fast"
	testDeviceSidecar = "duo-sidecar"
)

type fakeLifecycleClient struct {
	mu          sync.Mutex
	pauseCalls  int
	resumeCalls int
	stopCalls   int
	statusResp  *devicev1alpha1.GetStatusResponse
	resumeErr   error
	stopErr     error
	lastAuthTok string
	lastPodIP   string
}

func (f *fakeLifecycleClient) GetStatus(_ context.Context, podIP, token string) (*devicev1alpha1.GetStatusResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.lastPodIP = podIP
	f.lastAuthTok = token

	if f.statusResp != nil {
		return f.statusResp, nil
	}

	return &devicev1alpha1.GetStatusResponse{
		State: devicev1alpha1.GuestState_GUEST_STATE_RUNNING,
	}, nil
}

func (f *fakeLifecycleClient) Start(_ context.Context, _, _ string) error {
	return nil
}

func (f *fakeLifecycleClient) Stop(_ context.Context, podIP, token string, _ ...deviceclient.StopOption) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.stopCalls++
	f.lastPodIP = podIP
	f.lastAuthTok = token

	return f.stopErr
}

func (f *fakeLifecycleClient) Pause(_ context.Context, podIP, token string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.pauseCalls++
	f.lastPodIP = podIP
	f.lastAuthTok = token

	return nil
}

func (f *fakeLifecycleClient) Resume(_ context.Context, podIP, token string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.resumeCalls++
	f.lastPodIP = podIP
	f.lastAuthTok = token

	return f.resumeErr
}

func sampleDeviceDefinition() *devicesv1alpha1.DeviceDefinition {
	return &devicesv1alpha1.DeviceDefinition{
		ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
			Name:       "iphone-duo-ios-27-2",
			Generation: 1,
		},
		Spec: devicesv1alpha1.DeviceDefinitionSpec{
			Platform: devicesv1alpha1.DevicePlatformAppleiOS,
			Driver: devicedef.DriverConfig{
				X86Sim: &devicedef.X86SimDriverConfig{
					Fidelity:    devicedef.FidelityFast,
					DisplayPort: 7380,
					NonRoot:     ptr.To(true),
				},
			},
			DisplayName: "iPhone Duo (iOS 27.2)",
			Model:       "iphone-duo",
			OS: devicedef.OSInfo{
				Name:    "iOS",
				Version: "27.2",
				Build:   "24B91016s",
			},
			Image: "registry.example.com/rc/x86sim:0.13.1",
			Assets: []devicedef.ImageAsset{
				{
					Name:      "applesim",
					Kind:      devicedef.AssetKindSimulatorParts,
					Image:     "registry.example.com/apple/applesim:27.3",
					MountPath: "/mnt/applesim",
				},
			},
			Endpoints: []devicedef.EndpointSpec{
				{
					Name:      "stream",
					Protocol:  devicedef.EndpointProtocolStream,
					Transport: devicedef.EndpointTransportWebSocket,
					Port:      7380,
				},
				{
					Name:      "execd",
					Protocol:  devicedef.EndpointProtocolExecd,
					Transport: devicedef.EndpointTransportHTTP,
					Port:      44772,
				},
			},
			FormFactor: devicedef.FormFactor{
				Category: devicedef.FormCategoryFoldablePhone,
				Foldable: true,
			},
		},
	}
}

func TestDeviceReconcilerColdBoot(t *testing.T) {
	t.Parallel()

	t.Run("provisions Pod, PVC, Service, Secrets, and Workspace attachment while isolating internal port", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		def := sampleDeviceDefinition()
		dev := &devicesv1alpha1.Device{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:       testDeviceOne,
				Namespace:  testNamespace,
				Generation: 1,
			},
			Spec: devicesv1alpha1.DeviceSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
				Attachments: []devicesv1alpha1.DeviceWorkspaceAttachment{
					{
						WorkspaceName: "ws-dev",
						Alias:         "primary-duo",
					},
				},
			},
		}

		fakeClient := k8stest.NewFakeClient(t, def, dev)
		lc := &fakeLifecycleClient{}
		reconciler := &DeviceReconciler{
			Client:          fakeClient,
			APIReader:       fakeClient,
			Scheme:          fakeClient.Scheme(),
			LifecycleClient: lc,
		}

		_, err := reconciler.Reconcile(ctx, ctrl.Request{
			Namespace: testNamespace, Name: testDeviceOne,
		})
		require.NoError(t, err)

		var updated devicesv1alpha1.Device
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: testDeviceOne}, &updated))
		assert.Equal(t, devicesv1alpha1.DevicePhaseProvisioning, updated.Status.Phase)
		assert.Equal(t, devicedef.DriverKindX86Sim, updated.Status.DriverKind)
		assert.Equal(t, deviceServiceName(testDeviceOne), updated.Status.ServiceName)
		assert.Equal(t, deviceTokenSecretName(testDeviceOne), updated.Status.AccessTokenSecretName)
		assert.True(t, controllerutil.ContainsFinalizer(&updated, deviceFinalizer))

		for _, ep := range updated.Status.Endpoints {
			assert.NotEqual(t, int32(deviceclient.DefaultInternalLifecyclePort), ep.Port)
		}

		var svc corev1.Service
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: deviceServiceName(testDeviceOne)}, &svc))
		require.Len(t, svc.Spec.Ports, 2)

		for _, port := range svc.Spec.Ports {
			assert.NotEqual(t, int32(deviceclient.DefaultInternalLifecyclePort), port.Port)
		}

		var wsSecret corev1.Secret
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: workspaceDevicesSecretName("ws-dev")}, &wsSecret))
		assert.NotEmpty(t, wsSecret.Data["token-primary-duo"])

		var manifest workspaceDeviceManifest
		require.NoError(t, json.Unmarshal(wsSecret.Data["manifest.json"], &manifest))
		require.Len(t, manifest.Devices, 1)
		assert.Equal(t, "primary-duo", manifest.Devices[0].Alias)

		var pod corev1.Pod
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: updated.Status.RuntimePodName}, &pod))

		hasImageVol := false
		for _, vol := range pod.Spec.Volumes {
			if vol.Image != nil && vol.Image.Reference == "registry.example.com/apple/applesim:27.3" {
				hasImageVol = true
			}
		}

		assert.True(t, hasImageVol, "Pod should mount OCI ImageVolume asset")
	})

	t.Run("fails fast on cross-driver override", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		def := sampleDeviceDefinition()
		dev := &devicesv1alpha1.Device{
			Name:       testDeviceBad,
			Namespace:  testNamespace,
			Generation: 1,
			Spec: devicesv1alpha1.DeviceSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
				DriverOverride: &devicedef.DriverConfig{
					Android: &devicedef.AndroidDriverConfig{
						ADBPort: 5555,
					},
				},
			},
		}

		fakeClient := k8stest.NewFakeClient(t, def, dev)
		reconciler := &DeviceReconciler{
			Client:          fakeClient,
			APIReader:       fakeClient,
			Scheme:          fakeClient.Scheme(),
			LifecycleClient: &fakeLifecycleClient{},
		}

		_, err := reconciler.Reconcile(ctx, ctrl.Request{
			Namespace: testNamespace, Name: testDeviceBad,
		})
		require.NoError(t, err)

		var updated devicesv1alpha1.Device
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: testDeviceBad}, &updated))
		assert.Equal(t, devicesv1alpha1.DevicePhaseFailed, updated.Status.Phase)

		readyCond := meta.FindStatusCondition(updated.Status.Conditions, devicesv1alpha1.DeviceConditionReady)
		require.NotNil(t, readyCond)
		assert.Equal(t, metav1.ConditionFalse, readyCond.Status)
		assert.Equal(t, reasonDriverMismatch, readyCond.Reason)
	})

	t.Run("preserves running Pod when DeviceDefinition is deleted", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		def := sampleDeviceDefinition()
		dev := &devicesv1alpha1.Device{
			Name:       "duo-orphan-def",
			Namespace:  testNamespace,
			Generation: 1,
			Spec: devicesv1alpha1.DeviceSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
				Pod: &runtimedef.PodRequirements{
					HostUsers: ptr.To(false),
				},
			},
		}

		fakeClient := k8stest.NewFakeClient(t, def, dev)
		reconciler := &DeviceReconciler{
			Client:          fakeClient,
			APIReader:       fakeClient,
			Scheme:          fakeClient.Scheme(),
			LifecycleClient: &fakeLifecycleClient{},
		}
		req := ctrl.Request{Namespace: testNamespace, Name: "duo-orphan-def"}

		_, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		require.NoError(t, fakeClient.Delete(ctx, def))
		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		var updated devicesv1alpha1.Device
		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
		assert.NotEqual(t, devicesv1alpha1.DevicePhaseFailed, updated.Status.Phase)

		defCond := meta.FindStatusCondition(updated.Status.Conditions, devicesv1alpha1.DeviceConditionDefinitionResolved)
		require.NotNil(t, defCond)
		assert.Equal(t, metav1.ConditionFalse, defCond.Status)
		assert.Equal(t, reasonDefinitionNotFound, defCond.Reason)
	})

	// ROOT CAUSE:
	//
	// ensureSecretToken previously fell through to r.Create when an existing
	// Secret had an empty token key, failing with AlreadyExists on every
	// reconcile.
	//
	// Switching to scope.EnsureOwnedOne patches the existing Secret in place.
	t.Run("populates existing empty token Secret via EnsureOwnedOne", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		def := sampleDeviceDefinition()
		dev := &devicesv1alpha1.Device{
			Name:       "duo-empty-sec",
			Namespace:  testNamespace,
			Generation: 1,
			Spec: devicesv1alpha1.DeviceSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
			},
		}
		emptySec := &corev1.Secret{
			Name:      deviceTokenSecretName(dev.Name),
			Namespace: testNamespace,
			Type:      corev1.SecretTypeOpaque,
		}

		fakeClient := k8stest.NewFakeClient(t, def, dev, emptySec)
		reconciler := &DeviceReconciler{
			Client:          fakeClient,
			APIReader:       fakeClient,
			Scheme:          fakeClient.Scheme(),
			LifecycleClient: &fakeLifecycleClient{},
		}

		_, err := reconciler.Reconcile(ctx, ctrl.Request{
			Namespace: testNamespace, Name: dev.Name,
		})
		require.NoError(t, err)

		var updatedSec corev1.Secret
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: emptySec.Name}, &updatedSec))
		assert.NotEmpty(t, updatedSec.Data[deviceTokenSecretKey])
	})
}

func TestDeviceReconcilerLifecycle(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// reconcileSuspended previously deleted the Pod and immediately marked
	// Phase=Suspended in the same pass without checkpointing Suspending or
	// awaiting Pod deletion, and never cleared SuspendedAt on resume.
	//
	// Suspend now checkpoints Phase=Suspending, calls Stop, awaits Pod deletion
	// via AwaitDeletedOne, marks Suspended only once gone, and clears
	// SuspendedAt when returning to active phases.
	t.Run("handles pause, resume, two-phase checkpoint suspend, and resume clearing SuspendedAt", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		now := time.Date(2026, 12, 18, 3, 0, 0, 0, time.UTC)
		fakeClock := clocktesting.NewFakeClock(now)
		def := sampleDeviceDefinition()
		dev := &devicesv1alpha1.Device{
			Name:       "duo-life",
			Namespace:  testNamespace,
			Generation: 1,
			Spec: devicesv1alpha1.DeviceSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
				IdleTimeout: &metav1.Duration{Duration: 10 * time.Minute},
			},
		}

		fakeClient := k8stest.NewFakeClient(t, def, dev)
		lc := &fakeLifecycleClient{
			statusResp: &devicev1alpha1.GetStatusResponse{
				State:            devicev1alpha1.GuestState_GUEST_STATE_RUNNING,
				LastActivityTime: timestamppb.New(now),
				ActiveStreams:    1,
			},
		}
		reconciler := &DeviceReconciler{
			Client:          fakeClient,
			APIReader:       fakeClient,
			Scheme:          fakeClient.Scheme(),
			LifecycleClient: lc,
			Clock:           fakeClock,
		}

		req := ctrl.Request{Namespace: testNamespace, Name: "duo-life"}
		_, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		var updated devicesv1alpha1.Device
		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))

		var pod corev1.Pod
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: updated.Status.RuntimePodName}, &pod))
		pod.Status.Phase = corev1.PodRunning
		pod.Status.PodIP = "10.0.0.42"
		pod.Status.Conditions = []corev1.PodCondition{
			{
				Type:   corev1.PodReady,
				Status: corev1.ConditionTrue,
			},
		}
		require.NoError(t, fakeClient.Status().Update(ctx, &pod))

		// Transition to Paused -> calls internal gRPC Pause.
		updated.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStatePaused
		require.NoError(t, fakeClient.Update(ctx, &updated))
		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, 1, lc.pauseCalls)
		assert.NotEmpty(t, lc.lastAuthTok)

		// Transition back to Running -> calls internal gRPC Resume.
		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
		updated.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStateRunning
		require.NoError(t, fakeClient.Update(ctx, &updated))
		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, 1, lc.resumeCalls)

		// Transition to Suspended: phase 1 checkpoints Suspending, calls Stop, deletes Pod, and requeues.
		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
		pvcName := updated.Status.StateVolumeClaimName
		podName := updated.Status.RuntimePodName
		updated.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStateSuspended
		require.NoError(t, fakeClient.Update(ctx, &updated))

		res, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, suspendAwaitPoll, res.RequeueAfter)
		assert.Equal(t, 1, lc.stopCalls)

		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
		assert.Equal(t, devicesv1alpha1.DevicePhaseSuspending, updated.Status.Phase)
		assert.Nil(t, updated.Status.SuspendedAt)

		err = fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: podName}, &corev1.Pod{})
		assert.True(t, apierrors.IsNotFound(err), "Pod should be deleted on Suspended")

		// Phase 2: Pod is gone -> transitions to Suspended and preserves PVC.
		res, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
		assert.Equal(t, devicesv1alpha1.DevicePhaseSuspended, updated.Status.Phase)
		assert.Empty(t, updated.Status.RuntimePodName)
		assert.Empty(t, updated.Status.RuntimePodIP)
		assert.NotNil(t, updated.Status.SuspendedAt)

		var pvc corev1.PersistentVolumeClaim
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: pvcName}, &pvc))

		// Resume from Suspended -> clears SuspendedAt.
		updated.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStateRunning
		require.NoError(t, fakeClient.Update(ctx, &updated))
		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
		assert.Equal(t, devicesv1alpha1.DevicePhaseProvisioning, updated.Status.Phase)
		assert.Nil(t, updated.Status.SuspendedAt)
	})

	// ROOT CAUSE:
	//
	// findActivePod previously returned terminal (PodFailed / PodSucceeded) Pods,
	// wedging a Device forever if its runtime Pod crashed.
	//
	// Filtering out conditions.IsPodTerminal(pod) allows the controller to
	// provision a fresh Pod.
	t.Run("recycles terminal Device Pod instead of wedging", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		def := sampleDeviceDefinition()
		dev := &devicesv1alpha1.Device{
			Name:       "duo-crash",
			Namespace:  testNamespace,
			Generation: 1,
			Spec: devicesv1alpha1.DeviceSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
			},
		}

		fakeClient := k8stest.NewFakeClient(t, def, dev)
		reconciler := &DeviceReconciler{
			Client:          fakeClient,
			APIReader:       fakeClient,
			Scheme:          fakeClient.Scheme(),
			LifecycleClient: &fakeLifecycleClient{},
		}
		req := ctrl.Request{Namespace: testNamespace, Name: dev.Name}

		_, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		var updated devicesv1alpha1.Device
		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))

		var crashed corev1.Pod
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: updated.Status.RuntimePodName}, &crashed))
		crashed.Status.Phase = corev1.PodFailed
		require.NoError(t, fakeClient.Status().Update(ctx, &crashed))

		kube := reconcilex.NewKube(fakeClient, reconcilex.WithLiveReader(fakeClient), reconcilex.WithScheme(fakeClient.Scheme()))
		active, err := reconciler.findActivePod(ctx, kube, &updated)
		require.NoError(t, err)
		assert.Nil(t, active, "terminal Pod must not be returned as active")
	})

	t.Run("auto-suspends idle Device via merge patch", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		startTime := time.Date(2026, 12, 18, 3, 0, 0, 0, time.UTC)
		fakeClock := clocktesting.NewFakeClock(startTime)
		def := sampleDeviceDefinition()
		dev := &devicesv1alpha1.Device{
			Name:       "duo-idle",
			Namespace:  testNamespace,
			Generation: 1,
			Spec: devicesv1alpha1.DeviceSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
				IdleTimeout: &metav1.Duration{Duration: 5 * time.Minute},
			},
		}

		fakeClient := k8stest.NewFakeClient(t, def, dev)
		lc := &fakeLifecycleClient{
			statusResp: &devicev1alpha1.GetStatusResponse{
				State:            devicev1alpha1.GuestState_GUEST_STATE_RUNNING,
				LastActivityTime: timestamppb.New(startTime),
				ActiveStreams:    0,
			},
		}
		reconciler := &DeviceReconciler{
			Client:          fakeClient,
			APIReader:       fakeClient,
			Scheme:          fakeClient.Scheme(),
			LifecycleClient: lc,
			Clock:           fakeClock,
		}
		req := ctrl.Request{Namespace: testNamespace, Name: dev.Name}

		_, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		var updated devicesv1alpha1.Device
		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))

		var pod corev1.Pod
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: updated.Status.RuntimePodName}, &pod))
		pod.Status.Phase = corev1.PodRunning
		pod.Status.PodIP = "10.0.0.44"
		pod.Status.Conditions = []corev1.PodCondition{
			{
				Type:   corev1.PodReady,
				Status: corev1.ConditionTrue,
			},
		}
		require.NoError(t, fakeClient.Status().Update(ctx, &pod))

		// First reconcile once Pod is Ready to record RunningSince at startTime.
		res, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, idlePollInterval, res.RequeueAfter)

		// Advance clock past IdleTimeout.
		fakeClock.Step(6 * time.Minute)

		res, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, time.Second, res.RequeueAfter)

		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
		assert.Equal(t, devicesv1alpha1.DeviceDesiredStateSuspended, updated.Spec.DesiredState)
	})
}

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

		ctx := context.Background()
		def := sampleDeviceDefinition()
		dev := &devicesv1alpha1.Device{
			Name:       "duo-attach",
			Namespace:  testNamespace,
			Generation: 1,
			Spec: devicesv1alpha1.DeviceSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
				Attachments: []devicesv1alpha1.DeviceWorkspaceAttachment{
					{
						WorkspaceName: "ws-a",
						Alias:         "alias-a",
					},
					{
						WorkspaceName: "ws-b",
						Alias:         "alias-b",
					},
				},
			},
		}

		fakeClient := k8stest.NewFakeClient(t, def, dev)
		reconciler := &DeviceReconciler{
			Client:          fakeClient,
			APIReader:       fakeClient,
			Scheme:          fakeClient.Scheme(),
			LifecycleClient: &fakeLifecycleClient{},
		}
		req := ctrl.Request{Namespace: testNamespace, Name: dev.Name}

		_, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		// Detach ws-a while keeping ws-b.
		var updated devicesv1alpha1.Device
		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
		updated.Spec.Attachments = []devicesv1alpha1.DeviceWorkspaceAttachment{
			{
				WorkspaceName: "ws-b",
				Alias:         "alias-b",
			},
		}
		require.NoError(t, fakeClient.Update(ctx, &updated))

		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		var secA corev1.Secret
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: workspaceDevicesSecretName("ws-a")}, &secA))
		assert.NotContains(t, secA.Data, "token-alias-a")

		var manifestA workspaceDeviceManifest
		require.NoError(t, json.Unmarshal(secA.Data["manifest.json"], &manifestA))
		assert.Empty(t, manifestA.Devices)

		// Delete Device -> finalizer cleans up ws-b and removes finalizer.
		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
		require.NoError(t, fakeClient.Delete(ctx, &updated))

		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		var secB corev1.Secret
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: workspaceDevicesSecretName("ws-b")}, &secB))
		assert.NotContains(t, secB.Data, "token-alias-b")

		var manifestB workspaceDeviceManifest
		require.NoError(t, json.Unmarshal(secB.Data["manifest.json"], &manifestB))
		assert.Empty(t, manifestB.Devices)

		err = fakeClient.Get(ctx, req.NamespacedName, &devicesv1alpha1.Device{})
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

		ctx := context.Background()
		def := sampleDeviceDefinition()
		dev := &devicesv1alpha1.Device{
			Name:       "duo-corrupt",
			Namespace:  testNamespace,
			Generation: 1,
			Spec: devicesv1alpha1.DeviceSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
				Attachments: []devicesv1alpha1.DeviceWorkspaceAttachment{
					{
						WorkspaceName: "ws-corrupt",
						Alias:         "duo",
					},
				},
			},
		}
		corruptSecret := &corev1.Secret{
			Name:      workspaceDevicesSecretName("ws-corrupt"),
			Namespace: testNamespace,
			Type:      corev1.SecretTypeOpaque,
			Data: map[string][]byte{
				"manifest.json": []byte("{invalid-json"),
			},
		}

		fakeClient := k8stest.NewFakeClient(t, def, dev, corruptSecret)
		reconciler := &DeviceReconciler{
			Client:          fakeClient,
			APIReader:       fakeClient,
			Scheme:          fakeClient.Scheme(),
			LifecycleClient: &fakeLifecycleClient{},
		}

		_, err := reconciler.Reconcile(ctx, ctrl.Request{
			Namespace: testNamespace, Name: dev.Name,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unmarshal Workspace devices manifest")
	})
}

func TestDeviceReconcilerWarmAdoptionTokenAndRetry(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// Warm Pods mount a pool-created internal-token Secret, NOT the adopting
	// Device's cold-boot internal-token Secret. Previously, tryAdoptWarmPod
	// called Resume with the cold-boot token (auth failure), never transferred
	// Secret ownership (leaving it to be deleted with the pool), and swallowed
	// Resume errors.
	//
	// Adoption now transfers Secret ownership to the Device, reads the Pod's
	// mounted warm Secret token for Resume, and returns Resume errors without
	// falling back to a duplicate cold Pod.
	t.Run("transfers warm Secret ownership, uses warm token for Resume, and propagates Resume errors", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		def := sampleDeviceDefinition()
		pool := &devicesv1alpha1.DeviceWarmPool{
			Name:       testWarmPoolName,
			Namespace:  testNamespace,
			UID:        types.UID("pool-uid-1"),
			Generation: 1,
			Spec: devicesv1alpha1.DeviceWarmPoolSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
				Replicas:       1,
				PauseWhenReady: ptr.To(true),
			},
		}

		fakeClient := k8stest.NewFakeClient(t, def, pool)
		poolReconciler := &DeviceWarmPoolReconciler{
			Client:    fakeClient,
			APIReader: fakeClient,
			Scheme:    fakeClient.Scheme(),
		}

		_, err := poolReconciler.Reconcile(ctx, ctrl.Request{
			Namespace: testNamespace, Name: testWarmPoolName,
		})
		require.NoError(t, err)

		var podList corev1.PodList
		require.NoError(t, fakeClient.List(ctx, &podList, client.InNamespace(testNamespace)))
		require.Len(t, podList.Items, 1)

		warmPod := &podList.Items[0]
		warmSecretName := warmPodInternalTokenSecretName(warmPod)
		require.NotEmpty(t, warmSecretName)

		var warmSecret corev1.Secret
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: warmSecretName}, &warmSecret))
		expectedWarmToken := string(warmSecret.Data[internalTokenSecretKey])
		require.NotEmpty(t, expectedWarmToken)

		warmPod.Status.Phase = corev1.PodRunning
		warmPod.Status.PodIP = "10.0.0.88"
		warmPod.Status.Conditions = []corev1.PodCondition{
			{
				Type:   corev1.PodReady,
				Status: corev1.ConditionTrue,
			},
		}
		require.NoError(t, fakeClient.Status().Update(ctx, warmPod))

		dev := &devicesv1alpha1.Device{
			Name:       "duo-adopt-retry",
			Namespace:  testNamespace,
			UID:        types.UID("dev-uid-1"),
			Generation: 1,
			Spec: devicesv1alpha1.DeviceSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
				WarmPoolName: testWarmPoolName,
			},
		}
		require.NoError(t, fakeClient.Create(ctx, dev))

		lc := &fakeLifecycleClient{
			resumeErr: errors.New("transient rpc timeout"),
		}
		devReconciler := &DeviceReconciler{
			Client:          fakeClient,
			APIReader:       fakeClient,
			Scheme:          fakeClient.Scheme(),
			LifecycleClient: lc,
		}
		req := ctrl.Request{Namespace: testNamespace, Name: dev.Name}

		// First reconcile: Resume error is returned, warm Secret ownership is transferred,
		// warm token was sent, and no duplicate cold Pod was created.
		_, err = devReconciler.Reconcile(ctx, req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "resume adopted warm Pod")
		assert.Equal(t, expectedWarmToken, lc.lastAuthTok)

		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: warmSecretName}, &warmSecret))
		assert.True(t, metav1.IsControlledBy(&warmSecret, dev), "warm Secret must be owned by adopting Device")

		var podsAfterErr corev1.PodList
		require.NoError(t, fakeClient.List(ctx, &podsAfterErr, client.InNamespace(testNamespace)))
		assert.Len(t, podsAfterErr.Items, 1, "must not cold-boot a duplicate Pod when Resume fails after adoption")

		// Subsequent reconcile succeeds using the adopted warm Pod and its mounted token.
		lc.resumeErr = nil
		_, err = devReconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		var updatedDev devicesv1alpha1.Device
		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updatedDev))
		assert.Equal(t, warmPod.Name, updatedDev.Status.RuntimePodName)
		assert.Equal(t, devicesv1alpha1.DevicePhaseRunning, updatedDev.Status.Phase)
	})
}
