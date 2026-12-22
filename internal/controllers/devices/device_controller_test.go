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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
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
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	"github.com/nekomeowww/rc/internal/datad/grpc/clients/devicesv1"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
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
	devicev1alpha1.DeviceLifecycleServiceClient

	mu          sync.Mutex
	statusCalls int
	startCalls  int
	pauseCalls  int
	resumeCalls int
	stopCalls   int
	statusResp  *devicev1alpha1.GetStatusResponse
	startResp   *devicev1alpha1.StartResponse
	startErr    error
	resumeErr   error
	stopErr     error
	lastAuthTok string
	openCalls   int
	closeCalls  int
}

func (f *fakeLifecycleClient) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.closeCalls++

	return nil
}

func (f *fakeLifecycleClient) GetStatus(context.Context, *devicev1alpha1.GetStatusRequest, ...grpc.CallOption) (*devicev1alpha1.GetStatusResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.statusCalls++
	if f.statusResp != nil {
		return f.statusResp, nil
	}

	return &devicev1alpha1.GetStatusResponse{
		State: devicev1alpha1.GuestState_GUEST_STATE_RUNNING,
	}, nil
}

func (f *fakeLifecycleClient) Start(context.Context, *devicev1alpha1.StartRequest, ...grpc.CallOption) (*devicev1alpha1.StartResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.startCalls++
	if f.startErr != nil {
		return nil, f.startErr
	}

	if f.startResp != nil {
		return f.startResp, nil
	}

	return &devicev1alpha1.StartResponse{
		State: devicev1alpha1.GuestState_GUEST_STATE_BOOTING,
	}, nil
}

func (f *fakeLifecycleClient) Stop(context.Context, *devicev1alpha1.StopRequest, ...grpc.CallOption) (*devicev1alpha1.StopResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.stopCalls++

	return new(devicev1alpha1.StopResponse), f.stopErr
}

func (f *fakeLifecycleClient) Pause(context.Context, *devicev1alpha1.PauseRequest, ...grpc.CallOption) (*devicev1alpha1.PauseResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.pauseCalls++

	return new(devicev1alpha1.PauseResponse), nil
}

func (f *fakeLifecycleClient) Resume(context.Context, *devicev1alpha1.ResumeRequest, ...grpc.CallOption) (*devicev1alpha1.ResumeResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.resumeCalls++

	return new(devicev1alpha1.ResumeResponse), f.resumeErr
}

