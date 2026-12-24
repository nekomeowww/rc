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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/output"
)

const (
	testNamespace      = "default"
	testDeviceCLI      = "duo-cli"
	testDefinitionName = "iphone-duo-ios-27-2"
	testStreamEndpoint = "stream"
	testPortPair       = "8888:7380"
)

func sampleDef() *devicesv1alpha1.DeviceDefinition {
	return &devicesv1alpha1.DeviceDefinition{
		ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
			Name: testDefinitionName,
		},
		Spec: devicesv1alpha1.DeviceDefinitionSpec{
			Platform: devicesv1alpha1.DevicePlatformAppleiOS,
			Driver: devicedef.DriverConfig{
				X86Sim: &devicedef.X86SimDriverConfig{
					Fidelity:    devicedef.FidelityFast,
					DisplayPort: 7380,
				},
			},
			DisplayName: "iPhone Duo",
			Model:       "iphone-duo",
			OS: devicedef.OSInfo{
				Name:    "iOS",
				Version: "27.2",
				Build:   "24B91016s",
			},
			Image: "registry.example.com/rc/x86sim:0.13.1",
			Endpoints: []devicedef.EndpointSpec{
				{
					Name:      testStreamEndpoint,
					Protocol:  devicedef.EndpointProtocolStream,
					Transport: devicedef.EndpointTransportWebSocket,
					Port:      7380,
				},
			},
			FormFactor: devicedef.FormFactor{
				Category: devicedef.FormCategoryFoldablePhone,
				Foldable: true,
			},
		},
	}
}

func TestBuildDeviceFromOptions(t *testing.T) {
	t.Parallel()

	x86Def := sampleDef()

	peachDef := sampleDef()
	peachDef.Name = "iphone-peach"
	peachDef.Spec.Driver = devicedef.DriverConfig{
		PeachSim: &devicedef.PeachSimDriverConfig{
			Fidelity: devicedef.FidelityFast,
		},
	}

	androidDef := sampleDef()
	androidDef.Name = "pixel-9"
	androidDef.Spec.Platform = devicesv1alpha1.DevicePlatformAndroid
	androidDef.Spec.Driver = devicedef.DriverConfig{
		Android: &devicedef.AndroidDriverConfig{},
	}

	testCases := []struct {
		name      string
		devName   string
		def       *devicesv1alpha1.DeviceDefinition
		opts      createOptions
		wantErr   string
		checkSpec func(*testing.T, *devicesv1alpha1.Device)
	}{
		{
			name:    "builds full x86Sim device spec",
			devName: testDeviceCLI,
			def:     x86Def,
			opts: createOptions{
				definition:       x86Def.Name,
				warmPool:         "duo-warm",
				image:            "registry.example.com/custom:1",
				runtimeClassName: "kata-clh",
				fidelity:         "High",
				gpuCount:         1,
				gpuVRAM:          "3Gi",
				deviceClassName:  "gpu.example.com",
				storageClass:     "local-path",
				storageSize:      "16Gi",
				workspaces:       []string{"ws-1", ""},
				imagePullSecrets: []string{"regcred", ""},
				idleTimeout:      30 * time.Minute,
			},
			checkSpec: func(t *testing.T, dev *devicesv1alpha1.Device) {
				t.Helper()

				require.NotNil(t, dev.Spec.DriverOverride)
				require.NotNil(t, dev.Spec.DriverOverride.X86Sim)
				assert.Equal(t, devicedef.FidelityHigh, dev.Spec.DriverOverride.X86Sim.Fidelity)
				require.NotNil(t, dev.Spec.GPU)
				assert.Equal(t, uint32(1), dev.Spec.GPU.Count)
				assert.Equal(t, "gpu.example.com", dev.Spec.GPU.DeviceClassName)
				require.NotNil(t, dev.Spec.GPU.Memory)
				assert.Equal(t, "3Gi", dev.Spec.GPU.Memory.String())
				require.NotNil(t, dev.Spec.Storage)
				require.NotNil(t, dev.Spec.Storage.Size)
				assert.Equal(t, "16Gi", dev.Spec.Storage.Size.String())
				require.Len(t, dev.Spec.Attachments, 1)
				assert.Equal(t, "ws-1", dev.Spec.Attachments[0].WorkspaceName)
				require.Len(t, dev.Spec.ImagePullSecrets, 1)
				assert.Equal(t, "regcred", dev.Spec.ImagePullSecrets[0].Name)
				require.NotNil(t, dev.Spec.IdleTimeout)
				assert.Equal(t, 30*time.Minute, dev.Spec.IdleTimeout.Duration)
			},
		},
		{
			name:    "builds peachSim fidelity override",
			devName: "peach-dev",
			def:     peachDef,
			opts: createOptions{
				definition: peachDef.Name,
				fidelity:   "Fast",
			},
			checkSpec: func(t *testing.T, dev *devicesv1alpha1.Device) {
				t.Helper()

				require.NotNil(t, dev.Spec.DriverOverride)
				require.NotNil(t, dev.Spec.DriverOverride.PeachSim)
				assert.Equal(t, devicedef.FidelityFast, dev.Spec.DriverOverride.PeachSim.Fidelity)
			},
		},
		{
			name:    "rejects empty device name",
			devName: "",
			def:     x86Def,
			opts: createOptions{
				definition: x86Def.Name,
			},
			wantErr: "device name is required",
		},
		{
			name:    "rejects invalid fidelity value",
			devName: testDeviceCLI,
			def:     x86Def,
			opts: createOptions{
				definition: x86Def.Name,
				fidelity:   "Ultra",
			},
			wantErr: "invalid --fidelity",
		},
		{
			name:    "rejects fidelity on unsupported driver",
			devName: "android-dev",
			def:     androidDef,
			opts: createOptions{
				definition: androidDef.Name,
				fidelity:   "High",
			},
			wantErr: "--fidelity is not supported",
		},
		{
			name:    "rejects zero gpu-vram",
			devName: testDeviceCLI,
			def:     x86Def,
			opts: createOptions{
				definition: x86Def.Name,
				gpuVRAM:    "0",
			},
			wantErr: "parse --gpu-vram",
		},
		{
			name:    "rejects negative storage size",
			devName: testDeviceCLI,
			def:     x86Def,
			opts: createOptions{
				definition:  x86Def.Name,
				storageSize: "-5Gi",
			},
			wantErr: "parse --size",
		},
		{
			name:    "rejects negative idle-timeout",
			devName: testDeviceCLI,
			def:     x86Def,
			opts: createOptions{
				definition:  x86Def.Name,
				idleTimeout: -time.Minute,
			},
			wantErr: "--idle-timeout must not be negative",
		},
		{
			name:    "rejects non-positive timeout when wait is enabled",
			devName: testDeviceCLI,
			def:     x86Def,
			opts: createOptions{
				definition: x86Def.Name,
				wait:       true,
				timeout:    0,
			},
			wantErr: "--timeout must be positive",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dev, err := buildDeviceFromOptions(testNamespace, tc.devName, tc.def, tc.opts)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)

				return
			}

			require.NoError(t, err)
			require.NotNil(t, dev)

			if tc.checkSpec != nil {
				tc.checkSpec(t, dev)
			}
		})
	}
}

