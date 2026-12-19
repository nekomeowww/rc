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

package devices

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/util/validation"
)

func TestNamingHelpers(t *testing.T) {
	t.Parallel()

	t.Run("keeps all Kubernetes object and volume names within 63-char DNS-1123 label limit", func(t *testing.T) {
		t.Parallel()

		longA := strings.Repeat("a", 70) + "-one"
		longB := strings.Repeat("a", 70) + "-two"

		for _, pair := range [][2]string{
			{DevicePodName(longA), DevicePodName(longB)},
			{DeviceServiceName(longA), DeviceServiceName(longB)},
			{DeviceTokenSecretName(longA), DeviceTokenSecretName(longB)},
			{DeviceInternalTokenSecretName(longA), DeviceInternalTokenSecretName(longB)},
			{DeviceStatePVCName(longA), DeviceStatePVCName(longB)},
			{WorkspaceDevicesSecretName(longA), WorkspaceDevicesSecretName(longB)},
			{assetVolumeName(longA), assetVolumeName(longB)},
			{WarmReplicaPodName(longA, "abcd1234"), WarmReplicaPodName(longB, "abcd1234")},
			{WarmReplicaPVCName(longA, "abcd1234"), WarmReplicaPVCName(longB, "abcd1234")},
			{WarmReplicaTokenSecretName(longA, "abcd1234"), WarmReplicaTokenSecretName(longB, "abcd1234")},
		} {
			assert.LessOrEqual(t, len(pair[0]), validation.DNS1123LabelMaxLength)
			assert.LessOrEqual(t, len(pair[1]), validation.DNS1123LabelMaxLength)
			assert.Empty(t, validation.IsDNS1123Label(pair[0]), "invalid DNS-1123 label %q", pair[0])
			assert.Empty(t, validation.IsDNS1123Label(pair[1]), "invalid DNS-1123 label %q", pair[1])
			assert.NotEqual(t, pair[0], pair[1], "distinct long names must not collide")
		}
	})

	t.Run("formatPortName stays within 15 chars and avoids prefix collisions", func(t *testing.T) {
		t.Parallel()

		short := formatPortName("stream")
		assert.Equal(t, "p-stream", short)
		assert.Empty(t, validation.IsValidPortName(short))

		longA := formatPortName("very-long-endpoint-name-alpha")
		longB := formatPortName("very-long-endpoint-name-beta")

		assert.LessOrEqual(t, len(longA), maxPortNameLength)
		assert.LessOrEqual(t, len(longB), maxPortNameLength)
		assert.Empty(t, validation.IsValidPortName(longA))
		assert.Empty(t, validation.IsValidPortName(longB))
		assert.NotEqual(t, longA, longB)
		assert.Equal(t, longA, formatPortName("very-long-endpoint-name-alpha"))
	})
}
