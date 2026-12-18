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

// Package resourceclaim provides pure Kubernetes Dynamic Resource Allocation
// (DRA, resource.k8s.io/v1) helpers for deterministic ResourceClaimTemplate
// construction, Pod/Container claim merging, and canonical hashing without
// coupling to project-specific CRDs.
package resourceclaim

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
	"github.com/nekomeowww/rc/pkg/utils/digest"
)

const (
	// Reference: HAMi-DRA ResourceSlice capacity keys ("memory" and "cores") and
	// standard Kubernetes DRA request conventions:
	// https://github.com/Project-HAMi/HAMi-DRA/blob/v0.1.0/docs/user-guide.md
	defaultDeviceRequestName = "gpu"
	defaultMemoryCapacityKey = "memory"
	defaultCoresCapacityKey  = "cores"

	specHashPrefixHexLength = 8
)

// GPURequest describes a single DRA GPU allocation request.
type GPURequest struct {
	DeviceClassName   string
	Count             int64
	Memory            *resource.Quantity
	MemoryCapacityKey string
	Cores             *int64
	CoresCapacityKey  string
}

// Validate checks that r specifies a non-empty DeviceClassName, a positive
// Count, and non-negative optional Memory and Cores limits.
func (r GPURequest) Validate() error {
	if strings.TrimSpace(r.DeviceClassName) == "" {
		return errors.New("DRA GPU deviceClassName is required")
	}

	if r.Count <= 0 {
		return errors.New("DRA GPU count must be positive")
	}

	if r.Memory != nil && r.Memory.Sign() < 0 {
		return errors.New("DRA GPU memory must not be negative")
	}

	if r.Cores != nil && *r.Cores < 0 {
		return errors.New("DRA GPU cores must not be negative")
	}

	return nil
}

// ToDeviceRequest validates r and converts it into a Kubernetes DRA
// DeviceRequest named requestName (defaulting to "gpu" when empty).
func (r GPURequest) ToDeviceRequest(requestName string) (resourcev1.DeviceRequest, error) {
	err := r.Validate()
	if err != nil {
		return resourcev1.DeviceRequest{}, err
	}

	name := strings.TrimSpace(requestName)
	if name == "" {
		name = defaultDeviceRequestName
	}

	capacityRequests := make(map[resourcev1.QualifiedName]resource.Quantity)

	if r.Memory != nil && r.Memory.Sign() > 0 {
		memKey := strings.TrimSpace(r.MemoryCapacityKey)
		if memKey == "" {
			memKey = defaultMemoryCapacityKey
		}

		capacityRequests[resourcev1.QualifiedName(memKey)] = r.Memory.DeepCopy()
	}

	if r.Cores != nil {
		coresKey := strings.TrimSpace(r.CoresCapacityKey)
		if coresKey == "" {
			coresKey = defaultCoresCapacityKey
		}

		capacityRequests[resourcev1.QualifiedName(coresKey)] = *resource.NewQuantity(*r.Cores, resource.DecimalSI)
	}

	var capacity *resourcev1.CapacityRequirements
	if len(capacityRequests) > 0 {
		capacity = &resourcev1.CapacityRequirements{
			Requests: capacityRequests,
		}
	}

	return resourcev1.DeviceRequest{
		Name: name,
		Exactly: &resourcev1.ExactDeviceRequest{
			DeviceClassName: strings.TrimSpace(r.DeviceClassName),
			AllocationMode:  resourcev1.DeviceAllocationModeExactCount,
			Count:           r.Count,
			Capacity:        capacity,
		},
	}, nil
}

// GPUTemplateSpec holds the inputs for BuildGPUTemplate.
type GPUTemplateSpec struct {
	Namespace string
	OwnerName string
	OwnerRef  metav1.OwnerReference
	Request   GPURequest
	Labels    map[string]string
}

// ComputeSpecHash returns an 8-character lowercase hex SHA-256 prefix over the
// canonical JSON representation of a ResourceClaimTemplateSpec.
func ComputeSpecHash(spec resourcev1.ResourceClaimTemplateSpec) (string, error) {
	hash, err := digest.SHA256JSONHexPrefix(spec, specHashPrefixHexLength)
	if err != nil {
		return "", fmt.Errorf("hash ResourceClaimTemplateSpec: %w", err)
	}

	return hash, nil
}

