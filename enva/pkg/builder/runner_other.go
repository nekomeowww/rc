//go:build !unix

package builder

import (
	"context"
	"errors"
	"io"
)

// ShellStepRunner is not available outside Unix: setups only run in Linux
// build Pods.
func ShellStepRunner(context.Context, Step, []string, io.Writer) error {
	return errors.New("in-place setup steps only run on Unix")
}