func TestRunCreateDevice(t *testing.T) {
	t.Parallel()

	t.Run("creates device without waiting", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		def := sampleDef()
		fakeClient := k8stest.NewFakeClient(t, def)

		var out bytes.Buffer

		cmd := &cobra.Command{}
		cmd.SetOut(&out)

		err := runCreateDevice(ctx, fakeClient, testNamespace, testDeviceCLI, createOptions{
			definition: def.Name,
			wait:       false,
		}, cmd)
		require.NoError(t, err)
		assert.Contains(t, out.String(), "Created Device default/duo-cli")
	})

	t.Run("waits until Ready condition is true", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		def := sampleDef()
		baseClient := k8stest.NewFakeClient(t, def)

		var polls atomic.Int32

		intercepted := interceptor.NewClient(baseClient, interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				err := c.Get(ctx, key, obj, opts...)
				if err != nil {
					return err
				}

				if dev, ok := obj.(*devicesv1alpha1.Device); ok && polls.Add(1) >= 2 {
					dev.Status.Phase = devicesv1alpha1.DevicePhaseRunning
					dev.Status.RuntimePodName = "duo-cli-pod"
					dev.Status.Endpoints = []devicesv1alpha1.DeviceEndpointStatus{
						{
							Name: testStreamEndpoint,
							Port: 7380,
						},
					}
					dev.Status.Conditions = []metav1.Condition{
						{
							Type:   devicesv1alpha1.DeviceConditionReady,
							Status: metav1.ConditionTrue,
						},
					}
				}

				return nil
			},
		})

		var out, errOut bytes.Buffer

		cmd := &cobra.Command{}
		cmd.SetOut(&out)
		cmd.SetErr(&errOut)

		err := runCreateDevice(ctx, intercepted, testNamespace, testDeviceCLI, createOptions{
			definition: def.Name,
			wait:       true,
			timeout:    5 * time.Second,
		}, cmd)
		require.NoError(t, err)
		assert.Contains(t, out.String(), "Device default/duo-cli is Ready")
		assert.Contains(t, out.String(), "stream:7380")
	})

	t.Run("aborts immediately when Device enters Failed phase", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		def := sampleDef()
		baseClient := k8stest.NewFakeClient(t, def)

		intercepted := interceptor.NewClient(baseClient, interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				err := c.Get(ctx, key, obj, opts...)
				if err != nil {
					return err
				}

				if dev, ok := obj.(*devicesv1alpha1.Device); ok {
					dev.Status.Phase = devicesv1alpha1.DevicePhaseFailed
					dev.Status.Conditions = []metav1.Condition{
						{
							Type:    devicesv1alpha1.DeviceConditionReady,
							Status:  metav1.ConditionFalse,
							Message: "GPU quota exceeded",
						},
					}
				}

				return nil
			},
		})

		var out, errOut bytes.Buffer

		cmd := &cobra.Command{}
		cmd.SetOut(&out)
		cmd.SetErr(&errOut)

		err := runCreateDevice(ctx, intercepted, testNamespace, testDeviceCLI, createOptions{
			definition: def.Name,
			wait:       true,
			timeout:    5 * time.Second,
		}, cmd)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "GPU quota exceeded")
	})

	t.Run("surfaces API errors during wait", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		def := sampleDef()
		baseClient := k8stest.NewFakeClient(t, def)
		apiErr := errors.New("apiserver unavailable")

		intercepted := interceptor.NewClient(baseClient, interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*devicesv1alpha1.Device); ok {
					return apiErr
				}

				return c.Get(ctx, key, obj, opts...)
			},
		})

		var out, errOut bytes.Buffer

		cmd := &cobra.Command{}
		cmd.SetOut(&out)
		cmd.SetErr(&errOut)

		err := runCreateDevice(ctx, intercepted, testNamespace, testDeviceCLI, createOptions{
			definition: def.Name,
			wait:       true,
			timeout:    5 * time.Second,
		}, cmd)
		require.ErrorIs(t, err, apiErr)
	})
}

