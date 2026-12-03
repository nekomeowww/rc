package envspec

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	validOSValues = map[string]struct{}{
		PlatformOSLinux:   {},
		PlatformOSWindows: {},
		PlatformOSDarwin:  {},
	}

	validArchValues = map[string]struct{}{
		PlatformArchAMD64: {},
		PlatformArchARM64: {},
	}

	validPackageManagers = map[string]struct{}{
		PackageManagerAuto: {},
		"apt":              {},
		"apk":              {},
		"dnf":              {},
		"pacman":           {},
	}

	validOverlayKinds = map[string]struct{}{
		OverlayKindOCI:     {},
		OverlayKindPixi:    {},
		OverlayKindProto:   {},
		OverlayKindNix:     {},
		OverlayKindWeights: {},
	}

	validToolManagers = map[string]struct{}{
		ToolManagerAuto:  {},
		ToolManagerMise:  {},
		ToolManagerProto: {},
	}
)

// Validate checks that the EnvSpec conforms to all EnvSpec v1 schema and security invariants.
func (s *EnvSpec) Validate() error {
	if s == nil {
		return errors.New("envspec is nil")
	}

	if s.SchemaVersion != SchemaVersionV1 {
		return fmt.Errorf(
			"unsupported schemaVersion %q: expected %q",
			s.SchemaVersion,
			SchemaVersionV1,
		)
	}

	if err := validatePlatform(s.Platform); err != nil {
		return err
	}
	if err := validateBase(s.Base); err != nil {
		return err
	}
	if s.System != nil {
		if err := validateSystem(s.System); err != nil {
			return err
		}
	}
	if err := validateOverlays(s.Overlays); err != nil {
		return err
	}
	if s.UserSpace != nil {
		if err := validateUserSpace(s.UserSpace); err != nil {
			return err
		}
	}
	if err := validateRuntime(s.Runtime); err != nil {
		return err
	}

	return nil
}

func validatePlatform(p PlatformSpec) error {
	if _, ok := validOSValues[p.OS]; !ok {
		return fmt.Errorf("platform.os %q is invalid: must be one of linux, windows, darwin", p.OS)
	}
	if _, ok := validArchValues[p.Arch]; !ok {
		return fmt.Errorf("platform.arch %q is invalid: must be one of amd64, arm64", p.Arch)
	}
	return nil
}

func validateBase(b BaseSpec) error {
	hasPreset := strings.TrimSpace(b.Preset) != ""
	hasImage := strings.TrimSpace(b.Image) != ""
	if !hasPreset && !hasImage {
		return errors.New("base must specify either preset or image")
	}
	if hasPreset && hasImage {
		return errors.New("base must not specify both preset and image")
	}
	return nil
}

func validateSystem(b *SystemSpec) error {
	if b.PackageManager != "" {
		if _, ok := validPackageManagers[b.PackageManager]; !ok {
			return fmt.Errorf(
				"system.packageManager %q is invalid: must be one of auto, apt, apk, dnf, pacman",
				b.PackageManager,
			)
		}
	}
	for i, pkg := range b.Packages {
		if strings.TrimSpace(pkg) == "" {
			return fmt.Errorf("system.packages[%d] must not be empty", i)
		}
	}
	for i, layer := range b.Layers {
		if err := validateSystemLayer(i, layer); err != nil {
			return err
		}
	}
	return validateEnvMap("system.env", b.Env)
}

func validateSystemLayer(idx int, layer SystemLayer) error {
	hasFeature := layer.Feature != nil
	hasRun := strings.TrimSpace(layer.Run) != ""
	if !hasFeature && !hasRun {
		return fmt.Errorf("system.layers[%d] must specify either feature or run", idx)
	}
	if hasFeature && hasRun {
		return fmt.Errorf("system.layers[%d] must not specify both feature and run", idx)
	}
	if hasFeature {
		if err := validateFeature(fmt.Sprintf("system.layers[%d].feature", idx), layer.Feature); err != nil {
			return err
		}
	}
	return validateEnvMap(fmt.Sprintf("system.layers[%d].env", idx), layer.Env)
}

