package envspec

// EnvValue unifies literal env vars and secret references with UI metadata.
// Label is UI-only and excluded from buildKey and contentHash.
type EnvValue struct {
	Type  EnvValueType `json:"type" yaml:"type"`
	Label string       `json:"label,omitempty" yaml:"label,omitempty"`
	Value string       `json:"value" yaml:"value" jsonschema:"minLength=1"`
}