func (f *fakeLifecycleClient) open(_ string, token string) (LifecycleClient, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.lastAuthTok = token
	f.openCalls++

	return f, nil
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
			Client:             fakeClient,
			APIReader:          fakeClient,
			Scheme:             fakeClient.Scheme(),
			NewLifecycleClient: lc.open,
		}

		_, err := reconciler.Reconcile(ctx, ctrl.Request{
			Namespace: testNamespace, Name: testDeviceOne,
		})
		require.NoError(t, err)

		var updated devicesv1alpha1.Device
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: testDeviceOne}, &updated))
		assert.Equal(t, devicesv1alpha1.DevicePhaseProvisioning, updated.Status.Phase)
		assert.Equal(t, devicedef.DriverKindX86Sim, updated.Status.DriverKind)
		assert.Equal(t, deviceobj.DeviceServiceName(testDeviceOne), updated.Status.ServiceName)
		assert.Equal(t, deviceobj.DeviceTokenSecretName(testDeviceOne), updated.Status.AccessTokenSecretName)
		assert.True(t, controllerutil.ContainsFinalizer(&updated, deviceFinalizer))

		require.NotEmpty(t, updated.Status.Endpoints)

		for _, ep := range updated.Status.Endpoints {
			assert.NotEqual(t, int32(devicesv1.DefaultInternalLifecyclePort), ep.Port)
		}

		var svc corev1.Service
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: deviceobj.DeviceServiceName(testDeviceOne)}, &svc))
		require.Len(t, svc.Spec.Ports, 2)

		for _, port := range svc.Spec.Ports {
			assert.NotEqual(t, int32(devicesv1.DefaultInternalLifecyclePort), port.Port)
		}

		var wsSecret corev1.Secret
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: deviceobj.WorkspaceDevicesSecretName("ws-dev")}, &wsSecret))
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
			Client:             fakeClient,
			APIReader:          fakeClient,
			Scheme:             fakeClient.Scheme(),
			NewLifecycleClient: new(fakeLifecycleClient).open,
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
		assert.Equal(t, deviceobj.ReasonDriverMismatch, readyCond.Reason)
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
			Client:             fakeClient,
			APIReader:          fakeClient,
			Scheme:             fakeClient.Scheme(),
			NewLifecycleClient: new(fakeLifecycleClient).open,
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
		assert.Equal(t, deviceobj.ReasonDefinitionNotFound, defCond.Reason)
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
			Name:      deviceobj.DeviceTokenSecretName(dev.Name),
			Namespace: testNamespace,
			Type:      corev1.SecretTypeOpaque,
		}

		fakeClient := k8stest.NewFakeClient(t, def, dev, emptySec)
		reconciler := &DeviceReconciler{
			Client:             fakeClient,
			APIReader:          fakeClient,
			Scheme:             fakeClient.Scheme(),
			NewLifecycleClient: new(fakeLifecycleClient).open,
		}

		_, err := reconciler.Reconcile(ctx, ctrl.Request{
			Namespace: testNamespace, Name: dev.Name,
		})
		require.NoError(t, err)

		var updatedSec corev1.Secret
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: emptySec.Name}, &updatedSec))
		assert.NotEmpty(t, updatedSec.Data[deviceobj.DeviceTokenSecretKey])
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
			Client:             fakeClient,
			APIReader:          fakeClient,
			Scheme:             fakeClient.Scheme(),
			NewLifecycleClient: lc.open,
			Clock:              fakeClock,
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
		assert.Equal(t, 1, lc.openCalls)
		assert.Equal(t, 1, lc.closeCalls)
		assert.NotEmpty(t, lc.lastAuthTok)

		// Transition back to Running -> calls internal gRPC Resume.
		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
		updated.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStateRunning
		require.NoError(t, fakeClient.Update(ctx, &updated))
		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, 1, lc.resumeCalls)
		assert.Equal(t, 1, lc.statusCalls)
		assert.Equal(t, 2, lc.openCalls, "Resume and GetStatus share the same Pod connection")
		assert.Equal(t, 2, lc.closeCalls)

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
			Client:             fakeClient,
			APIReader:          fakeClient,
			Scheme:             fakeClient.Scheme(),
			NewLifecycleClient: new(fakeLifecycleClient).open,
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

		// Reconcile 2: deletes the owned PodFailed cold Pod and requeues before replacement.
		res, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, suspendAwaitPoll, res.RequeueAfter)

		err = fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: crashed.Name}, &corev1.Pod{})
		assert.True(t, apierrors.IsNotFound(err), "terminal cold Pod should be deleted before replacement")

		// Reconcile 3: creates the replacement cold Pod cleanly without AlreadyExists.
		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		var replacement corev1.Pod
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: deviceobj.DevicePodName(dev.Name)}, &replacement))
		assert.NotEqual(t, corev1.PodFailed, replacement.Status.Phase)
	})

	// ROOT CAUSE:
	//
	// stepReconcileSuspended previously only awaited Pod deletion when
	// state.existingPod != nil. Because findActivePod filters out terminating
	// Pods (non-zero DeletionTimestamp), a Pod still held by a finalizer caused
	// the next reconcile to skip awaiting deletion and prematurely mark
	// Phase=Suspended while the Pod was still terminating.
	//
	// stepReconcileSuspended now calls AwaitDeletedOne on Status.RuntimePodName
	// when state.existingPod is nil, keeping Phase=Suspending until NotFound.
	t.Run("keeps Device Suspending until terminating Pod with finalizer is gone", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		def := sampleDeviceDefinition()
		dev := &devicesv1alpha1.Device{
			Name:       "duo-suspend-term",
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
			Client:             fakeClient,
			APIReader:          fakeClient,
			Scheme:             fakeClient.Scheme(),
			NewLifecycleClient: new(fakeLifecycleClient).open,
		}
		req := ctrl.Request{Namespace: testNamespace, Name: dev.Name}

		_, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		var updated devicesv1alpha1.Device
		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
		podName := updated.Status.RuntimePodName

		// Attach a finalizer so the Pod enters terminating state instead of disappearing immediately.
		var pod corev1.Pod
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: podName}, &pod))
		pod.Finalizers = append(pod.Finalizers, "test.rc.ayaka.io/hold-pod")
		require.NoError(t, fakeClient.Update(ctx, &pod))

		updated.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStateSuspended
		require.NoError(t, fakeClient.Update(ctx, &updated))

		// Reconcile 1: issues Delete on Pod (now has DeletionTimestamp) and checkpoints Suspending.
		res, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, suspendAwaitPoll, res.RequeueAfter)

		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: podName}, &pod))
		assert.False(t, pod.DeletionTimestamp.IsZero(), "Pod should be terminating")

		// Reconcile 2: findActivePod skips terminating Pod, but Device must stay Suspending.
		res, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, suspendAwaitPoll, res.RequeueAfter)

		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
		assert.Equal(t, devicesv1alpha1.DevicePhaseSuspending, updated.Status.Phase)
		assert.Equal(t, podName, updated.Status.RuntimePodName)
		assert.Nil(t, updated.Status.SuspendedAt)

		// Remove finalizer so Pod disappears.
		pod.Finalizers = nil
		require.NoError(t, fakeClient.Update(ctx, &pod))

		// Reconcile 3: Pod is NotFound -> transitions to Suspended.
		res, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
		assert.Equal(t, devicesv1alpha1.DevicePhaseSuspended, updated.Status.Phase)
		assert.Empty(t, updated.Status.RuntimePodName)
		assert.NotNil(t, updated.Status.SuspendedAt)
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
			Client:             fakeClient,
			APIReader:          fakeClient,
			Scheme:             fakeClient.Scheme(),
			NewLifecycleClient: lc.open,
			Clock:              fakeClock,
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
			Client:             fakeClient,
			APIReader:          fakeClient,
			Scheme:             fakeClient.Scheme(),
			NewLifecycleClient: new(fakeLifecycleClient).open,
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
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: deviceobj.WorkspaceDevicesSecretName("ws-a")}, &secA))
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
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: deviceobj.WorkspaceDevicesSecretName("ws-b")}, &secB))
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
			Name:      deviceobj.WorkspaceDevicesSecretName("ws-corrupt"),
			Namespace: testNamespace,
			Type:      corev1.SecretTypeOpaque,
			Data: map[string][]byte{
				"manifest.json": []byte("{invalid-json"),
			},
		}

		fakeClient := k8stest.NewFakeClient(t, def, dev, corruptSecret)
		reconciler := &DeviceReconciler{
			Client:             fakeClient,
			APIReader:          fakeClient,
			Scheme:             fakeClient.Scheme(),
			NewLifecycleClient: new(fakeLifecycleClient).open,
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
		warmSecretName := deviceobj.WarmPodInternalTokenSecretName(warmPod)
		require.NotEmpty(t, warmSecretName)

		var warmSecret corev1.Secret
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: warmSecretName}, &warmSecret))
		expectedWarmToken := string(warmSecret.Data[deviceobj.InternalTokenSecretKey])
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
			Client:             fakeClient,
			APIReader:          fakeClient,
			Scheme:             fakeClient.Scheme(),
			NewLifecycleClient: lc.open,
		}
		req := ctrl.Request{Namespace: testNamespace, Name: dev.Name}

		// First reconcile: Resume error is returned, Phase is checkpointed as Paused,
		// warm Secret ownership is transferred, warm token was sent, and no duplicate
		// cold Pod was created.
		_, err = devReconciler.Reconcile(ctx, req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "resume adopted warm Pod")
		assert.Equal(t, 1, lc.resumeCalls)
		assert.Equal(t, expectedWarmToken, lc.lastAuthTok)

		var devAfterErr devicesv1alpha1.Device
		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &devAfterErr))
		assert.Equal(t, devicesv1alpha1.DevicePhasePaused, devAfterErr.Status.Phase)

		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: warmSecretName}, &warmSecret))
		assert.True(t, metav1.IsControlledBy(&warmSecret, dev), "warm Secret must be owned by adopting Device")

		var podsAfterErr corev1.PodList
		require.NoError(t, fakeClient.List(ctx, &podsAfterErr, client.InNamespace(testNamespace)))
		assert.Len(t, podsAfterErr.Items, 1, "must not cold-boot a duplicate Pod when Resume fails after adoption")

		// Second reconcile: Resume is retried via stepReconcileLifecycle and Phase
		// only transitions to Running after Resume succeeds.
		lc.resumeErr = nil
		_, err = devReconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, 2, lc.openCalls)
		assert.Equal(t, lc.openCalls, lc.closeCalls)
		assert.Equal(t, 2, lc.resumeCalls, "Resume must be retried on the reconcile following a failed warm Resume")
		assert.Equal(t, expectedWarmToken, lc.lastAuthTok)

		var updatedDev devicesv1alpha1.Device
		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updatedDev))
		assert.Equal(t, warmPod.Name, updatedDev.Status.RuntimePodName)
		assert.Equal(t, devicesv1alpha1.DevicePhaseRunning, updatedDev.Status.Phase)
	})

	// ROOT CAUSE:
	//
	// ensureAdoptedWarmResourcesOwned previously called scope.Adopt on any PVC
	// or internal-token Secret referenced by a Pod without verifying that the
	// Pod carried warm-pool provenance and that the target resource was
	// controlled by the expected DeviceWarmPool, allowing adoption to steal
	// resources controlled by unrelated owners.
	//
	// Adoption now verifies warm-pool provenance and controller ownership
	// (Kind=DeviceWarmPool matching the Pod's warmpool label) before adopting.
	t.Run("rejects adopting warm companion PVC or Secret controlled by an unrelated owner", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		def := sampleDeviceDefinition()
		otherDev := &devicesv1alpha1.Device{
			Name:      "duo-other",
			Namespace: testNamespace,
			UID:       types.UID("other-dev-uid"),
		}
		dev := &devicesv1alpha1.Device{
			Name:       "duo-adopt-guard",
			Namespace:  testNamespace,
			UID:        types.UID("guard-dev-uid"),
			Generation: 1,
			Spec: devicesv1alpha1.DeviceSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
			},
		}

		foreignPVC := &corev1.PersistentVolumeClaim{
			Name:      "foreign-pvc",
			Namespace: testNamespace,
		}
		foreignSecret := &corev1.Secret{
			Name:      "foreign-internal-token",
			Namespace: testNamespace,
			Type:      corev1.SecretTypeOpaque,
			Data: map[string][]byte{
				deviceobj.InternalTokenSecretKey: []byte("foreign-secret"),
			},
		}
		claimedPod := &corev1.Pod{
			Name:      "warm-claimed-pod",
			Namespace: testNamespace,
			Labels: map[string]string{
				deviceobj.LabelDeviceName:   dev.Name,
				deviceobj.LabelWarmPoolName: testWarmPoolName,
				labelWarmPoolState:          warmPoolStateClaimed,
			},
			Annotations: map[string]string{
				deviceobj.AnnotationWarmPoolPVC:                 foreignPVC.Name,
				deviceobj.AnnotationWarmPoolInternalTokenSecret: foreignSecret.Name,
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				PodIP: "10.0.0.99",
				Conditions: []corev1.PodCondition{
					{
						Type:   corev1.PodReady,
						Status: corev1.ConditionTrue,
					},
				},
			},
		}

		fakeClient := k8stest.NewFakeClient(t, def, otherDev, dev, foreignPVC, foreignSecret, claimedPod)
		require.NoError(t, controllerutil.SetControllerReference(otherDev, foreignPVC, fakeClient.Scheme()))
		require.NoError(t, fakeClient.Update(ctx, foreignPVC))
		require.NoError(t, controllerutil.SetControllerReference(otherDev, foreignSecret, fakeClient.Scheme()))
		require.NoError(t, fakeClient.Update(ctx, foreignSecret))
		require.NoError(t, controllerutil.SetControllerReference(dev, claimedPod, fakeClient.Scheme()))
		require.NoError(t, fakeClient.Update(ctx, claimedPod))

		reconciler := &DeviceReconciler{
			Client:             fakeClient,
			APIReader:          fakeClient,
			Scheme:             fakeClient.Scheme(),
			NewLifecycleClient: new(fakeLifecycleClient).open,
		}
		req := ctrl.Request{Namespace: testNamespace, Name: dev.Name}

		// Rejects foreign-owned PVC without adopting it.
		_, err := reconciler.Reconcile(ctx, req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "refusing to adopt PVC")

		var checkPVC corev1.PersistentVolumeClaim
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: foreignPVC.Name}, &checkPVC))
		assert.True(t, metav1.IsControlledBy(&checkPVC, otherDev), "foreign PVC must remain owned by original controller")

		// Now transfer PVC to dev so we reach the Secret check and verify foreign Secret is also rejected.
		checkPVC.OwnerReferences = nil
		require.NoError(t, controllerutil.SetControllerReference(dev, &checkPVC, fakeClient.Scheme()))
		require.NoError(t, fakeClient.Update(ctx, &checkPVC))

		_, err = reconciler.Reconcile(ctx, req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "refusing to adopt Secret")

		var checkSec corev1.Secret
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: foreignSecret.Name}, &checkSec))
		assert.True(t, metav1.IsControlledBy(&checkSec, otherDev), "foreign Secret must remain owned by original controller")
	})
}