func validateFeature(fieldPath string, f *DevContainerFeature) error {
	if strings.TrimSpace(f.Ref) == "" {
		return fmt.Errorf("%s.ref must not be empty", fieldPath)
	}
	for _, k := range sortedMapKeys(f.With) {
		if strings.TrimSpace(k) == "" {
			return fmt.Errorf("%s.with contains an empty option key", fieldPath)
		}
		v := f.With[k]
		if v.IsZero() {
			return fmt.Errorf("%s.with[%q] must be a string, bool, or int64", fieldPath, k)
		}
		switch v.Kind() {
		case OptionKindString, OptionKindBool, OptionKindInt64:
		default:
			return fmt.Errorf("%s.with[%q] has unsupported kind %q", fieldPath, k, v.Kind())
		}
	}
	return nil
}

var overlayNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

func validateOverlays(overlays []OverlayRef) error {
	seen := make(map[string]struct{}, len(overlays))
	for i, ov := range overlays {
		if strings.TrimSpace(ov.Name) == "" {
			return fmt.Errorf("overlays[%d].name must not be empty", i)
		}
		// The name is a path segment of the mount path and of the overlay's
		// image repository.
		if !overlayNamePattern.MatchString(ov.Name) {
			return fmt.Errorf(
				"overlays[%d].name %q must be lowercase letters, digits, '.', '_' or '-', at most 63 characters",
				i,
				ov.Name,
			)
		}
		if _, dup := seen[ov.Name]; dup {
			return fmt.Errorf("overlays[%d].name %q is duplicated", i, ov.Name)
		}
		seen[ov.Name] = struct{}{}

		if _, ok := validOverlayKinds[ov.Kind]; !ok {
			return fmt.Errorf(
				"overlays[%d].kind %q is invalid: must be one of oci, pixi, proto, nix, weights",
				i,
				ov.Kind,
			)
		}
		if err := validateOverlayInputs(i, ov); err != nil {
			return err
		}
		if ov.MountPath != "" {
			field := fmt.Sprintf("overlays[%d].mountPath", i)
			if err := validateAbsoluteNoTraversal(field, ov.MountPath); err != nil {
				return err
			}
			if err := validateOverlayMountPath(field, path.Clean(ov.MountPath)); err != nil {
				return err
			}
		}
	}

	return validateOverlayMountPathsDisjoint(overlays)
}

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

func validateOverlayMountPath(field, mountPath string) error {
	if mountPath == "/" || mountPath == "/opt" {
		return fmt.Errorf("%s %q would hide the environment's own files; use a dedicated directory", field, mountPath)
	}
	for _, reserved := range reservedMountRoots {
		if mountPath == reserved || strings.HasPrefix(mountPath, reserved+"/") {
			return fmt.Errorf("%s %q is inside the system directory %s; use a dedicated directory", field, mountPath, reserved)
		}
	}

	return nil
}

// validateOverlayMountPathsDisjoint rejects overlays mounted at or inside
// another overlay's mount path.
func validateOverlayMountPathsDisjoint(overlays []OverlayRef) error {
	paths := make([]string, len(overlays))
	for i, ov := range overlays {
		paths[i] = path.Join(DefaultOverlayMountRoot, ov.Name)
		if ov.MountPath != "" {
			paths[i] = path.Clean(ov.MountPath)
		}
	}
	for i := range paths {
		for j := range paths {
			if i != j && (paths[i] == paths[j] || strings.HasPrefix(paths[j], paths[i]+"/")) {
				return fmt.Errorf(
					"overlays[%d].mountPath %q is inside overlays[%d].mountPath %q; overlays cannot nest",
					j,
					paths[j],
					i,
					paths[i],
				)
			}
		}
	}

	return nil
}

