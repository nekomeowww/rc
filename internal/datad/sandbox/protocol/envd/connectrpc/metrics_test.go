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

package envdconnectrpc

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseCgroupMemoryLimit(t *testing.T) {
	t.Parallel()

	value, ok := parseCgroupMemoryLimit("134217728\n")
	assert.True(t, ok)
	assert.Equal(t, uint64(134217728), value)

	_, ok = parseCgroupMemoryLimit("max\n")
	assert.False(t, ok)

	_, ok = parseCgroupMemoryLimit("9223372036854771712\n")
	assert.False(t, ok)

	used, ok := parseCgroupMemoryCurrent("41943040\n")
	assert.True(t, ok)
	assert.Equal(t, uint64(41943040), used)

	_, ok = parseCgroupMemoryCurrent("invalid")
	assert.False(t, ok)
}

func TestParseMeminfo(t *testing.T) {
	t.Parallel()

	content := "MemTotal:       16384000 kB\nMemFree:         2000000 kB\nMemAvailable:    6384000 kB\n"

	total, used := parseMeminfo(content)
	assert.Equal(t, uint64(16384000*1024), total)
	assert.Equal(t, uint64(10000000*1024), used)

	fallback := "MemTotal:       4096 kB\nMemFree:        1024 kB\n"

	total, used = parseMeminfo(fallback)
	assert.Equal(t, uint64(4096*1024), total)
	assert.Equal(t, uint64(3072*1024), used)
}
