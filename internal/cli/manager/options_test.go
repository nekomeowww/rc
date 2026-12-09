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

package manager

import (
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

func TestOptionsAddFlagsAndBuild(t *testing.T) {
	t.Parallel()

	t.Run("parses defaults and builds valid feature configs", func(t *testing.T) {
		t.Parallel()

		fs := pflag.NewFlagSet("manager", pflag.ContinueOnError)

		var opts Options

		opts.AddFlags(fs)
		require.NoError(t, fs.Parse(nil))

		needyCfg, err := opts.Needy.Build()
		require.NoError(t, err)
		assert.False(t, needyCfg.IsEnabled())

		dockerCfg, err := opts.Docker.Build()
		require.NoError(t, err)
		assert.False(t, dockerCfg.IsEnabled())

		gpuCfg := opts.GPU.Build()
		assert.NotEmpty(t, gpuCfg.Count)
	})

	t.Run("parses Docker feature flags", func(t *testing.T) {
		t.Parallel()

		fs := pflag.NewFlagSet("manager", pflag.ContinueOnError)

		var opts Options

		opts.AddFlags(fs)
		require.NoError(t, fs.Parse([]string{
			"--docker-runtime-class=kata-clh-runtime-rs",
			"--docker-node-selector=example.com/kvm=true",
			`--docker-tolerations=[{"key":"example.com/kvm","operator":"Equal","value":"true","effect":"NoSchedule"}]`,
			"--docker-storage-class=gp3",
			"--docker-default-storage=30Gi",
		}))

		cfg, err := opts.Docker.Build()
		require.NoError(t, err)
		assert.True(t, cfg.IsEnabled())
		assert.Equal(t, "kata-clh-runtime-rs", cfg.RuntimeClass)
		assert.Equal(t, "true", cfg.NodeSelector["example.com/kvm"])
		require.Len(t, cfg.Tolerations, 1)
		assert.Equal(t, corev1.TaintEffectNoSchedule, cfg.Tolerations[0].Effect)
		assert.Equal(t, "gp3", cfg.StorageClass)
		assert.Equal(t, int64(30<<30), cfg.DefaultStorage.Value())
	})

	t.Run("rejects invalid needy and docker flags", func(t *testing.T) {
		t.Parallel()

		_, err := (&NeedyOptions{DaemonKVM: true}).Build()
		require.ErrorContains(t, err, "--needy-daemon-kvm requires --needy-kvm-resource")

		_, err = (&DockerOptions{DefaultStorage: "not-a-size"}).Build()
		require.ErrorContains(t, err, "--docker-default-storage")
	})
}
