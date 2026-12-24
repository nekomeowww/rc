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
	"testing"

	"github.com/stretchr/testify/assert"
	"golang.org/x/sys/unix"
)

func TestCapabilityBits(t *testing.T) {
	t.Parallel()

	want := map[string]uint{
		"CAP_SETGID":     unix.CAP_SETGID,
		"CAP_SETUID":     unix.CAP_SETUID,
		"CAP_NET_ADMIN":  unix.CAP_NET_ADMIN,
		"CAP_SYS_PTRACE": unix.CAP_SYS_PTRACE,
		"CAP_SYS_ADMIN":  unix.CAP_SYS_ADMIN,
		"CAP_MKNOD":      unix.CAP_MKNOD,
	}

	for _, capability := range capabilityBits {
		assert.Equal(t, want[capability.name], capability.bit, capability.name)
	}

	assert.Equal(t, uint(unix.CAP_SYS_ADMIN), uint(capSysAdminBit))
}
