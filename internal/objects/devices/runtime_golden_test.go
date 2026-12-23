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
	stderrors "errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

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
		condErr, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok, "planning failed with a non-condition error: %v", err)

		return &runtimeGoldenPlan{Error: &runtimeGoldenError{Reason: condErr.Reason, Message: condErr.Message}}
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
	if stderrors.Is(err, os.ErrNotExist) {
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
		if stderrors.Is(err, io.EOF) {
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
