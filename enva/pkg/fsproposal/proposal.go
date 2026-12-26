// Package fsproposal proposes an EnvSpec from the files an environment edit
// session changed.
//
// An edit session is compared with its start: every file it created,
// modified, or deleted is a Change. ComputeProposal runs the toolchain
// detection that repositories use (toolchains.Detect) over each directory
// that holds a change, declares what the changed manifests describe, such
// as a pixi overlay from pixi.toml and pixi.lock or the tools of a
// mise.toml, keeps the other changed text files as inline files, and lists
// what it cannot replay. Commands are never recorded: a replay reproduces
// the files, not the session.
package fsproposal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/nekomeowww/rc/enva/pkg/detect"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

// MaxFileBytes bounds a changed file that a proposal keeps as an inline
// file. Larger files live only in the environment's snapshot or image.
const MaxFileBytes = 64 << 10

// Proposal is the EnvSpec that the files of an edit session propose, with
// the entries a review shows.
type Proposal struct {
	// Spec is the current EnvSpec with the declarations and files added.
	Spec *envspec.EnvSpec
	// Entries hold one entry per changed file, sorted by path.
	Entries []Entry
	// Declarations are what the changed manifests declared, in order.
	Declarations []Declaration
	// Warnings describe changes that the proposal could not declare.
	Warnings []string
}

var overlayNameInvalid = regexp.MustCompile(`[^a-z0-9._-]+`)

// ComputeProposal proposes how current changes to stand for the files an
// edit session changed. files holds the content of the environment at the
// end of the session, rooted at /. current is not modified.
//
// For every directory that holds a created or modified file, it runs the
// toolchain detection over that directory and keeps each result whose
// manifest changed:
//
//   - an overlay, such as pixi from pixi.toml and pixi.lock, is declared
//     with the directory as its mount path, but only inside the prefix of
//     WithPrefix: elsewhere its files are kept as files, with a warning;
//   - a tool manager and the tools it pins set userSpace.toolManager and
//     userSpace.tools.
//
// Every changed file then becomes an entry: a manifest of a declared
// overlay is ReasonDeclared, a text file up to MaxFileBytes under ~/ or
// /workspace/ is kept as an inline file, and the rest is left out with the
// reason it cannot be replayed.
func ComputeProposal(
	ctx context.Context,
	current *envspec.EnvSpec,
	changes []Change,
	files fs.FS,
	opts ...Option,
) (*Proposal, error) {
	if current == nil {
		return nil, errors.New("current envspec is nil")
	}

	optsItem := newOptions(opts...)

	for _, c := range changes {
		err := c.Validate()
		if err != nil {
			return nil, err
		}
	}

	changed := make(map[string]Change, len(changes))
	for _, c := range changes {
		changed[path.Clean(c.Path)] = c
	}

	proposal := &Proposal{Spec: cloneSpec(current)}
	declared := make(map[string]string)
	fed := make(map[string]string)
	overlays := make(map[string]string)

	for _, dir := range detectionDirectories(changes, optsItem) {
		err := ctx.Err()
		if err != nil {
			return nil, fmt.Errorf("detect proposals in %s: %w", dir, err)
		}

		sub, err := fs.Sub(files, strings.TrimPrefix(dir, "/"))
		if dir == "/" {
			sub, err = files, nil
		}

		if err != nil {
			return nil, fmt.Errorf("open %s: %w", dir, err)
		}
		// A home or prefix that the session never created holds nothing to
		// detect.
		info, err := fs.Stat(sub, ".")
		if err != nil || !info.IsDir() {
			continue
		}

		results, err := optsItem.detect(ctx, sub)
		if err != nil {
			proposal.Warnings = append(proposal.Warnings, fmt.Sprintf("detection in %s failed in part: %v", dir, err))
		}

		for _, result := range results {
			// A nested project is detected in its own directory, which a
			// change there adds to the directories detected.
			if result.Dir != "" {
				continue
			}

			source := ""
			if result.Source != "" {
				source = path.Join(dir, strings.SplitN(result.Source, " > ", 2)[0])
			}

			_, sourceChanged := changed[source]

			filesChanged := slices.ContainsFunc(slices.Collect(maps.Keys(result.Files)), func(name string) bool {
				_, found := changed[path.Join(dir, name)]
				return found
			})

			if !sourceChanged && !filesChanged {
				continue
			}

			declaration, ok := proposal.declare(result, dir, optsItem)
			if !ok {
				continue
			}

			if result.Group == detect.GroupOverlay {
				for name := range result.Files {
					declared[path.Join(dir, name)] = declaration.String()
				}

				overlays[dir] = declaration.String()

				continue
			}

			if source != "" {
				fed[source] = declaration.String()
			}
		}
	}

	for _, val := range slices.Sorted(maps.Keys(changed)) {
		cur := changed[val]

		var entry Entry

		switch {
		case cur.Kind == ChangeKindDelete:
			entry = Entry{Path: inlinePath(val, optsItem.home), Reason: ReasonDeletedFile}
		case declared[val] != "":
			entry = Entry{Path: inlinePath(val, optsItem.home), Reason: ReasonDeclared, Declaration: declared[val]}
		case overlayOf(val, overlays) != "":
			entry = Entry{Path: inlinePath(val, optsItem.home), Reason: ReasonRebuilt, Declaration: overlayOf(val, overlays)}
		default:
			proposed, ok, err := proposeFile(proposal.Spec, val, files, optsItem.home)
			if err != nil {
				return nil, err
			}

			if !ok {
				continue
			}

			entry = proposed
			entry.Declaration = fed[val]
		}

		entry.Kind = cur.Kind
		proposal.Entries = append(proposal.Entries, entry)
	}

	err := proposal.Spec.Validate()
	if err != nil {
		return nil, fmt.Errorf("proposed envspec is invalid: %w", err)
	}

	return proposal, nil
}

