package command

import (
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func parseComputeFlags(t *testing.T, arguments ...string) *ComputeOptions {
	t.Helper()

	flags := pflag.NewFlagSet("compute", pflag.ContinueOnError)
	options := new(ComputeOptions)
	options.AddFlags(flags)
	require.NoError(t, flags.Parse(arguments))

	return options
}

func TestComputeOptionsBuildRequestsAndLimits(t *testing.T) {
	t.Parallel()
	options := parseComputeFlags(t,
		"--cpu", "500m",
		"--memory", "1Gi",
		"--cpu-limit", "2",
		"--memory-limit", "4Gi",
	)

	requirements, err := options.ResourceRequirements()

	require.NoError(t, err)
	assert.Equal(t, corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("500m"),
			corev1.ResourceMemory: resource.MustParse("1Gi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("2"),
			corev1.ResourceMemory: resource.MustParse("4Gi"),
		},
	}, requirements)
}

func TestComputeOptionsOmitUnsetResources(t *testing.T) {
	t.Parallel()
	requirements, err := parseComputeFlags(t, "--memory-limit", "2Gi").ResourceRequirements()

	require.NoError(t, err)
	assert.Nil(t, requirements.Requests, "leave requests unset without --cpu or --memory")
	assert.Equal(t, corev1.ResourceList{
		corev1.ResourceMemory: resource.MustParse("2Gi"),
	}, requirements.Limits)

	requirements, err = parseComputeFlags(t).ResourceRequirements()

	require.NoError(t, err)
	assert.Equal(t, corev1.ResourceRequirements{}, requirements, "set nothing without flags")
}

func TestComputeOptionsRejectInvalidValues(t *testing.T) {
	t.Parallel()

	for name, arguments := range map[string][]string{
		"invalid cpu":            {"--cpu", "fast"},
		"zero memory":            {"--memory", "0"},
		"negative cpu limit":     {"--cpu-limit", "-1"},
		"cpu limit below cpu":    {"--cpu", "2", "--cpu-limit", "1"},
		"memory limit below req": {"--memory", "2Gi", "--memory-limit", "1Gi"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := parseComputeFlags(t, arguments...).ResourceRequirements()
			require.Error(t, err)
		})
	}
}
