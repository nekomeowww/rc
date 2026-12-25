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
	"bufio"
	"bytes"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestNamingHelpers(t *testing.T) {
	t.Parallel()

	t.Run("keeps all Kubernetes object and volume names within 63-char DNS-1123 label limit", func(t *testing.T) {
		t.Parallel()

		longA := strings.Repeat("a", 70) + "-one"
		longB := strings.Repeat("a", 70) + "-two"

		for _, pair := range [][2]string{
			{DevicePodName(longA), DevicePodName(longB)},
			{DeviceServiceName(longA), DeviceServiceName(longB)},
			{DeviceTokenSecretName(longA), DeviceTokenSecretName(longB)},
			{DeviceInternalTokenSecretName(longA), DeviceInternalTokenSecretName(longB)},
			{DeviceStatePVCName(longA), DeviceStatePVCName(longB)},
			{WorkspaceDevicesSecretName(longA), WorkspaceDevicesSecretName(longB)},
			{assetVolumeName(longA), assetVolumeName(longB)},
			{WarmReplicaPodName(longA, "abcd1234"), WarmReplicaPodName(longB, "abcd1234")},
			{WarmReplicaPVCName(longA, "abcd1234"), WarmReplicaPVCName(longB, "abcd1234")},
			{WarmReplicaTokenSecretName(longA, "abcd1234"), WarmReplicaTokenSecretName(longB, "abcd1234")},
		} {
			assert.LessOrEqual(t, len(pair[0]), validation.DNS1123LabelMaxLength)
			assert.LessOrEqual(t, len(pair[1]), validation.DNS1123LabelMaxLength)
			assert.Empty(t, validation.IsDNS1123Label(pair[0]), "invalid DNS-1123 label %q", pair[0])
			assert.Empty(t, validation.IsDNS1123Label(pair[1]), "invalid DNS-1123 label %q", pair[1])
			assert.NotEqual(t, pair[0], pair[1], "distinct long names must not collide")
		}
	})

	t.Run("formatPortName stays within 15 chars and avoids prefix collisions", func(t *testing.T) {
		t.Parallel()

		short := formatPortName("stream")
		assert.Equal(t, "p-stream", short)
		assert.Empty(t, validation.IsValidPortName(short))

		longA := formatPortName("very-long-endpoint-name-alpha")
		longB := formatPortName("very-long-endpoint-name-beta")

		assert.LessOrEqual(t, len(longA), maxPortNameLength)
		assert.LessOrEqual(t, len(longB), maxPortNameLength)
		assert.Empty(t, validation.IsValidPortName(longA))
		assert.Empty(t, validation.IsValidPortName(longB))
		assert.NotEqual(t, longA, longB)
		assert.Equal(t, longA, formatPortName("very-long-endpoint-name-alpha"))
	})
}

