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

// Package podresize provides pure Kubernetes Pod in-place resize and QoS
// classification helpers without coupling to project-specific CRDs.
package podresize

import (
	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// ResizableResources lists the Kubernetes compute resources supported for
// in-place Pod resizing.
var ResizableResources = []corev1.ResourceName{
	corev1.ResourceCPU,
	corev1.ResourceMemory,
}

// NonResizableResources returns a copy of resources with CPU and memory removed.
// Only non-resizable resources (such as GPUs, ephemeral storage, and DRA Claims) remain.
func NonResizableResources(resources corev1.ResourceRequirements) corev1.ResourceRequirements {
	copied := resources.DeepCopy()

	return corev1.ResourceRequirements{
		Requests: nilIfEmpty(lo.OmitByKeys(copied.Requests, ResizableResources)),
		Limits:   nilIfEmpty(lo.OmitByKeys(copied.Limits, ResizableResources)),
		Claims:   copied.Claims,
	}
}

// ResizableOnlyResources returns a copy of resources containing only CPU and
// memory requests and limits (suitable for PodSpec.Resources under KEP-2837).
func ResizableOnlyResources(resources corev1.ResourceRequirements) corev1.ResourceRequirements {
	copied := resources.DeepCopy()

	return corev1.ResourceRequirements{
		Requests: nilIfEmpty(lo.PickByKeys(copied.Requests, ResizableResources)),
		Limits:   nilIfEmpty(lo.PickByKeys(copied.Limits, ResizableResources)),
	}
}

// ComputeContainerQoS evaluates the Kubernetes QoS class implied by a single
// container's resource requirements (BestEffort, Burstable, or Guaranteed).
func ComputeContainerQoS(resources corev1.ResourceRequirements) corev1.PodQOSClass {
	if len(resources.Requests) == 0 && len(resources.Limits) == 0 {
		return corev1.PodQOSBestEffort
	}

	var class corev1.PodQOSClass

	for _, name := range ResizableResources {
		resourceClass := singleResourceQoS(resources, name)
		if resourceClass == corev1.PodQOSBurstable {
			return corev1.PodQOSBurstable
		}

		if class == "" {
			class = resourceClass

			continue
		}

		if class != resourceClass {
			return corev1.PodQOSBurstable
		}
	}

	return class
}

// InPlaceResourcesEqual reports whether the CPU and memory requests/limits of
// current and desired are semantically equal.
func InPlaceResourcesEqual(current, desired corev1.ResourceRequirements) bool {
	return apiequality.Semantic.DeepEqual(
		corev1.ResourceRequirements{
			Requests: nilIfEmpty(lo.PickByKeys(current.Requests, ResizableResources)),
			Limits:   nilIfEmpty(lo.PickByKeys(current.Limits, ResizableResources)),
		},
		corev1.ResourceRequirements{
			Requests: nilIfEmpty(lo.PickByKeys(desired.Requests, ResizableResources)),
			Limits:   nilIfEmpty(lo.PickByKeys(desired.Limits, ResizableResources)),
		},
	)
}

// ApplyInPlaceResources replaces the CPU and memory requests/limits on target
// with those from desired while preserving non-resizable resources.
func ApplyInPlaceResources(target *corev1.ResourceRequirements, desired corev1.ResourceRequirements) {
	desiredCopy := desired.DeepCopy()
	target.Requests = nilIfEmpty(lo.Assign(
		lo.OmitByKeys(target.Requests, ResizableResources),
		lo.PickByKeys(desiredCopy.Requests, ResizableResources),
	))
	target.Limits = nilIfEmpty(lo.Assign(
		lo.OmitByKeys(target.Limits, ResizableResources),
		lo.PickByKeys(desiredCopy.Limits, ResizableResources),
	))
}

// AddResizableResources adds CPU and memory quantities from src into dst in place.
func AddResizableResources(dst, src corev1.ResourceList) {
	if dst == nil || len(src) == 0 {
		return
	}

	for _, name := range ResizableResources {
		qty, ok := src[name]
		if !ok {
			continue
		}

		existing := dst[name]
		existing.Add(qty)
		dst[name] = existing
	}
}

// IsRejectedError reports whether the API server rejected a Pod resize patch
// permanently (invalid, bad request, forbidden, or unsupported).
func IsRejectedError(err error) bool {
	return apierrors.IsInvalid(err) ||
		apierrors.IsBadRequest(err) ||
		apierrors.IsForbidden(err) ||
		apierrors.IsMethodNotSupported(err)
}

func singleResourceQoS(resources corev1.ResourceRequirements, name corev1.ResourceName) corev1.PodQOSClass {
	req := resources.Requests[name]
	lim := resources.Limits[name]

	if !req.Equal(lim) {
		return corev1.PodQOSBurstable
	}

	if req.IsZero() {
		return corev1.PodQOSBestEffort
	}

	return corev1.PodQOSGuaranteed
}

func nilIfEmpty(list corev1.ResourceList) corev1.ResourceList {
	if len(list) == 0 {
		return nil
	}

	return list
}
