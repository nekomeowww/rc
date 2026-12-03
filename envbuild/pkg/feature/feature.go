package feature

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/nekomeowww/rc/envbuild/pkg/registry"

	"github.com/tidwall/jsonc"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

const featureMetadataFilename = "devcontainer-feature.json"

var (
	featureOptionNonIdentRe = regexp.MustCompile(`[^\w_]`)
	featureOptionLeadTrimRe = regexp.MustCompile(`^[\d_]+`)
)

// BlobPuller pulls the OCI artifact of a Dev Container Feature.
type BlobPuller interface {
	PullFeatureBlob(ctx context.Context, ref string) (digest string, blob []byte, err error)
}

// Metadata represents the parsed devcontainer-feature.json descriptor.
// Reference: https://containers.dev/implementors/features/#devcontainer-feature-json-properties
type Metadata struct {
	ID            string               `json:"id"`
	Version       string               `json:"version,omitempty"`
	Name          string               `json:"name,omitempty"`
	Description   string               `json:"description,omitempty"`
	Options       map[string]OptionDef `json:"options,omitempty"`
	ContainerEnv  map[string]string    `json:"containerEnv,omitempty"`
	InstallsAfter []string             `json:"installsAfter,omitempty"`
	DependsOn     map[string]any       `json:"dependsOn,omitempty"`

	// Security-sensitive fields rejected by CheckAllowed (needy-style policy).
	Privileged  *bool    `json:"privileged,omitempty"`
	CapAdd      []string `json:"capAdd,omitempty"`
	SecurityOpt []string `json:"securityOpt,omitempty"`
	Mounts      []any    `json:"mounts,omitempty"`
	Entrypoint  string   `json:"entrypoint,omitempty"`
}

// OptionDef describes a single option declared in devcontainer-feature.json.
type OptionDef struct {
	Type        string `json:"type,omitempty"`
	Default     any    `json:"default,omitempty"`
	Description string `json:"description,omitempty"`
}

// Prepared is a pre-fetched, validated, and unpacked Dev Container
// Feature whose install script the run stage executes from Dir.
type Prepared struct {
	Ref      string
	Digest   string
	Dir      string
	Metadata Metadata
	Options  map[string]envspec.OptionValue
}

// ParseMetadata parses a devcontainer-feature.json file allowing JSONC
// comments and trailing commas via github.com/tidwall/jsonc.
func ParseMetadata(raw []byte) (*Metadata, error) {
	if len(raw) == 0 {
		return nil, errors.New("devcontainer-feature.json is empty")
	}
	clean := jsonc.ToJSON(raw)
	var meta Metadata
	if err := json.Unmarshal(clean, &meta); err != nil {
		return nil, fmt.Errorf("parse devcontainer-feature.json: %w", err)
	}
	if strings.TrimSpace(meta.ID) == "" {
		return nil, errors.New("devcontainer-feature.json is missing required field \"id\"")
	}
	return &meta, nil
}

// CheckAllowed enforces needy-style security validation on a Dev Container Feature,
// rejecting features that request privileged mode, Linux capabilities, security
// options, host mounts, or custom container entrypoints.
func CheckAllowed(meta *Metadata) error {
	if meta == nil {
		return errors.New("feature metadata is nil")
	}

	var violations []string
	if meta.Privileged != nil && *meta.Privileged {
		violations = append(violations, "privileged")
	}
	if len(meta.CapAdd) > 0 {
		violations = append(violations, "capAdd")
	}
	if len(meta.SecurityOpt) > 0 {
		violations = append(violations, "securityOpt")
	}
	if len(meta.Mounts) > 0 {
		violations = append(violations, "mounts")
	}
	if strings.TrimSpace(meta.Entrypoint) != "" {
		violations = append(violations, "entrypoint")
	}

	if len(violations) > 0 {
		return fmt.Errorf(
			"dev container feature %q is disallowed: forbidden fields [%s]",
			meta.ID,
			strings.Join(violations, ", "),
		)
	}
	return nil
}

// Prefetch pulls Dev Container Feature OCI blobs, sniffs uncompressed
// POSIX tar vs gzip, unpacks them into digest-keyed directories under cacheDir,
// parses and validates devcontainer-feature.json via CheckAllowed, and returns
// them sorted topologically by installsAfter/dependsOn using Kahn's algorithm.
func Prefetch(
	ctx context.Context,
	reg BlobPuller,
	features []envspec.DevContainerFeature,
	cacheDir string,
) ([]Prepared, error) {
	if len(features) == 0 {
		return nil, nil
	}
	if reg == nil {
		return nil, errors.New("registry client is nil")
	}
	if strings.TrimSpace(cacheDir) == "" {
		return nil, errors.New("feature cache directory must not be empty")
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil, fmt.Errorf("create feature cache dir: %w", err)
	}

	prepared := make([]Prepared, 0, len(features))
	for _, feat := range features {
		digest, blob, err := reg.PullFeatureBlob(ctx, feat.Ref)
		if err != nil {
			return nil, fmt.Errorf("pull feature %q: %w", feat.Ref, err)
		}

		dirKey := sanitizeDigestKey(digest)
		destDir := filepath.Join(cacheDir, dirKey)
		metaPath := filepath.Join(destDir, featureMetadataFilename)

		if _, statErr := os.Stat(metaPath); errors.Is(statErr, os.ErrNotExist) {
			if err := ExtractTar(blob, destDir); err != nil {
				return nil, fmt.Errorf("extract feature %q: %w", feat.Ref, err)
			}
		}

		metaRaw, err := os.ReadFile(metaPath)
		if err != nil {
			return nil, fmt.Errorf("read %s for feature %q: %w", featureMetadataFilename, feat.Ref, err)
		}
		meta, err := ParseMetadata(metaRaw)
		if err != nil {
			return nil, fmt.Errorf("feature %q: %w", feat.Ref, err)
		}
		if err := CheckAllowed(meta); err != nil {
			return nil, err
		}

		prepared = append(prepared, Prepared{
			Ref:      feat.Ref,
			Digest:   digest,
			Dir:      destDir,
			Metadata: *meta,
			Options:  feat.With,
		})
	}

	return Sort(prepared)
}

