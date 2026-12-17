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
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/output"
)

const (
	testNamespace = "default"
	testDeviceCLI = "duo-cli"
)

func sampleDef() *devicesv1alpha1.DeviceDefinition {
	return &devicesv1alpha1.DeviceDefinition{
		ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
			Name: "iphone-duo-ios-27-2",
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
					Name:      "stream",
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

func TestListPossibleCreateAndLifecycle(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	def := sampleDef()
	fakeClient := k8stest.NewFakeClient(t, def)

	var out bytes.Buffer

	cmd := &cobra.Command{}
	cmd.SetOut(&out)

	require.NoError(t, runListPossible(ctx, fakeClient, output.Options{Format: output.FormatTable}, cmd))
	assert.Contains(t, out.String(), "iphone-duo-ios-27-2")
	assert.Contains(t, out.String(), "x86Sim")
	assert.Contains(t, out.String(), "stream:7380")

	out.Reset()
	require.NoError(t, runCreateDevice(ctx, fakeClient, testNamespace, testDeviceCLI, createOptions{
		definition:      def.Name,
		fidelity:        "High",
		gpuCount:        1,
		gpuVRAM:         "3Gi",
		deviceClassName: "gpu.example.com",
		storageClass:    "local-path",
		storageSize:     "16Gi",
		warmPool:        "duo-warm",
		wait:            false,
	}, cmd))

	var created devicesv1alpha1.Device
	require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: testDeviceCLI}, &created))
	require.NotNil(t, created.Spec.DriverOverride)
	require.NotNil(t, created.Spec.DriverOverride.X86Sim)
	assert.Equal(t, devicedef.FidelityHigh, created.Spec.DriverOverride.X86Sim.Fidelity)
	require.NotNil(t, created.Spec.GPU)
	assert.Equal(t, "gpu.example.com", created.Spec.GPU.DeviceClassName)
	assert.Equal(t, "duo-warm", created.Spec.WarmPoolName)

	require.NoError(t, setDesiredState(ctx, fakeClient, testNamespace, testDeviceCLI, devicesv1alpha1.DeviceDesiredStatePaused, cmd))
	require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: testDeviceCLI}, &created))
	assert.Equal(t, devicesv1alpha1.DeviceDesiredStatePaused, created.Spec.DesiredState)

	require.NoError(t, attachWorkspace(ctx, fakeClient, testNamespace, testDeviceCLI, "ws-1", "my-duo", cmd))
	require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: testDeviceCLI}, &created))
	require.Len(t, created.Spec.Attachments, 1)
	assert.Equal(t, "my-duo", created.Spec.Attachments[0].Alias)

	require.NoError(t, detachWorkspace(ctx, fakeClient, testNamespace, testDeviceCLI, "ws-1", cmd))
	require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: testDeviceCLI}, &created))
	assert.Empty(t, created.Spec.Attachments)
}

func TestPortForwardAndHardwareArgParsing(t *testing.T) {
	t.Parallel()

	dev := &devicesv1alpha1.Device{
		ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
			Name: testDeviceCLI,
		},
		Status: devicesv1alpha1.DeviceStatus{
			Endpoints: []devicesv1alpha1.DeviceEndpointStatus{
				{Name: "stream", Port: 7380},
				{Name: "execd", Port: 44772},
			},
		},
	}

	spec, err := resolvePortForwardSpec(dev, "", 0)
	require.NoError(t, err)
	assert.Equal(t, "7380:7380", spec)

	spec, err = resolvePortForwardSpec(dev, "execd", 14772)
	require.NoError(t, err)
	assert.Equal(t, "14772:44772", spec)

	spec, err = resolvePortForwardSpec(dev, "8888:7380", 0)
	require.NoError(t, err)
	assert.Equal(t, "8888:7380", spec)

	_, err = resolvePortForwardSpec(dev, "unknown", 0)
	require.Error(t, err)

	_, err = parseButtonArg("side")
	require.NoError(t, err)

	_, err = parseFoldPostureArg("folded")
	require.NoError(t, err)

	_, err = parseOrientationArg("landscape-left")
	require.NoError(t, err)
}
