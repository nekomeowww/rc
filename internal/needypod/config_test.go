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

package needypod

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestConfigIsEnabled(t *testing.T) {
	t.Parallel()

	assert.False(t, Config{}.IsEnabled())
	assert.True(t, Config{Image: testNeedyImage}.IsEnabled())
}

func TestConfigActorUnavailableReason(t *testing.T) {
	t.Parallel()

	t.Run("ImageMissing", func(t *testing.T) {
		t.Parallel()

		reason := Config{KVMResource: testKVMResource}.ActorUnavailableReason()
		assert.Equal(t, "the manager has no needy image (--needy-image)", reason)
	})

	t.Run("KVMMissing", func(t *testing.T) {
		t.Parallel()

		reason := Config{Image: testNeedyImage}.ActorUnavailableReason()
		assert.Equal(t, "the manager has no KVM resource (--needy-kvm-resource)", reason)
	})

	t.Run("Enabled", func(t *testing.T) {
		t.Parallel()

		reason := Config{
			Image:       testNeedyImage,
			KVMResource: testKVMResource,
		}.ActorUnavailableReason()
		assert.Empty(t, reason)
	})
}
