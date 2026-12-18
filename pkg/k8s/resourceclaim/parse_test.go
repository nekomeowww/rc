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

package resourceclaim

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

func TestParseList(t *testing.T) {
	t.Parallel()

	t.Run("preserves order across templates and existing claims", func(t *testing.T) {
		t.Parallel()

		claims, err := ParseList([]string{
			"gpu=vgpu-4g",
			"template=vgpu-8g,name=extra",
			"name=shared-nic,claim=shared.nic",
		})
		require.NoError(t, err)
		assert.Equal(t, []corev1.PodResourceClaim{
			{Name: "gpu", ResourceClaimTemplateName: new("vgpu-4g")},
			{Name: "extra", ResourceClaimTemplateName: new("vgpu-8g")},
			{Name: "shared-nic", ResourceClaimName: new("shared.nic")},
		}, claims)
	})

	t.Run("omits an empty list", func(t *testing.T) {
		t.Parallel()

		claims, err := ParseList(nil)
		require.NoError(t, err)
		assert.Nil(t, claims)
	})

	for name, items := range map[string][]string{
		"missing separator":           {"gpu"},
		"empty template":              {"gpu="},
		"empty name":                  {"=vgpu-4g"},
		"invalid name":                {"GPU_0=vgpu-4g"},
		"invalid template":            {"gpu=Bad_Template"},
		"invalid claim ref":           {"name=gpu,claim=Bad_Claim"},
		"both template claim":         {"name=gpu,template=t1,claim=c1"},
		"duplicate name key":          {"name=gpu,name=gpu"},
		"missing name":                {"template=t1,claim=c1"},
		"unsupported key":             {"name=gpu,foo=bar"},
		"duplicate structured":        {"name=gpu,template=t1,template=t2"},
		"duplicate name across forms": {"gpu=t1", "name=gpu,template=t2"},
		"empty structured value":      {"name=gpu,claim="},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			claims, err := ParseList(items)
			require.Error(t, err)
			assert.Nil(t, claims)
		})
	}
}
