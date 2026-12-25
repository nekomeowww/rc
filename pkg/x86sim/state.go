/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package x86sim

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/renameio/v2/maybe"
	"github.com/samber/lo"
)

const (
	// legacyDataPrefix is the root-user XDG data path used by legacy x86sim
	// deployments before non-root mode (upstream x86sim v0.18.0:
	// https://github.com/x86sim/x86sim/releases/tag/v0.18.0).
	legacyDataPrefix = "/root/.local/share/x86sim"

	versionStampFile = ".x86sim-version"

	// runtimeDownloadDir is the directory below runtimes/<runtime> where
	// `x86sim runtime fetch` keeps the archive while it downloads. It was seen
	// on a Device state volume after an interrupted fetch; no upstream
	// permalink documents it.
	runtimeDownloadDir = "download"

	// darlingPrefix matches per-device Darling prefix cache directories created
	// under X86SIM_CACHE by upstream x86sim v0.18.0
	// (https://github.com/x86sim/x86sim/releases/tag/v0.18.0, `device prune`).
	darlingPrefix = "a64prefix-*"

	// maxDeviceSlugLength is the length to which x86sim cuts the slug in a device
	// directory name, because Unix socket paths below it are limited in length.
	//
	// Source: https://github.com/x86sim/x86sim/blob/629d26c87fa292bdafedea2974c3fece9ad1e837/tools/launcher/core/src/devlife.rs#L130-L135
	maxDeviceSlugLength = 24
)

// AssetLink maps a read-only mounted OCI ImageVolume path to a symlink target
// expected by x86sim.
type AssetLink struct {
	SourcePath string
	TargetPath string
}

// ParseAssetLink parses a "<source>=<target>" flag value into an AssetLink.
func ParseAssetLink(raw string) (AssetLink, error) {
	src, dst, ok := strings.Cut(raw, "=")
	src = strings.TrimSpace(src)
	dst = strings.TrimSpace(dst)

	if !ok || src == "" || dst == "" {
		return AssetLink{}, fmt.Errorf("invalid asset link %q (expected <source>=<target>): %w", raw, ErrInvalidArgument)
	}

	return AssetLink{
		SourcePath: filepath.Clean(src),
		TargetPath: filepath.Clean(dst),
	}, nil
}

// SanitizeDeviceSlug normalizes a model or device label into a lowercase ASCII
// filesystem slug suitable for `x86sim device create` directory names.
func SanitizeDeviceSlug(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if lower == "" {
		return "default"
	}

	var b strings.Builder

	lastDash := false

	for _, r := range lower {
		isAlnum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if isAlnum {
			b.WriteRune(r)

			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')

			lastDash = true
		}
	}

	return cmp.Or(strings.Trim(b.String(), "-"), "default")
}

// DeviceDirName returns the name of the directory below <dataDir>/var that
// `x86sim device create` uses for a model or device label. The x86sim `--phone`
// flag accepts this name.
func DeviceDirName(raw string) string {
	slug := SanitizeDeviceSlug(raw)

	return "device-a64-" + strings.TrimRight(slug[:min(len(slug), maxDeviceSlugLength)], "-")
}

// ResolveDataDir resolves X86SIM_DATA from an explicit value or environment.
func ResolveDataDir(configured string) string {
	dir := cmp.Or(strings.TrimSpace(configured), strings.TrimSpace(os.Getenv("X86SIM_DATA")))
	if dir == "" {
		return ""
	}

	return filepath.Clean(dir)
}

// ResolveCacheDir resolves X86SIM_CACHE from an explicit value, X86SIM_CACHE,
// or XDG_CACHE_HOME/x86sim.
//
// NOTICE: Intentionally does not fall back to the host user's default home cache
// directory via github.com/adrg/xdg so unconfigured hosts and unit tests never
// mutate ~/.cache/x86sim as a side effect.
func ResolveCacheDir(configured string) string {
	if dir := cmp.Or(strings.TrimSpace(configured), strings.TrimSpace(os.Getenv("X86SIM_CACHE"))); dir != "" {
		return filepath.Clean(dir)
	}

	if xdg := strings.TrimSpace(os.Getenv("XDG_CACHE_HOME")); xdg != "" {
		return filepath.Join(filepath.Clean(xdg), "x86sim")
	}

	return ""
}

// ResolveDeviceDir resolves the active device directory from an explicit value,
// X86SIM_DEVICE / A64_DEVICE, or <dataDir>/var/device-a64-<slug>.
func ResolveDeviceDir(configured, dataDir, slug string) string {
	if dir := cmp.Or(
		strings.TrimSpace(configured),
		strings.TrimSpace(os.Getenv("X86SIM_DEVICE")),
		strings.TrimSpace(os.Getenv("A64_DEVICE")),
	); dir != "" {
		return filepath.Clean(dir)
	}

	if cleaned := strings.TrimSpace(dataDir); cleaned != "" {
		return filepath.Join(filepath.Clean(cleaned), "var", DeviceDirName(slug))
	}

	return ""
}

// HasInstalledRuntime reports whether <dataDir>/runtimes contains at least one
// extracted or symlinked simulator runtime directory. A runtime directory that
// holds only an in-progress download/ directory does not count.
//
// It cannot tell a complete runtime from a partly unpacked one. Callers that
// know the runtime build should ask Client.ListRuntimes first.
func HasInstalledRuntime(dataDir string) bool {
	if strings.TrimSpace(dataDir) == "" {
		return false
	}

	runtimesDir := filepath.Join(dataDir, "runtimes")

	entries, err := os.ReadDir(runtimesDir)
	if err != nil {
		return false
	}

	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}

		runtimeDir := filepath.Join(runtimesDir, entry.Name())

		if entry.IsDir() && !isRuntimeDownloadOnly(runtimeDir) {
			return true
		}

		if entry.Type()&os.ModeSymlink != 0 {
			info, statErr := os.Stat(runtimeDir)
			if statErr == nil && info.IsDir() && !isRuntimeDownloadOnly(runtimeDir) {
				return true
			}
		}
	}

	return false
}

