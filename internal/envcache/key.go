// Package envcache computes the keys of the shared environment cache and
// lays out the artifacts it publishes under them.
//
// A key is a content address of what a plan.Unit installs: the unit's
// inputs, the keys of the tools it installs with, the platform, and the
// installer version, plus the repository, project directory, and checkout
// path where the result depends on them. A new lockfile, manifest,
// toolchain, or installer gives a new key; nothing published under a key
// ever changes. Toolchains that run no repository code are keyed without
// the repository, so every repository that asks for one shares it.
//
// An artifact is an OCI image tagged with its key. Its one layer holds the
// unit's install directory at its root, activation.json included, and
// Workspaces mount it read-only with ImageVolume at MountPath, the path it
// was installed at. The tool's cache after the install is published
// beside it as a cache snapshot, which Workspaces copy to CachePath when a
// tool needs a writable cache.
//
// Reference: docs/ai/references/envspec/2026-12-05-shared-environment-cache-design.md
package envcache

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/nekomeowww/rc/enva/pkg/encoding/jcs"
	"github.com/nekomeowww/rc/enva/pkg/plan"
)

const (
	// keyPrefix versions the key payload: it is hashed before the payload,
	// so a new version gives every unit a new key.
	keyPrefix = "rc.envcache.key.v1:"
	// keyHexLength is how many hex digits of the payload's SHA-256 a key
	// holds: 192 bits, short enough that a key is a Kubernetes label value.
	keyHexLength = 48
)

// keyPattern matches a key: the unit kind and the payload digest.
var keyPattern = regexp.MustCompile(`^(tool|pixi|uv|pnpm)-[0-9a-f]{48}$`)

// Key is the key of an artifact, such as "pixi-0123...", the unit kind
// and 48 hex digits. It is a valid OCI tag, Kubernetes label value, DNS
// label, and path segment.
type Key string

// ParseKey returns s as a Key, failing when s is not one.
func ParseKey(s string) (Key, error) {
	if !keyPattern.MatchString(s) {
		return "", fmt.Errorf("%q is not an environment cache key", s)
	}

	return Key(s), nil
}

// String returns the key.
func (k Key) String() string {
	return string(k)
}

// Kind returns the kind of the unit k keys.
func (k Key) Kind() plan.UnitKind {
	kind, _, _ := strings.Cut(string(k), "-")
	return plan.UnitKind(kind)
}

// Layer returns the cache layer of the unit k keys.
func (k Key) Layer() int {
	return k.Kind().Layer()
}

// keyPayload is what a key is the digest of. Fields that do not apply to a
// unit stay empty and are left out, so the payload of a unit never changes
// when a field is added for another kind.
type keyPayload struct {
	Kind      plan.UnitKind `json:"kind"`
	OS        string        `json:"os"`
	Arch      string        `json:"arch"`
	Libc      string        `json:"libc,omitempty"`
	Installer string        `json:"installer"`
	// Name and Version are the tool of a tool unit, or the environment
	// name of a pixi unit.
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"`
	// Repository and Dir identify the project of a unit that belongs to
	// one.
	Repository string `json:"repository,omitempty"`
	Dir        string `json:"dir,omitempty"`
	// Checkout is the checkout path of a path dependent unit.
	Checkout string            `json:"checkout,omitempty"`
	Inputs   map[string]string `json:"inputs,omitempty"`
	// Requires holds the keys of the tool units the unit installs with,
	// sorted.
	Requires []Key `json:"requires,omitempty"`
}

// ComputeKeys returns, by unit ID, the keys of units, a plan computed for
// scope. Tool units are keyed first, since the other units are keyed by the
// keys of the tools they require.
//
// A project environment without a lockfile has no key: what it installs
// depends on when it resolves, so it is installed where it is used and
// never shared.
func ComputeKeys(units []plan.Unit, scope Scope) (map[string]Key, error) {
	if err := scope.validate(units); err != nil {
		return nil, err
	}

	byLayer := slices.Clone(units)
	slices.SortStableFunc(byLayer, func(a, b plan.Unit) int {
		return a.Kind.Layer() - b.Kind.Layer()
	})

	keys := make(map[string]Key, len(units))
	var errs []error
	for _, u := range byLayer {
		if err := u.Validate(); err != nil {
			errs = append(errs, err)
			continue
		}
		if u.Kind.Layer() == 3 && u.LockFile == "" {
			continue
		}

		payload := keyPayload{
			Kind:      u.Kind,
			OS:        scope.Platform.OS.String(),
			Arch:      scope.Platform.Arch.String(),
			Libc:      scope.Platform.Libc,
			Installer: installerName(u.Kind) + "@" + scope.Installers[u.Kind],
			Name:      u.Name,
			Version:   u.Version,
			Inputs:    u.Inputs,
		}
		if u.Kind != plan.UnitKindTool || u.ProjectScoped {
			payload.Repository = scope.Repository
			payload.Dir = u.Dir
		}
		if u.PathDependent {
			payload.Checkout = scope.Checkout
		}
		for _, id := range u.Requires {
			key, ok := keys[id]
			if !ok {
				errs = append(errs, fmt.Errorf("unit %s requires unit %s, which has no key", u.ID(), id))
				continue
			}
			payload.Requires = append(payload.Requires, key)
		}
		slices.Sort(payload.Requires)

		canonical, err := jcs.Canonicalize(payload)
		if err != nil {
			errs = append(errs, fmt.Errorf("unit %s: canonicalize key payload: %w", u.ID(), err))
			continue
		}
		sum := sha256.Sum256(append([]byte(keyPrefix), canonical...))
		keys[u.ID()] = Key(u.Kind.String() + "-" + hex.EncodeToString(sum[:])[:keyHexLength])
	}
	if len(errs) > 0 {
		return keys, errors.Join(errs...)
	}

	return keys, nil
}
