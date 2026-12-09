package detect

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
)

// VersionSource is a version a repository asks for and where it asks for it.
type VersionSource struct {
	// Version is the requested version, such as "22" or "lts". Empty means
	// the source does not set one.
	Version string
	// Source names the file and field, such as "package.json > engines > node".
	Source string
}

// Tool returns the GroupTool result for name at the first of sources, in
// precedence order, that sets a version. Detectors pass their default version
// last, so the result always has a version.
func Tool(name string, sources ...VersionSource) Result {
	result := Result{
		Group: GroupTool,
		Name:  name,
	}

	for _, s := range sources {
		if version := strings.TrimSpace(s.Version); version != "" {
			result.Version = version
			result.Source = s.Source

			break
		}
	}

	return result
}

// FindFirst returns the first of names that exists in fsys, as a file or a
// directory, or an empty string when none does.
func FindFirst(fsys fs.FS, names ...string) (string, error) {
	for _, name := range names {
		_, err := fs.Stat(fsys, name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return "", fmt.Errorf("stat %s: %w", name, err)
		}

		return name, nil
	}

	return "", nil
}
