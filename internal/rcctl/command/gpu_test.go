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

package command

import (
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

func TestGPUOptionsResolvesTheGPURequestAndRawResources(t *testing.T) {
	t.Parallel()

	options := GPUOptions{}
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	options.AddFlags(flags)
	require.NoError(t, flags.Parse([]string{
		"--gpu=2",
		"--gpu-vram=24Gi",
		"--gpu-cores=30",
		"--gpu-resource=amd.com/gpu=1",
		"--gpu-resource=example.com/gpu-slices=4",
	}))

	gpu, resources, err := options.Resolve(flags)

	require.NoError(t, err, "resolve GPU flags")
	assert.Equal(t, &workspacesv1alpha1.WorkspaceGPU{
		Count:  2,
		Memory: new(resource.MustParse("24Gi")),
		Cores:  ptr.To(int32(30)),
	}, gpu, "leave resource names to the controller")
	want := corev1.ResourceList{
		corev1.ResourceName("amd.com/gpu"):            resource.MustParse("1"),
		corev1.ResourceName("example.com/gpu-slices"): resource.MustParse("4"),
	}
	assert.Equal(t, want, resources.Requests, "request every raw resource")
	assert.Equal(t, want, resources.Limits, "limit every raw resource")
}

func TestGPUOptionsWithoutFlagsRequestsNothing(t *testing.T) {
	t.Parallel()

	options := GPUOptions{}
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	options.AddFlags(flags)
	require.NoError(t, flags.Parse(nil))

	gpu, resources, err := options.Resolve(flags)

	require.NoError(t, err)
	assert.Nil(t, gpu)
	assert.Equal(t, corev1.ResourceRequirements{}, resources)
}

func TestGPUOptionsCoresZero(t *testing.T) {
	t.Parallel()

	t.Run("sets cores pointer to zero when --gpu-cores=0 is passed", func(t *testing.T) {
		t.Parallel()

		options := GPUOptions{}
		flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
		options.AddFlags(flags)
		require.NoError(t, flags.Parse([]string{
			"--gpu=1",
			"--gpu-cores=0",
		}))

		gpu, _, err := options.Resolve(flags)

		require.NoError(t, err)
		require.NotNil(t, gpu)
		assert.Equal(t, int32(1), gpu.Count)
		require.NotNil(t, gpu.Cores, "explicit --gpu-cores=0 must set non-nil pointer")
		assert.Equal(t, int32(0), *gpu.Cores)
	})

	t.Run("leaves cores pointer nil when --gpu-cores is omitted", func(t *testing.T) {
		t.Parallel()

		options := GPUOptions{}
		flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
		options.AddFlags(flags)
		require.NoError(t, flags.Parse([]string{
			"--gpu=1",
		}))

		gpu, _, err := options.Resolve(flags)

		require.NoError(t, err)
		require.NotNil(t, gpu)
		assert.Nil(t, gpu.Cores, "omitted --gpu-cores must leave pointer nil")
	})
}

func TestGPUOptionsRejectsInvalidRequests(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		args []string
		want string
	}{
		"ZeroGPUCount": {args: []string{"--gpu=0"}, want: "--gpu must be greater than zero"},
		"InvalidVRAM":  {args: []string{"--gpu-vram=nope"}, want: "parse --gpu-vram: value must be a positive Kubernetes quantity"},
		"ZeroVRAM":     {args: []string{"--gpu-vram=0"}, want: "parse --gpu-vram: value must be a positive Kubernetes quantity"},
		// ROOT CAUSE:
		//
		// Without a count the DRA planner skips GPU allocation, silently dropping
		// an explicit zero. Reject this combination before connecting to the cluster.
		// Reference: PR #524.
		"zero cores without a GPU count": {args: []string{"--gpu-cores=0"}, want: "--gpu-cores=0 requires --gpu to request a GPU"},
		"TooManyCores":                   {args: []string{"--gpu-cores=101"}, want: "--gpu-cores must be between 0 and 100"},
		"MissingAssignment":              {args: []string{"--gpu-resource=amd.com/gpu"}, want: "parse --gpu-resource \"amd.com/gpu\": expected NAME=QUANTITY"},
		"NativeResource":                 {args: []string{"--gpu-resource=cpu=1"}, want: "parse --gpu-resource \"cpu=1\": resource name must use a non-Kubernetes qualified domain"},
		"DuplicateResource":              {args: []string{"--gpu-resource=amd.com/gpu=1", "--gpu-resource=amd.com/gpu=2"}, want: "GPU resource \"amd.com/gpu\" is selected more than once"},
		"FractionalResource":             {args: []string{"--gpu-resource=example.com/gpu=500m"}, want: "parse --gpu-resource example.com/gpu: extended resource quantity must be a whole number"},
	}
	for name, testCase := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			options := GPUOptions{}
			flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
			options.AddFlags(flags)
			require.NoError(t, flags.Parse(testCase.args))

			_, _, err := options.Resolve(flags)

			assert.EqualError(t, err, testCase.want, "report the invalid GPU request")
		})
	}
}