// Sort orders PreparedFeatures using Kahn's topological sort based on
// installsAfter and dependsOn declarations, breaking ties by original input
// order. Returns an error if a dependency cycle exists.
//
// REVIEW: dependsOn only orders features the EnvSpec lists. A dependency it
// does not list is ignored, not fetched or installed (see matchFeatureRef),
// so its feature may fail at install time. Decide whether Prefetch should
// fetch it or reject the spec.
func Sort(features []Prepared) ([]Prepared, error) {
	n := len(features)
	if n <= 1 {
		return slices.Clone(features), nil
	}

	// Build lookup keys from full ref, tagless ref, and feature ID to index.
	refToIdx := make(map[string]int, n*3)
	for i, f := range features {
		refToIdx[f.Ref] = i
		if base := registry.Repository(f.Ref); base != "" {
			if _, exists := refToIdx[base]; !exists {
				refToIdx[base] = i
			}
		}
		if f.Metadata.ID != "" {
			if _, exists := refToIdx[f.Metadata.ID]; !exists {
				refToIdx[f.Metadata.ID] = i
			}
		}
	}

	adj := make([][]int, n)
	inDegree := make([]int, n)
	seenEdge := make(map[[2]int]struct{})

	addDep := func(depRef string, targetIdx int) {
		depIdx, ok := matchFeatureRef(refToIdx, depRef)
		if !ok || depIdx == targetIdx {
			return
		}
		edge := [2]int{depIdx, targetIdx}
		if _, dup := seenEdge[edge]; dup {
			return
		}
		seenEdge[edge] = struct{}{}
		adj[depIdx] = append(adj[depIdx], targetIdx)
		inDegree[targetIdx]++
	}

	for i, f := range features {
		for _, after := range f.Metadata.InstallsAfter {
			addDep(after, i)
		}
		depKeys := make([]string, 0, len(f.Metadata.DependsOn))
		for k := range f.Metadata.DependsOn {
			depKeys = append(depKeys, k)
		}
		slices.Sort(depKeys)
		for _, dep := range depKeys {
			addDep(dep, i)
		}
	}

	// Deterministic Kahn's algorithm: always pop the smallest original index with inDegree == 0.
	ready := make([]int, 0, n)
	for i := range n {
		if inDegree[i] == 0 {
			ready = append(ready, i)
		}
	}

	ordered := make([]Prepared, 0, n)
	for len(ready) > 0 {
		slices.Sort(ready)
		curr := ready[0]
		ready = ready[1:]
		ordered = append(ordered, features[curr])

		for _, next := range adj[curr] {
			inDegree[next]--
			if inDegree[next] == 0 {
				ready = append(ready, next)
			}
		}
	}

	if len(ordered) != n {
		return nil, errors.New("cyclic dependency detected among dev container features")
	}
	return ordered, nil
}

func matchFeatureRef(refToIdx map[string]int, ref string) (int, bool) {
	if idx, ok := refToIdx[ref]; ok {
		return idx, true
	}
	if base := registry.Repository(ref); base != "" {
		if idx, ok := refToIdx[base]; ok {
			return idx, true
		}
	}
	return 0, false
}

// OptionEnv builds the normalized environment variables passed to a Dev
// Container Feature's install.sh script from metadata defaults and user overrides.
// Naming follows the Dev Container Features specification:
// https://containers.dev/implementors/features/#option-resolution
func OptionEnv(
	meta Metadata,
	overrides map[string]envspec.OptionValue,
) map[string]string {
	env := make(map[string]string, len(meta.Options)+len(overrides))

	for optName, def := range meta.Options {
		if def.Default == nil {
			continue
		}
		key := NormalizeOptionName(optName)
		if key == "" {
			continue
		}
		env[key] = formatOptionDefault(def.Default)
	}

	for optName, val := range overrides {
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

// NormalizeOptionName converts a Dev Container Feature option name to its
// canonical shell variable name per the Dev Container Features specification.
func NormalizeOptionName(name string) string {
	s := featureOptionNonIdentRe.ReplaceAllString(name, "_")
	s = featureOptionLeadTrimRe.ReplaceAllString(s, "")
	return strings.ToUpper(s)
}

func formatOptionDefault(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case bool:
		return strconv.FormatBool(val)
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64)
	default:
		return fmt.Sprint(val)
	}
}

func sanitizeDigestKey(digest string) string {
	s := strings.TrimPrefix(digest, "sha256:")
	s = strings.ReplaceAll(s, ":", "-")
	s = strings.ReplaceAll(s, "/", "-")
	if s == "" {
		return "unknown"
	}
	return s
}
