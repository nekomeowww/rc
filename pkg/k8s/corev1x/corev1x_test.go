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

package corev1x

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func TestAttachClaims(t *testing.T) {
	t.Parallel()

	const (
		gpuClaim   = "rc-gpu"
		extraClaim = "extra-device"
		reqName    = "req-0"
	)

	t.Run("deduplicates existing claims while preserving order", func(t *testing.T) {
		t.Parallel()

		c := &corev1.Container{
			Name: "rc-kube",
			Resources: corev1.ResourceRequirements{
				Claims: []corev1.ResourceClaim{
					{Name: gpuClaim},
				},
			},
		}

		AttachClaims(c, []corev1.ResourceClaim{
			{Name: gpuClaim},
			{Name: extraClaim, Request: reqName},
			{Name: extraClaim, Request: reqName},
		})

		require.Len(t, c.Resources.Claims, 2)
		assert.Equal(t, corev1.ResourceClaim{Name: gpuClaim}, c.Resources.Claims[0])
		assert.Equal(t, corev1.ResourceClaim{Name: extraClaim, Request: reqName}, c.Resources.Claims[1])
	})

	t.Run("handles nil container safely", func(t *testing.T) {
		t.Parallel()
		AttachClaims(nil, []corev1.ResourceClaim{{Name: gpuClaim}})
	})
}

func TestEnsureEnvVar(t *testing.T) {
	t.Parallel()

	orig := []corev1.EnvVar{
		{Name: "A", Value: "1"},
		{Name: "B", Value: "2"},
	}

	replaced := EnsureEnvVar(orig, corev1.EnvVar{Name: "B", Value: "20"})
	assert.Equal(t, "2", orig[1].Value, "must not mutate original slice")
	assert.Equal(t, "20", replaced[1].Value)

	appended := EnsureEnvVar(orig, corev1.EnvVar{Name: "C", Value: "3"})
	require.Len(t, appended, 3)
	assert.Equal(t, corev1.EnvVar{Name: "C", Value: "3"}, appended[2])
}

func TestCloneResourceRequirementsAndSetPrivileged(t *testing.T) {
	t.Parallel()

	const gpuClaim = "rc-gpu"

	orig := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU: resource.MustParse("500m"),
		},
		Claims: []corev1.ResourceClaim{{Name: gpuClaim}},
	}
	cloned := CloneResourceRequirements(orig)
	cloned.Claims[0].Name = "mutated"
	assert.Equal(t, gpuClaim, orig.Claims[0].Name)

	sc := SetPrivileged(nil, false)
	require.NotNil(t, sc.Privileged)
	assert.False(t, *sc.Privileged)

	scTrue := SetPrivileged(sc, true)
	assert.False(t, *sc.Privileged, "must not mutate input SecurityContext")
	assert.True(t, *scTrue.Privileged)
}
