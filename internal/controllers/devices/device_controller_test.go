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

package devices_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	devicescontroller "github.com/nekomeowww/rc/internal/controllers/devices"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/deviceproto"
)

const (
	testNamespace       = "default"
	testWorkspaceName   = "dev-ws"
	testDevicePrimary   = "duo-1"
	testDeviceIdle      = "duo-idle"
	testDeviceStreaming = "duo-streaming"
	testRCKubeImage     = "example.com/rc-kube:latest"
)

type fakeActivityChecker struct {
	resp *deviceproto.ActivityResponse
	err  error
}

func (f fakeActivityChecker) FetchActivity(_ context.Context, _ string, _ int32, _ string) (*deviceproto.ActivityResponse, error) {
	return f.resp, f.err
}

func sampleDefinition() *devicesv1alpha1.DeviceDefinition {
	sc := "local-nvme"
	gpuMem := resource.MustParse("3Gi")
	storageSize := resource.MustParse("8Gi")
	idle := metav1.Duration{Duration: 15 * time.Minute}

	return &devicesv1alpha1.DeviceDefinition{
		Name: "iphone-duo-ios-27-2",
		Spec: devicesv1alpha1.DeviceDefinitionSpec{
			Platform:    devicesv1alpha1.DevicePlatformAppleiOS,
			Driver:      devicesv1alpha1.DeviceDriverEmulatorx86Sim,
			DisplayName: "iPhone Duo (iOS 27.2)",
			Model:       "iphone-duo",
			OS: devicesv1alpha1.DeviceOSInfo{
				Name:         "iOS",
				Version:      "27.2",
				Build:        "24B91016s",
				Architecture: "arm64",
			},
			Image: "example.com/rc-x86sim:0.13.1",
			Assets: []devicesv1alpha1.DeviceImageAsset{
				{
					Name:       "applesim",
					Kind:       devicesv1alpha1.DeviceAssetKindSimulatorParts,
					Image:      "example.com/apple/applesim:27.3",
					MountPath:  "/mnt/applesim",
					TargetPath: "/root/.local/share/x86sim/applesim",
				},
			},
			FormFactor: devicesv1alpha1.DeviceFormFactor{
				Category:             devicesv1alpha1.DeviceFormCategoryFoldablePhone,
				ScreenWidth:          1398,
				ScreenHeight:         2034,
				UnfoldedScreenWidth:  2853,
				UnfoldedScreenHeight: 2007,
				Foldable:             true,
				Buttons: []devicesv1alpha1.DeviceHardwareButton{
					devicesv1alpha1.DeviceButtonSide,
					devicesv1alpha1.DeviceButtonVolUp,
					devicesv1alpha1.DeviceButtonVolDown,
					devicesv1alpha1.DeviceButtonAction,
				},
			},
			Defaults: devicesv1alpha1.DeviceRuntimeDefaults{
				StorageSize:      &storageSize,
				StorageClassName: &sc,
				GPU: &devicesv1alpha1.DeviceGPU{
					Count:  1,
					Memory: &gpuMem,
				},
				Fidelity:    devicesv1alpha1.DeviceFidelityFast,
				IdleTimeout: &idle,
			},
		},
	}
}

