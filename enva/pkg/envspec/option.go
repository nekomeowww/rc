package envspec

// Option configures how an EnvSpec is built from another format, such as
// by NewFromDevcontainer.
type Option func(*options)

type options struct {
	platform PlatformSpec
	base     BaseSpec
	workdir  string
}

// newOptions returns the defaults, linux/amd64 on the DefaultBasePreset
// with DefaultWorkdir, with opts applied.
func newOptions(opts ...Option) options {
	o := options{
		platform: PlatformSpec{
			OS:   OSLinux,
			Arch: ArchAMD64,
		},
		base: BaseSpec{
			Preset: DefaultBasePreset,
		},
		workdir: DefaultWorkdir,
	}
	for _, opt := range opts {
		opt(&o)
	}

	return o
}

// WithPlatform sets the platform the EnvSpec targets. Without it the
// EnvSpec targets linux/amd64.
func WithPlatform(platform PlatformSpec) Option {
	return func(o *options) {
		o.platform = platform
	}
}

// WithBase sets the base an EnvSpec built by NewFromDetection starts from.
// Without it the EnvSpec uses the DefaultBasePreset. NewFromDevcontainer
// takes its base from the devcontainer.json image instead.
func WithBase(base BaseSpec) Option {
	return func(o *options) {
		o.base = base
	}
}

// WithWorkdir sets the runtime working directory of an EnvSpec built by
// NewFromDetection. Without it the EnvSpec uses DefaultWorkdir.
// NewFromDevcontainer takes it from the devcontainer.json workspaceFolder
// instead.
func WithWorkdir(workdir string) Option {
	return func(o *options) {
		o.workdir = workdir
	}
}
