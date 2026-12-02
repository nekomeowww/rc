//go:build !unix

package envbuilder

import (
	"context"
	"errors"
	"io"
)

// ShellStepRunner is not available outside Unix: setups only run in Linux
// build Pods.
func ShellStepRunner(context.Context, InPlaceStep, []string, io.Writer) error {
	return errors.New("in-place setup steps only run on Unix")
}