func TestWaitForDevicePhase(t *testing.T) {
	t.Parallel()

	t.Run("rejects non-positive timeout", func(t *testing.T) {
		t.Parallel()

		cmd := &cobra.Command{}
		err := waitForDevicePhase(context.Background(), k8stest.NewFakeClient(t), testNamespace, testDeviceCLI, devicesv1alpha1.DevicePhasePaused, 0, 0, cmd)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--timeout must be positive")
	})

	t.Run("returns nil when target phase is reached", func(t *testing.T) {
		t.Parallel()

		dev := &devicesv1alpha1.Device{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      testDeviceCLI,
				Namespace: testNamespace,
			},
			Status: devicesv1alpha1.DeviceStatus{
				Phase: devicesv1alpha1.DevicePhasePaused,
			},
		}
		fakeClient := k8stest.NewFakeClient(t, dev)

		var errOut bytes.Buffer

		cmd := &cobra.Command{}
		cmd.SetErr(&errOut)

		err := waitForDevicePhase(context.Background(), fakeClient, testNamespace, testDeviceCLI, devicesv1alpha1.DevicePhasePaused, 0, 5*time.Second, cmd)
		require.NoError(t, err)
	})

	t.Run("aborts immediately on DevicePhaseFailed", func(t *testing.T) {
		t.Parallel()

		dev := &devicesv1alpha1.Device{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      testDeviceCLI,
				Namespace: testNamespace,
			},
			Status: devicesv1alpha1.DeviceStatus{
				Phase: devicesv1alpha1.DevicePhaseFailed,
				Conditions: []metav1.Condition{
					{
						Type:    devicesv1alpha1.DeviceConditionReady,
						Status:  metav1.ConditionFalse,
						Message: "pod crashed",
					},
				},
			},
		}
		fakeClient := k8stest.NewFakeClient(t, dev)

		var errOut bytes.Buffer

		cmd := &cobra.Command{}
		cmd.SetErr(&errOut)

		err := waitForDevicePhase(context.Background(), fakeClient, testNamespace, testDeviceCLI, devicesv1alpha1.DevicePhaseRunning, 0, 5*time.Second, cmd)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "pod crashed")
	})

	// ROOT CAUSE:
	//
	// waitForDevicePhase previously inspected current.Status.Phase without checking
	// Status.ObservedGeneration against the updated Device Generation from setDesiredState.
	// A stale Failed (or target) phase from the previous generation could abort or
	// succeed immediately before the controller observed the new desiredState.
	//
	// Gating phase evaluation on ObservedGeneration >= minGeneration keeps polling
	// until the controller has reconciled the new generation.
	t.Run("ignores stale Failed phase until ObservedGeneration reaches minGeneration", func(t *testing.T) {
		t.Parallel()

		dev := &devicesv1alpha1.Device{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:       testDeviceCLI,
				Namespace:  testNamespace,
				Generation: 2,
			},
			Status: devicesv1alpha1.DeviceStatus{
				ObservedGeneration: 1,
				Phase:              devicesv1alpha1.DevicePhaseFailed,
				Conditions: []metav1.Condition{
					{
						Type:    devicesv1alpha1.DeviceConditionReady,
						Status:  metav1.ConditionFalse,
						Message: "stale previous failure",
					},
				},
			},
		}
		baseClient := k8stest.NewFakeClient(t, dev)

		var polls atomic.Int32

		intercepted := interceptor.NewClient(baseClient, interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				err := c.Get(ctx, key, obj, opts...)
				if err != nil {
					return err
				}

				if current, ok := obj.(*devicesv1alpha1.Device); ok && polls.Add(1) >= 2 {
					current.Status.ObservedGeneration = 2
					current.Status.Phase = devicesv1alpha1.DevicePhaseRunning
				}

				return nil
			},
		})

		var errOut bytes.Buffer

		cmd := &cobra.Command{}
		cmd.SetErr(&errOut)

		err := waitForDevicePhase(context.Background(), intercepted, testNamespace, testDeviceCLI, devicesv1alpha1.DevicePhaseRunning, 2, 5*time.Second, cmd)
		require.NoError(t, err)
		assert.GreaterOrEqual(t, polls.Load(), int32(2))
	})

	t.Run("surfaces API Get errors instead of hanging", func(t *testing.T) {
		t.Parallel()

		fakeClient := k8stest.NewFakeClient(t)

		var errOut bytes.Buffer

		cmd := &cobra.Command{}
		cmd.SetErr(&errOut)

		err := waitForDevicePhase(context.Background(), fakeClient, testNamespace, "missing-device", devicesv1alpha1.DevicePhaseRunning, 0, 5*time.Second, cmd)
		require.Error(t, err)
		assert.True(t, apierrors.IsNotFound(err))
	})
}