func TestPlanDeviceRuntime(t *testing.T) {
	t.Parallel()

	t.Run("warm compatibility follows effective placement rather than the matching rule name", func(t *testing.T) {
		t.Parallel()

		def := sampleDeviceDefinition()
		def.Spec.Defaults.RuntimeClassName = new("simulator")
		in := managerconfig.DeviceInput{
			Device:     new(devicesv1alpha1.Device),
			Definition: def,
			RuntimeDefinitions: k8stest.AcceptRuntimeDefinitions([]configsv1alpha1.RuntimeDefinition{
				{
					Name: "placement",
					Spec: configsv1alpha1.RuntimeDefinitionSpec{
						Match: configsv1alpha1.RuntimeDefinitionMatch{When: `"tier" in labels && labels["tier"] == "fast"`},
						Pod:   &runtimedef.PodRequirements{NodeSelector: map[string]string{"tier": "fast"}},
					},
				},
			}...),
		}
		base, err := PlanRuntime(nil, in)
		require.NoError(t, err)

		in.Device.Labels = map[string]string{"tier": "fast"}
		fast, err := PlanRuntime(nil, in)
		require.NoError(t, err)
		assert.NotEqual(t, base.PoolKeyDigest, fast.PoolKeyDigest)

		in.RuntimeDefinitions[0].Name = "renamed"
		equivalent, err := PlanRuntime(nil, in)
		require.NoError(t, err)
		assert.Equal(t, fast.PoolKeyDigest, equivalent.PoolKeyDigest)
	})

	// ROOT CAUSE:
	// The warm key hashed the raw GPU request, so changing an inherited DRA
	// class could leave an incompatible Pod eligible for adoption. Fingerprint
	// the generated template spec independently of the owning object.
	t.Run("warm compatibility follows the resolved GPU class across different owners", func(t *testing.T) {
		t.Parallel()

		cfg := managerconfig.ManagerConfig{
			GPU: managerconfig.GPUConfig{
				Mode: managerconfig.GPUModeDRA,
				DRA:  &managerconfig.GPUDRAConfig{DeviceClassName: "first.example.com"},
			},
		}
		store, err := managerconfig.NewStore(cfg, nil, "")
		require.NoError(t, err)

		pool := &devicesv1alpha1.DeviceWarmPool{
			Name:      testWarmPoolName,
			Namespace: testNamespace,
			Spec:      devicesv1alpha1.DeviceWarmPoolSpec{GPU: &devicesv1alpha1.DeviceGPU{Count: 1}},
		}
		in := managerconfig.DeviceInput{Definition: sampleDeviceDefinition(), WarmPool: pool}
		warm, err := PlanRuntime(store.Current(), in)
		require.NoError(t, err)
		require.NotNil(t, warm.DesiredGPUTemplate)

		in.WarmPool = nil
		in.Device = &devicesv1alpha1.Device{
			Name:      testDeviceFast,
			Namespace: testNamespace,
			Spec:      devicesv1alpha1.DeviceSpec{GPU: pool.Spec.GPU},
		}
		device, err := PlanRuntime(store.Current(), in)
		require.NoError(t, err)
		require.NotNil(t, device.DesiredGPUTemplate)
		assert.NotEqual(t, warm.DesiredGPUTemplate.Name, device.DesiredGPUTemplate.Name)
		assert.Equal(t, warm.PoolKeyDigest, device.PoolKeyDigest)

		cfg.GPU.DRA = &managerconfig.GPUDRAConfig{DeviceClassName: "second.example.com"}
		store, err = managerconfig.NewStore(cfg, nil, "")
		require.NoError(t, err)

		changed, err := PlanRuntime(store.Current(), in)
		require.NoError(t, err)
		assert.NotEqual(t, warm.PoolKeyDigest, changed.PoolKeyDigest)
	})

	t.Run("rejects missing DeviceDefinition", func(t *testing.T) {
		t.Parallel()

		_, err := PlanRuntime(nil, managerconfig.DeviceInput{})
		require.Error(t, err)

		rejection, ok := errors.AsType[*Rejection](err)
		require.True(t, ok)
		assert.Equal(t, ReasonDefinitionNotFound, rejection.Reason)
	})

	t.Run("rejects cross-driver override with DriverMismatch", func(t *testing.T) {
		t.Parallel()

		def := sampleDeviceDefinition()
		_, err := PlanRuntime(nil, managerconfig.DeviceInput{
			Definition: def,
			Device: &devicesv1alpha1.Device{
				Spec: devicesv1alpha1.DeviceSpec{
					DriverOverride: &devicedef.DriverConfig{
						Android: &devicedef.AndroidDriverConfig{
							ADBPort: 5555,
						},
					},
				},
			},
		})
		require.Error(t, err)

		rejection, ok := errors.AsType[*Rejection](err)
		require.True(t, ok)
		assert.Equal(t, ReasonDriverMismatch, rejection.Reason)
	})

	t.Run("rejects duplicate endpoint port and reserved internal port", func(t *testing.T) {
		t.Parallel()

		def := sampleDeviceDefinition()
		_, err := PlanRuntime(nil, managerconfig.DeviceInput{
			Definition: def,
			Device: &devicesv1alpha1.Device{
				Spec: devicesv1alpha1.DeviceSpec{
					Endpoints: []devicedef.EndpointSpec{
						{
							Name:      "dup-stream",
							Protocol:  devicedef.EndpointProtocolStream,
							Transport: devicedef.EndpointTransportWebSocket,
							Port:      7380,
						},
					},
				},
			},
		})
		require.Error(t, err)

		rejection, ok := errors.AsType[*Rejection](err)
		require.True(t, ok)
		assert.Equal(t, ReasonInvalidDriverConfig, rejection.Reason)
	})

	t.Run("does not reject existing PVC on default VolumeMode drift", func(t *testing.T) {
		t.Parallel()

		def := sampleDeviceDefinition()
		blockMode := corev1.PersistentVolumeBlock
		def.Spec.Defaults.VolumeMode = &blockMode

		def.Spec.Defaults.RuntimeClassName = new("sysbox-runc")
		rtDef := runtimedef.ResolveDefault(*def.Spec.Defaults.RuntimeClassName)
		require.False(t, rtDef.SupportsVolumeMode(corev1.PersistentVolumeBlock))

		// New Device without an existing PVC must be rejected.
		_, err := PlanRuntime(nil, managerconfig.DeviceInput{
			Definition: def,
			Device:     new(devicesv1alpha1.Device),
		})
		require.Error(t, err)
		rejection, ok := errors.AsType[*Rejection](err)
		require.True(t, ok)
		assert.Equal(t, ReasonUnsupportedVolumeMode, rejection.Reason)

		// Existing Device with an already-provisioned PVC tolerates default drift.
		plan, err := PlanRuntime(nil, managerconfig.DeviceInput{
			Definition: def,
			Device: &devicesv1alpha1.Device{
				Status: devicesv1alpha1.DeviceStatus{StateVolumeClaimName: "existing"},
			},
		})
		require.NoError(t, err)
		require.NotNil(t, plan)

		// Explicit Device.spec.storage.volumeMode is still rejected.
		_, err = PlanRuntime(nil, managerconfig.DeviceInput{
			Definition: def,
			Device: &devicesv1alpha1.Device{
				Status: devicesv1alpha1.DeviceStatus{StateVolumeClaimName: "existing"},
				Spec: devicesv1alpha1.DeviceSpec{
					Storage: &devicesv1alpha1.DeviceStorageSpec{
						VolumeMode: &blockMode,
					},
				},
			},
		})
		require.Error(t, err)

		explicitRejection, ok := errors.AsType[*Rejection](err)
		require.True(t, ok)
		assert.Equal(t, ReasonUnsupportedVolumeMode, explicitRejection.Reason)
	})

	// ROOT CAUSE:
	//
	// The Device Pod Manifest carries the x86sim settings (model, runtime
	// build, fidelity, display port, foldable, asset links), but the plan
	// fingerprint the resolver compares with status.runtime covered only the
	// RuntimeDefinition, the RuntimeClass, and the Features. A running Device
	// whose DeviceDefinition changed its fidelity resolved to ActionKeep, so
	// the idle Device kept the old manifest forever (decision R1 of the Pod
	// Modules design).
	//
	// The manifest settings now join the plan fingerprint, so such a change
	// resolves to ActionReplaceWhenIdle and follows the update policy.
	t.Run("a Device manifest setting change follows the update policy", func(t *testing.T) {
		t.Parallel()

		store, err := managerconfig.NewStore(managerconfig.ManagerConfig{
			Runtime: managerconfig.RuntimeConfig{RCKubeImage: testRCKubeImage},
		}, nil, "")
		require.NoError(t, err)

		plan := func(t *testing.T, def *devicesv1alpha1.DeviceDefinition, current runtimedefinition.Current) *RuntimePlan {
			t.Helper()

			plan, err := PlanRuntime(store.Current(), managerconfig.DeviceInput{
				Device:     new(devicesv1alpha1.Device),
				Definition: def,
			}, WithCurrent(current))
			require.NoError(t, err)

			return plan
		}

		running := plan(t, sampleDeviceDefinition(), runtimedefinition.Current{})
		current := runtimedefinition.Current{
			HasPod:   true,
			Recorded: running.Resolution.Runtime(),
		}
		assert.Equal(t, runtimedefinition.ActionKeep, plan(t, sampleDeviceDefinition(), current).Resolution.Action)

		changes := map[string]func(def *devicesv1alpha1.DeviceDefinition){
			"fidelity": func(def *devicesv1alpha1.DeviceDefinition) {
				def.Spec.Driver.X86Sim.Fidelity = devicedef.FidelityHigh
			},
			"model": func(def *devicesv1alpha1.DeviceDefinition) {
				def.Spec.Driver.X86Sim.Model = "iphone-duo-max"
			},
			"runtime build": func(def *devicesv1alpha1.DeviceDefinition) {
				def.Spec.Driver.X86Sim.RuntimeBuild = "24C9998"
			},
			"display port": func(def *devicesv1alpha1.DeviceDefinition) {
				def.Spec.Driver.X86Sim.DisplayPort = 7381
			},
			"foldable": func(def *devicesv1alpha1.DeviceDefinition) {
				def.Spec.FormFactor.Foldable = false
			},
			"asset link": func(def *devicesv1alpha1.DeviceDefinition) {
				def.Spec.Assets[0].TargetPath = "/opt/applesim"
			},
		}

		for name, change := range changes {
			def := sampleDeviceDefinition()
			change(def)

			changed := plan(t, def, current)
			assert.NotEqual(t, running.Resolution.Plan.Fingerprint, changed.Resolution.Plan.Fingerprint, name)
			assert.Equal(t, runtimedefinition.ActionReplaceWhenIdle, changed.Resolution.Action, name)
		}
	})
}

