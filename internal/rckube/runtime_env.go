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

package rckube

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

const (
	// WorkspaceEnvManifestVar carries the base64url-encoded JSON manifest of
	// Workspace.Spec.Env variables into the rc-kube supervisor container.
	WorkspaceEnvManifestVar = "RC_WORKSPACE_ENV_MANIFEST"
	// WorkspaceEnvPrefix names the runtime container variables that carry
	// Secret and ConfigMap values referenced by Workspace.Spec.Env.
	WorkspaceEnvPrefix = "RC_WORKSPACE_ENV_"
	// MergedEnvFileName is the execve-ready environment file materialized
	// under <runtimeRoot>/env/00-merged.env.
	MergedEnvFileName = "00-merged.env"
	// ShellHooksFileName is the interactive/login shell hook script
	// materialized under <runtimeRoot>/env/10-hooks.sh.
	ShellHooksFileName = "10-hooks.sh"
	// defaultRuntimeUser is the non-root username inside Linux runner images.
	defaultRuntimeUser = "agent"
	// defaultUnixCacheRoot is the container-local writable cache root.
	defaultUnixCacheRoot = "/tmp/cache"
)

// WorkspaceEnvManifest is the wire representation of Workspace.Spec.Env and
// optional activation metadata (such as PathPrepend and ShellHooks for
// Spec 2 WorkspaceSetup integration).
type WorkspaceEnvManifest struct {
	Env         map[string]string `json:"env,omitempty"`
	EnvFrom     map[string]string `json:"envFrom,omitempty"`
	PathPrepend []string          `json:"pathPrepend,omitempty"`
	ShellHooks  []string          `json:"shellHooks,omitempty"`
}

// RuntimeActivation describes optional runtime environment activations (for
// example from Spec 2 WorkspaceSetup overlays) merged into 00-merged.env and
// 10-hooks.sh.
type RuntimeActivation struct {
	Env         map[string]string
	PathPrepend []string
	ShellHooks  []string
}

// EncodeWorkspaceEnvManifest serializes a WorkspaceEnvManifest for transport
// via WorkspaceEnvManifestVar.
func EncodeWorkspaceEnvManifest(manifest WorkspaceEnvManifest) (string, error) {
	data, err := json.Marshal(manifest)
	if err != nil {
		return "", fmt.Errorf("marshal workspace env manifest: %w", err)
	}

	return base64.RawURLEncoding.EncodeToString(data), nil
}

// DecodeWorkspaceEnvManifest restores a manifest encoded by EncodeWorkspaceEnvManifest.
func DecodeWorkspaceEnvManifest(encoded string) (WorkspaceEnvManifest, error) {
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return WorkspaceEnvManifest{}, fmt.Errorf("decode workspace env manifest: %w", err)
	}
	var manifest WorkspaceEnvManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return WorkspaceEnvManifest{}, fmt.Errorf("unmarshal workspace env manifest: %w", err)
	}

	return manifest, nil
}

// RuntimeEnvDir returns the directory under runtimeRoot holding 00-merged.env
// and 10-hooks.sh.
func RuntimeEnvDir(runtimeRoot string) string {
	return filepath.Join(runtimeRoot, "env")
}

// MergedEnvPath returns the path to 00-merged.env under runtimeRoot.
func MergedEnvPath(runtimeRoot string) string {
	return filepath.Join(RuntimeEnvDir(runtimeRoot), MergedEnvFileName)
}

// ShellHooksPath returns the path to 10-hooks.sh under runtimeRoot.
func ShellHooksPath(runtimeRoot string) string {
	return filepath.Join(RuntimeEnvDir(runtimeRoot), ShellHooksFileName)
}

// WithRuntimeActivation configures additional runtime environment activations
// (such as Spec 2 WorkspaceSetup overlays) merged into 00-merged.env and
// 10-hooks.sh.
func WithRuntimeActivation(activation RuntimeActivation) SupervisorOption {
	return func(supervisor *Supervisor) {
		supervisor.runtimeActivations = append(supervisor.runtimeActivations, RuntimeActivation{
			Env:         maps.Clone(activation.Env),
			PathPrepend: slices.Clone(activation.PathPrepend),
			ShellHooks:  slices.Clone(activation.ShellHooks),
		})
	}
}