// BuildGPUTemplate constructs a deterministic, owner-referenced
// ResourceClaimTemplate for a DRA GPU request. The generated name has the form
// "<owner>-gpu-<hash8>", truncated to the Kubernetes 253-character DNS
// subdomain limit when necessary.
func BuildGPUTemplate(spec GPUTemplateSpec) (*resourcev1.ResourceClaimTemplate, error) {
	ownerName := strings.TrimSpace(spec.OwnerName)
	if ownerName == "" {
		return nil, errors.New("DRA GPU template ownerName is required")
	}

	deviceReq, err := spec.Request.ToDeviceRequest(defaultDeviceRequestName)
	if err != nil {
		return nil, err
	}

	templateSpec := resourcev1.ResourceClaimTemplateSpec{
		Spec: resourcev1.ResourceClaimSpec{
			Devices: resourcev1.DeviceClaim{
				Requests: []resourcev1.DeviceRequest{deviceReq},
			},
		},
	}

	hash, err := ComputeSpecHash(templateSpec)
	if err != nil {
		return nil, err
	}

	var ownerRefs []metav1.OwnerReference
	if spec.OwnerRef.Name != "" || spec.OwnerRef.UID != "" {
		ownerRefs = []metav1.OwnerReference{spec.OwnerRef}
	}

	tmpl := &resourcev1.ResourceClaimTemplate{
		Name:            k8sutils.FormatDNS1123WithSuffix(ownerName, "-gpu-"+hash),
		Namespace:       spec.Namespace,
		Labels:          maps.Clone(spec.Labels),
		OwnerReferences: ownerRefs,
		Spec:            templateSpec,
	}

	return tmpl, nil
}

// MergeForPod combines an optional synthesized PodResourceClaim with
// user-provided claims, validating that all names are non-empty and unique.
func MergeForPod(
	synthesized *corev1.PodResourceClaim,
	userClaims []corev1.PodResourceClaim,
) ([]corev1.PodResourceClaim, error) {
	if synthesized == nil && len(userClaims) == 0 {
		return nil, nil
	}

	candidates := make([]corev1.PodResourceClaim, 0, len(userClaims)+1)
	synthName := ""

	if synthesized != nil {
		synthName = strings.TrimSpace(synthesized.Name)
		if synthName == "" {
			return nil, errors.New("synthesized PodResourceClaim name must not be empty")
		}

		copied := *synthesized.DeepCopy()
		copied.Name = synthName
		candidates = append(candidates, copied)
	}

	for _, claim := range k8sutils.DeepCopySlice(userClaims) {
		claim.Name = strings.TrimSpace(claim.Name)
		if claim.Name == "" {
			return nil, errors.New("PodResourceClaim name must not be empty")
		}

		candidates = append(candidates, claim)
	}

	if dupes := lo.FindDuplicatesBy(candidates, func(claim corev1.PodResourceClaim) string {
		return claim.Name
	}); len(dupes) > 0 {
		name := dupes[0].Name
		if synthName != "" && name == synthName {
			return nil, fmt.Errorf("resourceClaim name %q conflicts with synthesized claim", name)
		}

		return nil, fmt.Errorf("duplicate resourceClaim name %q", name)
	}

	return candidates, nil
}

// ForContainers converts PodResourceClaims into container-level
// corev1.ResourceClaim references in deterministic order.
func ForContainers(podClaims []corev1.PodResourceClaim) []corev1.ResourceClaim {
	if len(podClaims) == 0 {
		return nil
	}

	return lo.Map(podClaims, func(claim corev1.PodResourceClaim, _ int) corev1.ResourceClaim {
		return corev1.ResourceClaim{
			Name: claim.Name,
		}
	})
}

// AttachToContainer appends any DRA ResourceClaim references not already
// present on container.Resources.Claims in place, preserving existing order.
func AttachToContainer(container *corev1.Container, claims []corev1.ResourceClaim) {
	if container == nil || len(claims) == 0 {
		return
	}

	for _, claim := range claims {
		if strings.TrimSpace(claim.Name) == "" {
			continue
		}

		if slices.ContainsFunc(container.Resources.Claims, func(existing corev1.ResourceClaim) bool {
			return existing.Name == claim.Name && existing.Request == claim.Request
		}) {
			continue
		}

		container.Resources.Claims = append(container.Resources.Claims, claim)
	}
}

