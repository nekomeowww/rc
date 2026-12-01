package envspec

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// DetectRepository inspects common project manifests in dir (pixi.toml, mise.toml,
// package.json, go.mod, pyproject.toml) and synthesizes a valid EnvSpec v1.
func DetectRepository(dir string) (*EnvSpec, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("stat repository directory %q: %w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("path %q is not a directory", dir)
	}

	spec := &EnvSpec{
		SchemaVersion: SchemaVersionV1,
		Platform: PlatformSpec{
			OS:   PlatformOSLinux,
			Arch: PlatformArchAMD64,
		},
		Base: BaseSpec{
			Preset: DefaultBasePreset,
		},
		Runtime: RuntimeSpec{
			Workdir: DefaultWorkdir,
		},
	}

	tools := make(map[string]string)
	toolManager := ""

	detectPixi(dir, spec)
	if detected, err := detectMise(dir, tools); err != nil {
		return nil, err
	} else if detected {
		toolManager = ToolManagerMise
	}
	if err := detectPackageJSON(dir, tools); err != nil {
		return nil, err
	}
	if err := detectGoMod(dir, tools); err != nil {
		return nil, err
	}
	if err := detectPyProject(dir, tools); err != nil {
		return nil, err
	}

	if len(tools) > 0 || toolManager != "" {
		spec.UserSpace = &UserSpec{
			ToolManager: toolManager,
			Tools:       tools,
		}
	}

	if err := spec.Validate(); err != nil {
		return nil, err
	}
	return spec, nil
}

func detectPixi(dir string, spec *EnvSpec) {
	tomlPath := filepath.Join(dir, "pixi.toml")
	if !fileExists(tomlPath) {
		return
	}

	lockPath := "pixi.toml"
	if fileExists(filepath.Join(dir, "pixi.lock")) {
		lockPath = "pixi.lock"
	}
	spec.Overlays = append(spec.Overlays, OverlayRef{
		Name:     "pixi",
		Kind:     OverlayKindPixi,
		LockPath: lockPath,
		Default:  true,
	})
}

func detectMise(dir string, tools map[string]string) (bool, error) {
	misePath := filepath.Join(dir, "mise.toml")
	if !fileExists(misePath) {
		return false, nil
	}

	var cfg struct {
		Tools map[string]any `toml:"tools"`
	}
	if _, err := toml.DecodeFile(misePath, &cfg); err != nil {
		return false, fmt.Errorf("parse mise.toml: %w", err)
	}
	for _, name := range sortedMapKeys(cfg.Tools) {
		switch v := cfg.Tools[name].(type) {
		case string:
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				tools[name] = trimmed
			}
		case map[string]any:
			if ver, ok := v["version"].(string); ok && strings.TrimSpace(ver) != "" {
				tools[name] = strings.TrimSpace(ver)
			}
		}
	}
	return true, nil
}

func detectPackageJSON(dir string, tools map[string]string) error {
	pkgPath := filepath.Join(dir, "package.json")
	if !fileExists(pkgPath) {
		return nil
	}

	data, err := os.ReadFile(pkgPath)
	if err != nil {
		return fmt.Errorf("read package.json: %w", err)
	}

	var pkg struct {
		Engines map[string]string `json:"engines"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return fmt.Errorf("parse package.json: %w", err)
	}

	if _, exists := tools["node"]; !exists {
		ver := strings.TrimSpace(pkg.Engines["node"])
		if ver == "" {
			ver = "lts"
		}
		tools["node"] = ver
	}
	return nil
}

func detectGoMod(dir string, tools map[string]string) error {
	goModPath := filepath.Join(dir, "go.mod")
	if !fileExists(goModPath) {
		return nil
	}

	data, err := os.ReadFile(goModPath)
	if err != nil {
		return fmt.Errorf("read go.mod: %w", err)
	}

	if _, exists := tools["go"]; exists {
		return nil
	}

	ver := "latest"
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if after, ok := strings.CutPrefix(line, "go "); ok {
			fields := strings.Fields(after)
			if len(fields) > 0 {
				ver = fields[0]
				break
			}
		}
	}
	tools["go"] = ver
	return nil
}

func detectPyProject(dir string, tools map[string]string) error {
	pyPath := filepath.Join(dir, "pyproject.toml")
	if !fileExists(pyPath) {
		return nil
	}

	var cfg struct {
		Project struct {
			RequiresPython string `toml:"requires-python"`
		} `toml:"project"`
		Tool map[string]any `toml:"tool"`
	}
	if _, err := toml.DecodeFile(pyPath, &cfg); err != nil {
		return fmt.Errorf("parse pyproject.toml: %w", err)
	}

	if _, exists := tools["python"]; !exists {
		ver := cleanPythonVersionSpec(cfg.Project.RequiresPython)
		if ver == "" {
			ver = "3.12"
		}
		tools["python"] = ver
	}
	if _, exists := tools["uv"]; !exists {
		_, hasToolUV := cfg.Tool["uv"]
		if hasToolUV || fileExists(filepath.Join(dir, "uv.lock")) {
			tools["uv"] = "latest"
		}
	}
	return nil
}

func cleanPythonVersionSpec(spec string) string {
	cleaned := strings.TrimLeft(strings.TrimSpace(spec), "><=~!^ ")
	if idx := strings.IndexAny(cleaned, ", "); idx != -1 {
		cleaned = cleaned[:idx]
	}
	return cleaned
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}
