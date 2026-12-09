package progress

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWarnPrintsALineWithoutATerminal(t *testing.T) {
	t.Parallel()

	var output bytes.Buffer

	indicator := Start(&output, "waiting...")

	indicator.Warn("warning: no node fits")
	indicator.Stop()

	assert.Equal(t, "warning: no node fits\n", output.String())
}
