package command

import (
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func parseLabelFlags(t *testing.T, arguments ...string) *LabelOptions {
	t.Helper()

	flags := pflag.NewFlagSet("label", pflag.ContinueOnError)
	options := new(LabelOptions)
	options.AddFlags(flags)
	require.NoError(t, flags.Parse(arguments))

	return options
}

func TestLabelOptionsResolveRepeatedLabels(t *testing.T) {
	t.Parallel()
	options := parseLabelFlags(t,
		"--label=example.com/team=platform",
		"-l", "tier=dev",
	)

	labels, err := options.Resolve()

	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"example.com/team": "platform",
		"tier":             "dev",
	}, labels, "accept --label and -l repeatedly")
}

func TestLabelOptionsResolveOmitsEmptyLabels(t *testing.T) {
	t.Parallel()
	labels, err := parseLabelFlags(t).Resolve()

	require.NoError(t, err)
	assert.Nil(t, labels, "leave metadata.labels unset without flags")
}

func TestLabelOptionsRejectInvalidLabels(t *testing.T) {
	t.Parallel()

	for name, arguments := range map[string][]string{
		"missing value separator": {"--label=team"},
		"reserved key":            {"--label=workspaces.rc.ayaka.io/workspace=other"},
		"duplicate key":           {"--label=team=a", "--label=team=b"},
		"invalid value":           {"--label=team=platform team"},
		"invalid key":             {"--label=not a key=value"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := parseLabelFlags(t, arguments...).Resolve()
			require.Error(t, err)
		})
	}
}
