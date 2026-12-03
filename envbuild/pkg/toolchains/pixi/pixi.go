// Package pixi detects pixi environments (https://pixi.sh) and names the
// files a pixi overlay is built from.
package pixi

import (
	"context"
	"io/fs"

	"github.com/nekomeowww/rc/envbuild/pkg/detect"
)

const (
	// Name is the toolchain name, also the overlay kind and the name of the
	// detected overlay.
	Name = "pixi"
	// ManifestFile is the manifest a pixi overlay is built from.
	ManifestFile = "pixi.toml"
	// LockFile is the default lockfile of a pixi overlay.
	LockFile = "pixi.lock"
)

// Detector reports a pixi overlay holding pixi.toml, and pixi.lock when the
// repository has one.
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect reads pixi.toml and pixi.lock from the repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	manifest, ok, err := detect.ReadFile(fsys, ManifestFile)
	if err != nil || !ok {
		return nil, err
	}

	result := detect.Result{
		Group:  detect.GroupOverlay,
		Name:   Name,
		Source: ManifestFile,
		Files: map[string]string{
			ManifestFile: string(manifest),
		},
	}

	lock, ok, err := detect.ReadFile(fsys, LockFile)
	if err != nil {
		return nil, err
	}
	if ok {
		result.Files[LockFile] = string(lock)
		result.LockFile = LockFile
	}

	return []detect.Result{
		result,
	}, nil
}