func TestDeviceReconciler(t *testing.T) {
	t.Parallel()

	t.Run("provisions the device runtime", func(t *testing.T) {
		t.Parallel()

		asserts := assert.New(t)
		requires := require.New(t)

		def := sampleDefinition()
		ws := &workspacesv1alpha1.Workspace{
			Name:      testWorkspaceName,
			Namespace: testNamespace,
		}
		dev := &devicesv1alpha1.Device{
			Name:       testDevicePrimary,
			Namespace:  testNamespace,
			Generation: 1,
			Spec: devicesv1alpha1.DeviceSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
				Attachments: []devicesv1alpha1.DeviceWorkspaceAttachment{
					{
						WorkspaceName: testWorkspaceName,
						Alias:         "primary-duo",
					},
				},
			},
		}

		c := k8stest.NewFakeClient(t, def, ws, dev)
		reconciler := &devicescontroller.DeviceReconciler{
			Client:      c,
			Scheme:      k8stest.NewScheme(t),
			RCKubeImage: testRCKubeImage,
		}

		_, err := reconciler.Reconcile(t.Context(), ctrl.Request{
			Namespace: testNamespace,
			Name:      testDevicePrimary,
		})
		requires.NoError(err)

		var gotPod corev1.Pod
		requires.NoError(c.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: testDevicePrimary}, &gotPod))
		requires.NotNil(gotPod.Spec.SecurityContext)
		requires.NotNil(gotPod.Spec.SecurityContext.RunAsNonRoot)
		requires.NotNil(gotPod.Spec.SecurityContext.RunAsUser)
		asserts.True(*gotPod.Spec.SecurityContext.RunAsNonRoot)
		asserts.Equal(int64(1000), *gotPod.Spec.SecurityContext.RunAsUser)

		var foundImageVol bool

		for _, v := range gotPod.Spec.Volumes {
			if v.Name == "asset-applesim" && v.Image != nil {
				foundImageVol = true

				asserts.Equal("example.com/apple/applesim:27.3", v.Image.Reference)
			}
		}

		asserts.True(foundImageVol, "expected ImageVolume for applesim asset")

		requires.NotEmpty(gotPod.Spec.Containers, "runtime needs a container")
		gpuQty := gotPod.Spec.Containers[0].Resources.Limits["nvidia.com/gpu"]
		asserts.Equal(int64(1), gpuQty.Value())

		var gotPVC corev1.PersistentVolumeClaim
		requires.NoError(c.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: "device-" + dev.Name + "-state"}, &gotPVC))

		var gotSecret corev1.Secret
		requires.NoError(c.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: dev.Name + "-device-token"}, &gotSecret))
		asserts.NotEmpty(gotSecret.Data[deviceproto.AccessTokenSecretKey])

		var gotSvc corev1.Service
		requires.NoError(c.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: "device-" + dev.Name}, &gotSvc))
		asserts.Len(gotSvc.Spec.Ports, 2)

		var updated devicesv1alpha1.Device
		requires.NoError(c.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: testDevicePrimary}, &updated))
		asserts.Equal([]string{testWorkspaceName}, updated.Status.AttachedWorkspaces)
		asserts.Equal("device-"+dev.Name, updated.Status.ServiceName)
		asserts.Equal("http://device-duo-1.default.svc.cluster.local:44773", updated.Status.ControlEndpoint)
		asserts.Equal("http://device-duo-1.default.svc.cluster.local:7380", updated.Status.StreamEndpoint)
	})

	t.Run("suspends an idle device", func(t *testing.T) {
		t.Parallel()

		asserts := assert.New(t)
		requires := require.New(t)

		now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
		stale := metav1.NewTime(now.Add(-20 * time.Minute))

		def := sampleDefinition()
		dev := &devicesv1alpha1.Device{
			Name:       testDeviceIdle,
			Namespace:  testNamespace,
			Generation: 1,
			Spec: devicesv1alpha1.DeviceSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
			},
			Status: devicesv1alpha1.DeviceStatus{
				LastActivityTime: &stale,
				RunningSince:     &stale,
			},
		}
		pod := &corev1.Pod{
			Name:      testDeviceIdle,
			Namespace: testNamespace,
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				PodIP: "10.0.0.10",
				Conditions: []corev1.PodCondition{
					{
						Type:   corev1.PodReady,
						Status: corev1.ConditionTrue,
					},
				},
			},
		}
		pvc := &corev1.PersistentVolumeClaim{
			Name:      "device-duo-idle-state",
			Namespace: testNamespace,
			Status: corev1.PersistentVolumeClaimStatus{
				Phase: corev1.ClaimBound,
			},
		}

		c := k8stest.NewFakeClient(t, def, dev, pod, pvc)
		reconciler := &devicescontroller.DeviceReconciler{
			Client: c,
			Scheme: k8stest.NewScheme(t),
			Clock:  func() time.Time { return now },
			Activity: fakeActivityChecker{
				resp: &deviceproto.ActivityResponse{
					LastActivity:  &stale.Time,
					ActiveStreams: 0,
				},
			},
		}

		res, err := reconciler.Reconcile(t.Context(), ctrl.Request{
			Namespace: testNamespace,
			Name:      testDeviceIdle,
		})
		requires.NoError(err)
		asserts.Positive(res.RequeueAfter)

		var updated devicesv1alpha1.Device
		requires.NoError(c.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: testDeviceIdle}, &updated))
		asserts.Equal(devicesv1alpha1.DeviceDesiredStateSuspended, updated.Spec.DesiredState)
	})

	t.Run("keeps a device with an active display stream running", func(t *testing.T) {
		t.Parallel()

		asserts := assert.New(t)
		requires := require.New(t)

		now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
		stale := metav1.NewTime(now.Add(-20 * time.Minute))

		def := sampleDefinition()
		dev := &devicesv1alpha1.Device{
			Name:       testDeviceStreaming,
			Namespace:  testNamespace,
			Generation: 1,
			Spec: devicesv1alpha1.DeviceSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: def.Name,
				},
			},
			Status: devicesv1alpha1.DeviceStatus{
				LastActivityTime: &stale,
				RunningSince:     &stale,
			},
		}
		pod := &corev1.Pod{
			Name:      testDeviceStreaming,
			Namespace: testNamespace,
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				PodIP: "10.0.0.11",
				Conditions: []corev1.PodCondition{
					{
						Type:   corev1.PodReady,
						Status: corev1.ConditionTrue,
					},
				},
			},
		}
		pvc := &corev1.PersistentVolumeClaim{
			Name:      "device-duo-streaming-state",
			Namespace: testNamespace,
			Status: corev1.PersistentVolumeClaimStatus{
				Phase: corev1.ClaimBound,
			},
		}

		c := k8stest.NewFakeClient(t, def, dev, pod, pvc)
		reconciler := &devicescontroller.DeviceReconciler{
			Client: c,
			Scheme: k8stest.NewScheme(t),
			Clock:  func() time.Time { return now },
			Activity: fakeActivityChecker{
				resp: &deviceproto.ActivityResponse{
					LastActivity:  &stale.Time,
					ActiveStreams: 1,
				},
			},
		}

		_, err := reconciler.Reconcile(t.Context(), ctrl.Request{
			Namespace: testNamespace,
			Name:      testDeviceStreaming,
		})
		requires.NoError(err)

		var updated devicesv1alpha1.Device
		requires.NoError(c.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: testDeviceStreaming}, &updated))
		asserts.NotEqual(devicesv1alpha1.DeviceDesiredStateSuspended, updated.Spec.DesiredState)
		asserts.Equal(int32(1), updated.Status.ActiveStreams)
	})
}

