package builder

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"al.essio.dev/pkg/shellescape"
	ocispecs "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

const (
	// Version identifies how EnvSpecs are built, for buildKey hashing:
	// setup steps run in place and are captured as one layer.
	Version = "envbuilder/inplace-v1"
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

func ociPlatform(p envspec.PlatformSpec) ocispecs.Platform {
	return ocispecs.Platform{
		OS:           p.OS,
		Architecture: p.Arch,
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

const (
	// SetupLabelKey is the OCI image label holding SetupLabelPayload of a built overlay.
	SetupLabelKey = "io.ayaka.rc.setup.v1"
)

// SetupLabelPayload is stored as JSON in the SetupLabelKey label of a built
// overlay image, so a later build reusing the image knows its activation.
type SetupLabelPayload struct {
	SchemaVersion string                  `json:"schemaVersion"`
	Name          string                  `json:"name"`
	Kind          string                  `json:"kind"`
	MountPath     string                  `json:"mountPath"`
	Platform      envspec.PlatformSpec    `json:"platform"`
	Activation    *envspec.ActivationSpec `json:"activation,omitempty"`
}

// CanonicalOverlayMountPath returns where an overlay is built and mounted:
// its mountPath, or envspec.DefaultOverlayMountRoot/<name>.
func CanonicalOverlayMountPath(overlay envspec.OverlayRef) string {
	if strings.TrimSpace(overlay.MountPath) != "" {
		return path.Clean(overlay.MountPath)
	}

	return path.Join(envspec.DefaultOverlayMountRoot, overlay.Name)
}

// OverlayKey is the deduplication key of a built overlay:
// SHA256("envspec.overlay.v1:" + JCS(platform, overlay, builderVersion)).
// It covers the overlay's files but not the base image, so environments
// with different bases share one overlay image.
//
// REVIEW: builderVersion is the Version constant, not the pixi and proto
// versions the envbuild image ships (PIXI_VERSION and PROTO_VERSION in
// images/envbuild/Dockerfile). Bumping a tool keeps the key, so builds keep
// reusing overlays the older tool built until Version changes. Decide
// whether the tool versions belong in the key.
func OverlayKey(platform envspec.PlatformSpec, overlay envspec.OverlayRef, builderVersion string) (string, error) {
	if strings.TrimSpace(builderVersion) == "" {
		builderVersion = Version
	}
	payload := struct {
		Platform       envspec.PlatformSpec `json:"platform"`
		Overlay        envspec.OverlayRef   `json:"overlay"`
		BuilderVersion string               `json:"builderVersion"`
	}{
		Platform:       platform,
		Overlay:        overlay,
		BuilderVersion: builderVersion,
	}
	canonical, err := envspec.CanonicalizeJSON(payload)
	if err != nil {
		return "", fmt.Errorf("canonicalize overlay key payload: %w", err)
	}
	sum := sha256.Sum256(append([]byte("envspec.overlay.v1:"), canonical...))

	return hex.EncodeToString(sum[:]), nil
}