func validateOverlayInputs(i int, ov OverlayRef) error {
	field := fmt.Sprintf("overlays[%d] (%s)", i, ov.Name)
	switch ov.Kind {
	case OverlayKindOCI, OverlayKindWeights:
		if strings.TrimSpace(ov.Ref) == "" {
			return fmt.Errorf("%s: kind %s requires ref", field, ov.Kind)
		}
		if len(ov.Files) > 0 {
			return fmt.Errorf("%s: kind %s mounts ref and takes no files", field, ov.Kind)
		}
		return nil
	case OverlayKindPixi:
		if _, ok := ov.Files[PixiManifestFile]; !ok {
			return fmt.Errorf("%s: kind pixi requires files[%q]", field, PixiManifestFile)
		}
	case OverlayKindProto:
		if _, ok := ov.Files[ProtoToolsFile]; !ok {
			return fmt.Errorf("%s: kind proto requires files[%q]", field, ProtoToolsFile)
		}
	}

	if ov.LockPath != "" {
		if _, ok := ov.Files[ov.LockPath]; !ok {
			return fmt.Errorf("%s: lockPath %q is not among files", field, ov.LockPath)
		}
	}
	total := 0
	for _, name := range sortedMapKeys(ov.Files) {
		clean := path.Clean(name)
		if name == "" || path.IsAbs(name) || clean != name || clean == ".." || strings.HasPrefix(clean, "../") {
			return fmt.Errorf("%s: file name %q must be a clean relative path inside the overlay", field, name)
		}
		total += len(name) + len(ov.Files[name])
	}
	if total > MaxOverlayFilesBytes {
		return fmt.Errorf("%s: files hold %d bytes, more than %d", field, total, MaxOverlayFilesBytes)
	}

	return nil
}

func validateUserSpace(u *UserSpec) error {
	if u.ToolManager != "" {
		if _, ok := validToolManagers[u.ToolManager]; !ok {
			return fmt.Errorf(
				"userSpace.toolManager %q is invalid: must be one of auto, mise, proto",
				u.ToolManager,
			)
		}
	}
	for _, name := range sortedMapKeys(u.Tools) {
		if strings.TrimSpace(name) == "" {
			return errors.New("userSpace.tools contains an empty tool name")
		}
		if strings.TrimSpace(u.Tools[name]) == "" {
			return fmt.Errorf("userSpace.tools[%q] version must not be empty", name)
		}
	}
	if u.Dotfiles != nil {
		if strings.TrimSpace(u.Dotfiles.Repository) == "" {
			return errors.New("userSpace.dotfiles.repository must not be empty")
		}
		if u.Dotfiles.TargetPath != "" && hasTraversalSegment(u.Dotfiles.TargetPath) {
			return fmt.Errorf("userSpace.dotfiles.targetPath %q must not contain '..' traversal", u.Dotfiles.TargetPath)
		}
	}
	for i, f := range u.Files {
		if err := ValidateInlineFilePath(f.Path); err != nil {
			return fmt.Errorf("userSpace.files[%d].path: %w", i, err)
		}
		if f.Mode != "" {
			if err := validateFileMode(f.Mode); err != nil {
				return fmt.Errorf("userSpace.files[%d].mode: %w", i, err)
			}
		}
	}
	for i, step := range u.Setup {
		if err := validateLifecycleStep(fmt.Sprintf("userSpace.setup[%d]", i), step); err != nil {
			return err
		}
	}
	for i, step := range u.Maintenance {
		if err := validateLifecycleStep(fmt.Sprintf("userSpace.maintenance[%d]", i), step); err != nil {
			return err
		}
	}
	return nil
}