// ROOT CAUSE:
//
// An errored or unanswered runtime activity probe was treated as idleness,
// immediately suspending an active Device. Unknown activity must restart the
// idle clock, as Workspace retention does, while maxRunDuration remains a cap.
// Reference: https://github.com/nekomeowww/rc/pull/393
func TestDeviceIdleProbe(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		activity  fakeActivityChecker
		maxRun    bool
		suspended bool
	}{
		{
			name:     "restarts idle clock on a probe error",
			activity: fakeActivityChecker{err: errors.New("activity unavailable")},
		},
		{name: "restarts idle clock on an unanswered probe"},
		{
			name:      "still honors maximum run duration",
			activity:  fakeActivityChecker{err: errors.New("activity unavailable")},
			maxRun:    true,
			suspended: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			asserts := assert.New(t)
			requires := require.New(t)

			now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
			stale := metav1.NewTime(now.Add(-time.Hour))
			def := sampleDefinition()

			dev := &devicesv1alpha1.Device{
				Name:      testDeviceIdle,
				Namespace: testNamespace,
				Spec:      devicesv1alpha1.DeviceSpec{DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{Name: def.Name}},
				Status:    devicesv1alpha1.DeviceStatus{LastActivityTime: &stale, RunningSince: &stale},
			}
			if tc.maxRun {
				dev.Spec.MaxRunDuration = &metav1.Duration{Duration: 30 * time.Minute}
			}

			pod := &corev1.Pod{
				Name:      dev.Name,
				Namespace: dev.Namespace,
				Status: corev1.PodStatus{
					Phase:      corev1.PodRunning,
					PodIP:      "192.0.2.10",
					Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
				},
			}
			c := k8stest.NewFakeClient(t, def, dev, pod)
			r := &devicescontroller.DeviceReconciler{
				Client:   c,
				Scheme:   k8stest.NewScheme(t),
				Clock:    func() time.Time { return now },
				Activity: tc.activity,
			}
			req := ctrl.Request{Namespace: dev.Namespace, Name: dev.Name}
			result, err := r.Reconcile(t.Context(), req)
			requires.NoError(err)
			requires.NoError(c.Get(t.Context(), types.NamespacedName{Namespace: dev.Namespace, Name: dev.Name}, dev))

			if tc.suspended {
				asserts.Equal(devicesv1alpha1.DeviceDesiredStateSuspended, dev.Spec.DesiredState)
			} else {
				asserts.NotEqual(devicesv1alpha1.DeviceDesiredStateSuspended, dev.Spec.DesiredState)
				requires.NotNil(dev.Status.LastActivityTime)
				asserts.WithinDuration(now, dev.Status.LastActivityTime.Time, time.Second)
				asserts.Equal(def.Spec.Defaults.IdleTimeout.Duration, result.RequeueAfter)
				// Before the restarted deadline, the next reconcile must not suspend.
				r.Clock = func() time.Time { return now.Add(time.Minute) }
				_, err = r.Reconcile(t.Context(), req)
				requires.NoError(err)
				requires.NoError(c.Get(t.Context(), types.NamespacedName{Namespace: dev.Namespace, Name: dev.Name}, dev))
				asserts.NotEqual(devicesv1alpha1.DeviceDesiredStateSuspended, dev.Spec.DesiredState)
			}
		})
	}
}
