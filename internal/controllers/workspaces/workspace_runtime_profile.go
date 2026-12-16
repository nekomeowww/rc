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

package workspaces

import (
	"fmt"
	"strings"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
)

const reasonIncompatibleRuntimeCapabilities = "IncompatibleRuntimeCapabilities"

func derefString(p *string) string {
	if p == nil {
		return ""
	}

	return *p
}

func effectiveWorkspaceRuntimeClassName(workspace *workspacesv1alpha1.Workspace, mgrCfg reconciledManagerConfig) string {
	if workspace.Spec.RuntimeClassName != nil && strings.TrimSpace(*workspace.Spec.RuntimeClassName) != "" {
		return strings.TrimSpace(*workspace.Spec.RuntimeClassName)
	}

	if strings.TrimSpace(mgrCfg.defaultRuntimeClassName) != "" {
		return strings.TrimSpace(mgrCfg.defaultRuntimeClassName)
	}

	if workspaceDockerEnabled(workspace, mgrCfg.docker) && strings.TrimSpace(mgrCfg.docker.RuntimeClass) != "" {
		return strings.TrimSpace(mgrCfg.docker.RuntimeClass)
	}

	return ""
}

func resolveWorkspaceRuntimeProfile(workspace *workspacesv1alpha1.Workspace, mgrCfg reconciledManagerConfig) (string, managerconfig.RuntimeProfile) {
	rcName := effectiveWorkspaceRuntimeClassName(workspace, mgrCfg)

	return rcName, managerconfig.ResolveRuntimeProfile(rcName, mgrCfg.runtimeProfiles)
}

func validateWorkspaceRuntimeCapabilities(
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	mgrCfg reconciledManagerConfig,
	rcName string,
	profile managerconfig.RuntimeProfile,
) (string, string) {
	if resolved.runtime.OS() != corev1.Linux {
		return "", ""
	}

	dockerEnabled := workspaceDockerEnabled(workspace, mgrCfg.docker)
	if dockerEnabled {
		switch profile.DinD {
		case managerconfig.RuntimeDinDModeNone:
			return reasonIncompatibleRuntimeCapabilities, fmt.Sprintf(
				"RuntimeClass %q does not support Docker-in-Docker",
				rcName,
			)
		case managerconfig.RuntimeDinDModeUnsafePrivileged:
			if !mgrCfg.docker.AllowUnsafeDefaultRuntime {
				return reasonIncompatibleRuntimeCapabilities, fmt.Sprintf(
					"RuntimeClass %q requires docker.allowUnsafeDefaultRuntime=true for Docker-in-Docker",
					rcName,
				)
			}
		case managerconfig.RuntimeDinDModeUnprivileged, managerconfig.RuntimeDinDModePrivileged:
		}

		if mgrCfg.docker.UseBlockVolume() && !profile.BlockVolumes {
			return reasonIncompatibleRuntimeCapabilities, fmt.Sprintf(
				"RuntimeClass %q does not support raw Block Docker volumes; use storageVolumeMode=filesystem",
				rcName,
			)
		}
	}

	homeVolumeMode := resolveHomeVolumeMode(&resolved.storage, mgrCfg.homeVolumeMode)
	if homeVolumeMode == corev1.PersistentVolumeBlock && !profile.BlockVolumes {
		return reasonIncompatibleRuntimeCapabilities, fmt.Sprintf(
			"RuntimeClass %q does not support volumeMode=Block home PVCs; use Filesystem",
			rcName,
		)
	}

	if reason, msg := validateGPURuntimeCompatibility(workspace, mgrCfg, rcName, profile); reason != "" {
		return reason, msg
	}

	if workspace.Spec.DataPlane != nil && workspace.Spec.DataPlane.Enabled {
		if profile.SPIFFETransport == managerconfig.RuntimeSPIFFETransportPCROnly &&
			strings.TrimSpace(mgrCfg.dataPlanePodCertificateSigner) == "" {
			return reasonIncompatibleRuntimeCapabilities, fmt.Sprintf(
				"RuntimeClass %q requires dataPlane.podCertificateSigner for SPIFFE Data Plane mTLS",
				rcName,
			)
		}
	}

	if !profile.LXCFS {
		resolved.lxcfsDir = ""
	}

	if profile.HostUsers != nil {
		resolved.hostUsers = lo.ToPtr(*profile.HostUsers)
	}

	return "", ""
}

func validateGPURuntimeCompatibility(
	workspace *workspacesv1alpha1.Workspace,
	mgrCfg reconciledManagerConfig,
	rcName string,
	profile managerconfig.RuntimeProfile,
) (string, string) {
	if workspace.Spec.GPU == nil || workspace.Spec.GPU.Count <= 0 {
		return "", ""
	}

	if profile.GPU == managerconfig.RuntimeGPUModeNone {
		return reasonIncompatibleRuntimeCapabilities, fmt.Sprintf(
			"RuntimeClass %q does not support GPU allocation",
			rcName,
		)
	}

	if mgrCfg.gpuMode != managerconfig.GPUModeDRA {
		return "", ""
	}

	driverType := managerconfig.DRADriverTypeHostDevice
	if mgrCfg.gpuDRA != nil && strings.TrimSpace(mgrCfg.gpuDRA.DriverType) != "" {
		driverType = strings.TrimSpace(mgrCfg.gpuDRA.DriverType)
	}

	if driverType == managerconfig.DRADriverTypeHostDevice && profile.GPU == managerconfig.RuntimeGPUModeVFIO {
		return reasonIncompatibleRuntimeCapabilities, fmt.Sprintf(
			"RuntimeClass %q requires VFIO GPU passthrough, incompatible with host-device DRA driver",
			rcName,
		)
	}

	if driverType == managerconfig.DRADriverTypeVFIO && profile.GPU != managerconfig.RuntimeGPUModeVFIO {
		return reasonIncompatibleRuntimeCapabilities, fmt.Sprintf(
			"RuntimeClass %q does not support VFIO DRA GPU passthrough",
			rcName,
		)
	}

	return "", ""
}