// consumeWorkspaceEnvFromProcess reads WorkspaceEnvManifestVar and any
// WorkspaceEnvPrefix variables from the current process environment, then
// unsets them so unrelated child processes never observe the internal transport
// variables.
func consumeWorkspaceEnvFromProcess() (RuntimeActivation, error) {
	encoded, hasManifest := os.LookupEnv(WorkspaceEnvManifestVar)
	var activation RuntimeActivation
	if hasManifest && encoded != "" {
		manifest, err := DecodeWorkspaceEnvManifest(encoded)
		if err != nil {
			return RuntimeActivation{}, err
		}
		resolved := make(map[string]string, len(manifest.Env)+len(manifest.EnvFrom))
		maps.Copy(resolved, manifest.Env)
		for name, source := range manifest.EnvFrom {
			if !strings.HasPrefix(source, WorkspaceEnvPrefix) {
				return RuntimeActivation{}, fmt.Errorf("workspace variable %s must come from a %s variable", name, WorkspaceEnvPrefix)
			}
			value, found := os.LookupEnv(source)
			if !found {
				// Kubernetes leaves an optional reference to a missing key unset.
				continue
			}
			resolved[name] = value
		}
		activation = RuntimeActivation{
			Env:         resolved,
			PathPrepend: slices.Clone(manifest.PathPrepend),
			ShellHooks:  slices.Clone(manifest.ShellHooks),
		}
	}

	if hasManifest {
		if err := os.Unsetenv(WorkspaceEnvManifestVar); err != nil {
			return RuntimeActivation{}, fmt.Errorf("remove workspace env manifest variable: %w", err)
		}
	}
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(strings.ToUpper(name), WorkspaceEnvPrefix) {
			if err := os.Unsetenv(name); err != nil {
				return RuntimeActivation{}, fmt.Errorf("remove workspace variable %s: %w", name, err)
			}
		}
	}

	return activation, nil
}

// BaselineNonRootEnv returns the non-root baseline defaults required so
// unprivileged processes (uid=1000 without /etc/passwd or writable system
// directories) have a working USER, LOGNAME, HOME, and writable cache paths.
func BaselineNonRootEnv(homeDir string, existing map[string]string) map[string]string {
	cacheRoot := existing["XDG_CACHE_HOME"]
	if cacheRoot == "" {
		if runtime.GOOS == runtimeOSWindows {
			cacheRoot = filepath.Join(os.TempDir(), "cache")
		} else {
			cacheRoot = defaultUnixCacheRoot
		}
	}

	defaults := map[string]string{
		"USER":                    defaultRuntimeUser,
		"LOGNAME":                 defaultRuntimeUser,
		"XDG_CACHE_HOME":          cacheRoot,
		"PYTHONPYCACHEPREFIX":     filepath.Join(cacheRoot, "pycache"),
		"TRITON_CACHE_DIR":        filepath.Join(cacheRoot, "triton"),
		"TORCHINDUCTOR_CACHE_DIR": filepath.Join(cacheRoot, "torchinductor"),
		"PIXI_CACHE_DIR":          filepath.Join(cacheRoot, "pixi"),
	}
	if homeDir != "" {
		defaults["HOME"] = homeDir
	}

	result := make(map[string]string, len(defaults))
	for name, fallback := range defaults {
		current := existing[name]
		if current == "" || (name == "HOME" && current == "/") {
			result[name] = fallback
		} else {
			result[name] = current
		}
	}

	return result
}

// MaterializeRuntimeEnv computes the unified runtime environment from non-root
// baseline defaults, explicit RuntimeActivations (e.g. WorkspaceSetup and
// Workspace.Spec.Env), and writes 00-merged.env and 10-hooks.sh under
// <runtimeRoot>/env/. It returns the merged environment map that execve
// entrypoints should inherit.
func MaterializeRuntimeEnv(runtimeRoot, homeDir string, processEnv []string, activations ...RuntimeActivation) (map[string]string, error) {
	existing := parseEnvironSlice(processEnv)
	merged := BaselineNonRootEnv(homeDir, existing)

	var pathPrepends []string
	var shellHooks []string
	for _, activation := range activations {
		maps.Copy(merged, activation.Env)
		pathPrepends = append(pathPrepends, activation.PathPrepend...)
		shellHooks = append(shellHooks, activation.ShellHooks...)
	}

	if len(pathPrepends) > 0 {
		currentPath := merged["PATH"]
		if currentPath == "" {
			currentPath = existing["PATH"]
		}
		merged["PATH"] = prependPath(pathPrepends, currentPath)
	}

	if runtimeRoot != "" {
		envDir := RuntimeEnvDir(runtimeRoot)
		if err := os.MkdirAll(envDir, 0o755); err != nil {
			return nil, fmt.Errorf("create runtime env directory: %w", err)
		}
		if err := os.WriteFile(MergedEnvPath(runtimeRoot), []byte(FormatMergedEnv(merged)), 0o600); err != nil {
			return nil, fmt.Errorf("write %s: %w", MergedEnvFileName, err)
		}
		// REVIEW: 00-merged.env is 0600 because merged can hold values resolved from
		// Secrets (Workspace.Spec.Env valueFrom), but 10-hooks.sh exports the same
		// values (every name but PATH, FormatShellHooks) with mode 0644. Decide
		// whether the hooks file should be 0600 or reference 00-merged.env instead.
		if err := os.WriteFile(ShellHooksPath(runtimeRoot), []byte(FormatShellHooks(merged, pathPrepends, shellHooks)), 0o644); err != nil {
			return nil, fmt.Errorf("write %s: %w", ShellHooksFileName, err)
		}
	}

	return merged, nil
}

