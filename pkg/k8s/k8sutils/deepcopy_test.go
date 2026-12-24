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

package k8sutils_test

import (
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
)

func TestDeepCopySlice(t *testing.T) {
	t.Parallel()

	t.Run("returns nil for empty slice", func(t *testing.T) {
		t.Parallel()

		assert.Nil(t, k8sutils.DeepCopySlice([]corev1.Toleration(nil)))
		assert.Nil(t, k8sutils.DeepCopySlice([]corev1.Toleration{}))
	})

	t.Run("deep-copies pointer fields inside Kubernetes structs", func(t *testing.T) {
		t.Parallel()

		in := []corev1.Toleration{
			{
				Key:               "gpu",
				Operator:          corev1.TolerationOpExists,
				TolerationSeconds: lo.ToPtr(int64(30)),
			},
		}

		copied := k8sutils.DeepCopySlice(in)
		require.Len(t, copied, 1)
		require.NotNil(t, copied[0].TolerationSeconds)
		assert.Equal(t, int64(30), *copied[0].TolerationSeconds)
		assert.NotSame(t, in[0].TolerationSeconds, copied[0].TolerationSeconds)

		*copied[0].TolerationSeconds = 99
		assert.Equal(t, int64(30), *in[0].TolerationSeconds)
	})
}
