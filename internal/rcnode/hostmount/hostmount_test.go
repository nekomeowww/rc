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
package hostmount_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/rcnode/hostmount"
	"github.com/nekomeowww/rc/internal/rcnode/hostmount/hostmounttest"
)

func TestIsMountPoint(t *testing.T) {
	t.Parallel()

	mounts := hostmounttest.New("/bus", "/bus/src")

	for path, want := range map[string]bool{
		"/bus":       true,
		"/bus/src":   true,
		"/bus/other": false,
		"/elsewhere": false,
	} {
		got, err := hostmount.IsMountPoint(mounts, path)
		require.NoError(t, err)
		assert.Equal(t, want, got, path)
	}
}

func TestIsPathComponent(t *testing.T) {
	t.Parallel()

	assert.True(t, hostmount.IsPathComponent("pod-uid"))

	for _, s := range []string{"", ".", "..", "a/b", "../x", "a\x00b"} {
		assert.False(t, hostmount.IsPathComponent(s), "%q", s)
	}
}
