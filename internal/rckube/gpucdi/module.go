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

// Package gpucdi is the gpu-cdi Module of the Docker sidecar: it confirms the
// NVIDIA device nodes of the decided GPU mode and writes the CNCF CDI spec
// that lets nested Docker containers use them. It runs only when the Pod
// Manifest says the sidecar receives a GPU.
package gpucdi

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/nekomeowww/rc/internal/rckube/module"
	"github.com/nekomeowww/rc/pkg/cdi/dind/nvidia"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// ModuleName names the GPU CDI Module.
const ModuleName module.Name = "gpu-cdi"

// NewModuleParams configures the GPU CDI Module.
type NewModuleParams struct {
	// Mode is the decided GPU mode of the devices the container receives,
	// podmanifest.GPU.Mode with DockerCDI set.
	Mode runtimedef.GPUMode
	// OutputPath is where the spec is written. Empty means
	// nvidia.DefaultOutputPath, where dockerd looks for CDI specs.
	OutputPath string
}

// Module writes the GPU CDI spec once, before dockerd starts.
type Module struct {
	claim      module.Claim
	outputPath string

	// root and environ are what the Probe read, so Start writes the spec
	// for the devices the Probe confirmed.
	root    string
	environ []string
}

// NewModule returns the constructor of the GPU CDI Module. It fails on a GPU
// mode that has no capability path.
func NewModule() func(params NewModuleParams) (*Module, error) {
	return func(params NewModuleParams) (*Module, error) {
		claim, ok := module.ClaimForGPUMode(params.Mode)
		if !ok {
			return nil, fmt.Errorf("GPU mode %q has no capability path", params.Mode)
		}

		return &Module{
			claim:      claim,
			outputPath: cmp.Or(params.OutputPath, nvidia.DefaultOutputPath),
		}, nil
	}
}

// Name returns ModuleName.
func (m *Module) Name() module.Name { return ModuleName }

// Probe confirms the NVIDIA device nodes the decided GPU mode claims.
func (m *Module) Probe(ctx context.Context, host *module.Host) (module.Facts, error) {
	m.root, m.environ = host.Root(), host.Environ()

	return module.ProbeClaims(ctx, host, module.NewProbes(), m.claim)
}

// Start writes the CDI spec. A spec already at the output path is kept.
func (m *Module) Start(context.Context) error {
	_, err := nvidia.EnsureSpec(m.root, m.outputPath, m.environ)
	if err != nil {
		return fmt.Errorf("write GPU CDI spec: %w", err)
	}

	// EnsureSpec writes nothing when the device nodes went away after the
	// Probe; a missing spec would leave nested containers without the GPU.
	_, err = os.Stat(m.outputPath)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("write GPU CDI spec: no /dev/nvidia[0-9]* device node under %s", m.root)
	}

	if err != nil {
		return fmt.Errorf("stat GPU CDI spec %s: %w", m.outputPath, err)
	}

	return nil
}
