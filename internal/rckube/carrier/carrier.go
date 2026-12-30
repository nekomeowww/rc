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

// Package carrier runs the rc-kube carrier subcommand of a Worktree hot-mount
// carrier Pod (ADR 0018): it holds the Pod's volumes by staying alive until
// rc-node releases it.
package carrier

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// NOTICE: rc-node writes the release file from the host into the carrier's
// Memory emptyDir. A stat poll needs no inotify support across that boundary
// (Kata and gVisor do not forward host inotify events into the sandbox), and
// one second is short against the carrier's termination grace period.
const defaultPollInterval = time.Second

type options struct {
	pollInterval time.Duration
	logOutput    io.Writer
}

// Option configures Wait.
type Option func(*options)

// WithPollInterval sets how often Wait checks for the release file after the
// termination signal. The default is one second.
func WithPollInterval(interval time.Duration) Option {
	return func(o *options) { o.pollInterval = interval }
}

// WithLogOutput sets where Wait writes its log lines. The default is
// standard error.
func WithLogOutput(w io.Writer) Option {
	return func(o *options) { o.logOutput = w }
}

// Wait blocks until ctx is done and then until releaseFile exists. ctx is
// the signal context of rc-kube, so a carrier keeps its volumes staged after
// SIGTERM until rc-node has moved or released every hot mount that uses them.
// The kubelet ends a carrier that is never released when its termination
// grace period runs out. Wait returns an error only for a relative or empty
// releaseFile.
func Wait(ctx context.Context, releaseFile string, opts ...Option) error {
	if !filepath.IsAbs(releaseFile) {
		return errors.New("--release-file must be an absolute path")
	}

	o := options{
		pollInterval: defaultPollInterval,
		logOutput:    os.Stderr,
	}
	for _, opt := range opts {
		opt(&o)
	}

	<-ctx.Done()

	_, _ = fmt.Fprintf(o.logOutput, "Received termination signal, waiting for release file %s\n", releaseFile)

	ticker := time.NewTicker(o.pollInterval)
	defer ticker.Stop()

	for {
		// Any error, including a transient one, means "not released yet": a
		// carrier must not drop its volumes early.
		_, err := os.Stat(releaseFile)
		if err == nil {
			_, _ = fmt.Fprintf(o.logOutput, "Released by rc-node through %s\n", releaseFile)

			return nil
		}

		<-ticker.C
	}
}
