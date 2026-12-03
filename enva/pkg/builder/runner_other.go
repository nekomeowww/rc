//go:build !unix

package builder

import (
	"context"
	"errors"
	"io"

	"github.com/nekomeowww/rc/enva/pkg/builder/step"
)

// RunShellStep is not available outside Unix: setups only run in Linux
// build Pods.
func RunShellStep(context.Context, step.Step, []string, io.Writer) error {
	return errors.New("in-place setup steps only run on Unix")
}
