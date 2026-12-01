package envspec

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/tidwall/jsonc"
)

type devContainerConfig struct {
	Image             string             `json:"image"`
	DockerFile        string             `json:"dockerFile"`
	Build             *devContainerBuild `json:"build"`
	Features          map[string]any     `json:"features"`
	RemoteEnv         map[string]string  `json:"remoteEnv"`
	PostCreateCommand any                `json:"postCreateCommand"`
	WorkspaceFolder   string             `json:"workspaceFolder"`
}

type devContainerBuild struct {
	Dockerfile string `json:"dockerfile"`
}

// CompileDevContainer compiles a .devcontainer/devcontainer.json (JSONC) document into an EnvSpec v1.
func CompileDevContainer(data []byte) (*EnvSpec, error) {
	cleaned := jsonc.ToJSON(data)

	dec := json.NewDecoder(bytes.NewReader(cleaned))
	dec.UseNumber()

	var cfg devContainerConfig
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parse devcontainer.json: %w", err)
	}

	if strings.TrimSpace(cfg.DockerFile) != "" ||
		(cfg.Build != nil && strings.TrimSpace(cfg.Build.Dockerfile) != "") {
		return nil, fmt.Errorf(
			"devcontainer dockerfile builds are not supported in %s (deferred to V2 Tier-2 ephemeral buildkitd)",
			SchemaVersionV1,
		)
	}
	if strings.TrimSpace(cfg.Image) == "" {
		return nil, errors.New("devcontainer.json must specify a non-empty image")
	}

	spec := &EnvSpec{
		SchemaVersion: SchemaVersionV1,
		Platform: PlatformSpec{
			OS:   PlatformOSLinux,
			Arch: PlatformArchAMD64,
		},
		Base: BaseSpec{
			Image: strings.TrimSpace(cfg.Image),
		},
	}

	if err := applyDevContainerFeatures(spec, cfg.Features); err != nil {
		return nil, err
	}
	applyDevContainerRemoteEnv(spec, cfg.RemoteEnv)
	if err := applyDevContainerPostCreate(spec, cfg.PostCreateCommand); err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.WorkspaceFolder) != "" {
		spec.Runtime.Workdir = strings.TrimSpace(cfg.WorkspaceFolder)
	}

	if err := spec.Validate(); err != nil {
		return nil, err
	}
	return spec, nil
}

func applyDevContainerFeatures(spec *EnvSpec, features map[string]any) error {
	if len(features) == 0 {
		return nil
	}

	refs := sortedMapKeys(features)
	layers := make([]BakeLayer, 0, len(refs))
	for _, ref := range refs {
		with, err := parseDevContainerFeatureOptions(ref, features[ref])
		if err != nil {
			return err
		}
		layers = append(layers, BakeLayer{
			Feature: &DevContainerFeature{
				Ref:  ref,
				With: with,
			},
		})
	}
	spec.Bake = &BakeSpec{
		Layers: layers,
	}
	return nil
}

func parseDevContainerFeatureOptions(ref string, raw any) (map[string]OptionValue, error) {
	if raw == nil {
		return nil, nil
	}
	switch v := raw.(type) {
	case string:
		return map[string]OptionValue{
			"version": StringOption(v),
		}, nil
	case map[string]any:
		if len(v) == 0 {
			return nil, nil
		}
		out := make(map[string]OptionValue, len(v))
		for _, k := range sortedMapKeys(v) {
			opt, err := optionValueFromDecoded(v[k])
			if err != nil {
				return nil, fmt.Errorf("feature %q option %q: %w", ref, k, err)
			}
			out[k] = opt
		}
		return out, nil
	default:
		return nil, fmt.Errorf("feature %q options must be an object or string, got %T", ref, raw)
	}
}

func applyDevContainerRemoteEnv(spec *EnvSpec, remoteEnv map[string]string) {
	if len(remoteEnv) == 0 {
		return
	}
	env := make(map[string]EnvValue, len(remoteEnv))
	for _, k := range sortedMapKeys(remoteEnv) {
		val := remoteEnv[k]
		if val == "" {
			continue
		}
		env[k] = EnvValue{
			Type:  EnvValueTypeLiteral,
			Value: val,
		}
	}
	if len(env) > 0 {
		spec.Runtime.Env = env
	}
}

func applyDevContainerPostCreate(spec *EnvSpec, raw any) error {
	if raw == nil {
		return nil
	}

	steps, err := parseDevContainerCommand("postCreateCommand", raw)
	if err != nil {
		return err
	}
	if len(steps) == 0 {
		return nil
	}
	if spec.UserSpace == nil {
		spec.UserSpace = &UserSpec{}
	}
	spec.UserSpace.Setup = append(spec.UserSpace.Setup, steps...)
	return nil
}

func parseDevContainerCommand(defaultName string, raw any) ([]LifecycleStep, error) {
	switch v := raw.(type) {
	case string:
		cmd := strings.TrimSpace(v)
		if cmd == "" {
			return nil, nil
		}
		return []LifecycleStep{
			{
				Name: defaultName,
				Run:  cmd,
			},
		}, nil
	case []any:
		cmd, err := joinCommandArgs(v)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", defaultName, err)
		}
		if cmd == "" {
			return nil, nil
		}
		return []LifecycleStep{
			{
				Name: defaultName,
				Run:  cmd,
			},
		}, nil
	case map[string]any:
		names := sortedMapKeys(v)
		steps := make([]LifecycleStep, 0, len(names))
		for _, name := range names {
			sub, err := parseDevContainerCommand(name, v[name])
			if err != nil {
				return nil, fmt.Errorf("%s.%s: %w", defaultName, name, err)
			}
			steps = append(steps, sub...)
		}
		return steps, nil
	default:
		return nil, fmt.Errorf("%s must be a string, string array, or object map", defaultName)
	}
}

func joinCommandArgs(items []any) (string, error) {
	parts := make([]string, 0, len(items))
	for i, item := range items {
		s, ok := item.(string)
		if !ok {
			return "", fmt.Errorf("command element[%d] must be a string", i)
		}
		parts = append(parts, quoteShellArg(s))
	}
	return strings.Join(parts, " "), nil
}

func quoteShellArg(s string) string {
	if s == "" {
		return "''"
	}
	if !strings.ContainsAny(s, " \t\n'\"\\$`!;|&<>()*?[]{}~#") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
