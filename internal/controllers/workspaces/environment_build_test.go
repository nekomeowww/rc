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

package workspaces

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/nekomeowww/rc/enva/pkg/report"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
)

// testFailedBuildStep is a step that failed a build.
const testFailedBuildStep = "tools"

func TestEnvironmentBuildResultTransient(t *testing.T) {
	t.Parallel()

	failed := func(log string) workspaceobj.EnvironmentBuildResult {
		return workspaceobj.EnvironmentBuildResult{Apply: &report.ApplyResult{FailedStep: &report.FailedStep{Name: testFailedBuildStep, LogTail: log}}}
	}

	assert.True(t, failed("curl: (56) GnuTLS recv error (-110): The TLS connection was non-properly terminated.").Transient())
	assert.True(t, failed("Failed to download primary link https://example.com/sdk.tar.gz").Transient())
	assert.True(t, failed("dial tcp: lookup example.com: Temporary failure in name resolution").Transient())
	assert.True(t, workspaceobj.EnvironmentBuildResult{Unreadable: "the apply container exited with code 1: read: connection reset by peer"}.Transient())
	assert.False(t, failed("mise ERROR xcodegen is not available on linux").Transient())
	assert.False(t, failed("error: no matching package found for jq").Transient())
	assert.False(t, workspaceobj.EnvironmentBuildResult{}.Transient())
}