func TestDeviceDefaults(t *testing.T) {
	t.Parallel()

	def := sampleDeviceDefinition()
	def.Spec.Defaults = devicesv1alpha1.DeviceRuntimeDefaults{}
	in := managerconfig.DeviceInput{Device: new(devicesv1alpha1.Device), Definition: def, StaticRCKubeImage: "example/static"}
	plan, err := PlanRuntime(nil, in)
	require.NoError(t, err)
	assert.Equal(t, "10Gi", plan.StorageSize.ToPtr().String())
	assert.Equal(t, "example/static", plan.RCKubeImage)
	assert.Equal(t, def.Spec.Image, plan.Image)
	assert.Nil(t, plan.VolumeMode.ToPtr())

	snapshot := new(managerconfig.Snapshot)
	snapshot.Config.Runtime.RCKubeImage = "example/manager"

	def.Spec.Defaults.StorageSize = new(resource.MustParse("12Gi"))
	def.Spec.Defaults.RuntimeClassName = new("sysbox-runc")
	plan, err = PlanRuntime(snapshot, in)
	require.NoError(t, err)
	assert.Equal(t, "12Gi", plan.StorageSize.ToPtr().String())
	assert.Equal(t, "example/manager", plan.RCKubeImage)
	assert.Equal(t, "sysbox-runc", plan.RuntimeClassName.ToValue())
	assert.False(t, plan.RuntimeDef.SupportsVolumeMode(corev1.PersistentVolumeBlock))

	in.Device.Spec.Storage = &devicesv1alpha1.DeviceStorageSpec{Size: new(resource.MustParse("15Gi"))}
	in.Device.Spec.RuntimeClassName = new("")
	in.Device.Spec.Image = "example/custom"
	plan, err = PlanRuntime(snapshot, in)
	require.NoError(t, err)
	assert.Equal(t, "15Gi", plan.StorageSize.ToPtr().String())
	assert.Empty(t, plan.RuntimeClassName.ToValue())
	assert.True(t, plan.RuntimeDef.SupportsVolumeMode(corev1.PersistentVolumeBlock))
	assert.Equal(t, "example/custom", plan.Image)
}