func TestDeviceReconcilerGuestBootStates(t *testing.T) {
	t.Parallel()

	t.Run("tracks guest Stopped -> Start -> Booting -> Running -> Failed transitions", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		def := sampleDeviceDefinition()
		dev := &devicesv1alpha1.Device{
			Name:       "duo-guest-states",
			Namespace:  testNamespace,
			Generation: 1,
			Spec: devicesv1alpha1.DeviceSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
			},
		}

		fakeClient := k8stest.NewFakeClient(t, def, dev)
		lc := &fakeLifecycleClient{
			statusResp: &devicev1alpha1.GetStatusResponse{
				State: devicev1alpha1.GuestState_GUEST_STATE_STOPPED,
			},
		}
		reconciler := &DeviceReconciler{
			Client:             fakeClient,
			APIReader:          fakeClient,
			Scheme:             fakeClient.Scheme(),
			NewLifecycleClient: lc.open,
		}
		req := ctrl.Request{Namespace: testNamespace, Name: dev.Name}

		// Reconcile 1: creates cold Pod.
		_, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		var updated devicesv1alpha1.Device
		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))

		var pod corev1.Pod
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: updated.Status.RuntimePodName}, &pod))
		pod.Status.Phase = corev1.PodRunning
		pod.Status.PodIP = "10.0.0.77"
		pod.Status.Conditions = []corev1.PodCondition{
			{
				Type:   corev1.PodReady,
				Status: corev1.ConditionTrue,
			},
		}
		require.NoError(t, fakeClient.Status().Update(ctx, &pod))

		// Reconcile 2: guest is STOPPED -> calls Start and reports Booting.
		res, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, bootPollInterval, res.RequeueAfter)
		assert.Equal(t, 1, lc.startCalls)

		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
		assert.Equal(t, devicesv1alpha1.DevicePhaseBooting, updated.Status.Phase)
		assert.False(t, meta.IsStatusConditionTrue(updated.Status.Conditions, devicesv1alpha1.DeviceConditionReady))

		// Reconcile 3: guest is BOOTING -> stays Booting with progress message.
		lc.mu.Lock()
		lc.statusResp = &devicev1alpha1.GetStatusResponse{
			State:   devicev1alpha1.GuestState_GUEST_STATE_BOOTING,
			Message: "Fetching iOS simulator runtime 24B91016s",
		}
		lc.mu.Unlock()

		res, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, bootPollInterval, res.RequeueAfter)

		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
		assert.Equal(t, devicesv1alpha1.DevicePhaseBooting, updated.Status.Phase)
		readyCond := meta.FindStatusCondition(updated.Status.Conditions, devicesv1alpha1.DeviceConditionReady)
		require.NotNil(t, readyCond)
		assert.Contains(t, readyCond.Message, "Fetching iOS simulator runtime")

		// Reconcile 4: guest is RUNNING -> transitions to Running, Ready=True, and keeps health polling enabled even without idleTimeout.
		lc.mu.Lock()
		lc.statusResp = &devicev1alpha1.GetStatusResponse{
			State: devicev1alpha1.GuestState_GUEST_STATE_RUNNING,
		}
		lc.mu.Unlock()

		res, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, idlePollInterval, res.RequeueAfter)

		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
		assert.Equal(t, devicesv1alpha1.DevicePhaseRunning, updated.Status.Phase)
		assert.True(t, meta.IsStatusConditionTrue(updated.Status.Conditions, devicesv1alpha1.DeviceConditionReady))

		// Reconcile 5: guest crashes with oversized 40 KiB error -> transitions to Failed with bounded condition message preserving tail.
		oversizedErr := strings.Repeat("A", 40*1024) + "guest process exited: exit status 1"

		lc.mu.Lock()
		lc.statusResp = &devicev1alpha1.GetStatusResponse{
			State:   devicev1alpha1.GuestState_GUEST_STATE_FAILED,
			Message: oversizedErr,
		}
		lc.mu.Unlock()

		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
		assert.Equal(t, devicesv1alpha1.DevicePhaseFailed, updated.Status.Phase)
		assert.False(t, meta.IsStatusConditionTrue(updated.Status.Conditions, devicesv1alpha1.DeviceConditionReady))
		readyCond = meta.FindStatusCondition(updated.Status.Conditions, devicesv1alpha1.DeviceConditionReady)
		require.NotNil(t, readyCond)
		assert.Equal(t, "GuestFailed", readyCond.Reason)
		assert.LessOrEqual(t, len(readyCond.Message), maxConditionMessageBytes)
		assert.Contains(t, readyCond.Message, "guest process exited: exit status 1")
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

		ctx := context.Background()
		def := sampleDeviceDefinition()
		dev := &devicesv1alpha1.Device{
			Name:       "duo-start-errors",
			Namespace:  testNamespace,
			Generation: 1,
			Spec: devicesv1alpha1.DeviceSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
			},
		}

		fakeClient := k8stest.NewFakeClient(t, def, dev)
		lc := &fakeLifecycleClient{
			statusResp: &devicev1alpha1.GetStatusResponse{
				State: devicev1alpha1.GuestState_GUEST_STATE_STOPPED,
			},
		}
		reconciler := &DeviceReconciler{
			Client:             fakeClient,
			APIReader:          fakeClient,
			Scheme:             fakeClient.Scheme(),
			NewLifecycleClient: lc.open,
		}
		req := ctrl.Request{Namespace: testNamespace, Name: dev.Name}

		_, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		var updated devicesv1alpha1.Device
		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))

		var pod corev1.Pod
		require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: updated.Status.RuntimePodName}, &pod))
		pod.Status.Phase = corev1.PodRunning
		pod.Status.PodIP = "10.0.0.78"
		pod.Status.Conditions = []corev1.PodCondition{
			{
				Type:   corev1.PodReady,
				Status: corev1.ConditionTrue,
			},
		}
		require.NoError(t, fakeClient.Status().Update(ctx, &pod))

		transientErrors := []error{
			status.Error(codes.DeadlineExceeded, "context deadline exceeded"),
			status.Error(codes.Unavailable, "transport is closing"),
			status.Error(codes.Canceled, "request canceled"),
			status.Error(codes.ResourceExhausted, "busy"),
			context.DeadlineExceeded,
		}

		for _, transientErr := range transientErrors {
			lc.mu.Lock()
			lc.startErr = transientErr
			lc.mu.Unlock()

			res, recErr := reconciler.Reconcile(ctx, req)
			require.NoError(t, recErr)
			assert.Equal(t, bootPollInterval, res.RequeueAfter, "transient Start error %v should requeue", transientErr)

			require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
			assert.Equal(t, devicesv1alpha1.DevicePhaseBooting, updated.Status.Phase, "transient Start error %v must not fail Device", transientErr)

			readyCond := meta.FindStatusCondition(updated.Status.Conditions, devicesv1alpha1.DeviceConditionReady)
			require.NotNil(t, readyCond)
			assert.Equal(t, metav1.ConditionFalse, readyCond.Status)
			assert.Equal(t, "Booting", readyCond.Reason)
		}

		// Recovery once Start succeeds.
		lc.mu.Lock()
		lc.startErr = nil
		lc.startResp = &devicev1alpha1.StartResponse{
			State: devicev1alpha1.GuestState_GUEST_STATE_RUNNING,
		}
		lc.mu.Unlock()

		_, err = reconciler.Reconcile(ctx, req)
		require.NoError(t, err)

		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
		assert.Equal(t, devicesv1alpha1.DevicePhaseRunning, updated.Status.Phase)

		// Permanent Start error still fails closed.
		lc.mu.Lock()
		lc.statusResp = &devicev1alpha1.GetStatusResponse{
			State: devicev1alpha1.GuestState_GUEST_STATE_STOPPED,
		}
		lc.startResp = nil
		lc.startErr = status.Error(codes.FailedPrecondition, "no installed simulator runtime")
		lc.mu.Unlock()

		res, err := reconciler.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Zero(t, res.RequeueAfter)

		require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
		assert.Equal(t, devicesv1alpha1.DevicePhaseFailed, updated.Status.Phase)

		readyCond := meta.FindStatusCondition(updated.Status.Conditions, devicesv1alpha1.DeviceConditionReady)
		require.NotNil(t, readyCond)
		assert.Equal(t, "GuestFailed", readyCond.Reason)
		assert.Contains(t, readyCond.Message, "no installed simulator runtime")
	})
}
