package versionrange

import (
	"testing"

	"deps.dev/util/semver"
	"github.com/stretchr/testify/assert"
)

func TestResolve(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		system     semver.System
		constraint string
		opts       []Option
		want       string
		wantOK     bool
	}{
		{
			name:       "keeps a bare npm major",
			system:     semver.NPM,
			constraint: "22",
			want:       "22",
			wantOK:     true,
		},
		{
			name:       "takes the lower bound of an npm range",
			system:     semver.NPM,
			constraint: ">=22.1.3 <23",
			want:       "22",
			wantOK:     true,
		},
		{
			name:       "takes the major of an npm caret range",
			system:     semver.NPM,
			constraint: "^18.17.0",
			want:       "18",
			wantOK:     true,
		},
		{
			name:       "keeps the minor of an npm tilde range",
			system:     semver.NPM,
			constraint: "~14.3.2",
			want:       "14.3",
			wantOK:     true,
		},
		{
			name:       "takes the lowest alternative of an npm union",
			system:     semver.NPM,
			constraint: ">=20 || ^18",
			want:       "18",
			wantOK:     true,
		},
		{
			name:       "reads an npm hyphen range",
			system:     semver.NPM,
			constraint: "18 - 20",
			want:       "18",
			wantOK:     true,
		},
		{
			name:       "reads an npm x-range",
			system:     semver.NPM,
			constraint: "14.2.x",
			want:       "14.2",
			wantOK:     true,
		},
		{
			name:       "takes the version below an npm upper bound",
			system:     semver.NPM,
			constraint: "<23",
			want:       "22",
			wantOK:     true,
		},
		{
			name:       "keeps an exact npm version",
			system:     semver.NPM,
			constraint: "v18.3.2",
			want:       "18.3.2",
			wantOK:     true,
		},
		{
			name:       "rejects an npm wildcard",
			system:     semver.NPM,
			constraint: "*",
		},
		{
			name:       "rejects an alias",
			system:     semver.NPM,
			constraint: "lts/*",
		},
		{
			name:       "takes the minor lower bound of requires-python",
			system:     semver.PyPI,
			constraint: ">=3.10,<4",
			opts: []Option{
				WithParts(2),
			},
			want:   "3.10",
			wantOK: true,
		},
		{
			name:       "reads a compatible release clause",
			system:     semver.PyPI,
			constraint: "~=3.11",
			opts: []Option{
				WithParts(2),
			},
			want:   "3.11",
			wantOK: true,
		},
		{
			name:       "skips an excluded minor",
			system:     semver.PyPI,
			constraint: ">=3.10,!=3.10.*",
			opts: []Option{
				WithParts(2),
			},
			want:   "3.11",
			wantOK: true,
		},
		{
			name:       "takes the minor below a PEP 440 upper bound",
			system:     semver.PyPI,
			constraint: "<3.13",
			opts: []Option{
				WithParts(2),
			},
			want:   "3.12",
			wantOK: true,
		},
		{
			name:       "keeps an exact PEP 440 version",
			system:     semver.PyPI,
			constraint: "==3.11.4",
			opts: []Option{
				WithParts(2),
			},
			want:   "3.11.4",
			wantOK: true,
		},
		{
			name:       "rejects an exclusion that bounds nothing",
			system:     semver.PyPI,
			constraint: "!=3.12",
			opts: []Option{
				WithParts(2),
			},
		},
		{
			name:       "rejects a version without an operator under PEP 440",
			system:     semver.PyPI,
			constraint: "3.12",
		},
		{
			name:       "reads a RubyGems pessimistic constraint",
			system:     semver.RubyGems,
			constraint: "~> 3.2",
			opts: []Option{
				WithParts(2),
			},
			want:   "3.2",
			wantOK: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, ok := Resolve(tc.system, tc.constraint, tc.opts...)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}
