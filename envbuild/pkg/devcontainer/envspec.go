package devcontainer

import (
	"errors"
	"fmt"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

// CompileEnvSpec parses a devcontainer.json document and converts it to an
// EnvSpec. See Config.EnvSpec.
func CompileEnvSpec(data []byte) (*envspec.EnvSpec, error) {
	cfg, err := Parse(data)
	if err != nil {
		return nil, err
	}

	return cfg.EnvSpec()
}

// EnvSpec converts the configuration to a valid EnvSpec v1 on its image:
// each Feature becomes a system layer, remoteEnv becomes runtime literals,
// postCreateCommand becomes user-space setup steps, and workspaceFolder
// becomes the runtime working directory. Other properties are ignored.
//
// TODO: Dockerfile and Compose configurations are rejected, because EnvSpec
// v1 builds in place on an image and has no Dockerfile source (see
// envspec.SystemSpec). Revisit if EnvSpec gains one.
func (c *Config) EnvSpec() (*envspec.EnvSpec, error) {
	if c.Dockerfile() != "" {
		return nil, fmt.Errorf(
			"devcontainer dockerfile builds are not supported in %s; use an image with system layers",
			envspec.SchemaVersionV1,
		)
	}
	if c.Image() == "" {
		return nil, errors.New("devcontainer.json must specify a non-empty image")
	}

	spec := &envspec.EnvSpec{
		SchemaVersion: envspec.SchemaVersionV1,
		Platform: envspec.PlatformSpec{
			OS:   envspec.OSLinux,
			Arch: envspec.ArchAMD64,
		},
		Base: envspec.BaseSpec{
			Image: c.Image(),
		},
		Runtime: envspec.RuntimeSpec{
			Workdir: c.WorkspaceFolder(),
		},
	}

	if features := c.Features(); len(features) > 0 {
		layers := make([]envspec.SystemLayer, 0, len(features))
		for _, f := range features {
			ref := f.EnvSpec()
			layers = append(layers, envspec.SystemLayer{
				Feature: &ref,
			})
		}
		spec.System = &envspec.SystemSpec{
			Layers: layers,
		}
	}

	if remoteEnv := c.RemoteEnv(); len(remoteEnv) > 0 {
		spec.Runtime.Env = make(map[string]envspec.EnvValue, len(remoteEnv))
		for k, v := range remoteEnv {
			spec.Runtime.Env[k] = envspec.EnvValue{
				Type:  envspec.EnvValueTypeLiteral,
				Value: v,
			}
		}
	}

	if commands := c.PostCreateCommands(); len(commands) > 0 {
		steps := make([]envspec.LifecycleStep, 0, len(commands))
		for _, cmd := range commands {
			steps = append(steps, envspec.LifecycleStep{
				Name: cmd.Name,
				Run:  cmd.Run,
			})
		}
		spec.UserSpace = &envspec.UserSpec{
			Setup: steps,
		}
	}

	if err := spec.Validate(); err != nil {
		return nil, err
	}

	return spec, nil
}