func TestRunDeleteDevice(t *testing.T) {
	t.Parallel()

	t.Run("deletes and waits until NotFound", func(t *testing.T) {
		t.Parallel()

		dev := &devicesv1alpha1.Device{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      testDeviceCLI,
				Namespace: testNamespace,
			},
		}
		fakeClient := k8stest.NewFakeClient(t, dev)

		var out bytes.Buffer

		err := runDeleteDevice(context.Background(), fakeClient, testNamespace, testDeviceCLI, true, 5*time.Second, &out)
		require.NoError(t, err)
		assert.Contains(t, out.String(), "Deleted Device default/duo-cli")
	})

	t.Run("surfaces non-NotFound errors while waiting for deletion", func(t *testing.T) {
		t.Parallel()

		dev := &devicesv1alpha1.Device{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      testDeviceCLI,
				Namespace: testNamespace,
			},
		}
		baseClient := k8stest.NewFakeClient(t, dev)
		forbiddenErr := apierrors.NewForbidden(schema.GroupResource{Group: "devices.rc.ayaka.io", Resource: "devices"}, testDeviceCLI, errors.New("denied"))

		intercepted := interceptor.NewClient(baseClient, interceptor.Funcs{
			Get: func(_ context.Context, _ client.WithWatch, _ client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
				return forbiddenErr
			},
		})

		var out bytes.Buffer

		err := runDeleteDevice(context.Background(), intercepted, testNamespace, testDeviceCLI, true, 5*time.Second, &out)
		require.Error(t, err)
		assert.True(t, apierrors.IsForbidden(err))
	})

	t.Run("rejects non-positive timeout when wait is enabled", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer

		err := runDeleteDevice(context.Background(), k8stest.NewFakeClient(t), testNamespace, testDeviceCLI, true, 0, &out)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--timeout must be positive")
	})
}

