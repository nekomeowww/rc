package envbuilder

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"al.essio.dev/pkg/shellescape"
	ocispecs "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/nekomeowww/rc/pkg/envspec"
)

const (
	// BuilderVersion identifies how EnvSpecs are built, for buildKey hashing:
	// setup steps run in place and are captured as one layer.
	BuilderVersion = "envbuilder/inplace-v1"
	// BuildKeyTagPrefix is the OCI tag prefix used for buildKey-addressed artifacts.
	BuildKeyTagPrefix = "bk-"

	// DefaultRemoteUser is the non-root runtime user expected by Dev Container Features.
	DefaultRemoteUser = "agent"
	// DefaultRemoteUserHome is the home directory of DefaultRemoteUser.
	DefaultRemoteUserHome = "/home/agent"
	// DefaultRemoteUID is the numeric UID of the non-root runtime user.
	DefaultRemoteUID = 1000
	// DefaultRemoteGID is the numeric GID of the non-root runtime user.
	DefaultRemoteGID = 1000

	pkgMgrAPT = "apt"
)

// ResolveBaseImageRef returns the image reference an EnvSpec builds on: its
// base image, or the presets entry for its base preset.
func ResolveBaseImageRef(base envspec.BaseSpec, presets map[string]string) (string, error) {
	if strings.TrimSpace(base.Image) != "" {
		return strings.TrimSpace(base.Image), nil
	}
	if strings.TrimSpace(base.Preset) != "" {
		if presets != nil {
			if img, ok := presets[base.Preset]; ok && strings.TrimSpace(img) != "" {
				return strings.TrimSpace(img), nil
			}
		}
		return "", fmt.Errorf("base preset %q not found in BasePresets catalog", base.Preset)
	}
	return "", errors.New("base must specify either image or preset")
}

// packagesScript returns the shell script that installs packages with
// pkgMgr, or with the first package manager found when pkgMgr is auto.
func packagesScript(pkgMgr string, packages []string) string {
	quoted := make([]string, len(packages))
	for i, p := range packages {
		quoted[i] = shellescape.Quote(p)
	}
	pkgList := strings.Join(quoted, " ")

	switch pkgMgr {
	case pkgMgrAPT:
		return fmt.Sprintf(
			"export DEBIAN_FRONTEND=noninteractive && apt-get update && apt-get install -y --no-install-recommends %s",
			pkgList,
		)
	case "apk":
		return fmt.Sprintf("apk add --no-cache %s", pkgList)
	case "dnf":
		return fmt.Sprintf("dnf install -y %s && dnf clean all", pkgList)
	case "pacman":
		return fmt.Sprintf("pacman -Sy --noconfirm %s", pkgList)
	default:
		// auto-detect package manager at build time
		return fmt.Sprintf(
			`if command -v apt-get >/dev/null 2>&1; then `+
				`export DEBIAN_FRONTEND=noninteractive && apt-get update && apt-get install -y --no-install-recommends %s; `+
				`elif command -v apk >/dev/null 2>&1; then apk add --no-cache %s; `+
				`elif command -v dnf >/dev/null 2>&1; then dnf install -y %s && dnf clean all; `+
				`elif command -v pacman >/dev/null 2>&1; then pacman -Sy --noconfirm %s; `+
				`else echo "no supported package manager found" >&2; exit 1; fi`,
			pkgList,
			pkgList,
			pkgList,
			pkgList,
		)
	}
}

func resolveOCIPlatform(p envspec.PlatformSpec, target envspec.CompileTarget) ocispecs.Platform {
	osName := target.OS
	if osName == "" {
		osName = p.OS
	}
	archName := target.Arch
	if archName == "" {
		archName = p.Arch
	}
	return ocispecs.Platform{
		OS:           osName,
		Architecture: archName,
	}
}

func mergeEnvMaps(
	base map[string]envspec.EnvValue,
	override map[string]envspec.EnvValue,
) map[string]envspec.EnvValue {
	if len(base) == 0 && len(override) == 0 {
		return nil
	}
	out := make(map[string]envspec.EnvValue, len(base)+len(override))
	maps.Copy(out, base)
	maps.Copy(out, override)
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
