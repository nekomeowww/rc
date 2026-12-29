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

package module

import (
	"os"
	"testing"
)

// childMarkerVariable names a file that this test binary writes and then
// exits when a probe runs it as a child process. A probe that re-executes
// os.Executable() runs this test binary, which would otherwise run the whole
// suite again.
const childMarkerVariable = "RC_TEST_MODULE_CHILD_MARKER"

func TestMain(m *testing.M) {
	if marker := os.Getenv(childMarkerVariable); marker != "" {
		_ = os.WriteFile(marker, nil, 0o600)

		os.Exit(0)
	}

	os.Exit(m.Run())
}