func TestListAndGetDevices(t *testing.T) {
	t.Parallel()

	t.Run("list-possible prints empty hint and wide image column", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		emptyClient := k8stest.NewFakeClient(t)

		var out bytes.Buffer
		require.NoError(t, runListPossible(ctx, emptyClient, output.Options{Format: output.FormatTable}, &out))
		assert.Contains(t, out.String(), "No DeviceDefinitions found")

		out.Reset()

		def := sampleDef()
		fakeClient := k8stest.NewFakeClient(t, def)

		require.NoError(t, runListPossible(ctx, fakeClient, output.Options{Format: output.FormatWide}, &out))
		assert.Contains(t, out.String(), testDefinitionName)
		assert.Contains(t, out.String(), "IMAGE")
		assert.Contains(t, out.String(), "registry.example.com/rc/x86sim:0.13.1")
	})

	t.Run("list prints devices with wide columns and consistent workspaces", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		dev := &devicesv1alpha1.Device{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      testDeviceCLI,
				Namespace: testNamespace,
			},
			Spec: devicesv1alpha1.DeviceSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
					Name: testDefinitionName,
				},
				Attachments: []devicesv1alpha1.DeviceWorkspaceAttachment{
					{
						WorkspaceName: "ws-spec",
					},
				},
			},
			Status: devicesv1alpha1.DeviceStatus{
				Phase:              devicesv1alpha1.DevicePhaseRunning,
				Platform:           devicesv1alpha1.DevicePlatformAppleiOS,
				DriverKind:         devicedef.DriverKindX86Sim,
				RuntimePodName:     "duo-cli-pod",
				ServiceName:        "duo-cli-svc",
				AttachedWorkspaces: []string{"ws-status"},
				Endpoints: []devicesv1alpha1.DeviceEndpointStatus{
					{
						Name: testStreamEndpoint,
						Port: 7380,
					},
				},
			},
		}
		fakeClient := k8stest.NewFakeClient(t, dev)

		var out bytes.Buffer
		require.NoError(t, runListDevices(ctx, fakeClient, testNamespace, false, output.Options{Format: output.FormatWide}, &out))
		assert.Contains(t, out.String(), "duo-cli")
		assert.Contains(t, out.String(), "ws-status")
		assert.Contains(t, out.String(), "duo-cli-pod")
		assert.Contains(t, out.String(), "duo-cli-svc")

		fields := deviceDetailFields(dev)

		var wsField any
		for _, f := range fields {
			if f.Name == "Workspaces" {
				wsField = f.Value

				break
			}
		}

		assert.Equal(t, "ws-status", wsField)
	})
}

func TestDeviceDetailFieldsShowResolvedRuntime(t *testing.T) {
	t.Parallel()

	dev := &devicesv1alpha1.Device{
		ObjectMeta: metav1.ObjectMeta{Name: testDeviceCLI, Namespace: testNamespace}, //nolint:modernize // standard Kubernetes API struct literal style
		Status: devicesv1alpha1.DeviceStatus{
			Runtime: &runtimedef.ResolvedRuntime{
				Definition:  &runtimedef.AppliedDefinition{Name: "sysbox", Generation: 2},
				Fingerprint: "0123456789abcdef0123",
				Features:    []runtimedef.EnabledFeature{{Name: runtimedef.FeatureGPU, Mode: string(runtimedef.GPUModeHostDevice)}},
			},
			Conditions: []metav1.Condition{
				{Type: devicesv1alpha1.DeviceConditionRuntimeResolved, Status: metav1.ConditionTrue, Reason: "Resolved", Message: `Resolved RuntimeDefinition "sysbox" generation 2`},
				{Type: devicesv1alpha1.DeviceConditionOutdated, Status: metav1.ConditionFalse, Reason: "Current"},
			},
		},
	}

	values := map[string]any{}
	for _, field := range deviceDetailFields(dev) {
		values[field.Name] = field.Value
	}

	assert.Equal(t, `True (Resolved): Resolved RuntimeDefinition "sysbox" generation 2`, values["Runtime resolved"])
	assert.Equal(t, "sysbox (generation 2)", values["Runtime definition"])
	assert.Equal(t, "0123456789ab", values["Runtime fingerprint"])
	assert.Equal(t, "gpu=HostDevice", values["Runtime features"])
	assert.Equal(t, "False (Current)", values["Outdated"])
}

func TestWorkspaceAttachmentsAndDesiredState(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dev := &devicesv1alpha1.Device{
		ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
			Name:      testDeviceCLI,
			Namespace: testNamespace,
		},
		Spec: devicesv1alpha1.DeviceSpec{
			DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
				Name: testDefinitionName,
			},
			DesiredState: devicesv1alpha1.DeviceDesiredStateRunning,
		},
	}
	baseClient := k8stest.NewFakeClient(t, dev)

	var conflicts atomic.Int32

	intercepted := interceptor.NewClient(baseClient, interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if conflicts.Add(1) == 1 {
				return apierrors.NewConflict(
					schema.GroupResource{Group: "devices.rc.ayaka.io", Resource: "devices"},
					testDeviceCLI,
					errors.New("optimistic lock conflict"),
				)
			}

			return c.Update(ctx, obj, opts...)
		},
	})

	var out bytes.Buffer

	cmd := &cobra.Command{}
	cmd.SetOut(&out)

	_, err := setDesiredState(ctx, intercepted, testNamespace, testDeviceCLI, devicesv1alpha1.DeviceDesiredStatePaused, cmd)
	require.NoError(t, err)

	var updated devicesv1alpha1.Device
	require.NoError(t, baseClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: testDeviceCLI}, &updated))
	assert.Equal(t, devicesv1alpha1.DeviceDesiredStatePaused, updated.Spec.DesiredState)

	require.NoError(t, attachWorkspace(ctx, baseClient, testNamespace, testDeviceCLI, "ws-1", "primary", cmd))
	require.NoError(t, baseClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: testDeviceCLI}, &updated))
	require.Len(t, updated.Spec.Attachments, 1)
	assert.Equal(t, "primary", updated.Spec.Attachments[0].Alias)

	require.NoError(t, attachWorkspace(ctx, baseClient, testNamespace, testDeviceCLI, "ws-1", "renamed", cmd))
	require.NoError(t, baseClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: testDeviceCLI}, &updated))
	require.Len(t, updated.Spec.Attachments, 1)
	assert.Equal(t, "renamed", updated.Spec.Attachments[0].Alias)

	require.NoError(t, detachWorkspace(ctx, baseClient, testNamespace, testDeviceCLI, "ws-1", cmd))
	require.NoError(t, baseClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: testDeviceCLI}, &updated))
	assert.Empty(t, updated.Spec.Attachments)
}

