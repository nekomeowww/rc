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

// Package resourceclaim provides pure Kubernetes DRA (resource.k8s.io/v1)
// ResourceClaimTemplate and PodResourceClaim helpers without coupling to
// project-specific CRDs.
package resourceclaim

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	// ReservedWorkspaceGPUClaimName is the PodResourceClaim name synthesized
	// from Workspace.spec.gpu when gpu.mode is "dra".
	ReservedWorkspaceGPUClaimName = "rc-gpu"

	defaultDeviceRequestName = "gpu"
	defaultMemoryCapacityKey = "memory"
	defaultCoresCapacityKey  = "cores"
	specHashPrefixHexLength  = 8
)

// GPURequest describes a single DRA GPU allocation request.
type GPURequest struct {
	DeviceClassName   string
	Count             int64
	Memory            *resource.Quantity
	MemoryCapacityKey string
	Cores             int64
	CoresCapacityKey  string
}

// ComputeSpecHash returns an 8-character lowercase hex SHA-256 prefix over the
// canonical JSON representation of a ResourceClaimTemplateSpec.
func ComputeSpecHash(spec resourcev1.ResourceClaimTemplateSpec) (string, error) {
	data, err := json.Marshal(spec)
	if err != nil {
		return "", fmt.Errorf("marshal ResourceClaimTemplateSpec: %w", err)
	}

	sum := sha256.Sum256(data)

	return hex.EncodeToString(sum[:])[:specHashPrefixHexLength], nil
}

// BuildGPUTemplate constructs an immutable, controller-owned ResourceClaimTemplate
// named "<ownerName>-gpu-<hash8>".
func BuildGPUTemplate(
	namespace string,
	ownerName string,
	ownerRef metav1.OwnerReference,
	req GPURequest,
	labels map[string]string,
) (*resourcev1.ResourceClaimTemplate, error) {
	className := strings.TrimSpace(req.DeviceClassName)
	if className == "" {
		return nil, errors.New("DRA GPU deviceClassName must not be empty")
	}

	if req.Count <= 0 {
		return nil, fmt.Errorf("DRA GPU count must be positive, got %d", req.Count)
	}

	var capacity *resourcev1.CapacityRequirements

	capReqs := make(map[resourcev1.QualifiedName]resource.Quantity)

	if req.Memory != nil && !req.Memory.IsZero() {
		memKey := strings.TrimSpace(req.MemoryCapacityKey)
		if memKey == "" {
			memKey = defaultMemoryCapacityKey
		}

		capReqs[resourcev1.QualifiedName(memKey)] = req.Memory.DeepCopy()
	}

	if req.Cores > 0 {
		coresKey := strings.TrimSpace(req.CoresCapacityKey)
		if coresKey == "" {
			coresKey = defaultCoresCapacityKey
		}

		capReqs[resourcev1.QualifiedName(coresKey)] = *resource.NewQuantity(req.Cores, resource.DecimalSI)
	}

	if len(capReqs) > 0 {
		capacity = &resourcev1.CapacityRequirements{
			Requests: capReqs,
		}
	}

	templateSpec := resourcev1.ResourceClaimTemplateSpec{
		Spec: resourcev1.ResourceClaimSpec{
			Devices: resourcev1.DeviceClaim{
				Requests: []resourcev1.DeviceRequest{
					{
						Name: defaultDeviceRequestName,
						Exactly: &resourcev1.ExactDeviceRequest{
							DeviceClassName: className,
							AllocationMode:  resourcev1.DeviceAllocationModeExactCount,
							Count:           req.Count,
							Capacity:        capacity,
						},
					},
				},
			},
		},
	}

	hash, err := ComputeSpecHash(templateSpec)
	if err != nil {
		return nil, err
	}

	var copiedLabels map[string]string
	if len(labels) > 0 {
		copiedLabels = make(map[string]string, len(labels))
		maps.Copy(copiedLabels, labels)
	}

	return &resourcev1.ResourceClaimTemplate{
		Name:            fmt.Sprintf("%s-gpu-%s", ownerName, hash),
		Namespace:       namespace,
		Labels:          copiedLabels,
		OwnerReferences: []metav1.OwnerReference{ownerRef},
		Spec:            templateSpec,
	}, nil
}

// MergePodClaims merges an optional synthesized GPU PodResourceClaim with
// user-provided PodResourceClaims. Returns an error on empty/duplicate names
// or if a user claim collides with ReservedWorkspaceGPUClaimName when a
// synthesized claim is present.
func MergePodClaims(
	synthesized *corev1.PodResourceClaim,
	userClaims []corev1.PodResourceClaim,
) ([]corev1.PodResourceClaim, error) {
	if synthesized == nil && len(userClaims) == 0 {
		return nil, nil
	}

	seen := make(map[string]struct{}, len(userClaims)+1)
	merged := make([]corev1.PodResourceClaim, 0, len(userClaims)+1)

	if synthesized != nil {
		name := strings.TrimSpace(synthesized.Name)
		if name == "" {
			return nil, errors.New("synthesized PodResourceClaim name must not be empty")
		}

		seen[name] = struct{}{}

		merged = append(merged, *synthesized.DeepCopy())
	}

	for _, claim := range userClaims {
		name := strings.TrimSpace(claim.Name)
		if name == "" {
			return nil, errors.New("PodResourceClaim name must not be empty")
		}

		if _, exists := seen[name]; exists {
			if synthesized != nil && name == synthesized.Name {
				return nil, fmt.Errorf("resourceClaim name %q is reserved for Workspace spec.gpu", name)
			}

			return nil, fmt.Errorf("duplicate resourceClaim name %q", name)
		}

		seen[name] = struct{}{}

		merged = append(merged, *claim.DeepCopy())
	}

	return merged, nil
}

// BuildContainerClaims converts PodResourceClaims into container-level
// corev1.ResourceClaim references in deterministic order.
func BuildContainerClaims(podClaims []corev1.PodResourceClaim) []corev1.ResourceClaim {
	if len(podClaims) == 0 {
		return nil
	}

	out := make([]corev1.ResourceClaim, 0, len(podClaims))
	for _, claim := range podClaims {
		out = append(out, corev1.ResourceClaim{
			Name: claim.Name,
		})
	}

	return out
}

// ComputePodClaimsHash returns a deterministic digest over PodResourceClaims
// for inclusion in Pod topology hashes. Returns "" when podClaims is empty.
func ComputePodClaimsHash(podClaims []corev1.PodResourceClaim) (string, error) {
	if len(podClaims) == 0 {
		return "", nil
	}

	sorted := make([]corev1.PodResourceClaim, len(podClaims))
	copy(sorted, podClaims)
	slices.SortFunc(sorted, func(a, b corev1.PodResourceClaim) int {
		return strings.Compare(a.Name, b.Name)
	})

	data, err := json.Marshal(sorted)
	if err != nil {
		return "", fmt.Errorf("marshal PodResourceClaims: %w", err)
	}

	sum := sha256.Sum256(data)

	return hex.EncodeToString(sum[:]), nil
}

// ListStaleTemplates returns owned templates whose name differs from activeName
// so the controller can garbage-collect superseded immutable templates after
// Pod rollover.
func ListStaleTemplates(
	owned []resourcev1.ResourceClaimTemplate,
	activeName string,
) []resourcev1.ResourceClaimTemplate {
	if len(owned) == 0 {
		return nil
	}

	var stale []resourcev1.ResourceClaimTemplate

	for i := range owned {
		if owned[i].Name != activeName {
			stale = append(stale, owned[i])
		}
	}

	return stale
}
