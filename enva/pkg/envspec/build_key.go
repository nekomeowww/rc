package envspec

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/samber/lo"

	"github.com/nekomeowww/rc/enva/pkg/encoding/jcs"
)

const (
	buildKeyPrefix    = "envspec.build.v1:"
	contentHashPrefix = "envspec.content.v1:"
	overlayKeyPrefix  = "envspec.overlay.v1:"
)

type buildKeyPayload struct {
	Platform       PlatformSpec `json:"platform"`
	BaseDigest     string       `json:"baseDigest"`
	System         *SystemSpec  `json:"system,omitempty"`
	Overlays       []OverlayRef `json:"overlays,omitempty"`
	BuilderVersion string       `json:"builderVersion"`
}

type overlayKeyPayload struct {
	Platform       PlatformSpec `json:"platform"`
	Overlay        OverlayRef   `json:"overlay"`
	BuilderVersion string       `json:"builderVersion"`
	ToolsDigest    string       `json:"toolsDigest,omitempty"`
}

type contentHashPayload struct {
	BuildKey  string      `json:"buildKey"`
	UserSpace *UserSpec   `json:"userSpace,omitempty"`
	Runtime   RuntimeSpec `json:"runtime,omitempty"`
}

// ComputeBuildKey computes the deterministic OCI image build deduplication key:
// SHA256("envspec.build.v1:" + JCS(platform, baseDigest, system, overlays, builderVersion)).
// It is unaffected by EnvValue.Label, UserSpace, and Runtime.
//
// NOTICE: only the base image is keyed by digest. Feature refs, package
// names, run scripts, and secret IDs are keyed as written, so a moved
// feature tag, a newer package version, or a rotated secret value still
// hits the image built before; a build with --no-cache picks them up.
func (s *EnvSpec) ComputeBuildKey(baseDigest, builderVersion string) (string, error) {
	err := s.Validate()
	if err != nil {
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

	canonical, err := jcs.Canonicalize(payload)
	if err != nil {
		return "", fmt.Errorf("canonicalize build key payload: %w", err)
	}

	return sha256Prefixed(buildKeyPrefix, canonical), nil
}

// ComputeContentHash computes the deterministic execution identity hash:
// SHA256("envspec.content.v1:" + JCS(buildKey, userSpace, runtime)).
// It excludes EnvValue.Label and never contains plaintext secret bytes.
func (s *EnvSpec) ComputeContentHash(buildKey string) (string, error) {
	err := s.Validate()
	if err != nil {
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

	canonical, err := jcs.Canonicalize(payload)
	if err != nil {
		return "", fmt.Errorf("canonicalize content hash payload: %w", err)
	}

	return sha256Prefixed(contentHashPrefix, canonical), nil
}

// ComputeBuildKey computes the deduplication key of the overlay built from o:
// SHA256("envspec.overlay.v1:" + JCS(platform, overlay, builderVersion,
// toolsDigest)). It covers the overlay's files but not the base image, so
// environments with different bases share one overlay image.
//
// toolsDigest identifies the tool binaries that build the overlay, such as
// pixi or proto, so a new tool version builds new overlays.
func (o OverlayRef) ComputeBuildKey(platform PlatformSpec, builderVersion, toolsDigest string) (string, error) {
	if strings.TrimSpace(builderVersion) == "" {
		return "", errors.New("builderVersion must not be empty")
	}

	canonical, err := jcs.Canonicalize(overlayKeyPayload{
		Platform:       platform,
		Overlay:        o,
		BuilderVersion: builderVersion,
		ToolsDigest:    toolsDigest,
	})
	if err != nil {
		return "", fmt.Errorf("canonicalize overlay key payload: %w", err)
	}

	return sha256Prefixed(overlayKeyPrefix, canonical), nil
}

// ComputeScopedKey salts key, a build key, with scope so equal inputs from
// different scopes never share a key, and so never share the artifact tagged
// with it. An empty scope leaves key unchanged.
func ComputeScopedKey(key, scope string) string {
	if scope == "" {
		return key
	}

	sum := sha256.Sum256([]byte(key + "\x00scope=" + scope))

	return hex.EncodeToString(sum[:])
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

func sanitizeUserSpaceForHash(unit *UserSpec) *UserSpec {
	if unit == nil {
		return nil
	}

	out := &UserSpec{
		ToolManager: unit.ToolManager,
		Tools:       maps.Clone(unit.Tools),
		Files:       slices.Clone(unit.Files),
	}

	if unit.Dotfiles != nil {
		cp := *unit.Dotfiles
		out.Dotfiles = &cp
	}

	if len(unit.Setup) > 0 {
		out.Setup = sanitizeStepsForHash(unit.Setup)
	}

	if len(unit.Maintenance) > 0 {
		out.Maintenance = sanitizeStepsForHash(unit.Maintenance)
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
			// os is omitempty, so a step without a gate keeps the hash it
			// had before steps could be gated.
			OS: step.OS,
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

	return lo.MapValues(env, func(v EnvValue, _ string) EnvValue {
		return EnvValue{
			Type:  v.Type,
			Value: v.Value,
		}
	})
}
