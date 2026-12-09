package command

import (
	"fmt"

	"github.com/spf13/pflag"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// ComputeOptions holds the CPU and memory requests and limits of a Workspace
// runtime container.
type ComputeOptions struct {
	CPU         string
	Memory      string
	CPULimit    string
	MemoryLimit string
}

// AddFlags exposes CPU and memory requests and limits.
func (options *ComputeOptions) AddFlags(flags *pflag.FlagSet) {
	flags.StringVar(&options.CPU, "cpu", "", "CPU request of the runtime container, for example 500m or 2")
	flags.StringVar(&options.Memory, "memory", "", "Memory request of the runtime container, for example 4Gi")
	flags.StringVar(&options.CPULimit, "cpu-limit", "", "CPU limit of the runtime container")
	flags.StringVar(&options.MemoryLimit, "memory-limit", "", "Memory limit of the runtime container")
}

// ResourceRequirements converts the flags into container requests and limits.
// Unset flags leave their resource out, so Kubernetes defaults apply.
func (options *ComputeOptions) ResourceRequirements() (corev1.ResourceRequirements, error) {
	var requirements corev1.ResourceRequirements
	for _, entry := range []struct {
		flag  string
		value string
		name  corev1.ResourceName
		list  *corev1.ResourceList
	}{
		{flag: "--cpu", value: options.CPU, name: corev1.ResourceCPU, list: &requirements.Requests},
		{flag: "--memory", value: options.Memory, name: corev1.ResourceMemory, list: &requirements.Requests},
		{flag: "--cpu-limit", value: options.CPULimit, name: corev1.ResourceCPU, list: &requirements.Limits},
		{flag: "--memory-limit", value: options.MemoryLimit, name: corev1.ResourceMemory, list: &requirements.Limits},
	} {
		if entry.value == "" {
			continue
		}

		quantity, err := resource.ParseQuantity(entry.value)
		if err != nil || quantity.Sign() <= 0 {
			return corev1.ResourceRequirements{}, fmt.Errorf("parse %s: value must be a positive Kubernetes quantity", entry.flag)
		}

		if *entry.list == nil {
			*entry.list = make(corev1.ResourceList)
		}

		(*entry.list)[entry.name] = quantity
	}

	for _, name := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory} {
		request, requested := requirements.Requests[name]

		limit, limited := requirements.Limits[name]

		if requested && limited && limit.Cmp(request) < 0 {
			return corev1.ResourceRequirements{}, fmt.Errorf("%s limit %s is less than its request %s", name, limit.String(), request.String())
		}
	}

	return requirements, nil
}
