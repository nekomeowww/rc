package envspec

import (
	"errors"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/nekomeowww/rc/enva/pkg/toolchains/pixi"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/proto"
)

// OverlayRef declares a read-only capability overlay mounted into the Workspace.
//
// oci and weights overlays mount the image named by Ref. pixi and proto
// overlays are built from Files: pixi from pixi.toml (and the lockfile named
// by LockPath, pixi.lock by default, when present), proto from .prototools.
type OverlayRef struct {
	Name      string      `json:"name" yaml:"name" jsonschema:"minLength=1,maxLength=63,pattern=^[a-z0-9][a-z0-9._-]*$"`
	Kind      OverlayKind `json:"kind" yaml:"kind"`
	Ref       string      `json:"ref,omitempty" yaml:"ref,omitempty"`
	LockPath  string      `json:"lockPath,omitempty" yaml:"lockPath,omitempty"`
	EnvName   string      `json:"envName,omitempty" yaml:"envName,omitempty"`
	MountPath string      `json:"mountPath,omitempty" yaml:"mountPath,omitempty"`
	Default   bool        `json:"default,omitempty" yaml:"default,omitempty"`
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
var reservedMountRoots = []string{
	"/bin",
	"/boot",
	"/dev",
	"/etc",
	"/home",
	"/lib",
	"/lib32",
	"/lib64",
	"/libx32",
	"/proc",
	"/root",
	"/run",
	"/sbin",
	"/sys",
	"/tmp",
	"/usr",
	"/var",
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
	switch o.Kind {
	case OverlayKindOCI, OverlayKindWeights:
		var errs []error
		if strings.TrimSpace(o.Ref) == "" {
			errs = append(errs, newFieldError(at.Field("ref"), RuleRequired, "kind %s requires ref", o.Kind))
		}
		if len(o.Files) > 0 {
			errs = append(errs, newFieldError(files, RuleExclusive, "kind %s mounts ref and takes no files", o.Kind))
		}
		return errors.Join(errs...)
	case OverlayKindPixi:
		if _, ok := o.Files[pixi.ManifestFile]; !ok {
			return newFieldError(files.Key(pixi.ManifestFile), RuleRequired, "kind pixi requires %s", pixi.ManifestFile)
		}
	case OverlayKindProto:
		if _, ok := o.Files[proto.ToolsFile]; !ok {
			return newFieldError(files.Key(proto.ToolsFile), RuleRequired, "kind proto requires %s", proto.ToolsFile)
		}
	}

	var errs []error
	if o.LockPath != "" {
		if _, ok := o.Files[o.LockPath]; !ok {
			errs = append(errs, newFieldError(at.Field("lockPath"), RuleRequired, "%q is not among files", o.LockPath))
		}
	}
	total := 0
	for _, name := range slices.Sorted(maps.Keys(o.Files)) {
		clean := path.Clean(name)
		if name == "" || path.IsAbs(name) || clean != name || clean == ".." || strings.HasPrefix(clean, "../") {
			errs = append(errs, newFieldError(
				files.Key(name),
				RulePath,
				"file name %q must be a clean relative path inside the overlay",
				name,
			))
		}
		total += len(name) + len(o.Files[name])
	}
	if total > MaxOverlayFilesBytes {
		errs = append(errs, newFieldError(files, RuleSize, "files hold %d bytes, more than %d", total, MaxOverlayFilesBytes))
	}

	return errors.Join(errs...)
}

// MountPathOrDefault returns where the overlay is built and mounted: its
// clean mountPath, or DefaultOverlayMountRoot/<name> without one.
func (o OverlayRef) MountPathOrDefault() string {
	if o.MountPath != "" {
		return path.Clean(o.MountPath)
	}

	return path.Join(DefaultOverlayMountRoot, o.Name)
}

func validateOverlayMountPath(at fieldPath, mountPath string) error {
	if err := checkAbsoluteNoTraversal(mountPath); err != nil {
		return newFieldError(at, RulePath, "%v", err)
	}

	mountPath = path.Clean(mountPath)
	if mountPath == "/" || mountPath == "/opt" {
		return newFieldError(at, RulePath, "%q would hide the environment's own files; use a dedicated directory", mountPath)
	}
	for _, reserved := range reservedMountRoots {
		if mountPath == reserved || strings.HasPrefix(mountPath, reserved+"/") {
			return newFieldError(
				at,
				RulePath,
				"%q is inside the system directory %s; use a dedicated directory",
				mountPath,
				reserved,
			)
		}
	}

	return nil
}
