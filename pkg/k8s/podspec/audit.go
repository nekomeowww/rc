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
	"fmt"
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
	// PermissionIssues lists volume/securityContext permission anti-patterns
	// detected in the PodSpec: world-readable Secret/PodCertificate volumes,
	// non-root Pods mounting restricted Secrets or writable PVCs without
	// FSGroup, or PersistentVolumeClaimVolumeSource.ReadOnly == true.
	PermissionIssues []string
}

// Audit inspects podSpec and returns a summary of privileged containers,
// HostPath volumes, per-container Secret volume mounts, and volume permission
// issues.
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

	summary.PermissionIssues = auditPermissions(podSpec, allContainers)

	return summary
}

func auditPermissions(podSpec corev1.PodSpec, containers []corev1.Container) []string {
	var issues []string

	hasFSGroup := podSpec.SecurityContext != nil && podSpec.SecurityContext.FSGroup != nil
	nonRootPod := isNonRootPod(podSpec, containers)

	writablePVCs := make(map[string]bool)
	for _, c := range containers {
		for _, m := range c.VolumeMounts {
			if !m.ReadOnly {
				writablePVCs[m.Name] = true
			}
		}
	}

	for _, vol := range podSpec.Volumes {
		if vol.Secret != nil {
			issues = append(issues, auditSensitiveMode(vol.Name, vol.Secret.DefaultMode, nonRootPod, hasFSGroup)...)
		}

		if vol.Projected != nil && projectedContainsSensitive(vol.Projected) {
			issues = append(issues, auditSensitiveMode(vol.Name, vol.Projected.DefaultMode, nonRootPod, hasFSGroup)...)
		}

		if vol.PersistentVolumeClaim != nil {
			if vol.PersistentVolumeClaim.ReadOnly {
				issues = append(issues, fmt.Sprintf("volume %q sets PersistentVolumeClaim.ReadOnly=true; enforce read-only on VolumeMount instead", vol.Name))
			}

			if nonRootPod && !hasFSGroup && writablePVCs[vol.Name] {
				issues = append(issues, fmt.Sprintf("volume %q mounts writable PVC into non-root Pod without PodSecurityContext.FSGroup", vol.Name))
			}
		}
	}

	return issues
}

func projectedContainsSensitive(projected *corev1.ProjectedVolumeSource) bool {
	for _, src := range projected.Sources {
		if src.Secret != nil || src.PodCertificate != nil {
			return true
		}
	}

	return false
}

func auditSensitiveMode(volumeName string, defaultMode *int32, nonRootPod, hasFSGroup bool) []string {
	var issues []string

	if defaultMode == nil {
		issues = append(issues, fmt.Sprintf("volume %q omits DefaultMode (defaults to world-readable 0644)", volumeName))
		return issues
	}

	mode := *defaultMode
	if mode&0o007 != 0 {
		issues = append(issues, fmt.Sprintf("volume %q has world-accessible DefaultMode %04o", volumeName, mode))
	}

	if nonRootPod && !hasFSGroup && mode&0o004 == 0 {
		issues = append(issues, fmt.Sprintf("volume %q uses restricted DefaultMode %04o in non-root Pod without PodSecurityContext.FSGroup", volumeName, mode))
	}

	return issues
}

func isNonRootPod(podSpec corev1.PodSpec, containers []corev1.Container) bool {
	if podSpec.SecurityContext != nil {
		if podSpec.SecurityContext.RunAsNonRoot != nil && *podSpec.SecurityContext.RunAsNonRoot {
			return true
		}

		if podSpec.SecurityContext.RunAsUser != nil && *podSpec.SecurityContext.RunAsUser > 0 {
			return true
		}
	}

	for _, c := range containers {
		if c.SecurityContext != nil {
			if c.SecurityContext.RunAsNonRoot != nil && *c.SecurityContext.RunAsNonRoot {
				return true
			}

			if c.SecurityContext.RunAsUser != nil && *c.SecurityContext.RunAsUser > 0 {
				return true
			}
		}
	}

	return false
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
