package fsproposal

import (
	"context"
	"io/fs"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/toolchains"
)

// Option configures ComputeProposal.
type Option func(*options)

type options struct {
	home   string
	prefix string
	detect func(ctx context.Context, fsys fs.FS) (detect.Results, error)
}

func newOptions(opts ...Option) options {
	o := options{
		home:   envspec.RuntimeUserHome,
		detect: toolchains.Detect,
	}
	for _, opt := range opts {
		opt(&o)
	}

	return o
}

// WithHome sets the home of the edit session, which inline file paths are
// relative to. Without it the home is envspec.RuntimeUserHome.
func WithHome(home string) Option {
	return func(o *options) {
		o.home = home
	}
}

// WithPrefix sets the directory of the Prefix environment the session
// edited. Only then are overlays, which install under their own directory,
// declared, for the overlay manifests inside the prefix.
func WithPrefix(prefix string) Option {
	return func(o *options) {
		o.prefix = prefix
	}
}
