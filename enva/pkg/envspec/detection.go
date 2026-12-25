package envspec

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"golang.org/x/exp/collection/set"
)

// NewFromDetection builds a valid EnvSpec v1 from toolchain detection
// results, such as those of toolchains.Detect, for the repository root:
// results of nested projects, which have Dir set, are not used. It merges
// the root results one group at a time:
//
//   - each overlay result becomes an overlay of the kind it names, built
//     from the files it carries. An overlay of a non-default environment is
//     named "<kind>-<environment>". No overlay is marked default: nothing
//     honors overlays[].default yet, so builder.FindUnsupportedFields
//     rejects it;
//   - the first tool manager result sets userSpace.toolManager;
//   - the first tool result of each tool sets userSpace.tools, so the
//     detector registered first wins when several report a tool. A tool
//     named with a backend, such as "npm:pnpm", is the same tool as "pnpm".
//     Results resolved at build carry no version to use and are skipped, and
//     so are ignored results while a default environment overlay is kept.
//
// When the root results hold more than an EnvSpec can express,
// NewFromDetection leaves it out and returns the valid EnvSpec together
// with an *IncompleteError listing each Omission, so the caller can warn
// and still use the EnvSpec:
//
//   - an overlay result without the files its kind requires, such as a pixi
//     manifest in pyproject.toml;
//   - the lockfile of an overlay whose files would exceed
//     MaxOverlayFilesBytes with it; the overlay solves without it, and the
//     omission carries the lockfile's digest;
//   - a tool the first tool manager installs with a repository plugin,
//     which is repository code the build does not run.
//
// A tool limited to platforms other than the EnvSpec's is left out without
// an omission, as the tool manager does. Any other error comes with a nil
// EnvSpec.
//
// TODO: a tool only resolved at build, such as a mise tool pinned with a
// template and found by no other detector, is left out of userSpace.tools.
// The project planning slice of the shared environment design hands such
// tools to mise.
//
// The EnvSpec targets linux/amd64 on the DefaultBasePreset without a
// runtime working directory unless WithPlatform, WithBase, or WithWorkdir
// set them.
func NewFromDetection(results detect.Results, opts ...Option) (*EnvSpec, error) {
	optsItem := newOptions(opts...)
	results = slices.DeleteFunc(slices.Clone(results), func(r detect.Result) bool {
		return r.Dir != ""
	})
	spec := &EnvSpec{
		SchemaVersion: SchemaVersionV1,
		Platform:      optsItem.platform,
		Base:          optsItem.base,
		Runtime: RuntimeSpec{
			Workdir: optsItem.workdir,
		},
	}

	var (
		omitted         []Omission
		overlays        = fieldPath("overlays")
		defaultOverlays int
	)

	for _, res := range results.FilterByGroup(detect.GroupOverlay) {
		kind := OverlayKind(res.Name)
		if missing := slices.DeleteFunc(slices.Clone(kind.RequiredFiles()), func(name string) bool {
			_, ok := res.Files[name]
			return ok
		}); len(missing) > 0 {
			omitted = append(omitted, Omission{
				Field: overlays.String(),
				Reason: fmt.Sprintf(
					"the %s overlay from %s lacks %s, which kind %s requires",
					res.Name,
					res.Source,
					strings.Join(missing, ", "),
					kind,
				),
			})

			continue
		}

		overlay := OverlayRef{
			Name:     res.Name,
			Kind:     kind,
			LockPath: res.LockFile,
			EnvName:  res.EnvName,
			Files:    res.Files,
		}
		if res.EnvName != "" {
			overlay.Name = res.Name + "-" + res.EnvName
		}

		if overlay.filesBytes() > MaxOverlayFilesBytes && overlay.LockPath != "" {
			lock := overlay.Files[overlay.LockPath]
			omitted = append(omitted, Omission{
				Field: overlays.Index(len(spec.Overlays)).Field("files").Key(overlay.LockPath).String(),
				Reason: fmt.Sprintf(
					"the lockfile holds %d bytes, and with it the files would exceed %d; the overlay solves without it",
					len(lock),
					MaxOverlayFilesBytes,
				),
				Digest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(lock))),
			})
			overlay.Files = maps.Clone(overlay.Files)
			delete(overlay.Files, overlay.LockPath)
			overlay.LockPath = ""
		}

		spec.Overlays = append(spec.Overlays, overlay)

		if res.EnvName == "" {
			defaultOverlays++
		}
	}

	var (
		toolManager ToolManager
		plugins     map[string]string
	)

	if managers := results.FilterByGroup(detect.GroupToolManager); len(managers) > 0 {
		toolManager = ToolManager(managers[0].Name)
		plugins = managers[0].Plugins
	}

	platforms := []string{
		optsItem.platform.OS.String(),
		optsItem.platform.OS.String() + "/" + optsItem.platform.Arch.String(),
	}

	tools := make(map[string]string)
	seen := make(set.Set[string])

	for _, res := range results.FilterByGroup(detect.GroupTool) {
		// A tool is ignored because the default environment of an overlay
		// provides it, which holds only while that overlay is in the spec.
		if (res.Ignored != "" && defaultOverlays > 0) || res.ResolvedAtBuild {
			continue
		}

		if len(res.Platforms) > 0 && !slices.ContainsFunc(res.Platforms, func(p string) bool {
			return slices.Contains(platforms, p)
		}) {
			continue
		}
		// A backend-qualified name, such as mise's "npm:pnpm", installs the
		// same tool as the plain name.
		_, key, ok := strings.Cut(res.Name, ":")
		if !ok {
			key = res.Name
		}

		if seen.Contains(key) {
			continue
		}

		seen.Insert(key)

		if source, ok := plugins[res.Name]; ok {
			omitted = append(omitted, Omission{
				Field: fieldPath("userSpace").Field("tools").Key(res.Name).String(),
				Reason: fmt.Sprintf(
					"the tool installs with the repository's %s plugin from %s, which the build does not install",
					toolManager,
					source,
				),
			})

			continue
		}

		tools[res.Name] = res.Version
	}

	if len(tools) > 0 || toolManager != "" {
		spec.UserSpace = &UserSpec{
			ToolManager: toolManager,
			Tools:       tools,
		}
	}

	err := spec.Validate()
	if err != nil {
		return nil, err
	}

	if len(omitted) > 0 {
		return spec, &IncompleteError{
			Omissions: omitted,
		}
	}

	return spec, nil
}
