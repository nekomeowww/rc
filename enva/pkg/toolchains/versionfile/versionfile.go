// Package versionfile reads plain version files such as .nvmrc,
// .python-version, or .ruby-version, which hold a version on a line and
// nothing else. mise calls them idiomatic version files.
//
// Reference: https://github.com/jdx/mise/blob/v2026.12.2/docs/configuration.md#idiomatic-version-files
package versionfile

import (
	"io/fs"
	"regexp"
	"strings"

	"github.com/nekomeowww/rc/enva/pkg/detect"
)

// byteOrderMark is the UTF-8 encoding of U+FEFF, which some editors write at
// the start of a file.
const byteOrderMark = "\ufeff"

// Parse returns the versions of a plain version file, one per line, in file
// order. It drops a byte-order mark, blank lines, whole-line comments, and
// inline comments that start with a "#" after whitespace, so a "#" inside a
// version such as "tool#tag" stays.
//
// Ported from normalize_idiomatic_contents in mise, the function every mise
// plain-text version file reader passes through.
// Source: https://github.com/jdx/mise/blob/v2026.12.2/src/backend/mod.rs#L1338-L1380
// License: MIT, see enva/third_party/mise/LICENSE.
func Parse(data []byte) []string {
	var versions []string

	for line := range strings.Lines(strings.TrimPrefix(string(data), byteOrderMark)) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		if i := inlineComment(line); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}

		if line != "" {
			versions = append(versions, line)
		}
	}

	return versions
}

func inlineComment(line string) int {
	for i, r := range line {
		if r == '#' && i > 0 && strings.TrimRight(line[:i], " \t") != line[:i] {
			return i
		}
	}

	return -1
}

// Read returns the first version of the plain version file name in fsys,
// the version mise selects. It returns an empty string when the file does
// not exist or holds no version.
func Read(fsys fs.FS, name string) (string, error) {
	data, ok, err := detect.ReadFile(fsys, name)
	if err != nil || !ok {
		return "", err
	}

	versions := Parse(data)
	if len(versions) == 0 {
		return "", nil
	}

	return versions[0], nil
}

var numberPattern = regexp.MustCompile(`\d+(?:\.\d+)?(?:\.\d+)?`)

// FindNumber returns the first version number of up to three components in
// text, such as "3.11.4" in "python-3.11.4", or an empty string.
//
// Ported from ExtractSemverVersion in railpack.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/internal/utils/utils.go#L108-L127
// License: MIT, see enva/third_party/railpack/LICENSE.
func FindNumber(text string) string {
	return numberPattern.FindString(text)
}