// ROOT CAUSE:
//
// The pool key is persisted on warm Pods. Grouping the storage fields or
// serializing resolution sources changes its JSON, invalidating compatible Pods.
// Pin the digest produced by the planner (including OSBuild so changing
// DeviceDefinition.spec.os.build invalidates incompatible warm replicas).
func TestDevicePoolKey(t *testing.T) {
	t.Parallel()

	def := sampleDeviceDefinition()
	plan, err := PlanRuntime(nil, managerconfig.DeviceInput{
		Definition: def,
		WarmPool:   new(devicesv1alpha1.DeviceWarmPool),
	})
	require.NoError(t, err)
	assert.Equal(t, "34085369efdca56b1c2988ba391a263634a6cc13545803f8f57cbb4153346819", plan.PoolKeyDigest)

	defNextBuild := sampleDeviceDefinition()
	defNextBuild.Spec.OS.Build = "24C9999"
	nextPlan, err := PlanRuntime(nil, managerconfig.DeviceInput{
		Definition: defNextBuild,
		WarmPool:   new(devicesv1alpha1.DeviceWarmPool),
	})
	require.NoError(t, err)
	assert.NotEqual(t, plan.PoolKeyDigest, nextPlan.PoolKeyDigest)
}

var updateRuntimeGolden = flag.Bool("update", false, "Rewrite the golden files under testdata/runtime")

