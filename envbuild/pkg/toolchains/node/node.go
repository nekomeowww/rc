// Package node detects Node.js projects from package.json.
package node

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"

	"github.com/nekomeowww/rc/envbuild/pkg/detect"
)

const (
	// Name is the toolchain name, also the tool it reports.
	Name = "node"
	// ManifestFile is the package manifest at the repository root.
	ManifestFile = "package.json"
	// DefaultVersion is the version reported when package.json does not
	// constrain engines.node.
	DefaultVersion = "lts"
)

// Detector reports the node tool when the repository has package.json, at
// the version engines.node asks for.
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect reads package.json from the repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	data, ok, err := detect.ReadFile(fsys, ManifestFile)
	if err != nil || !ok {
		return nil, err
	}

	var manifest struct {
		Engines map[string]string `json:"engines"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("parse %s: %w", ManifestFile, err)
	}

	result := detect.Result{
		Group:   detect.GroupTool,
		Name:    Name,
		Version: DefaultVersion,
		Source:  ManifestFile,
	}
	if version := strings.TrimSpace(manifest.Engines[Name]); version != "" {
		result.Version = version
		result.Source = ManifestFile + " > engines > node"
	}

	return []detect.Result{
		result,
	}, nil
}
