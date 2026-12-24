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

func TestCgroup2SuperMagic(t *testing.T) {
	t.Parallel()

	assert.Equal(t, int64(unix.CGROUP2_SUPER_MAGIC), int64(cgroup2SuperMagic))
	assert.Equal(t, int64(unix.TMPFS_MAGIC), int64(tmpfsMagic))
}