const runtimeGoldenDir = "testdata/runtime"

// runtimeGoldenPlan is either the rejection that planning returned or the
// resolved runtime of the Device.
type runtimeGoldenPlan struct {
	Action           runtimedefinition.Action    `json:"action,omitempty"`
	RuntimeClassName string                      `json:"runtimeClassName,omitempty"`
	Definition       *runtimedef.Definition      `json:"definition,omitempty"`
	Runtime          *runtimedef.ResolvedRuntime `json:"runtime,omitempty"`
	Error            *runtimeGoldenError         `json:"error,omitempty"`
}

type runtimeGoldenError struct {
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

// TestRuntimeResolutionGolden pins how a Device, its DeviceDefinition, and the
// RuntimeDefinitions resolve through the shared RuntimeDefinition resolver.
// Each directory under testdata/runtime is one case; run
// `go test -run TestRuntimeResolutionGolden -update` to rewrite plan.yaml after
// an intended change.
func TestRuntimeResolutionGolden(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(runtimeGoldenDir)
	require.NoError(t, err)
	assert.NotEmpty(t, entries, "testdata/runtime must contain golden cases")

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		dir := filepath.Join(runtimeGoldenDir, entry.Name())

		t.Run(entry.Name(), func(t *testing.T) {
			t.Parallel()

			actual, err := yaml.Marshal(resolveRuntimeGoldenCase(t, dir))
			require.NoError(t, err)

			path := filepath.Join(dir, "plan.yaml")
			if *updateRuntimeGolden {
				require.NoError(t, os.WriteFile(path, actual, 0o644))
			}

			want, err := os.ReadFile(path)
			require.NoError(t, err, "missing golden file; run with -update")
			assert.Equal(t, string(want), string(actual), "golden mismatch for %s; run with -update after an intended change", path)
		})
	}
}

func resolveRuntimeGoldenCase(t *testing.T, dir string) *runtimeGoldenPlan {
	t.Helper()

	definition := new(devicesv1alpha1.DeviceDefinition)
	require.NoError(t, yaml.UnmarshalStrict(readRuntimeGoldenFile(t, dir, "devicedefinition.yaml"), definition))

	device := new(devicesv1alpha1.Device)
	require.NoError(t, yaml.UnmarshalStrict(readRuntimeGoldenFile(t, dir, "device.yaml"), device))

	plan, err := PlanRuntime(nil, managerconfig.DeviceInput{
		Device:             device,
		Definition:         definition,
		RuntimeDefinitions: decodeRuntimeGoldenDefinitions(t, readRuntimeGoldenFile(t, dir, "definitions.yaml")),
	})
	if err != nil {
		rejection, ok := errors.AsType[*Rejection](err)
		require.True(t, ok, "planning failed with an error that is not a Rejection: %v", err)

		return &runtimeGoldenPlan{Error: &runtimeGoldenError{Reason: rejection.Reason, Message: rejection.Message}}
	}

	return &runtimeGoldenPlan{
		Action:           plan.Resolution.Action,
		RuntimeClassName: plan.RuntimeClassName.ToValue(),
		Definition:       &plan.RuntimeDef,
		Runtime:          plan.Resolution.Runtime(),
	}
}

// readRuntimeGoldenFile returns the file, or nil when the case omits it.
func readRuntimeGoldenFile(t *testing.T, dir, name string) []byte {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	require.NoError(t, err)

	return raw
}

func decodeRuntimeGoldenDefinitions(t *testing.T, raw []byte) []configsv1alpha1.RuntimeDefinition {
	t.Helper()

	var defs []configsv1alpha1.RuntimeDefinition

	reader := utilyaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(raw)))
	for {
		doc, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return defs
		}

		require.NoError(t, err)

		def := new(configsv1alpha1.RuntimeDefinition)
		require.NoError(t, yaml.UnmarshalStrict(doc, def))

		if def.Name != "" {
			defs = append(defs, *def)
		}
	}
}
