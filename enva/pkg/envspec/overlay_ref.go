package envspec

import (
	"errors"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/nekomeowww/rc/enva/pkg/fspath"
)

// OverlayRef declares a read-only capability overlay mounted into the Workspace.
//
// oci and weights overlays mount the image named by Ref. pixi, proto, and mise
// overlays are built from Files: pixi from PixiManifestFile (and the lockfile
// named by LockPath, PixiLockFile by default, when present), proto from
// ProtoToolsFile, mise from MiseConfigFile, ToolVersionsFile, or both.
// OverlayKind.RequiredFiles and OverlayKind.OptionalFiles
// list the input files of each kind.
type OverlayRef struct {
	Name      string      `json:"name"                jsonschema:"minLength=1,maxLength=63,pattern=^[a-z0-9][a-z0-9._-]*$" yaml:"name"`
	Kind      OverlayKind `json:"kind"                yaml:"kind"`
	Ref       string      `json:"ref,omitempty"       yaml:"ref,omitempty"`
	LockPath  string      `json:"lockPath,omitempty"  yaml:"lockPath,omitempty"`
	EnvName   string      `json:"envName,omitempty"   yaml:"envName,omitempty"`
	MountPath string      `json:"mountPath,omitempty" yaml:"mountPath,omitempty"`
	Default   bool        `json:"default,omitempty"   yaml:"default,omitempty"`
	// Files holds the inputs of a built overlay by relative path, such as
	// pixi.toml and pixi.lock. They are written into the overlay before it is
	// built and stay in it.
	Files map[string]string `json:"files,omitempty" yaml:"files,omitempty"`
}

var overlayNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

// reservedMountRoots are directories an overlay may not be mounted at or
// under: the base image's system tree, kernel and runtime filesystems, and
// the Workspace home. Mounting there would hide the environment's own files
// and drop them from the captured layer.
var reservedMountRoots = []fspath.Abs{
	fspath.MustNewAbs("/bin"),
	fspath.MustNewAbs("/boot"),
	fspath.MustNewAbs("/dev"),
	fspath.MustNewAbs("/etc"),
	fspath.MustNewAbs("/home"),
	fspath.MustNewAbs("/lib"),
	fspath.MustNewAbs("/lib32"),
	fspath.MustNewAbs("/lib64"),
	fspath.MustNewAbs("/libx32"),
	fspath.MustNewAbs("/proc"),
	fspath.MustNewAbs("/root"),
	fspath.MustNewAbs("/run"),
	fspath.MustNewAbs("/sbin"),
	fspath.MustNewAbs("/sys"),
	fspath.MustNewAbs("/tmp"),
	fspath.MustNewAbs("/usr"),
	fspath.MustNewAbs("/var"),
}

// MountPathOrDefault returns where the overlay is built and mounted: its
// clean mountPath, or DefaultOverlayMountRoot/<name> without one.
func (o OverlayRef) MountPathOrDefault() string {
	if o.MountPath != "" {
		return path.Clean(o.MountPath)
	}

	return path.Join(DefaultOverlayMountRoot, o.Name)
}

// validate checks the rules of one overlay. validateOverlays checks the rules
// between overlays.
func (o OverlayRef) validate(at fieldPath) error {
	var errs []error

	switch {
	case strings.TrimSpace(o.Name) == "":
		errs = append(errs, newFieldError(at.Field("name"), RuleRequired, "must not be empty"))
	// The name is a path segment of the mount path and of the overlay's
	// image repository.
	case !overlayNamePattern.MatchString(o.Name):
		errs = append(errs, newFieldError(
			at.Field("name"),
			RuleFormat,
			"%q must be lowercase letters, digits, '.', '_' or '-', at most 63 characters",
			o.Name,
		))
	}

	if o.Kind.Valid() {
		errs = append(errs, o.validateInputs(at))
	} else {
		errs = append(errs, enumError(at.Field("kind"), overlayKindValues, o.Kind))
	}

	if o.MountPath != "" {
		errs = append(errs, validateOverlayMountPath(at.Field("mountPath"), o.MountPath))
	}

	return errors.Join(errs...)
}

func (o OverlayRef) validateInputs(at fieldPath) error {
	files := at.Field("files")

	if !o.Kind.Built() {
		var errs []error
		if strings.TrimSpace(o.Ref) == "" {
			errs = append(errs, newFieldError(at.Field("ref"), RuleRequired, "kind %s requires ref", o.Kind))
		}

		if len(o.Files) > 0 {
			errs = append(errs, newFieldError(files, RuleExclusive, "kind %s mounts ref and takes no files", o.Kind))
		}

		return errors.Join(errs...)
	}

	var errs []error

	for _, name := range o.Kind.RequiredFiles() {
		if _, ok := o.Files[name]; !ok {
			errs = append(errs, newFieldError(files.Key(name), RuleRequired, "kind %s requires %s", o.Kind, name))
		}
	}

	if o.Kind == OverlayKindMise && !slices.ContainsFunc(o.Kind.OptionalFiles(), func(name string) bool {
		_, ok := o.Files[name]
		return ok
	}) {
		errs = append(errs, newFieldError(files, RuleRequired, "kind %s requires %s or %s",
			o.Kind, MiseConfigFile, ToolVersionsFile))
	}

	if len(errs) > 0 {
		return errors.Join(errs...)
	}

	if o.LockPath != "" {
		if _, ok := o.Files[o.LockPath]; !ok {
			errs = append(errs, newFieldError(at.Field("lockPath"), RuleRequired, "%q is not among files", o.LockPath))
		}
	}

	for _, name := range slices.Sorted(maps.Keys(o.Files)) {
		rel, err := fspath.NewRel(name)
		if err != nil || rel.IsZero() {
			errs = append(errs, newFieldError(
				files.Key(name),
				RulePath,
				"file name %q must be a clean relative path inside the overlay",
				name,
			))
		}
	}

	if total := o.filesBytes(); total > MaxOverlayFilesBytes {
		errs = append(errs, newFieldError(files, RuleSize, "files hold %d bytes, more than %d", total, MaxOverlayFilesBytes))
	}

	return errors.Join(errs...)
}

// filesBytes returns the size of Files that counts toward
// MaxOverlayFilesBytes: every name and content.
func (o OverlayRef) filesBytes() int {
	total := 0
	for name, content := range o.Files {
		total += len(name) + len(content)
	}

	return total
}

func validateOverlayMountPath(at fieldPath, mountPath string) error {
	mountAbs, err := fspath.NewAbs(mountPath)
	if err != nil {
		return newFieldError(at, RulePath, "%v", err)
	}

	if mountAbs.String() == "/" || mountAbs.String() == "/opt" {
		return newFieldError(at, RulePath, "%q would hide the environment's own files; use a dedicated directory", mountAbs)
	}

	for _, reserved := range reservedMountRoots {
		if reserved.Contains(mountAbs) {
			return newFieldError(
				at,
				RulePath,
				"%q is inside the system directory %s; use a dedicated directory",
				mountAbs,
				reserved,
			)
		}
	}

	return nil
}