// declare adds what result describes to the proposal's spec and reports the
// declaration, or false when it declares nothing: an overlay outside the
// prefix, or one whose name another kind of overlay already has.
func (proposal *Proposal) declare(result detect.Result, dir string, o options) (Declaration, bool) {
	spec := proposal.Spec

	declaration := Declaration{
		Group:   result.Group,
		Name:    result.Name,
		Version: result.Version,
		Dir:     dir,
		Source:  result.Source,
	}

	switch result.Group {
	case detect.GroupOverlay:
		prefix := path.Clean(o.prefix)
		if o.prefix == "" || (dir != prefix && !strings.HasPrefix(dir, prefix+"/")) {
			proposal.Warnings = append(proposal.Warnings, "the "+result.Name+" project in "+dir+" needs a Prefix environment, which keeps overlays; its files are proposed as files")

			return Declaration{}, false
		}

		declaration.Kind = result.Name
		declaration.Name = overlayName(dir, result.Name)
		overlay := envspec.OverlayRef{
			Name:      declaration.Name,
			Kind:      envspec.OverlayKind(result.Name),
			LockPath:  result.LockFile,
			MountPath: dir,
			Files:     result.Files,
		}

		index := slices.IndexFunc(spec.Overlays, func(existing envspec.OverlayRef) bool {
			return existing.Name == overlay.Name
		})

		switch {
		case index < 0:
			spec.Overlays = append(spec.Overlays, overlay)
		case spec.Overlays[index].Kind == overlay.Kind:
			spec.Overlays[index] = overlay
		default:
			proposal.Warnings = append(proposal.Warnings, fmt.Sprintf(
				"the %s project in %s is not declared: overlay %s is a %s overlay already",
				result.Name, dir, overlay.Name, spec.Overlays[index].Kind))

			return Declaration{}, false
		}
	case detect.GroupToolManager:
		if spec.UserSpace == nil {
			spec.UserSpace = &envspec.UserSpec{}
		}

		if spec.UserSpace.ToolManager == "" {
			spec.UserSpace.ToolManager = envspec.ToolManager(result.Name)
		}
	case detect.GroupTool:
		if spec.UserSpace == nil {
			spec.UserSpace = &envspec.UserSpec{}
		}

		if spec.UserSpace.Tools == nil {
			spec.UserSpace.Tools = make(map[string]string)
		}

		spec.UserSpace.Tools[result.Name] = result.Version
	default:
		return Declaration{}, false
	}

	proposal.Declarations = append(proposal.Declarations, declaration)

	return declaration, true
}

