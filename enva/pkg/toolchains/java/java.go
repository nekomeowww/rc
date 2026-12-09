// Package java detects Java projects: the JDK and the Gradle or Maven build
// tool they use.
package java

import (
	"cmp"
	"context"
	"io/fs"
	"regexp"
	"strconv"
	"strings"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/versionfile"
)

const (
	// Name is the toolchain name, also the JDK tool it reports.
	Name = "java"
	// GradleName is the Gradle tool.
	GradleName = "gradle"
	// MavenName is the Maven tool.
	MavenName = "maven"

	// VersionFile is the jenv version file.
	VersionFile = ".java-version"
	// SDKManFile is the SDKMAN! environment file.
	SDKManFile = ".sdkmanrc"
	// GradleWrapperFile pins the Gradle version of the Gradle wrapper.
	GradleWrapperFile = "gradle/wrapper/gradle-wrapper.properties"
)

// Default versions, ported from railpack.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/java/jdk.go#L9
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/java/gradle.go#L11
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/java/java.go#L50
// License: MIT, see enva/third_party/railpack/LICENSE.
const (
	DefaultVersion       = "21"
	DefaultGradleVersion = "8"
	DefaultMavenVersion  = "latest"
	// legacyGradleJDK is the JDK for Gradle 5 and older, which do not run on
	// newer JDKs.
	legacyGradleJDK = "8"
)

// GradleFiles mark a Gradle build, as railpack and new-dockerfile detect it.
var GradleFiles = []string{
	"gradlew",
	"build.gradle",
	"build.gradle.kts",
}

// MavenFiles mark a Maven build: a POM in any of the formats Polyglot Maven
// reads.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/java/java.go#L16-L18
// Source: https://github.com/flexstack/new-dockerfile/blob/v0.5.2/runtime/java.go#L25-L45
var MavenFiles = []string{
	"pom.xml",
	"pom.atom",
	"pom.clj",
	"pom.groovy",
	"pom.rb",
	"pom.scala",
	"pom.yaml",
	"pom.yml",
}

// Detector reports the java tool when the repository has a Gradle or Maven
// build or a JDK version file, and the gradle tool for a Gradle build or
// the maven tool for a Maven build.
//
// The JDK version comes from, in order: .java-version and .sdkmanrc, which
// mise reads, JDK 8 for Gradle 5 and older, then DefaultVersion. The Gradle
// version is the major version of the wrapper distribution, then
// DefaultGradleVersion.
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/java/jdk.go#L11-L23
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/java/gradle.go#L19-L60
// Source: https://github.com/jdx/mise/blob/v2026.12.2/registry/java.toml
// License: MIT, see enva/third_party/railpack/LICENSE.
type Detector struct{}

// Name returns the detector name.
func (Detector) Name() string {
	return Name
}

// Detect reads the build files and version files from the repository root.
func (Detector) Detect(_ context.Context, fsys fs.FS) ([]detect.Result, error) {
	gradle, err := detect.FindFirst(fsys, GradleFiles...)
	if err != nil {
		return nil, err
	}

	maven, err := detect.FindFirst(fsys, MavenFiles...)
	if err != nil {
		return nil, err
	}

	versionFile, err := versionfile.Read(fsys, VersionFile)
	if err != nil {
		return nil, err
	}

	sdkman, _, err := detect.ReadFile(fsys, SDKManFile)
	if err != nil {
		return nil, err
	}

	sdkmanJava := sdkmanVersion(string(sdkman), Name)

	signal := cmp.Or(gradle, maven, sourceOf(versionFile, VersionFile), sourceOf(sdkmanJava, SDKManFile))
	if signal == "" {
		return nil, nil
	}

	var (
		results   []detect.Result
		legacyJDK string
	)

	switch {
	case gradle != "":
		tool, err := gradleTool(fsys, gradle)
		if err != nil {
			return nil, err
		}

		major, err := strconv.Atoi(tool.Version)
		if err == nil && major <= 5 {
			legacyJDK = legacyGradleJDK
		}

		results = append(results, tool)
	case maven != "":
		results = append(results, detect.Tool(MavenName, detect.VersionSource{
			Version: DefaultMavenVersion,
			Source:  maven,
		}))
	}

	return append([]detect.Result{
		detect.Tool(Name,
			detect.VersionSource{
				Version: versionFile,
				Source:  VersionFile,
			},
			detect.VersionSource{
				Version: sdkmanJava,
				Source:  SDKManFile + " > java",
			},
			detect.VersionSource{
				Version: legacyJDK,
				Source:  GradleWrapperFile,
			},
			detect.VersionSource{
				Version: DefaultVersion,
				Source:  signal,
			},
		),
	}, results...), nil
}

// wrapperPattern matches the Gradle version of a wrapper distribution URL,
// such as "8" in "distributionUrl=https\://services.gradle.org/distributions/gradle-8.10.2-bin.zip".
// Source: https://github.com/railwayapp/railpack/blob/v0.45.0/core/providers/java/gradle.go#L37-L59
// License: MIT, see enva/third_party/railpack/LICENSE.
var wrapperPattern = regexp.MustCompile(`distributionUrl\s*=.*gradle-(\d+)[\d.]*-(?:bin|all)\.zip`)

func gradleTool(fsys fs.FS, signal string) (detect.Result, error) {
	data, _, err := detect.ReadFile(fsys, GradleWrapperFile)
	if err != nil {
		return detect.Result{}, err
	}

	var version string
	if match := wrapperPattern.FindStringSubmatch(string(data)); match != nil {
		version = match[1]
	}

	return detect.Tool(GradleName,
		detect.VersionSource{
			Version: version,
			Source:  GradleWrapperFile,
		},
		detect.VersionSource{
			Version: DefaultGradleVersion,
			Source:  signal,
		},
	), nil
}

// sdkmanVersion returns the major version of the candidate name in an
// .sdkmanrc, such as "21" for "java=21.0.5-tem".
//
// NOTICE: SDKMAN! identifiers name a vendor build ("21.0.5-tem"), and mise
// maps each vendor's numbering to its own catalog with per-vendor rules.
// The detector reports only the major version, which every vendor ships, so
// the tool manager picks its default vendor.
// Reference: https://sdkman.io/usage#env-command
// Reference: https://github.com/jdx/mise/blob/v2026.12.2/src/plugins/core/java.rs#L622-L643
func sdkmanVersion(sdkmanrc, name string) string {
	for line := range strings.Lines(sdkmanrc) {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || strings.TrimSpace(key) != name {
			continue
		}

		major, _, _ := strings.Cut(versionfile.FindNumber(value), ".")

		return major
	}

	return ""
}

// sourceOf returns file when version is set, so an empty version file does
// not mark a Java project.
func sourceOf(version, file string) string {
	if version == "" {
		return ""
	}

	return file
}
