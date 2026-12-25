package podspec

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDarwinWorkspacePodRejectsActivationFile(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: Darwin})
	require.NoError(t, err)

	intent := testRCKubeIntent()
	intent.ActivationFile = "/run/rc/environments/activation.json"

	_, err = runtime.WorkspacePod(intent)
	assert.Error(t, err)
}