// overlayName names the overlay of the project in dir after the directory,
// or after its kind when the directory name cannot be an overlay name.
func overlayName(dir, kind string) string {
	name := strings.Trim(overlayNameInvalid.ReplaceAllString(strings.ToLower(path.Base(dir)), "-"), "-._")
	if name == "" || len(name) > 63 {
		return kind
	}

	return name
}

// detectionDirectories returns the directories that detection runs in,
// sorted: each that holds a created or modified file, and the home and the
// prefix, whose manifests may sit in a subdirectory such as .config.
func detectionDirectories(changes []Change, o options) []string {
	var dirs []string

	for _, c := range changes {
		if c.Kind != ChangeKindDelete {
			dirs = append(dirs, path.Dir(path.Clean(c.Path)))
		}
	}

	if len(dirs) > 0 {
		dirs = append(dirs, path.Clean(o.home))
		if o.prefix != "" {
			dirs = append(dirs, path.Clean(o.prefix))
		}
	}

	slices.Sort(dirs)

	return slices.Compact(dirs)
}

// overlayOf returns the declaration of the overlay whose tool installed p:
// p is in a hidden directory of the overlay's directory, such as .pixi,
// where overlay tools keep what they install. It returns "" otherwise.
func overlayOf(p string, overlays map[string]string) string {
	for dir, declaration := range overlays {
		rel, inside := strings.CutPrefix(p, dir+"/")
		if inside && strings.HasPrefix(rel, ".") && strings.Contains(rel, "/") {
			return declaration
		}
	}

	return ""
}

// cloneSpec copies spec deep enough that a proposal can add overlays, tools,
// and inline files without changing spec.
func cloneSpec(spec *envspec.EnvSpec) *envspec.EnvSpec {
	out := *spec

	out.Overlays = slices.Clone(spec.Overlays)

	if spec.UserSpace != nil {
		userSpace := *spec.UserSpace
		userSpace.Files = slices.Clone(userSpace.Files)
		userSpace.Tools = maps.Clone(userSpace.Tools)
		out.UserSpace = &userSpace
	}

	return &out
}

// inlinePath returns p as an inline file path relative to home, ~/..., or
// p itself outside home.
func inlinePath(p, home string) string {
	if rel, ok := strings.CutPrefix(p, path.Clean(home)+"/"); ok {
		return "~/" + rel
	}

	return p
}

// proposeFile adds the changed text file at p to spec as an inline file when
// it can, and returns the entry that says what became of it. It reports
// false for a path that is not a regular file.
func proposeFile(spec *envspec.EnvSpec, val string, files fs.FS, home string) (Entry, bool, error) {
	filePath := inlinePath(val, home)
	entry := Entry{Path: filePath}

	info, err := fs.Stat(files, strings.TrimPrefix(val, "/"))

	switch {
	case errors.Is(err, fs.ErrNotExist):
		entry.Reason = ReasonMissingFile
		return entry, true, nil
	case err != nil:
		return Entry{}, false, fmt.Errorf("stat %s: %w", val, err)
	case !info.Mode().IsRegular():
		return Entry{}, false, nil
	case envspec.ValidateInlineFilePath(filePath) != nil:
		entry.Reason = ReasonUnsupportedPath
		return entry, true, nil //nolint:nilerr // unsupported path is reported as an Entry reason rather than an error
	case info.Size() > MaxFileBytes:
		entry.Reason = ReasonLargeFile
		return entry, true, nil
	}

	data, err := fs.ReadFile(files, strings.TrimPrefix(val, "/"))
	if err != nil {
		return Entry{}, false, fmt.Errorf("read %s: %w", val, err)
	}

	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		entry.Reason = ReasonBinaryFile
		return entry, true, nil
	}

	file := envspec.InlineFile{
		Path:      filePath,
		Content:   string(data),
		Overwrite: true,
	}
	if perm := info.Mode().Perm(); perm != 0 {
		file.Mode = fmt.Sprintf("%04o", perm)
	}

	if spec.UserSpace == nil {
		spec.UserSpace = &envspec.UserSpec{}
	}

	if i := slices.IndexFunc(spec.UserSpace.Files, func(f envspec.InlineFile) bool { return f.Path == filePath }); i >= 0 {
		spec.UserSpace.Files[i] = file
	} else {
		spec.UserSpace.Files = append(spec.UserSpace.Files, file)
	}

	entry.Reason = ReasonFile

	return entry, true, nil
}
