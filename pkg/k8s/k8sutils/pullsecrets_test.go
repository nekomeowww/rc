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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
)

func TestMergeImagePullSecrets(t *testing.T) {
	t.Parallel()

	first := corev1.LocalObjectReference{Name: "first"}
	second := corev1.LocalObjectReference{Name: "second"}
	base := []corev1.LocalObjectReference{first, {}}
	extra := []corev1.LocalObjectReference{second, first}
	merged := k8sutils.MergeImagePullSecrets(base, extra)
	require.Equal(t, []corev1.LocalObjectReference{first, second}, merged)
	merged[0].Name = "changed"

	assert.Equal(t, first, base[0])
	assert.Nil(t, k8sutils.MergeImagePullSecrets(nil, nil))
	assert.Equal(t, []corev1.LocalObjectReference{}, k8sutils.MergeImagePullSecrets(nil, []corev1.LocalObjectReference{{}}))
}
