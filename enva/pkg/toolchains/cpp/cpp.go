// Package cpp detects C and C++ projects that build with CMake or Meson,
// and reports the build tools they need.
package cpp

import (
	"context"
	"io/fs"

	"github.com/nekomeowww/rc/enva/pkg/detect"
)

const (
	// Name is the toolchain name.
	Name = "cpp"
	// CMakeName, MesonName, and NinjaName are the build tools.
	CMakeName = "cmake"
	MesonName = "meson"
	NinjaName = "ninja"
	// CMakeFile is the CMake project file.
	CMakeFile = "CMakeLists.txt"
	// MesonFile is the Meson project file.
	MesonFile = "meson.build"
	// DefaultVersion is the version of every build tool; railpack pins
	// none.
	DefaultVersion = "latest"
)

// Detector reports cmake for CMakeLists.txt and meson for meson.build,
// each with ninja, the backend railpack builds both with.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/cpp/cmake.go#L10-L21
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/cpp/meson.go#L10-L24
// License: MIT, see enva/third_party/railpack/LICENSE.
//
// NOTICE: railpack also installs python and pipx for Meson to work around
// an installation issue of its own; the meson tool does not need them.
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect looks for CMakeLists.txt and meson.build at the repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	var results []detect.Result

	for _, system := range []struct {
		tool string
		file string
	}{
		{
			tool: CMakeName,
			file: CMakeFile,
		},
		{
			tool: MesonName,
			file: MesonFile,
		},
	} {
		found, err := detect.FindFirst(fsys, system.file)
		if err != nil {
			return nil, err
		}

		if found == "" {
			continue
		}

		results = append(results, detect.Tool(system.tool, detect.VersionSource{
			Version: DefaultVersion,
			Source:  found,
		}))
	}

	if len(results) == 0 {
		return nil, nil
	}

	return append(results, detect.Tool(NinjaName, detect.VersionSource{
		Version: DefaultVersion,
		Source:  results[0].Source,
	})), nil
}
