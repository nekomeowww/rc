//go:build !windows

package actions

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/common/lifecycle"
)

func TestActionsRoundTripAndRunInOrder(t *testing.T) {
	t.Parallel()
	actions := []lifecycle.Action{
		{Command: []string{"printf", "command"}, WorkingDirectory: t.TempDir()},
		{Script: "printf -- '-script'", WorkingDirectory: t.TempDir()},
	}
	encoded, err := lifecycle.Encode(actions)
	require.NoError(t, err)
	decoded, err := lifecycle.Decode(encoded)
	require.NoError(t, err)
	assert.Equal(t, actions, decoded)

	output := new(bytes.Buffer)
	require.NoError(t, Run(context.Background(), decoded, nil, output, output))
	assert.Equal(t, "command-script", output.String())
}
