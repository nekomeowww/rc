package envspec

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/gowebpki/jcs"
)

const (
	buildKeyPrefix    = "envspec.build.v1:"
	contentHashPrefix = "envspec.content.v1:"
)

type buildKeyPayload struct {
	Platform       PlatformSpec `json:"platform"`
	BaseDigest     string       `json:"baseDigest"`
	System         *SystemSpec  `json:"system,omitempty"`
	Overlays       []OverlayRef `json:"overlays,omitempty"`
	BuilderVersion string       `json:"builderVersion"`
}

type contentHashPayload struct {
	BuildKey  string      `json:"buildKey"`
	UserSpace *UserSpec   `json:"userSpace,omitempty"`
	Runtime   RuntimeSpec `json:"runtime,omitempty"`
}

// BuildKey computes the deterministic OCI image build deduplication key:
// SHA256("envspec.build.v1:" + JCS(platform, baseDigest, system, overlays, builderVersion)).
// It is unaffected by EnvValue.Label, UserSpace, and Runtime.
//
// NOTICE: only the base image is keyed by digest. Feature refs, package
// names, run scripts, and secret IDs are keyed as written, so a moved
// feature tag, a newer package version, or a rotated secret value still
// hits the image built before; a build with --no-cache picks them up.
func (s *EnvSpec) BuildKey(baseDigest, builderVersion string) (string, error) {
	if err := s.Validate(); err != nil {
		return "", err
	}
	if strings.TrimSpace(baseDigest) == "" {
		return "", errors.New("baseDigest must not be empty")
	}
	if strings.TrimSpace(builderVersion) == "" {
		return "", errors.New("builderVersion must not be empty")
	}

	payload := buildKeyPayload{
		Platform:       s.Platform,
		BaseDigest:     baseDigest,
		System:         sanitizeSystemForHash(s.System),
		Overlays:       s.Overlays,
		BuilderVersion: builderVersion,
	}

	canonical, err := CanonicalizeJSON(payload)
	if err != nil {
		return "", fmt.Errorf("canonicalize build key payload: %w", err)
	}
	return sha256Prefixed(buildKeyPrefix, canonical), nil
}

// ContentHash computes the deterministic execution identity hash:
// SHA256("envspec.content.v1:" + JCS(buildKey, userSpace, runtime)).
// It excludes EnvValue.Label and never contains plaintext secret bytes.
func (s *EnvSpec) ContentHash(buildKey string) (string, error) {
	if err := s.Validate(); err != nil {
		return "", err
	}
	if strings.TrimSpace(buildKey) == "" {
		return "", errors.New("buildKey must not be empty")
	}

	payload := contentHashPayload{
		BuildKey:  buildKey,
		UserSpace: sanitizeUserSpaceForHash(s.UserSpace),
		Runtime:   sanitizeRuntimeForHash(s.Runtime),
	}

	canonical, err := CanonicalizeJSON(payload)
	if err != nil {
		return "", fmt.Errorf("canonicalize content hash payload: %w", err)
	}
	return sha256Prefixed(contentHashPrefix, canonical), nil
}

// CanonicalizeJSON serializes any JSON-encodable Go value according to RFC 8785
// (JSON Canonicalization Scheme, JCS).
func CanonicalizeJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return jcs.Transform(bytes.TrimSpace(buf.Bytes()))
}

// CanonicalizeJSONBytes parses raw JSON bytes and re-emits them in RFC 8785 canonical form.
func CanonicalizeJSONBytes(raw []byte) ([]byte, error) {
	return jcs.Transform(raw)
}

func sha256Prefixed(prefix string, payload []byte) string {
	h := sha256.New()
	_, _ = h.Write([]byte(prefix))
	_, _ = h.Write(payload)
	return hex.EncodeToString(h.Sum(nil))
}

func sanitizeSystemForHash(b *SystemSpec) *SystemSpec {
	if b == nil {
		return nil
	}
	out := &SystemSpec{
		PackageManager: b.PackageManager,
		Packages:       slices.Clone(b.Packages),
		Env:            stripEnvLabels(b.Env),
	}
	if len(b.Layers) > 0 {
		out.Layers = make([]SystemLayer, len(b.Layers))
		for i, layer := range b.Layers {
			out.Layers[i] = SystemLayer{
				Name:    layer.Name,
				Feature: cloneFeature(layer.Feature),
				Run:     layer.Run,
				Env:     stripEnvLabels(layer.Env),
			}
		}
	}
	return out
}

func cloneFeature(f *DevContainerFeature) *DevContainerFeature {
	if f == nil {
		return nil
	}
	return &DevContainerFeature{
		Ref:  f.Ref,
		With: maps.Clone(f.With),
	}
}

func sanitizeUserSpaceForHash(u *UserSpec) *UserSpec {
	if u == nil {
		return nil
	}
	out := &UserSpec{
		ToolManager: u.ToolManager,
		Tools:       maps.Clone(u.Tools),
		Files:       slices.Clone(u.Files),
	}
	if u.Dotfiles != nil {
		cp := *u.Dotfiles
		out.Dotfiles = &cp
	}
	if len(u.Setup) > 0 {
		out.Setup = sanitizeStepsForHash(u.Setup)
	}
	if len(u.Maintenance) > 0 {
		out.Maintenance = sanitizeStepsForHash(u.Maintenance)
	}
	return out
}

func sanitizeStepsForHash(steps []LifecycleStep) []LifecycleStep {
	out := make([]LifecycleStep, len(steps))
	for i, step := range steps {
		out[i] = LifecycleStep{
			Name:    step.Name,
			Workdir: step.Workdir,
			Timeout: step.Timeout,
			Env:     stripEnvLabels(step.Env),
			Run:     step.Run,
		}
	}
	return out
}

func sanitizeRuntimeForHash(r RuntimeSpec) RuntimeSpec {
	return RuntimeSpec{
		Workdir:     r.Workdir,
		Env:         stripEnvLabels(r.Env),
		PathPrepend: slices.Clone(r.PathPrepend),
		ShellHook:   r.ShellHook,
	}
}

func stripEnvLabels(env map[string]EnvValue) map[string]EnvValue {
	if len(env) == 0 {
		return nil
	}
	out := make(map[string]EnvValue, len(env))
	for k, v := range env {
		out[k] = EnvValue{
			Type:  v.Type,
			Value: v.Value,
		}
	}
	return out
}