// ValidateInlineFilePath verifies that p is strictly under ~/* or /workspace/* with no path traversal.
func ValidateInlineFilePath(p string) error {
	if p == "" {
		return errors.New("path must not be empty")
	}
	if strings.ContainsRune(p, '\x00') || strings.ContainsRune(p, '\\') {
		return fmt.Errorf("path %q contains forbidden characters", p)
	}

	var rel string
	switch {
	case strings.HasPrefix(p, "~/"):
		rel = strings.TrimPrefix(p, "~/")
	case strings.HasPrefix(p, "/workspace/"):
		rel = strings.TrimPrefix(p, "/workspace/")
	default:
		return fmt.Errorf("path %q must be strictly under ~/ or /workspace/", p)
	}

	if rel == "" || strings.HasPrefix(rel, "/") || strings.HasSuffix(rel, "/") {
		return fmt.Errorf("path %q must target a file under ~/ or /workspace/", p)
	}

	for seg := range strings.SplitSeq(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("path %q contains invalid or traversal segment %q", p, seg)
		}
	}

	if cleaned := path.Clean(rel); cleaned != rel || strings.HasPrefix(cleaned, "..") {
		return fmt.Errorf("path %q is not a clean relative path under ~/ or /workspace/", p)
	}
	return nil
}

func validateFileMode(mode string) error {
	if len(mode) < 3 || len(mode) > 4 {
		return fmt.Errorf("mode %q must be a 3- or 4-digit octal string", mode)
	}
	parsed, err := strconv.ParseUint(mode, 8, 32)
	if err != nil || parsed > 0o7777 {
		return fmt.Errorf("mode %q is not a valid octal file mode", mode)
	}
	return nil
}

func validateLifecycleStep(fieldPath string, step LifecycleStep) error {
	if strings.TrimSpace(step.Run) == "" {
		return fmt.Errorf("%s.run must not be empty", fieldPath)
	}
	if step.Workdir != "" && hasTraversalSegment(step.Workdir) {
		return fmt.Errorf("%s.workdir %q must not contain '..' traversal", fieldPath, step.Workdir)
	}
	if step.Timeout != "" {
		d, err := time.ParseDuration(step.Timeout)
		if err != nil || d <= 0 {
			return fmt.Errorf("%s.timeout %q must be a positive duration", fieldPath, step.Timeout)
		}
	}
	return validateEnvMap(fieldPath+".env", step.Env)
}

func validateRuntime(r RuntimeSpec) error {
	if r.Workdir != "" {
		if err := validateAbsoluteNoTraversal("runtime.workdir", r.Workdir); err != nil {
			return err
		}
	}
	if err := validateEnvMap("runtime.env", r.Env); err != nil {
		return err
	}
	for i, entry := range r.PathPrepend {
		if strings.TrimSpace(entry) == "" {
			return fmt.Errorf("runtime.pathPrepend[%d] must not be empty", i)
		}
	}
	return nil
}

func validateEnvMap(fieldPath string, env map[string]EnvValue) error {
	for _, k := range sortedMapKeys(env) {
		if !isValidEnvKey(k) {
			return fmt.Errorf("%s[%q] is not a valid environment variable name", fieldPath, k)
		}
		v := env[k]
		if v.Type != EnvValueTypeLiteral && v.Type != EnvValueTypeSecret {
			return fmt.Errorf(
				"%s[%q].type %q is invalid: must be %q or %q",
				fieldPath,
				k,
				v.Type,
				EnvValueTypeLiteral,
				EnvValueTypeSecret,
			)
		}
		if v.Value == "" {
			return fmt.Errorf("%s[%q].value must not be empty", fieldPath, k)
		}
	}
	return nil
}

func isValidEnvKey(key string) bool {
	if key == "" {
		return false
	}
	for i := range len(key) {
		c := key[i]
		isLetter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

func validateAbsoluteNoTraversal(fieldPath, p string) error {
	if !strings.HasPrefix(p, "/") {
		return fmt.Errorf("%s %q must be an absolute path", fieldPath, p)
	}
	if strings.ContainsRune(p, '\x00') || strings.ContainsRune(p, '\\') {
		return fmt.Errorf("%s %q contains forbidden characters", fieldPath, p)
	}
	if hasTraversalSegment(p) {
		return fmt.Errorf("%s %q must not contain '..' traversal", fieldPath, p)
	}
	return nil
}

func hasTraversalSegment(p string) bool {
	return slices.Contains(strings.Split(p, "/"), "..")
}

func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
