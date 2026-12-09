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

package command

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/spf13/pflag"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

// GPUOptions contains the portable GPU flags shared by Workspace commands.
type GPUOptions struct {
	Count     uint32
	VRAM      string
	Cores     uint32
	Resources []string
}

// AddFlags adds high-level GPU requests and the low-level extended-resource
// escape hatch to flags.
func (options *GPUOptions) AddFlags(flags *pflag.FlagSet) {
	flags.Uint32Var(&options.Count, "gpu", 0, "GPU count; the controller requests it as its GPU resource (nvidia.com/gpu by default)")
	flags.StringVar(&options.VRAM, "gpu-vram", "", "Device memory per GPU, for example 8Gi; the controller requests it in MiB (nvidia.com/gpumem by default)")
	flags.Uint32Var(&options.Cores, "gpu-cores", 0, "Percentage of each GPU's compute, 1-100 (nvidia.com/gpucores by default)")
	flags.StringArrayVar(&options.Resources, "gpu-resource", nil, "Low-level Kubernetes extended resource NAME=QUANTITY; repeat")
}

// Resolve converts the GPU flags set on flags into a Workspace GPU request,
// nil when none is set, and the requests and limits of the --gpu-resource
// extended resources. The controller chooses the resource names of the GPU
// request, so the same command works with any device plugin it is set up for.
func (options *GPUOptions) Resolve(flags *pflag.FlagSet) (*workspacesv1alpha1.WorkspaceGPU, corev1.ResourceRequirements, error) {
	var gpu *workspacesv1alpha1.WorkspaceGPU
	if flags.Changed("gpu") || flags.Changed("gpu-vram") || flags.Changed("gpu-cores") {
		gpu = new(workspacesv1alpha1.WorkspaceGPU)
	}

	if flags.Changed("gpu") {
		if options.Count == 0 {
			return nil, corev1.ResourceRequirements{}, errors.New("--gpu must be greater than zero")
		}

		gpu.Count = int32(min(options.Count, math.MaxInt32))
	}

	if flags.Changed("gpu-vram") {
		quantity, err := resource.ParseQuantity(options.VRAM)
		if err != nil || quantity.Sign() <= 0 {
			return nil, corev1.ResourceRequirements{}, errors.New("parse --gpu-vram: value must be a positive Kubernetes quantity")
		}

		gpu.Memory = &quantity
	}

	if flags.Changed("gpu-cores") {
		if options.Cores == 0 || options.Cores > 100 {
			return nil, corev1.ResourceRequirements{}, errors.New("--gpu-cores must be between 1 and 100")
		}

		gpu.Cores = int32(options.Cores)
	}

	resources := make(corev1.ResourceList)

	for _, value := range options.Resources {
		name, encodedQuantity, found := strings.Cut(value, "=")
		if !found || name == "" || encodedQuantity == "" {
			return nil, corev1.ResourceRequirements{}, fmt.Errorf("parse --gpu-resource %q: expected NAME=QUANTITY", value)
		}

		err := validateExtendedResourceName(name)
		if err != nil {
			return nil, corev1.ResourceRequirements{}, fmt.Errorf("parse --gpu-resource %q: %w", value, err)
		}

		resourceName := corev1.ResourceName(name)
		if _, exists := resources[resourceName]; exists {
			return nil, corev1.ResourceRequirements{}, fmt.Errorf("GPU resource %q is selected more than once", name)
		}

		quantity, err := positiveWholeQuantity("--gpu-resource "+name, encodedQuantity)
		if err != nil {
			return nil, corev1.ResourceRequirements{}, err
		}

		resources[resourceName] = quantity
	}

	if len(resources) == 0 {
		return gpu, corev1.ResourceRequirements{}, nil
	}

	return gpu, corev1.ResourceRequirements{Requests: resources.DeepCopy(), Limits: resources}, nil
}

func positiveWholeQuantity(flag string, value string) (resource.Quantity, error) {
	quantity, err := resource.ParseQuantity(value)
	if err != nil || quantity.Sign() <= 0 {
		return resource.Quantity{}, fmt.Errorf("parse %s: value must be a positive Kubernetes quantity", flag)
	}

	if _, exact := quantity.AsInt64(); !exact {
		return resource.Quantity{}, fmt.Errorf("parse %s: extended resource quantity must be a whole number", flag)
	}

	return quantity, nil
}

func validateExtendedResourceName(name string) error {
	if problems := validation.IsQualifiedName(name); len(problems) > 0 {
		return fmt.Errorf("invalid Kubernetes resource name: %s", strings.Join(problems, ", "))
	}

	namespace, _, qualified := strings.Cut(name, "/")
	if !qualified || namespace == "kubernetes.io" || strings.HasSuffix(namespace, ".kubernetes.io") {
		return errors.New("resource name must use a non-Kubernetes qualified domain")
	}

	return nil
}
