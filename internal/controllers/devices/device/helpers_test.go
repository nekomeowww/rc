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
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/clock"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
)

const (
	testNamespace    = "default"
	testWarmPoolName = "duo-warm"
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

func (f *fakeLifecycleClient) setStatus(resp *devicev1alpha1.GetStatusResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.statusResp = resp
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

func sampleDevice(name string) *devicesv1alpha1.Device {
	return &devicesv1alpha1.Device{
		Name:       name,
		Namespace:  testNamespace,
		UID:        types.UID(name + "-uid"),
		Generation: 1,
		Spec: devicesv1alpha1.DeviceSpec{
			DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
				Name: sampleDeviceDefinition().Name,
			},
		},
	}
}

// harness runs the Device controller against a fake cluster. cached counts
// the calls through the informer-backed client and live the uncached ones.
type harness struct {
	t        *testing.T
	ctx      context.Context
	base     client.WithWatch
	cached   *k8stest.CallCounter
	live     *k8stest.CallCounter
	recorder *events.FakeRecorder
	lc       *fakeLifecycleClient
	r        *DeviceReconciler
}

type harnessOption func(*harness)

func withClock(clk clock.PassiveClock) harnessOption {
	return func(h *harness) { h.r.Clock = clk }
}

func withLifecycle(lc *fakeLifecycleClient) harnessOption {
	return func(h *harness) {
		h.lc = lc
		h.r.NewLifecycleClient = lc.open
	}
}

func newHarness(t *testing.T, objs []client.Object, opts ...harnessOption) *harness {
	t.Helper()

	base := k8stest.NewFakeClientBuilder(t, objs...).
		WithIndex(new(devicesv1alpha1.Device), runtimeDefinitionIndex.Field, func(obj client.Object) []string {
			dev, _ := obj.(*devicesv1alpha1.Device)
			return runtimeDefinitionIndex.Extract(dev)
		}).
		Build()

	h := &harness{
		t:        t,
		ctx:      context.Background(),
		base:     base,
		cached:   k8stest.NewCallCounter(),
		live:     k8stest.NewCallCounter(),
		recorder: events.NewFakeRecorder(100),
		lc:       new(fakeLifecycleClient),
	}
	h.r = &DeviceReconciler{
		Client:             h.cached.Wrap(base),
		APIReader:          h.live.Wrap(base),
		Scheme:             base.Scheme(),
		Recorder:           h.recorder,
		NewLifecycleClient: h.lc.open,
	}

	for _, opt := range opts {
		opt(h)
	}

	return h
}

func (h *harness) reconcile(name string) (ctrl.Result, error) {
	h.t.Helper()

	return h.r.Reconcile(h.ctx, ctrl.Request{Namespace: testNamespace, Name: name})
}

func (h *harness) mustReconcile(name string) ctrl.Result {
	h.t.Helper()

	res, err := h.reconcile(name)
	require.NoError(h.t, err)

	return res
}

func (h *harness) device(name string) *devicesv1alpha1.Device {
	h.t.Helper()

	var dev devicesv1alpha1.Device
	require.NoError(h.t, h.base.Get(h.ctx, types.NamespacedName{Namespace: testNamespace, Name: name}, &dev))

	return &dev
}

func (h *harness) pod(name string) *corev1.Pod {
	h.t.Helper()

	var pod corev1.Pod
	require.NoError(h.t, h.base.Get(h.ctx, types.NamespacedName{Namespace: testNamespace, Name: name}, &pod))

	return &pod
}

// markPodReady makes the Device Pod Running and Ready with ip.
func (h *harness) markPodReady(name, ip string) {
	h.t.Helper()

	pod := h.pod(name)
	pod.Status.Phase = corev1.PodRunning
	pod.Status.PodIP = ip
	pod.Status.Conditions = []corev1.PodCondition{
		{
			Type:   corev1.PodReady,
			Status: corev1.ConditionTrue,
		},
	}
	require.NoError(h.t, h.base.Status().Update(h.ctx, pod))
}

// updateSpec applies mutate to the Device spec, as a user would.
func (h *harness) updateSpec(name string, mutate func(*devicesv1alpha1.Device)) {
	h.t.Helper()

	dev := h.device(name)
	mutate(dev)
	require.NoError(h.t, h.base.Update(h.ctx, dev))
}

// drainEvents returns the Events recorded so far.
func (h *harness) drainEvents() []string {
	var out []string

	for {
		select {
		case ev := <-h.recorder.Events:
			out = append(out, ev)
		default:
			return out
		}
	}
}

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
