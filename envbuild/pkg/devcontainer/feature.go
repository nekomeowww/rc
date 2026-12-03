package devcontainer

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/skevetter/devpod/pkg/devcontainer/config"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

// FeatureMetadataFile is the metadata file at the root of a Feature.
const FeatureMetadataFile = "devcontainer-feature.json"

var (
	optionNameNonIdentRe = regexp.MustCompile(`[^\w_]`)
	optionNameLeadTrimRe = regexp.MustCompile(`^[\d_]+`)
)

// FeatureMetadata is a parsed devcontainer-feature.json.
// Reference: https://containers.dev/implementors/features/#devcontainer-feature-json-properties
type FeatureMetadata config.FeatureConfig

// ParseFeatureMetadata parses a devcontainer-feature.json document, which
// may contain comments and trailing commas, and requires its id.
func ParseFeatureMetadata(data []byte) (*FeatureMetadata, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("%s is empty", FeatureMetadataFile)
	}

	var meta FeatureMetadata
	if err := decodeJSONC(data, &meta); err != nil {
		return nil, fmt.Errorf("parse %s: %w", FeatureMetadataFile, err)
	}
	if strings.TrimSpace(meta.ID) == "" {
		return nil, fmt.Errorf("%s is missing required field \"id\"", FeatureMetadataFile)
	}

	return &meta, nil
}

// CheckAllowed rejects a Feature that requests privileged mode, Linux
// capabilities, security options, mounts, or a custom entrypoint, none of
// which an in-place build can grant.
func (m *FeatureMetadata) CheckAllowed() error {
	if m == nil {
		return errors.New("feature metadata is nil")
	}

	var violations []string
	if m.Privileged != nil && *m.Privileged {
		violations = append(violations, "privileged")
	}
	if len(m.CapAdd) > 0 {
		violations = append(violations, "capAdd")
	}
	if len(m.SecurityOpt) > 0 {
		violations = append(violations, "securityOpt")
	}
	if len(m.Mounts) > 0 {
		violations = append(violations, "mounts")
	}
	if strings.TrimSpace(m.Entrypoint) != "" {
		violations = append(violations, "entrypoint")
	}

	if len(violations) > 0 {
		return fmt.Errorf(
			"dev container feature %q is disallowed: forbidden fields [%s]",
			m.ID,
			strings.Join(violations, ", "),
		)
	}

	return nil
}

// Feature is one Dev Container Feature: the reference and options a
// configuration lists and, once fetched, its metadata.
type Feature struct {
	// Ref is the OCI reference of the Feature, such as
	// "ghcr.io/devcontainers/features/go:1".
	Ref string
	// Options are the option values the configuration sets.
	Options map[string]envspec.OptionValue
	// Metadata is the Feature's devcontainer-feature.json, or nil until the
	// Feature is fetched.
	Metadata *FeatureMetadata
}

// FeatureFromEnvSpec returns the Feature an EnvSpec system layer references.
func FeatureFromEnvSpec(f envspec.DevContainerFeature) Feature {
	return Feature{
		Ref:     f.Ref,
		Options: f.With,
	}
}

// EnvSpec returns the EnvSpec reference of the Feature.
func (f Feature) EnvSpec() envspec.DevContainerFeature {
	return envspec.DevContainerFeature{
		Ref:  f.Ref,
		With: f.Options,
	}
}

// ID returns the Feature id from its metadata, or "" before it is fetched.
func (f Feature) ID() string {
	if f.Metadata == nil {
		return ""
	}

	return f.Metadata.ID
}

// Repository returns Ref without its tag or digest, the form installsAfter
// and dependsOn use to name another Feature. It returns Ref unchanged when
// Ref is not a valid OCI reference.
func (f Feature) Repository() string {
	return repository(f.Ref)
}

func repository(ref string) string {
	parsed, err := name.ParseReference(ref)
	if err != nil {
		return ref
	}

	return parsed.Context().Name()
}

// Dependencies returns the Features this one installs after: its
// installsAfter entries, then its dependsOn keys in sorted order.
func (f Feature) Dependencies() []string {
	if f.Metadata == nil {
		return nil
	}

	deps := slices.Clone(f.Metadata.InstallsAfter)

	return append(deps, slices.Sorted(maps.Keys(f.Metadata.DependsOn))...)
}

// OptionEnv returns the environment variables the Feature's install script
// runs with: each option's default from the metadata, overridden by the
// options the configuration sets, named by NormalizeOptionName.
// Reference: https://containers.dev/implementors/features/#option-resolution
func (f Feature) OptionEnv() map[string]string {
	env := make(map[string]string)
	if f.Metadata != nil {
		for optName, def := range f.Metadata.Options {
			key := NormalizeOptionName(optName)
			if key == "" || def.Default == "" {
				continue
			}
			env[key] = string(def.Default)
		}
	}

	for optName, val := range f.Options {
		key := NormalizeOptionName(optName)
		if key == "" {
			continue
		}
		switch val.Kind() {
		case envspec.OptionKindString:
			s, _ := val.StringVal()
			env[key] = s
		case envspec.OptionKindBool:
			b, _ := val.BoolVal()
			env[key] = strconv.FormatBool(b)
		case envspec.OptionKindInt64:
			n, _ := val.Int64Val()
			env[key] = strconv.FormatInt(n, 10)
		}
	}

	return env
}

// NormalizeOptionName converts a Feature option name to the environment
// variable its install script reads.
// Reference: https://containers.dev/implementors/features/#option-resolution
func NormalizeOptionName(option string) string {
	s := optionNameNonIdentRe.ReplaceAllString(option, "_")
	s = optionNameLeadTrimRe.ReplaceAllString(s, "")

	return strings.ToUpper(s)
}
