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

package runtimeprofile_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/pkg/k8s/runtimeprofile"
)

func TestResolve(t *testing.T) {
	t.Parallel()

	t.Run("built-in sysbox profile", func(t *testing.T) {
		t.Parallel()

		p := runtimeprofile.Resolve("sysbox-runc", nil)
		require.NotNil(t, p.HostUsers)
		assert.False(t, *p.HostUsers)
		assert.Equal(t, runtimeprofile.DinDModeUnprivileged, p.DinD)
		assert.False(t, p.BlockVolumes)
		assert.Equal(t, runtimeprofile.GPUModeHostDevice, p.GPU)
	})

	t.Run("built-in gvisor profile supports nvproxy", func(t *testing.T) {
		t.Parallel()

		p := runtimeprofile.Resolve("gvisor-cuda", nil)
		assert.Equal(t, runtimeprofile.DinDModeNone, p.DinD)
		assert.Equal(t, runtimeprofile.GPUModeNVProxy, p.GPU)
	})

	t.Run("ordered rules apply top to bottom with explicit defaultRuntime matcher", func(t *testing.T) {
		t.Parallel()

		rules := []runtimeprofile.Rule{
			{
				Name: "default-runc",
				Match: runtimeprofile.Matcher{
					DefaultRuntime: true,
				},
				LXCFS: ptr.To(false),
			},
			{
				Name: "kata-family",
				Match: runtimeprofile.Matcher{
					Prefixes: []string{"kata-"},
				},
				GPU: runtimeprofile.GPUModeNone,
				NodeSelector: map[string]string{
					"tier": "vm",
				},
			},
			{
				Name: "kata-vfio-exact",
				Match: runtimeprofile.Matcher{
					RuntimeClasses: []string{"kata-vfio"},
				},
				GPU: runtimeprofile.GPUModeVFIO,
			},
		}

		defaultProfile := runtimeprofile.Resolve("", rules)
		assert.False(t, defaultProfile.LXCFS)

		kataVFIO := runtimeprofile.Resolve("kata-vfio", rules)
		assert.Equal(t, runtimeprofile.GPUModeVFIO, kataVFIO.GPU)
		assert.Equal(t, map[string]string{"tier": "vm"}, kataVFIO.NodeSelector)
	})
}

func TestValidateRules(t *testing.T) {
	t.Parallel()

	errs := runtimeprofile.ValidateRules([]runtimeprofile.Rule{
		{
			Name:  "empty-matcher",
			Match: runtimeprofile.Matcher{},
			DinD:  "bogus",
			GPU:   "bogus",
		},
		{
			Name: "empty-matcher",
			Match: runtimeprofile.Matcher{
				DefaultRuntime: true,
			},
		},
	}, field.NewPath("runtimeProfiles"))

	assert.Len(t, errs, 4)
}

func TestCloneRules(t *testing.T) {
	t.Parallel()

	src := []runtimeprofile.Rule{
		{
			Override: runtimeprofile.Override{
				HostUsers: ptr.To(false),
				NodeSelector: map[string]string{
					"runtime": "sysbox",
				},
				Tolerations: []corev1.Toleration{
					{
						Key:               "gpu",
						Operator:          corev1.TolerationOpExists,
						TolerationSeconds: ptr.To[int64](30),
					},
				},
			},
			Name: "sysbox",
			Match: runtimeprofile.Matcher{
				Prefixes: []string{"sysbox-"},
			},
		},
	}

	cloned := runtimeprofile.CloneRules(src)
	cloned[0].NodeSelector["runtime"] = "mutated"
	cloned[0].Match.Prefixes[0] = "other-"
	*cloned[0].Tolerations[0].TolerationSeconds = 999

	assert.Equal(t, "sysbox", src[0].NodeSelector["runtime"])
	assert.Equal(t, "sysbox-", src[0].Match.Prefixes[0])
	assert.Equal(t, int64(30), *src[0].Tolerations[0].TolerationSeconds)
}
