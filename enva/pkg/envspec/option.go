package envspec

// Option configures how an EnvSpec is built from another format, such as
// by NewFromDevcontainer.
type Option func(*options)

type options struct {
	platform PlatformSpec
}

// newOptions returns the defaults, linux/amd64, with opts applied.
func newOptions(opts ...Option) options {
	o := options{
		platform: PlatformSpec{
			OS:   OSLinux,
			Arch: ArchAMD64,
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
