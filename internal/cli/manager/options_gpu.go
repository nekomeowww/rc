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

package manager

import (
	"github.com/spf13/pflag"
	corev1 "k8s.io/api/core/v1"

	workspacescontroller "github.com/nekomeowww/rc/internal/controller/workspaces"
)

// GPUOptions configures the extended resource names mapped from spec.gpu.
type GPUOptions struct {
	Resource       string
	MemoryResource string
	CoresResource  string
}

// AddFlags binds the GPU extended resource flags onto fs.
func (o *GPUOptions) AddFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.Resource, "gpu-resource", string(workspacescontroller.DefaultGPUResourceNames.Count),
		"The extended resource that a Workspace's spec.gpu.count requests, for example HAMi's nvidia.resourceCountName.")
	fs.StringVar(&o.MemoryResource, "gpu-memory-resource", string(workspacescontroller.DefaultGPUResourceNames.Memory),
		"The extended resource that a Workspace's spec.gpu.memory requests in MiB, "+
			"for example HAMi's nvidia.resourceMemoryName.")
	fs.StringVar(&o.CoresResource, "gpu-cores-resource", string(workspacescontroller.DefaultGPUResourceNames.Cores),
		"The extended resource that a Workspace's spec.gpu.cores requests as a percentage, "+
			"for example HAMi's nvidia.resourceCoreName.")
}

// Build returns the controller GPUResourceNames configuration.
func (o GPUOptions) Build() workspacescontroller.GPUResourceNames {
	return workspacescontroller.GPUResourceNames{
		Count:  corev1.ResourceName(o.Resource),
		Memory: corev1.ResourceName(o.MemoryResource),
		Cores:  corev1.ResourceName(o.CoresResource),
	}
}
