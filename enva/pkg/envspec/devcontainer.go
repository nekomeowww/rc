package envspec

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/nekomeowww/rc/enva/pkg/devcontainer"
)

// NewFromDevcontainer converts a parsed devcontainer.json to a valid EnvSpec
// v1 on its image: each Feature becomes a system layer, remoteEnv becomes
// runtime literals, postCreateCommand becomes user-space setup steps, and
// workspaceFolder becomes the runtime working directory. Other properties
// are ignored. The EnvSpec targets linux/amd64 unless WithPlatform sets
// another platform.
//
// TODO: Dockerfile and Compose configurations are rejected, because EnvSpec
// v1 builds in place on an image and has no Dockerfile source (see
// SystemSpec). Revisit if EnvSpec gains one.
func NewFromDevcontainer(cfg *devcontainer.Config, opts ...Option) (*EnvSpec, error) {
	if cfg == nil {
		return nil, errors.New("devcontainer config is nil")
	}

	if cfg.Dockerfile() != "" {
		return nil, fmt.Errorf(
			"devcontainer dockerfile builds are not supported in %s; use an image with system layers",
			SchemaVersionV1,
		)
	}

	if cfg.Image() == "" {
		return nil, errors.New("devcontainer.json must specify a non-empty image")
	}

	o := newOptions(opts...)
	spec := &EnvSpec{
		SchemaVersion: SchemaVersionV1,
		Platform:      o.platform,
		Base: BaseSpec{
			Image: cfg.Image(),
		},
		Runtime: RuntimeSpec{
			Workdir: cfg.WorkspaceFolder(),
		},
	}

	if features := cfg.Features(); len(features) > 0 {
		layers := make([]SystemLayer, 0, len(features))

		for _, f := range features {
			ref, err := NewDevContainerFeature(f)
			if err != nil {
				return nil, err
			}

			layers = append(layers, SystemLayer{
				Feature: &ref,
			})
		}

		spec.System = &SystemSpec{
			Layers: layers,
		}
	}

	if remoteEnv := cfg.RemoteEnv(); len(remoteEnv) > 0 {
		spec.Runtime.Env = make(map[string]EnvValue, len(remoteEnv))
		for k, v := range remoteEnv {
			spec.Runtime.Env[k] = EnvValue{
				Type:  EnvValueTypeLiteral,
				Value: v,
			}
		}
	}

	if commands := cfg.PostCreateCommands(); len(commands) > 0 {
		steps := make([]LifecycleStep, 0, len(commands))
		for _, cmd := range commands {
			steps = append(steps, LifecycleStep{
				Name: cmd.Name,
				Run:  cmd.Run,
			})
		}

		spec.UserSpace = &UserSpec{
			Setup: steps,
		}
	}

	if err := spec.Validate(); err != nil {
		return nil, err
	}

	return spec, nil
}

// NewDevContainerFeature converts a Feature a devcontainer.json lists to the
// EnvSpec reference of it. It fails on an option value that is not a
// string, bool, or int64.
func NewDevContainerFeature(f devcontainer.Feature) (DevContainerFeature, error) {
	ref := DevContainerFeature{
		Ref: f.Ref,
	}
	if len(f.Options) == 0 {
		return ref, nil
	}

	ref.With = make(map[string]OptionValue, len(f.Options))

	for _, name := range slices.Sorted(maps.Keys(f.Options)) {
		value, err := optionValueFromDecoded(f.Options[name])
		if err != nil {
			return DevContainerFeature{}, fmt.Errorf("feature %q option %q: %w", f.Ref, name, err)
		}

		ref.With[name] = value
	}

	return ref, nil
}

// ToDevcontainer converts f to the Dev Container Feature it references,
// without metadata until the Feature is fetched.
func (f DevContainerFeature) ToDevcontainer() devcontainer.Feature {
	feature := devcontainer.Feature{
		Ref: f.Ref,
	}
	if len(f.With) == 0 {
		return feature
	}

	feature.Options = make(map[string]any, len(f.With))
	for name, value := range f.With {
		feature.Options[name] = value.Any()
	}

	return feature
}
