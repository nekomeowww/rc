package devcontainer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"al.essio.dev/pkg/shellescape"
	"github.com/skevetter/devpod/pkg/devcontainer/config"
	"github.com/skevetter/devpod/pkg/types"
	"github.com/tailscale/hujson"
)

const (
	// ConfigFile is the name of a Dev Container configuration file.
	ConfigFile = "devcontainer.json"
	// postCreateCommandName names an unnamed postCreateCommand.
	postCreateCommandName = "postCreateCommand"
)

// Config is a parsed devcontainer.json.
type Config struct {
	raw      config.DevContainerConfig
	features []Feature
}

// LifecycleCommand is one command of a lifecycle hook such as
// postCreateCommand, rendered as a shell command line.
type LifecycleCommand struct {
	// Name is the key of the command in an object-form hook, or the hook
	// name for a string or array hook.
	Name string
	// Run is the shell command line.
	Run string
}

// Parse parses a devcontainer.json document, which is JSON with comments and
// trailing commas (JSONC), and its Feature references.
func Parse(data []byte) (*Config, error) {
	var raw config.DevContainerConfig

	err := decodeJSONC(data, &raw)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", ConfigFile, err)
	}

	features, err := parseFeatures(raw.Features)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", ConfigFile, err)
	}

	return &Config{
		raw:      raw,
		features: features,
	}, nil
}

// decodeJSONC decodes a JSONC document into v. Numbers in untyped fields
// decode as json.Number so Feature options keep their integer values.
func decodeJSONC(data []byte, v any) (err error) {
	// NOTICE: DevPod's types.LifecycleHook.UnmarshalJSON panics on a
	// non-string element in a named command array, such as
	// {"postCreateCommand": {"lint": ["npm", 1]}}, through an unchecked type
	// assertion. Report it as a parse error instead. Remove once the
	// unmarshaler checks the element type.
	// Reference: https://github.com/skevetter/devpod/blob/v0.26.3/pkg/types/types.go#L126
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("unsupported value: %v", r)
		}
	}()

	standard, err := hujson.Standardize(bytes.Clone(data))
	if err != nil {
		return fmt.Errorf("standardize: %w", err)
	}

	dec := json.NewDecoder(bytes.NewReader(standard))
	dec.UseNumber()

	wrapErr := dec.Decode(v)
	if wrapErr != nil {
		return fmt.Errorf("decode: %w", wrapErr)
	}

	return nil
}

// Raw returns the whole parsed document, for fields this package does not
// model.
func (c *Config) Raw() *config.DevContainerConfig {
	return &c.raw
}

// Image returns the container image, or "" for a Dockerfile or Compose
// configuration.
func (c *Config) Image() string {
	return strings.TrimSpace(c.raw.Image)
}

// Dockerfile returns the Dockerfile path from dockerFile or build.dockerfile,
// or "" for an image configuration.
func (c *Config) Dockerfile() string {
	return strings.TrimSpace(c.raw.GetDockerfile())
}

// WorkspaceFolder returns the path the workspace is mounted at in the
// container.
func (c *Config) WorkspaceFolder() string {
	return strings.TrimSpace(c.raw.WorkspaceFolder)
}

// RemoteEnv returns the variables set for processes in the container,
// without those set to an empty value.
func (c *Config) RemoteEnv() map[string]string {
	env := maps.Clone(c.raw.RemoteEnv)
	maps.DeleteFunc(env, func(_, v string) bool {
		return v == ""
	})

	return env
}

// Features returns the Features the configuration lists, sorted by
// reference. Their Metadata is nil until fetched.
func (c *Config) Features() []Feature {
	return slices.Clone(c.features)
}

// PostCreateCommands returns the commands of postCreateCommand. Commands of
// an object-form hook are sorted by name.
func (c *Config) PostCreateCommands() []LifecycleCommand {
	return lifecycleCommands(postCreateCommandName, c.raw.PostCreateCommand)
}

// lifecycleCommands renders a lifecycle hook as shell command lines. A
// single-element command is a shell string and stays as written; a longer
// one is an argument vector, quoted so a shell runs it unchanged.
// Reference: https://containers.dev/implementors/json_reference/#formatting-string-vs-array-properties
func lifecycleCommands(hookName string, hook types.LifecycleHook) []LifecycleCommand {
	names := slices.Sorted(maps.Keys(hook))

	commands := make([]LifecycleCommand, 0, len(names))

	for _, name := range names {
		args := hook[name]

		var run string

		if len(args) == 1 {
			run = strings.TrimSpace(args[0])
		} else {
			run = shellescape.QuoteCommand(args)
		}

		if run == "" {
			continue
		}

		if name == "" {
			name = hookName
		}

		commands = append(commands, LifecycleCommand{
			Name: name,
			Run:  run,
		})
	}

	return commands
}

// parseFeatures reads the features object of devcontainer.json. A value is
// either an options object or a string, short for {"version": <string>}.
// Reference: https://containers.dev/implementors/features/#devcontainer-json-properties
func parseFeatures(raw map[string]any) ([]Feature, error) {
	refs := slices.Sorted(maps.Keys(raw))

	features := make([]Feature, 0, len(refs))

	for _, ref := range refs {
		options, err := parseFeatureOptions(raw[ref])
		if err != nil {
			return nil, fmt.Errorf("feature %q: %w", ref, err)
		}

		features = append(features, Feature{
			Ref:     ref,
			Options: options,
		})
	}

	return features, nil
}

// parseFeatureOptions reads the options of one Feature. Option values are
// strings, booleans, or integers, kept as string, bool, or int64; floats,
// null, and composite values are rejected so options convert
// deterministically.
func parseFeatureOptions(raw any) (map[string]any, error) {
	switch v := raw.(type) {
	case nil:
		return nil, nil
	case string:
		return map[string]any{
			"version": v,
		}, nil
	case map[string]any:
		if len(v) == 0 {
			return nil, nil
		}

		options := make(map[string]any, len(v))

		for name, value := range v {
			option, err := parseOptionValue(value)
			if err != nil {
				return nil, fmt.Errorf("option %q: %w", name, err)
			}

			options[name] = option
		}

		return options, nil
	default:
		return nil, fmt.Errorf("options must be an object or string, got %T", raw)
	}
}

// parseOptionValue converts a decoded option value, with numbers as
// json.Number, to a string, bool, or int64.
func parseOptionValue(raw any) (any, error) {
	switch v := raw.(type) {
	case string, bool:
		return v, nil
	case json.Number:
		s := v.String()
		if strings.ContainsAny(s, ".eE") {
			return nil, errors.New(s + " is a float; only string, bool, or int64 are allowed")
		}

		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%s is not a valid int64: %w", s, err)
		}

		return n, nil
	default:
		return nil, fmt.Errorf("must be a string, bool, or int64, got %T", raw)
	}
}
