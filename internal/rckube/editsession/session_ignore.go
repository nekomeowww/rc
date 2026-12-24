/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package editsession

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/adrg/xdg"
	"github.com/bmatcuk/doublestar/v4"

	"github.com/nekomeowww/rc/enva/pkg/fspath"
)

// DefaultSessionIgnorePatterns are what an edit session never reports, as
// gitignore-style patterns relative to the home: a pattern that matches a
// directory covers everything below it, and ** matches any number of
// directories. They name rc's own state, such as process records and
// transcripts, the default XDG cache directory, and the history files of
// shells and REPLs, which nothing replays. The cache directory and the shell
// history that the environment names (XDG_CACHE_HOME, through adrg/xdg, and
// $HISTFILE) are added at run time.
//
// The XDG default comes from the XDG Base Directory Specification 0.8,
// https://specifications.freedesktop.org/basedir-spec/0.8/#variables.
func DefaultSessionIgnorePatterns() []string {
	return []string{
		".rc",
		".cache",
		".bash_history",
		".zsh_history",
		".python_history",
		".node_repl_history",
		".lesshst",
		".viminfo",
	}
}

// sessionIgnore matches the paths an edit session never reports: patterns
// relative to the home, and absolute paths outside it.
type sessionIgnore struct {
	home     fspath.Abs
	patterns []string
	paths    []fspath.Abs
}

// newSessionIgnore returns the matcher of patterns under home, with the XDG
// cache directory and $HISTFILE of this process. An absolute pattern — either
// an OS path or a slash-absolute container path — names a path as it is.
func newSessionIgnore(home string, patterns []string) sessionIgnore {
	homeAbs, _ := toContainerAbs(home)
	ignore := sessionIgnore{
		home: homeAbs,
	}

	runtimePaths := []string{xdg.CacheHome}
	if history := os.Getenv("HISTFILE"); history != "" {
		runtimePaths = append(runtimePaths, history)
	}

	for _, pattern := range append(slices.Clone(patterns), runtimePaths...) {
		if pattern == "" {
			continue
		}

		abs, isAbs := toContainerAbs(pattern)
		if !isAbs {
			ignore.patterns = append(ignore.patterns, strings.Trim(filepath.ToSlash(pattern), "/"))
			continue
		}

		if !ignore.home.IsZero() {
			rel, err := ignore.home.Rel(abs)
			if err == nil && !rel.IsZero() {
				ignore.patterns = append(ignore.patterns, escapeGlob(rel.String()))
				continue
			}
		}

		ignore.paths = append(ignore.paths, abs)
	}

	return ignore
}

// matches reports whether p, an absolute path, is never reported: it or a
// directory above it matches a pattern.
func (ignore sessionIgnore) matches(p string) bool {
	pAbs, ok := toContainerAbs(p)
	if !ok {
		return false
	}

	if slices.ContainsFunc(ignore.paths, func(dir fspath.Abs) bool {
		return dir.Contains(pAbs)
	}) {
		return true
	}

	if ignore.home.IsZero() {
		return false
	}

	rel, err := ignore.home.Rel(pAbs)
	if err != nil || rel.IsZero() {
		return false
	}

	for candidate := rel.String(); candidate != "." && candidate != "/" && candidate != ""; candidate = path.Dir(candidate) {
		for _, pattern := range ignore.patterns {
			if matched, _ := doublestar.Match(pattern, candidate); matched {
				return true
			}
		}
	}

	return false
}

// globMeta escapes the characters doublestar patterns treat as meta, so a
// path from the environment matches only itself.
var globMeta = strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`, "]", `\]`, "{", `\{`, "}", `\}`)

func escapeGlob(p string) string {
	return globMeta.Replace(p)
}
