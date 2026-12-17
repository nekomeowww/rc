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
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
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
	mu           sync.Mutex
	pauseCalls   int
	resumeCalls  int
	stopCalls    int
	statusResp   *devicev1alpha1.GetStatusResponse
	lastAuthTok  string
	lastPodIP    string
	lastPortUsed int32
}

func (f *fakeLifecycleClient) GetStatus(_ context.Context, podIP string, port int32, token string) (*devicev1alpha1.GetStatusResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.lastPodIP = podIP
	f.lastPortUsed = port
	f.lastAuthTok = token

	if f.statusResp != nil {
		return f.statusResp, nil
	}

	return &devicev1alpha1.GetStatusResponse{
		State: devicev1alpha1.GuestState_GUEST_STATE_RUNNING,
	}, nil
}

func (f *fakeLifecycleClient) Start(_ context.Context, _ string, _ int32, _ string) error {
	return nil
}

func (f *fakeLifecycleClient) Stop(_ context.Context, podIP string, port int32, token string, _ bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.stopCalls++
	f.lastPodIP = podIP
	f.lastPortUsed = port
	f.lastAuthTok = token

	return nil
}

func (f *fakeLifecycleClient) Reboot(_ context.Context, _ string, _ int32, _ string, _ bool) error {
	return nil
}

func (f *fakeLifecycleClient) Pause(_ context.Context, podIP string, port int32, token string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.pauseCalls++
	f.lastPodIP = podIP
	f.lastPortUsed = port
	f.lastAuthTok = token

	return nil
}

func (f *fakeLifecycleClient) Resume(_ context.Context, podIP string, port int32, token string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.resumeCalls++
	f.lastPodIP = podIP
	f.lastPortUsed = port
	f.lastAuthTok = token

	return nil
}

func sampleDeviceDefinition() *devicesv1alpha1.DeviceDefinition {
	return &devicesv1alpha1.DeviceDefinition{
		Name:       "iphone-duo-ios-27-2",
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

func TestDeviceReconcilerColdBootAndPortIsolation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	def := sampleDeviceDefinition()
	dev := &devicesv1alpha1.Device{
		Name:       testDeviceOne,
		Namespace:  testNamespace,
		Generation: 1,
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

	// Verify internal lifecycle port is NEVER advertised in status.endpoints or Service.
	for _, ep := range updated.Status.Endpoints {
		assert.NotEqual(t, DefaultInternalLifecyclePort, ep.Port)
	}

	var svc corev1.Service
	require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: deviceServiceName(testDeviceOne)}, &svc))
	require.Len(t, svc.Spec.Ports, 2)

	for _, port := range svc.Spec.Ports {
		assert.NotEqual(t, DefaultInternalLifecyclePort, port.Port)
	}

	// Verify Workspace projected Secret was created with manifest.json and scoped token.
	var wsSecret corev1.Secret
	require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: workspaceDevicesSecretName("ws-dev")}, &wsSecret))
	assert.NotEmpty(t, wsSecret.Data["token-primary-duo"])

	var manifest workspaceDeviceManifest
	require.NoError(t, json.Unmarshal(wsSecret.Data["manifest.json"], &manifest))
	require.Len(t, manifest.Devices, 1)
	assert.Equal(t, "primary-duo", manifest.Devices[0].Alias)

	// Verify Pod mounts OCI ImageVolume and dedicated internal token Secret.
	var pod corev1.Pod
	require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: updated.Status.RuntimePodName}, &pod))

	hasImageVol := false
	for _, vol := range pod.Spec.Volumes {
		if vol.Image != nil && vol.Image.Reference == "registry.example.com/apple/applesim:27.3" {
			hasImageVol = true
		}
	}

	assert.True(t, hasImageVol, "Pod should mount OCI ImageVolume asset")
}

func TestDeviceReconcilerDriverMismatchFailFast(t *testing.T) {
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
}

func TestDeviceReconcilerPauseResumeAndGracefulSuspend(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 12, 18, 3, 0, 0, 0, time.UTC)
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
		Scheme:          fakeClient.Scheme(),
		LifecycleClient: lc,
		Now:             func() time.Time { return now },
	}

	req := ctrl.Request{Namespace: testNamespace, Name: "duo-life"}
	_, err := reconciler.Reconcile(ctx, req)
	require.NoError(t, err)

	// Mark Pod Ready with an IP.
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
	assert.Equal(t, DefaultInternalLifecyclePort, lc.lastPortUsed)

	// Transition back to Running -> calls internal gRPC Resume.
	require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
	updated.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStateRunning
	require.NoError(t, fakeClient.Update(ctx, &updated))
	_, err = reconciler.Reconcile(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, 1, lc.resumeCalls)

	// Transition to Suspended -> calls graceful Stop before deleting Pod, preserves PVC.
	require.NoError(t, fakeClient.Get(ctx, req.NamespacedName, &updated))
	pvcName := updated.Status.StateVolumeClaimName
	podName := updated.Status.RuntimePodName
	updated.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStateSuspended
	require.NoError(t, fakeClient.Update(ctx, &updated))
	_, err = reconciler.Reconcile(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, 1, lc.stopCalls)

	err = fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: podName}, &corev1.Pod{})
	assert.True(t, apierrors.IsNotFound(err), "Pod should be deleted on Suspended")

	var pvc corev1.PersistentVolumeClaim
	require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: pvcName}, &pvc))
}

func TestDeviceReconcilerPreservesRunningPodWhenDefinitionDeleted(t *testing.T) {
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
		Scheme:          fakeClient.Scheme(),
		LifecycleClient: &fakeLifecycleClient{},
	}
	req := ctrl.Request{Namespace: testNamespace, Name: "duo-orphan-def"}

	_, err := reconciler.Reconcile(ctx, req)
	require.NoError(t, err)

	// Delete DeviceDefinition while Pod exists.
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
}