func TestResolvePortForwardSpec(t *testing.T) {
	t.Parallel()

	dev := &devicesv1alpha1.Device{
		ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
			Name: testDeviceCLI,
		},
		Status: devicesv1alpha1.DeviceStatus{
			Endpoints: []devicesv1alpha1.DeviceEndpointStatus{
				{
					Name: "stream",
					Port: 7380,
				},
				{
					Name: "execd",
					Port: 44772,
				},
			},
		},
	}

	testCases := []struct {
		name      string
		target    string
		localPort int32
		want      string
		wantErr   string
	}{
		{
			name:   "defaults to first advertised endpoint",
			target: "",
			want:   "7380:7380",
		},
		{
			name:      "resolves named endpoint with custom local port",
			target:    "execd",
			localPort: 14772,
			want:      "14772:44772",
		},
		{
			name:   "resolves explicit local:remote pair",
			target: testPortPair,
			want:   testPortPair,
		},
		{
			name:   "resolves numeric port target",
			target: "5555",
			want:   "5555:5555",
		},
		{
			name:      "rejects combining local:remote and --local-port",
			target:    testPortPair,
			localPort: 9999,
			wantErr:   "cannot combine --local-port",
		},
		{
			name:      "rejects out of range --local-port",
			target:    testStreamEndpoint,
			localPort: 70000,
			wantErr:   "invalid --local-port",
		},
		{
			name:    "rejects out of range local port in pair",
			target:  "0:7380",
			wantErr: "invalid local port",
		},
		{
			name:    "rejects out of range remote port in pair",
			target:  "7380:65536",
			wantErr: "invalid remote port",
		},
		{
			name:    "rejects malformed port pair",
			target:  "1:2:3",
			wantErr: "invalid port mapping",
		},
		{
			name:    "rejects out of range numeric port target",
			target:  "70000",
			wantErr: "invalid port",
		},
		{
			name:    "rejects unknown endpoint name",
			target:  "unknown",
			wantErr: "endpoint \"unknown\" not found",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := resolvePortForwardSpec(dev, tc.target, tc.localPort)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestHardwareArgParsing(t *testing.T) {
	t.Parallel()

	t.Run("buttons", func(t *testing.T) {
		t.Parallel()

		valid := map[string]devicev1alpha1.HardwareButton{
			"side":        devicev1alpha1.HardwareButton_HARDWARE_BUTTON_SIDE,
			"lock":        devicev1alpha1.HardwareButton_HARDWARE_BUTTON_LOCK,
			"home":        devicev1alpha1.HardwareButton_HARDWARE_BUTTON_HOME,
			"volup":       devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_UP,
			"volume-up":   devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_UP,
			"voldown":     devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_DOWN,
			"volume-down": devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_DOWN,
			"action":      devicev1alpha1.HardwareButton_HARDWARE_BUTTON_ACTION,
			"mute":        devicev1alpha1.HardwareButton_HARDWARE_BUTTON_MUTE,
			"back":        devicev1alpha1.HardwareButton_HARDWARE_BUTTON_BACK,
		}
		for raw, want := range valid {
			got, err := parseButtonArg(raw)
			require.NoError(t, err, raw)
			assert.Equal(t, want, got)
		}

		_, err := parseButtonArg("power-invalid")
		require.Error(t, err)
	})

	t.Run("fold postures", func(t *testing.T) {
		t.Parallel()

		valid := map[string]devicev1alpha1.FoldPosture{
			"folded":   devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED,
			"closed":   devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED,
			"unfolded": devicev1alpha1.FoldPosture_FOLD_POSTURE_UNFOLDED,
			"open":     devicev1alpha1.FoldPosture_FOLD_POSTURE_UNFOLDED,
		}
		for raw, want := range valid {
			got, err := parseFoldPostureArg(raw)
			require.NoError(t, err, raw)
			assert.Equal(t, want, got)
		}

		_, err := parseFoldPostureArg("halfway")
		require.Error(t, err)
	})

	t.Run("orientations", func(t *testing.T) {
		t.Parallel()

		valid := map[string]devicev1alpha1.Orientation{
			"portrait":             devicev1alpha1.Orientation_ORIENTATION_PORTRAIT,
			"landscape-left":       devicev1alpha1.Orientation_ORIENTATION_LANDSCAPE_LEFT,
			"landscape-right":      devicev1alpha1.Orientation_ORIENTATION_LANDSCAPE_RIGHT,
			"upside-down":          devicev1alpha1.Orientation_ORIENTATION_PORTRAIT_UPSIDE_DOWN,
			"portrait-upside-down": devicev1alpha1.Orientation_ORIENTATION_PORTRAIT_UPSIDE_DOWN,
		}
		for raw, want := range valid {
			got, err := parseOrientationArg(raw)
			require.NoError(t, err, raw)
			assert.Equal(t, want, got)
		}

		_, err := parseOrientationArg("diagonal")
		require.Error(t, err)
	})

	t.Run("fold request requires posture or angle", func(t *testing.T) {
		t.Parallel()

		_, err := resolveFoldRequest([]string{testDeviceCLI}, false, 0)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "specify a fold posture")

		req, err := resolveFoldRequest([]string{testDeviceCLI}, true, 120)
		require.NoError(t, err)
		require.NotNil(t, req.HingeAngle)
		assert.Equal(t, int32(120), req.GetHingeAngle())

		req, err = resolveFoldRequest([]string{testDeviceCLI, "folded"}, false, 0)
		require.NoError(t, err)
		assert.Equal(t, devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED, req.GetPosture())
		assert.Nil(t, req.HingeAngle)
	})
}

func TestReadDeviceAccessToken(t *testing.T) {
	t.Parallel()

	t.Run("returns empty token when secret name is empty", func(t *testing.T) {
		t.Parallel()

		token, err := readDeviceAccessToken(context.Background(), k8stest.NewFakeClient(t), testNamespace, testDeviceCLI, "")
		require.NoError(t, err)
		assert.Empty(t, token)
	})

	t.Run("reads trimmed token from Secret", func(t *testing.T) {
		t.Parallel()

		sec := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      "duo-cli-token",
				Namespace: testNamespace,
			},
			Data: map[string][]byte{
				"token": []byte("  secret-token-123 \n"),
			},
		}
		token, err := readDeviceAccessToken(context.Background(), k8stest.NewFakeClient(t, sec), testNamespace, testDeviceCLI, sec.Name)
		require.NoError(t, err)
		assert.Equal(t, "secret-token-123", token)
	})

	t.Run("returns helpful error when Secret is missing", func(t *testing.T) {
		t.Parallel()

		_, err := readDeviceAccessToken(context.Background(), k8stest.NewFakeClient(t), testNamespace, testDeviceCLI, "missing-secret")
		require.Error(t, err)
		assert.True(t, apierrors.IsNotFound(err))
		assert.Contains(t, err.Error(), "not found")
	})
}

