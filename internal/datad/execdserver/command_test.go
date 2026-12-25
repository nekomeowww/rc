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

package execdserver

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEvictFinishedCommandsRespectsLimit(t *testing.T) {
	t.Parallel()

	srv := &Server{
		commands:            make(map[string]*commandRecord),
		maxRetainedCommands: 3,
	}

	srv.cmdMu.Lock()
	for i := range 5 {
		id := fmt.Sprintf("cmd-%d", i)
		srv.commands[id] = &commandRecord{id: id}
		srv.evictFinishedCommandsLocked(id)
	}
	srv.cmdMu.Unlock()

	require.Len(t, srv.commands, 3)
	assert.NotContains(t, srv.commands, "cmd-0")
	assert.NotContains(t, srv.commands, "cmd-1")
	assert.Contains(t, srv.commands, "cmd-2")
	assert.Contains(t, srv.commands, "cmd-3")
	assert.Contains(t, srv.commands, "cmd-4")
}
