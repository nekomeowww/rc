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

package podmanifest

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testExecd = "execd"

func TestEncodeTerminationMessage(t *testing.T) {
	t.Parallel()

	t.Run("writes the compact form and decodes it", func(t *testing.T) {
		t.Parallel()

		report := &ModuleReport{
			Fingerprint: "3f2a9c",
			Cause:       testExecd,
			Modules: []ModuleStatus{
				{Name: "supervisor", Container: RuntimeContainerName, Required: true, State: ModuleRunning},
				{Name: testExecd, State: ModuleFailed, Reason: ReasonStartFailed, Message: "listen on :44772: address already in use"},
				{Name: "ssh", State: ModuleDisabled, Reason: ReasonNotInManifest},
			},
		}

		data := report.EncodeTerminationMessage()
		assert.JSONEq(t, `{"v":1,"fp":"3f2a9c","cause":"execd","modules":[`+
			`["supervisor","Running"],`+
			`["execd","Failed","StartFailed","listen on :44772: address already in use"],`+
			`["ssh","Disabled","NotInManifest"]]}`, string(data))

		decoded, err := DecodeTerminationMessage(string(data))
		require.NoError(t, err)
		assert.Equal(t, testExecd, decoded.Cause)
		assert.Equal(t, "3f2a9c", decoded.Fingerprint)
		assert.Equal(t, []ModuleStatus{
			{Name: "supervisor", State: ModuleRunning},
			{Name: testExecd, State: ModuleFailed, Reason: ReasonStartFailed, Message: "listen on :44772: address already in use"},
			{Name: "ssh", State: ModuleDisabled, Reason: ReasonNotInManifest},
		}, decoded.Modules)
	})

	t.Run("stays within the kubelet limit and keeps the cause", func(t *testing.T) {
		t.Parallel()

		report := &ModuleReport{Cause: "module-90"}
		for i := range 120 {
			state := ModuleRunning
			if i%3 == 0 {
				state = ModuleUnavailable
			}

			report.Modules = append(report.Modules, ModuleStatus{
				Name:    fmt.Sprintf("module-%d", i),
				State:   state,
				Reason:  ReasonCapabilityMissing,
				Message: strings.Repeat("é", 400),
			})
		}

		data := report.EncodeTerminationMessage()
		require.LessOrEqual(t, len(data), TerminationMessageLimit)
		assert.True(t, utf8.Valid(data))

		decoded, err := DecodeTerminationMessage(string(data))
		require.NoError(t, err)
		assert.Equal(t, "module-90", decoded.Cause)
		assert.Contains(t, string(data), `"trunc":true`)
		assert.Contains(t, string(data), `["module-90"`)
	})

	t.Run("trims messages before dropping rows", func(t *testing.T) {
		t.Parallel()

		report := &ModuleReport{}
		for i := range 10 {
			report.Modules = append(report.Modules, ModuleStatus{
				Name:    fmt.Sprintf("module-%d", i),
				State:   ModuleFailed,
				Reason:  ReasonExited,
				Message: strings.Repeat("x", 1000),
			})
		}

		data := report.EncodeTerminationMessage()
		require.LessOrEqual(t, len(data), TerminationMessageLimit)

		decoded, err := DecodeTerminationMessage(string(data))
		require.NoError(t, err)
		assert.Len(t, decoded.Modules, 10)
		assert.NotContains(t, string(data), `"trunc"`)
	})
}

func TestDecodeTerminationMessage(t *testing.T) {
	t.Parallel()

	for _, message := range []string{
		"",
		"panic: runtime error\ngoroutine 1 [running]:",
		`{"v":2,"modules":[]}`,
		`{"v":1,"modules":[["only-a-name"]]}`,
	} {
		_, err := DecodeTerminationMessage(message)
		require.ErrorIs(t, err, ErrNotModuleReport, message)
	}
}

func TestDescribeTermination(t *testing.T) {
	t.Parallel()

	failed := `{"v":1,"cause":"device","modules":[["device","Failed","StartFailed","read lifecycle token file: open /run/rc-internal/token: no such file or directory"]]}`

	for _, tc := range []struct {
		name     string
		exitCode int32
		message  string
		want     string
		table    bool
	}{
		{
			name:     "names the required Module that ended the run",
			exitCode: 1,
			message:  failed,
			want:     "Module device is Failed (StartFailed): read lifecycle token file: open /run/rc-internal/token: no such file or directory",
			table:    true,
		},
		{
			name:     "names a cause that has no row",
			exitCode: 1,
			message:  `{"v":1,"cause":"device","trunc":true,"modules":[]}`,
			want:     "Module device ended the run",
			table:    true,
		},
		{
			name:    "drops the table of a clean exit",
			message: failed,
			table:   true,
		},
		{
			name:     "drops a table without a cause",
			exitCode: 2,
			message:  `{"v":1,"modules":[["device","Running"]]}`,
			table:    true,
		},
		{
			name:     "leaves a message that is not a Module table to the caller",
			exitCode: 1,
			message:  "panic: runtime error",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			line, table := DescribeTermination(tc.exitCode, tc.message)
			assert.Equal(t, tc.want, line)
			assert.Equal(t, tc.table, table)
		})
	}

	t.Run("cuts a long Module message", func(t *testing.T) {
		t.Parallel()

		message := fmt.Sprintf(`{"v":1,"cause":"device","modules":[["device","Failed","StartFailed",%q]]}`, strings.Repeat("é", 400))
		line, _ := DescribeTermination(1, message)
		assert.True(t, strings.HasSuffix(line, "..."))
		assert.Equal(t, len([]rune("Module device is Failed (StartFailed): "))+256, utf8.RuneCountInString(line))
	})
}
