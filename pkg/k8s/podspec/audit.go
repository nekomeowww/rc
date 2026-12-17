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

package podspec

import (
	"slices"

	corev1 "k8s.io/api/core/v1"
)

// HostPathAudit describes one HostPath volume declared on a PodSpec and which
// containers mount it.
type HostPathAudit struct {
	VolumeName string
	Path       string
	Type       corev1.HostPathType
	Containers []string
}

// AuditSummary reports security-sensitive attributes of a compiled PodSpec.
type AuditSummary struct {
	// PrivilegedContainers lists init and main container names with
	// SecurityContext.Privileged == true.
	PrivilegedContainers []string
	// HostPaths lists every HostPath volume and the containers that mount it.
	HostPaths []HostPathAudit
	// SecretMounts maps container name to the sorted, deduplicated Secret names
	// mounted into that container (via Secret or Projected volumes).
	SecretMounts map[string][]string
}

// Audit inspects podSpec and returns a summary of privileged containers,
// HostPath volumes, and per-container Secret volume mounts.
func Audit(podSpec corev1.PodSpec) AuditSummary {
	summary := AuditSummary{
		SecretMounts: make(map[string][]string),
	}

	hostPathVolumes, secretVolumes := indexAuditVolumes(podSpec.Volumes)

	allContainers := make([]corev1.Container, 0, len(podSpec.InitContainers)+len(podSpec.Containers))
	allContainers = append(allContainers, podSpec.InitContainers...)
	allContainers = append(allContainers, podSpec.Containers...)

	for _, container := range allContainers {
		auditContainer(container, hostPathVolumes, secretVolumes, &summary)
	}

	for _, vol := range podSpec.Volumes {
		if hp, ok := hostPathVolumes[vol.Name]; ok {
			summary.HostPaths = append(summary.HostPaths, *hp)
		}
	}

	return summary
}

func indexAuditVolumes(volumes []corev1.Volume) (map[string]*HostPathAudit, map[string][]string) {
	hostPathVolumes := make(map[string]*HostPathAudit)
	secretVolumes := make(map[string][]string)

	for _, vol := range volumes {
		if vol.HostPath != nil {
			var hpType corev1.HostPathType
			if vol.HostPath.Type != nil {
				hpType = *vol.HostPath.Type
			}

			hostPathVolumes[vol.Name] = &HostPathAudit{
				VolumeName: vol.Name,
				Path:       vol.HostPath.Path,
				Type:       hpType,
			}
		}

		if vol.Secret != nil && vol.Secret.SecretName != "" {
			secretVolumes[vol.Name] = append(secretVolumes[vol.Name], vol.Secret.SecretName)
		}

		if vol.Projected != nil {
			for _, src := range vol.Projected.Sources {
				if src.Secret != nil && src.Secret.Name != "" {
					secretVolumes[vol.Name] = append(secretVolumes[vol.Name], src.Secret.Name)
				}
			}
		}
	}

	return hostPathVolumes, secretVolumes
}

func auditContainer(
	container corev1.Container,
	hostPathVolumes map[string]*HostPathAudit,
	secretVolumes map[string][]string,
	summary *AuditSummary,
) {
	if container.SecurityContext != nil && container.SecurityContext.Privileged != nil && *container.SecurityContext.Privileged {
		summary.PrivilegedContainers = append(summary.PrivilegedContainers, container.Name)
	}

	var secrets []string

	for _, mount := range container.VolumeMounts {
		if hp, ok := hostPathVolumes[mount.Name]; ok {
			if !slices.Contains(hp.Containers, container.Name) {
				hp.Containers = append(hp.Containers, container.Name)
			}
		}

		for _, name := range secretVolumes[mount.Name] {
			if !slices.Contains(secrets, name) {
				secrets = append(secrets, name)
			}
		}
	}

	if len(secrets) > 0 {
		slices.Sort(secrets)
		summary.SecretMounts[container.Name] = secrets
	}
}
