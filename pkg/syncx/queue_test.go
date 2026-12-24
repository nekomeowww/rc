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

package syncx

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestQueuePushPopAndClose(t *testing.T) {
	t.Parallel()

	q := NewQueue[int](2)
	assert.True(t, q.Push(1))
	assert.True(t, q.Push(2))

	v, ok := q.Pop()
	assert.True(t, ok)
	assert.Equal(t, 1, v)

	q.Close()
	q.Close() // idempotent
	assert.False(t, q.Push(3))
	_, ok = q.Pop()
	assert.False(t, ok)
}