// isRuntimeDownloadOnly reports whether runtimeDir holds nothing but the
// download/ directory that `x86sim runtime fetch` writes before it unpacks.
//
// NOTICE: The only layout evidence in this repository is that an unpacked
// runtime has RuntimeRoot/ (see HasRuntimeSWCD) and that an interrupted fetch
// leaves runtimes/<platform>-<version>-<build>-arm64/download/runtime.aar.
// Empty runtime directories and mounted runtimes without RuntimeRoot/ still
// count as installed, as they did before, so this rule only rejects the
// download-only case.
func isRuntimeDownloadOnly(runtimeDir string) bool {
	entries, err := os.ReadDir(runtimeDir)
	if err != nil {
		return false
	}

	visible := lo.Filter(entries, func(entry os.DirEntry, _ int) bool {
		return !strings.HasPrefix(entry.Name(), ".")
	})

	return len(visible) == 1 && visible[0].Name() == runtimeDownloadDir && visible[0].IsDir()
}

// HasProvisionedDevice reports whether deviceDir contains an initialized x86sim
// device (marked by both `model` and `runtime` metadata files).
func HasProvisionedDevice(deviceDir string) bool {
	if strings.TrimSpace(deviceDir) == "" {
		return false
	}

	_, modelErr := os.Stat(filepath.Join(deviceDir, "model"))
	_, runtimeErr := os.Stat(filepath.Join(deviceDir, "runtime"))

	return modelErr == nil && runtimeErr == nil
}

// EnsureAssetLinks atomically links each existing AssetLink source into its
// target path (redirecting legacy /root/.local/share/x86sim/<rel> paths into
// dataDir for rootless Pods) while preserving non-empty directories or files.
func EnsureAssetLinks(links []AssetLink, dataDir string) error {
	for _, link := range links {
		if link.SourcePath == "" || link.TargetPath == "" {
			continue
		}

		_, statErr := os.Stat(link.SourcePath)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				continue
			}

			return fmt.Errorf("stat asset source %s: %w", link.SourcePath, statErr)
		}

		target := filepath.Clean(link.TargetPath)
		if dataDir != "" && dataDir != legacyDataPrefix {
			if rel, ok := strings.CutPrefix(target, legacyDataPrefix+string(filepath.Separator)); ok && rel != "" {
				target = filepath.Join(dataDir, rel)
			}
		}

		err := linkAsset(link.SourcePath, target)
		if err != nil {
			return err
		}
	}

	return nil
}

func linkAsset(source, target string) error {
	if source == target {
		return nil
	}

	err := os.MkdirAll(filepath.Dir(target), 0o755)
	if err != nil {
		return fmt.Errorf("create parent directory for asset link %s: %w", target, err)
	}

	// Preserve existing regular files or non-empty directories; remove empty
	// placeholder directories so renameio.Symlink does not hit EISDIR.
	info, err := os.Lstat(target)
	if err == nil && info.Mode()&os.ModeSymlink == 0 {
		if !info.IsDir() {
			return nil
		}

		entries, readErr := os.ReadDir(target)
		if readErr != nil {
			return fmt.Errorf("read existing directory %s: %w", target, readErr)
		}

		if len(entries) > 0 {
			return nil
		}

		rmErr := os.Remove(target)
		if rmErr != nil {
			return fmt.Errorf("remove empty directory %s: %w", target, rmErr)
		}
	} else if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("stat asset target %s: %w", target, err)
	}

	return replaceSymlink(source, target)
}

// ReconcileCacheVersion removes stale Darling prefix caches (a64prefix-*)
// whenever the active x86sim / Darling binary version is missing or changes,
// while preserving AOT training caches (jc-*) and user data.
//
// NOTICE: Upgrading an existing persistent device volume across x86sim versions
// that bump the embedded Darling build causes backboardd to abort if an older
// a64prefix-* directory is reused.
func ReconcileCacheVersion(cacheDir, currentVersion string) error {
	cacheDir = strings.TrimSpace(cacheDir)
	currentVersion = strings.TrimSpace(currentVersion)

	if cacheDir == "" || currentVersion == "" {
		return nil
	}

	stampPath := filepath.Join(cacheDir, versionStampFile)

	prevBytes, readErr := os.ReadFile(stampPath)
	if readErr == nil && strings.TrimSpace(string(prevBytes)) == currentVersion {
		return nil
	}

	if readErr != nil && !os.IsNotExist(readErr) {
		return fmt.Errorf("read x86sim version stamp %s: %w", stampPath, readErr)
	}

	matches, globErr := filepath.Glob(filepath.Join(cacheDir, darlingPrefix))
	if globErr != nil {
		return fmt.Errorf("glob Darling prefix caches in %s: %w", cacheDir, globErr)
	}

	for _, match := range matches {
		removeErr := os.RemoveAll(match)
		if removeErr != nil {
			return fmt.Errorf("remove stale Darling prefix cache %s: %w", match, removeErr)
		}
	}

	mkdirErr := os.MkdirAll(cacheDir, 0o755)
	if mkdirErr != nil {
		return fmt.Errorf("create x86sim cache directory %s: %w", cacheDir, mkdirErr)
	}

	writeErr := maybe.WriteFile(stampPath, []byte(currentVersion+"\n"), 0o600)
	if writeErr != nil {
		return fmt.Errorf("write x86sim version stamp %s: %w", stampPath, writeErr)
	}

	return nil
}
