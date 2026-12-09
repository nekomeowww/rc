// Package versionrange turns a version constraint, such as package.json
// engines.node or pyproject.toml requires-python, into one version a tool
// manager can install, such as "22" or "3.11".
//
// Constraints are parsed and matched by deps.dev/util/semver, which
// implements the npm, PyPI (PEP 440), RubyGems, and Cargo constraint
// grammars.
// Reference: https://github.com/google/deps.dev/tree/319c5d33029f43811d1516f3b0e4c708eb7f0b61/util/semver
package versionrange

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"deps.dev/util/semver"
)

// unbounded stands for "any number" in a version component. It is larger
// than any real release number, so "22.999999.999999" is the last 22.x
// release.
const unbounded = 999999

// Option configures Resolve.
type Option func(*options)

type options struct {
	parts int
}

// WithParts makes Resolve keep at least parts version components, so with
// WithParts(2) ">=3.10" resolves to "3.10" rather than "3". The default is
// one component.
func WithParts(parts int) Option {
	return func(o *options) {
		o.parts = max(1, min(parts, 3))
	}
}

// Resolve returns a version that satisfies constraint under the rules of
// system, written as the shortest prefix a tool manager such as mise can
// install:
//
//   - with a lower bound, the lowest allowed version: ">=20 <23" is "20",
//     "^18.17.0" is "18", and "~=3.11" with WithParts(2) is "3.11";
//   - with only an upper bound, the highest allowed version: "<23" is "22";
//   - an exact version stays exact when a newer patch would not satisfy the
//     constraint: "==3.11.4" is "3.11.4".
//
// It reports false when constraint does not parse, allows every version
// (such as "*" or "!=3.12"), or allows none of the versions it names; the
// caller then keeps its default version.
//
// NOTICE: deps.dev/util/semver matches versions but does not expose the
// bounds of a constraint (CalculateMinVersion supports only npm), so Resolve
// tries the versions the constraint names and their neighbours, and keeps
// the lowest or highest match. A satisfying release always lies next to a
// bound, so the candidates cover every constraint the grammars allow.
func Resolve(system semver.System, constraint string, opts ...Option) (string, bool) {
	optsItem := options{
		parts: 1,
	}
	for _, opt := range opts {
		opt(&optsItem)
	}

	cur, err := system.ParseConstraint(strings.TrimSpace(constraint))
	if err != nil {
		return "", false
	}

	var match version

	lowerBounded := !cur.Match(version{}.String())
	upperBounded := !cur.Match(version{unbounded, 0, 0}.String())

	candidates := candidatesOf(constraint)

	switch {
	case lowerBounded:
		i := slices.IndexFunc(candidates, func(v version) bool {
			return cur.Match(v.String())
		})
		if i < 0 {
			return "", false
		}

		match = candidates[i]
	case upperBounded:
		found := false

		for _, v := range slices.Backward(candidates) {
			if cur.Match(v.String()) {
				match, found = v, true

				break
			}
		}

		if !found {
			return "", false
		}
	default:
		return "", false
	}

	for parts := optsItem.parts; parts < 3; parts++ {
		if cur.Match(match.widen(parts).String()) {
			return match.prefix(parts), true
		}
	}

	if slices.Contains(match[:], unbounded) {
		return "", false
	}

	return match.String(), true
}

// version is a release number of major, minor, and patch.
type version [3]int

func (v version) String() string {
	return v.prefix(3)
}

func (v version) prefix(parts int) string {
	out := make([]string, 0, parts)
	for _, n := range v[:parts] {
		out = append(out, strconv.Itoa(n))
	}

	return strings.Join(out, ".")
}

// widen returns the last release that shares the first parts components of
// v.
func (v version) widen(parts int) version {
	w := v
	for i := parts; i < len(w); i++ {
		w[i] = unbounded
	}

	return w
}

var versionPattern = regexp.MustCompile(`\d+(?:\.\d+){0,2}`)

// candidatesOf returns, in ascending order, every version constraint names
// and the versions right before and after each one.
func candidatesOf(constraint string) []version {
	candidates := []version{
		{},
	}

	for _, token := range versionPattern.FindAllString(constraint, -1) {
		var v version

		for i, part := range strings.Split(token, ".") {
			n, err := strconv.Atoi(part)
			if err != nil || n >= unbounded {
				return nil
			}

			v[i] = n
		}

		candidates = append(candidates,
			v,
			version{v[0], v[1], v[2] + 1},
			version{v[0], v[1] + 1, 0},
			version{v[0] + 1, 0, 0},
		)
		if v[2] > 0 {
			candidates = append(candidates, version{v[0], v[1], v[2] - 1})
		}

		if v[1] > 0 {
			candidates = append(candidates, version{v[0], v[1] - 1, unbounded})
		}

		if v[0] > 0 {
			candidates = append(candidates, version{v[0] - 1, unbounded, unbounded})
		}
	}

	slices.SortFunc(candidates, func(a, b version) int {
		return cmp.Or(
			cmp.Compare(a[0], b[0]),
			cmp.Compare(a[1], b[1]),
			cmp.Compare(a[2], b[2]),
		)
	})

	return slices.Compact(candidates)
}

// Installable returns the version Resolve finds for constraint, or
// constraint unchanged when Resolve reports false, so a tool alias such as
// "lts" or "stable" passes through to the tool manager.
func Installable(system semver.System, constraint string, opts ...Option) string {
	if version, ok := Resolve(system, constraint, opts...); ok {
		return version
	}

	return strings.TrimSpace(constraint)
}