// FormatMergedEnv renders a deterministic KEY=VALUE file suitable for
// ParseMergedEnv. Single-line values without control characters are written
// directly; multiline values are Go-quoted so round-tripping is lossless.
func FormatMergedEnv(values map[string]string) string {
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	slices.Sort(names)

	var builder strings.Builder
	for _, name := range names {
		value := values[name]
		builder.WriteString(name)
		builder.WriteByte('=')
		if needsEnvQuoting(value) {
			builder.WriteString(strconv.Quote(value))
		} else {
			builder.WriteString(value)
		}
		builder.WriteByte('\n')
	}

	return builder.String()
}

// ParseMergedEnv reads a 00-merged.env file formatted by FormatMergedEnv.
func ParseMergedEnv(data string) (map[string]string, error) {
	values := make(map[string]string)
	scanner := bufio.NewScanner(strings.NewReader(data))
	lineNumber := 0
	for scanner.Scan() {
		lineNumber++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, rawValue, ok := strings.Cut(line, "=")
		if !ok || name == "" {
			return nil, fmt.Errorf("invalid merged env line %d", lineNumber)
		}
		if len(rawValue) >= 2 && rawValue[0] == '"' && rawValue[len(rawValue)-1] == '"' {
			unquoted, err := strconv.Unquote(rawValue)
			if err != nil {
				return nil, fmt.Errorf("unquote merged env variable %s on line %d: %w", name, lineNumber, err)
			}
			values[name] = unquoted
		} else {
			values[name] = rawValue
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}

	return values, nil
}

// LoadMergedEnv reads and parses <runtimeRoot>/env/00-merged.env.
func LoadMergedEnv(runtimeRoot string) (map[string]string, error) {
	data, err := os.ReadFile(MergedEnvPath(runtimeRoot))
	if err != nil {
		return nil, err
	}

	return ParseMergedEnv(string(data))
}

// FormatShellHooks renders a POSIX-compatible 10-hooks.sh script exporting
// merged runtime variables, prepending PATH entries, and sourcing hook scripts.
func FormatShellHooks(values map[string]string, pathPrepends, shellHooks []string) string {
	var builder strings.Builder
	builder.WriteString("# Generated by rc-kube; sourced by interactive and login shells.\n")

	names := make([]string, 0, len(values))
	for name := range values {
		if name == "PATH" {
			continue
		}
		names = append(names, name)
	}
	slices.Sort(names)

	for _, name := range names {
		builder.WriteString("export ")
		builder.WriteString(name)
		builder.WriteByte('=')
		builder.WriteString(posixSingleQuote(values[name]))
		builder.WriteByte('\n')
	}

	for _, dir := range slices.Backward(pathPrepends) {

		if dir == "" {
			continue
		}
		quoted := posixSingleQuote(dir)
		builder.WriteString("case \":${PATH:-}:\" in *:")
		builder.WriteString(quoted)
		builder.WriteString(":*) ;; *) export PATH=")
		builder.WriteString(quoted)
		builder.WriteString("${PATH:+:${PATH}} ;; esac\n")
	}

	for _, hook := range shellHooks {
		if hook == "" {
			continue
		}
		quoted := posixSingleQuote(hook)
		builder.WriteString("if [ -r ")
		builder.WriteString(quoted)
		builder.WriteString(" ]; then . ")
		builder.WriteString(quoted)
		builder.WriteString("; fi\n")
	}

	return builder.String()
}

func posixSingleQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func needsEnvQuoting(value string) bool {
	if strings.ContainsAny(value, "\n\r") {
		return true
	}
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		return true
	}

	return false
}

func prependPath(prepends []string, current string) string {
	sep := string(os.PathListSeparator)
	seen := make(map[string]struct{})
	result := make([]string, 0, len(prepends)+4)
	for _, entry := range prepends {
		if entry == "" {
			continue
		}
		if _, exists := seen[entry]; exists {
			continue
		}
		seen[entry] = struct{}{}
		result = append(result, entry)
	}
	for entry := range strings.SplitSeq(current, sep) {
		if entry == "" {
			continue
		}
		if _, exists := seen[entry]; exists {
			continue
		}
		seen[entry] = struct{}{}
		result = append(result, entry)
	}

	return strings.Join(result, sep)
}

func parseEnvironSlice(entries []string) map[string]string {
	values := make(map[string]string, len(entries))
	for _, entry := range entries {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || name == "" {
			continue
		}
		if runtime.GOOS == runtimeOSWindows {
			name = strings.ToUpper(name)
		}
		values[name] = value
	}

	return values
}