type fakeHardwareClient struct {
	devicev1alpha1.DeviceHardwareServiceClient

	resp *devicev1alpha1.GetHardwareInfoResponse
	err  error
}

func (fake *fakeHardwareClient) GetHardwareInfo(
	context.Context,
	*devicev1alpha1.GetHardwareInfoRequest,
	...grpc.CallOption,
) (*devicev1alpha1.GetHardwareInfoResponse, error) {
	if fake.err != nil {
		return nil, fake.err
	}

	return fake.resp, nil
}

func TestHardwareInfoCommand(t *testing.T) {
	t.Parallel()

	const foldableModel = "iphone-duo"

	foldableResp := &devicev1alpha1.GetHardwareInfoResponse{
		Model:             foldableModel,
		Foldable:          true,
		HingeMinAngle:     0,
		HingeMaxAngle:     180,
		CurrentHingeAngle: 0,
		Posture:           devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED,
		Orientation:       devicev1alpha1.Orientation_ORIENTATION_PORTRAIT,
		SupportedButtons: []devicev1alpha1.HardwareButton{
			devicev1alpha1.HardwareButton_HARDWARE_BUTTON_SIDE,
			devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_UP,
		},
	}

	nonFoldableResp := &devicev1alpha1.GetHardwareInfoResponse{
		Model:       "iphone-16",
		Foldable:    false,
		Orientation: devicev1alpha1.Orientation_ORIENTATION_LANDSCAPE_LEFT,
		SupportedButtons: []devicev1alpha1.HardwareButton{
			devicev1alpha1.HardwareButton_HARDWARE_BUTTON_SIDE,
		},
	}

	t.Run("registers hardware-info and aliases on devices command", func(t *testing.T) {
		t.Parallel()

		root := &cobra.Command{Use: "rcctl"}
		Register(root, nil)

		const devicesCommand = "devices"

		for _, name := range []string{"hardware-info", "hw-info", "hwinfo"} {
			cmd, _, err := root.Find([]string{devicesCommand, name})
			require.NoError(t, err)
			assert.Equal(t, "hardware-info NAME", cmd.Use)
		}
	})

	t.Run("rejects wide and invalid output formats before connecting", func(t *testing.T) {
		t.Parallel()

		for _, format := range []string{"wide", "toml"} {
			cmd := newHardwareInfoCommand(nil)
			cmd.SetArgs([]string{testDeviceCLI, "-o", format})
			cmd.SilenceErrors = true
			cmd.SilenceUsage = true

			err := cmd.Execute()
			require.Error(t, err, "format %s must be rejected", format)
			assert.EqualError(t, err, fmt.Sprintf("unsupported output format %q", format))
		}
	})

	t.Run("renders foldable device table output", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer

		err := runHardwareInfo(t.Context(), &fakeHardwareClient{resp: foldableResp}, output.Options{}, &buf)
		require.NoError(t, err)

		got := buf.String()
		assert.Contains(t, got, foldableModel)
		assert.Contains(t, got, "true")
		assert.Contains(t, got, "folded")
		assert.Contains(t, got, "0 (range 0..180)")
		assert.Contains(t, got, "portrait")
		assert.Contains(t, got, "side,volume-up")
	})

	t.Run("preserves zero hinge angles in foldable JSON output", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer

		err := runHardwareInfo(t.Context(), &fakeHardwareClient{resp: foldableResp}, output.Options{Format: output.FormatJSON}, &buf)
		require.NoError(t, err)

		var got hardwareInfoOutput

		require.NoError(t, json.Unmarshal(buf.Bytes(), &got))

		assert.Equal(t, foldableModel, got.Model)
		assert.True(t, got.Foldable)
		assert.Equal(t, "folded", got.Posture)
		assert.Equal(t, "portrait", got.Orientation)
		assert.Equal(t, []string{"side", "volume-up"}, got.SupportedButtons)

		require.NotNil(t, got.HingeMinAngle)
		require.NotNil(t, got.HingeMaxAngle)
		require.NotNil(t, got.CurrentHingeAngle)
		assert.Equal(t, int32(0), *got.HingeMinAngle)
		assert.Equal(t, int32(180), *got.HingeMaxAngle)
		assert.Equal(t, int32(0), *got.CurrentHingeAngle)
	})

	t.Run("renders foldable YAML output", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer

		err := runHardwareInfo(t.Context(), &fakeHardwareClient{resp: foldableResp}, output.Options{Format: output.FormatYAML}, &buf)
		require.NoError(t, err)

		got := buf.String()
		assert.Contains(t, got, "model: "+foldableModel)
		assert.Contains(t, got, "currentHingeAngle: 0")
		assert.Contains(t, got, "hingeMinAngle: 0")
		assert.Contains(t, got, "hingeMaxAngle: 180")
		assert.Contains(t, got, "posture: folded")
	})

	t.Run("omits hinge and posture fields for non-foldable device", func(t *testing.T) {
		t.Parallel()

		var tableBuf bytes.Buffer

		require.NoError(t, runHardwareInfo(t.Context(), &fakeHardwareClient{resp: nonFoldableResp}, output.Options{}, &tableBuf))
		assert.NotContains(t, tableBuf.String(), "Posture")
		assert.NotContains(t, tableBuf.String(), "Hinge Angle")
		assert.Contains(t, tableBuf.String(), "landscape-left")

		var jsonBuf bytes.Buffer

		require.NoError(t, runHardwareInfo(t.Context(), &fakeHardwareClient{resp: nonFoldableResp}, output.Options{Format: output.FormatJSON}, &jsonBuf))

		var got hardwareInfoOutput

		require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &got))
		assert.Equal(t, "iphone-16", got.Model)
		assert.False(t, got.Foldable)
		assert.Empty(t, got.Posture)
		assert.Nil(t, got.HingeMinAngle)
		assert.Nil(t, got.HingeMaxAngle)
		assert.Nil(t, got.CurrentHingeAngle)
		assert.NotContains(t, jsonBuf.String(), "posture")
		assert.NotContains(t, jsonBuf.String(), "hingeMinAngle")
		assert.NotContains(t, jsonBuf.String(), "hingeMaxAngle")
		assert.NotContains(t, jsonBuf.String(), "currentHingeAngle")
	})

	t.Run("propagates GetHardwareInfo error", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer

		err := runHardwareInfo(t.Context(), &fakeHardwareClient{err: errors.New("rpc unavailable")}, output.Options{}, &buf)
		require.Error(t, err)
		assert.EqualError(t, err, "get hardware info: rpc unavailable")
	})
}
