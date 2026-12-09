// Package golang detects Go modules and workspaces.
package golang

import (
	"context"
	"fmt"
	"io/fs"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/versionfile"
)

const (
	// Name is the toolchain name, also the tool it reports.
	Name = "go"
	// ModFile is the module file at the repository root.
	ModFile = "go.mod"
	// WorkFile is the workspace file at the repository root.
	WorkFile = "go.work"
	// MainFile is a main package at the repository root.
	MainFile = "main.go"
	// VersionFile is the goenv version file mise reads.
	VersionFile = ".go-version"
	// DefaultVersion is the go version when the repository asks for none.
	// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/golang/golang.go#L15
	DefaultVersion = "1.26"
)

// Detector reports the go tool when the repository has go.mod, go.work,
// main.go, or .go-version, as railpack and new-dockerfile detect Go and mise
// reads .go-version.
//
// The version comes from, in order: .go-version, go.work, go.mod, then
// DefaultVersion. In workspace mode the go command takes its version from
// go.work, not from a module's go.mod. Within go.work or go.mod the toolchain
// directive wins over the go directive, since the go command switches to
// that toolchain.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/golang/golang.go#L28-L30
// Source: https://github.com/flexstack/new-dockerfile/blob/v0.5.2/runtime/golang.go#L25-L37
// Source: https://github.com/jdx/mise/blob/v2026.12.2/src/plugins/core/go.rs#L300-L320
// Reference: https://go.dev/doc/toolchain#config
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect reads .go-version, go.work, and go.mod from the repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	versionFile, err := versionfile.Read(fsys, VersionFile)
	if err != nil {
		return nil, err
	}

	work, hasWork, err := workVersion(fsys)
	if err != nil {
		return nil, err
	}

	mod, hasMod, err := modVersion(fsys)
	if err != nil {
		return nil, err
	}

	mainFile, err := detect.FindFirst(fsys, MainFile)
	if err != nil {
		return nil, err
	}

	var signal string

	switch {
	case hasMod:
		signal = ModFile
	case hasWork:
		signal = WorkFile
	case mainFile != "":
		signal = MainFile
	case versionFile != "":
		signal = VersionFile
	default:
		return nil, nil
	}

	return []detect.Result{
		detect.Tool(Name,
			detect.VersionSource{
				Version: strings.TrimPrefix(versionFile, "v"),
				Source:  VersionFile,
			},
			work,
			mod,
			detect.VersionSource{
				Version: DefaultVersion,
				Source:  signal,
			},
		),
	}, nil
}

func workVersion(fsys fs.FS) (detect.VersionSource, bool, error) {
	data, ok, err := detect.ReadFile(fsys, WorkFile)
	if err != nil || !ok {
		return detect.VersionSource{}, ok, err
	}

	f, err := modfile.ParseWork(WorkFile, data, nil)
	if err != nil {
		return detect.VersionSource{}, true, fmt.Errorf("parse %s: %w", WorkFile, err)
	}

	return directiveVersion(WorkFile, f.Toolchain, f.Go), true, nil
}

func modVersion(fsys fs.FS) (detect.VersionSource, bool, error) {
	data, ok, err := detect.ReadFile(fsys, ModFile)
	if err != nil || !ok {
		return detect.VersionSource{}, ok, err
	}

	f, err := modfile.Parse(ModFile, data, nil)
	if err != nil {
		return detect.VersionSource{}, true, fmt.Errorf("parse %s: %w", ModFile, err)
	}

	return directiveVersion(ModFile, f.Toolchain, f.Go), true, nil
}

func directiveVersion(file string, toolchain *modfile.Toolchain, goDirective *modfile.Go) detect.VersionSource {
	if toolchain != nil {
		if version := toolchainVersion(toolchain.Name); version != "" {
			return detect.VersionSource{
				Version: version,
				Source:  file + " > toolchain",
			}
		}
	}

	if goDirective != nil && goDirective.Version != "" {
		return detect.VersionSource{
			Version: goDirective.Version,
			Source:  file + " > go",
		}
	}

	return detect.VersionSource{}
}

// toolchainVersion turns a toolchain name such as "go1.26.1" or
// "go1.26.1-custom" into the release version "1.26.1".
// Reference: https://go.dev/doc/toolchain#name
func toolchainVersion(name string) string {
	version, ok := strings.CutPrefix(name, "go")
	if !ok {
		return ""
	}

	version, _, _ = strings.Cut(version, "-")

	return version
}
