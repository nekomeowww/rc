package envspec

// ResolvedEnv is the immutable, digest-pinned output produced by compiling an EnvSpec.
type ResolvedEnv struct {
	BuildKey    string            `json:"buildKey"           yaml:"buildKey"`
	ContentHash string            `json:"contentHash"        yaml:"contentHash"`
	Image       string            `json:"image"              yaml:"image"`
	Overlays    []ResolvedOverlay `json:"overlays,omitempty" yaml:"overlays,omitempty"`
	Runtime     RuntimeSpec       `json:"runtime,omitempty"  yaml:"runtime,omitempty"`
}
