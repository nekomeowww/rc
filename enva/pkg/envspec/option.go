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
// without a working directory, with opts applied.
func newOptions(opts ...Option) options {
	o := options{
		platform: PlatformSpec{
			OS:   OSLinux,
			Arch: ArchAMD64,
		},
		base: BaseSpec{
			Preset: DefaultBasePreset,
		},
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
// NewFromDetection. Without it the EnvSpec sets none: a repository's files
// say nothing about where its processes start, and a host that runs the
// EnvSpec, such as a Workspace, chooses its own.
// NewFromDevcontainer takes it from the devcontainer.json workspaceFolder
// instead.
func WithWorkdir(workdir string) Option {
	return func(o *options) {
		o.workdir = workdir
	}
}
