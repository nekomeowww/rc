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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	fspb "github.com/nekomeowww/rc/apis/sdk/go/envd/filesystem"
)

func TestAppendWatcherEventCapsFIFO(t *testing.T) {
	t.Parallel()

	var events []*fspb.FilesystemEvent
	for i := range 5 {
		events = appendWatcherEvent(events, &fspb.FilesystemEvent{
			Name: fmt.Sprintf("file-%d.txt", i),
		}, 3)
	}

	require.Len(t, events, 3)
	assert.Equal(t, "file-2.txt", events[0].GetName())
	assert.Equal(t, "file-3.txt", events[1].GetName())
	assert.Equal(t, "file-4.txt", events[2].GetName())
}