// HashForPod returns a deterministic SHA-256 hex digest over podClaims,
// independent of slice order, for Pod topology change detection.
func HashForPod(podClaims []corev1.PodResourceClaim) (string, error) {
	if len(podClaims) == 0 {
		return "", nil
	}

	sorted := slices.Clone(podClaims)
	slices.SortFunc(sorted, func(a, b corev1.PodResourceClaim) int {
		return strings.Compare(a.Name, b.Name)
	})

	hash, err := digest.SHA256JSONHex(sorted)
	if err != nil {
		return "", fmt.Errorf("hash PodResourceClaims: %w", err)
	}

	return hash, nil
}

// PodPlanInput describes the inputs for solving a Pod's effective container
// resources (base + optional extended resources) and DRA Pod/Container claims
// without performing any cluster I/O.
type PodPlanInput struct {
	BaseResources     corev1.ResourceRequirements
	ExtendedResources corev1.ResourceList
	SynthesizedClaim  *corev1.PodResourceClaim
	UserClaims        []corev1.PodResourceClaim
}

// PodPlan is the immutable, side-effect-free resource and DRA claim plan
// returned by PlanForPod.
type PodPlan struct {
	Resources       corev1.ResourceRequirements
	PodClaims       []corev1.PodResourceClaim
	ContainerClaims []corev1.ResourceClaim
	ClaimsHash      string
}

// PlanForPod solves effective container resources (merging ExtendedResources
// into both Requests and Limits without mutating BaseResources), validates and
// merges synthesized and user PodResourceClaims, derives container-level claim
// references, and computes the order-independent topology ClaimsHash.
func PlanForPod(in PodPlanInput) (PodPlan, error) {
	merged, err := MergeForPod(in.SynthesizedClaim, in.UserClaims)
	if err != nil {
		return PodPlan{}, err
	}

	claimsHash, err := HashForPod(merged)
	if err != nil {
		return PodPlan{}, err
	}

	return PodPlan{
		Resources:       mergeExtendedResources(in.BaseResources, in.ExtendedResources),
		PodClaims:       merged,
		ContainerClaims: ForContainers(merged),
		ClaimsHash:      claimsHash,
	}, nil
}

// ApplyToPod applies p's PodResourceClaims and container-level ResourceClaim
// references onto pod in place. When containerNames is empty, claims are
// attached to every container and initContainer; otherwise only to containers
// whose name is listed.
func (p PodPlan) ApplyToPod(pod *corev1.Pod, containerNames ...string) {
	if pod == nil {
		return
	}

	if len(p.PodClaims) > 0 {
		pod.Spec.ResourceClaims = k8sutils.DeepCopySlice(p.PodClaims)
	}

	if len(p.ContainerClaims) == 0 {
		return
	}

	matches := func(name string) bool {
		return len(containerNames) == 0 || slices.Contains(containerNames, name)
	}

	for i := range pod.Spec.Containers {
		if matches(pod.Spec.Containers[i].Name) {
			AttachToContainer(&pod.Spec.Containers[i], p.ContainerClaims)
		}
	}

	for i := range pod.Spec.InitContainers {
		if matches(pod.Spec.InitContainers[i].Name) {
			AttachToContainer(&pod.Spec.InitContainers[i], p.ContainerClaims)
		}
	}
}

func mergeExtendedResources(base corev1.ResourceRequirements, extended corev1.ResourceList) corev1.ResourceRequirements {
	if len(extended) == 0 {
		return *base.DeepCopy()
	}

	out := *base.DeepCopy()
	if out.Requests == nil {
		out.Requests = make(corev1.ResourceList, len(extended))
	}

	if out.Limits == nil {
		out.Limits = make(corev1.ResourceList, len(extended))
	}

	for name, qty := range extended {
		out.Requests[name] = qty.DeepCopy()
		out.Limits[name] = qty.DeepCopy()
	}

	return out
}
