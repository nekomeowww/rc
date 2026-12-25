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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/dataplane"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// runtimeManifestArgs returns the leading rc-kube run arguments of a runtime
// container whose Pod has no Features and no Resolved Runtime.
func runtimeManifestArgs(t *testing.T) []string {
	t.Helper()

	args, err := emptyManifestArgs()
	require.NoError(t, err)

	return args.Strings()
}

// featureIntent returns a Linux Workspace Pod intent that enables features
// with the config each one needs.
func featureIntent(features []runtimedef.EnabledFeature) WorkspacePodIntent {
	intent := WorkspacePodIntent{
		Metadata:           metav1.ObjectMeta{Name: "features", Namespace: "team-a"},
		Image:              testDataPlaneRunnerImage,
		HomeClaim:          "features-home",
		RCKubeImage:        testDataPlaneRCKubeImage,
		Features:           features,
		RuntimeFingerprint: "3f2a9c",
	}

	for _, feature := range features {
		switch feature.Name {
		case runtimedef.FeatureDataPlane:
			intent.DataPlane = &dataplane.Intent{
				GatewaySPIFFEID:      "spiffe://example.com/ns/rc-system/sa/rc-gateway",
				PodCertificateSigner: "example.com/signer",
			}
		case runtimedef.FeatureDocker:
			intent.Docker = &WorkspaceDockerPodConfig{Image: testDinD28Image}
		case runtimedef.FeatureGPU:
			intent.GPUClaim = true
		}
	}

	return intent
}

// TestRenderFeatures checks section 7 of the Pod Modules design over every
// mode of every Feature, alone and together: each enabled Feature has exactly
// one manifest entry in its mode, no entry exists without an enabled
// Feature, and every rc-kube container of the Pod gets the same manifest.
func TestRenderFeatures(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	modes := map[runtimedef.Feature][]string{
		runtimedef.FeatureDataPlane: {
			"",
			string(runtimedef.SPIFFEModeCSI),
			string(runtimedef.SPIFFEModePodCertificate),
		},
		runtimedef.FeatureDocker: {
			"",
			string(runtimedef.DockerModeUnprivileged),
			string(runtimedef.DockerModePrivileged),
			string(runtimedef.DockerModeUnsafePrivileged),
		},
		runtimedef.FeatureGPU: {
			"",
			string(runtimedef.GPUModeHostDevice),
			string(runtimedef.GPUModeNVProxy),
			string(runtimedef.GPUModeVFIO),
		},
	}

	// The empty mode leaves the Feature out. Features are sorted by name, as
	// the resolver sorts them.
	for _, dataPlaneMode := range modes[runtimedef.FeatureDataPlane] {
		for _, dockerMode := range modes[runtimedef.FeatureDocker] {
			for _, gpuMode := range modes[runtimedef.FeatureGPU] {
				var features []runtimedef.EnabledFeature

				for _, enabled := range []runtimedef.EnabledFeature{
					{Name: runtimedef.FeatureDataPlane, Mode: dataPlaneMode},
					{Name: runtimedef.FeatureDocker, Mode: dockerMode},
					{Name: runtimedef.FeatureGPU, Mode: gpuMode},
				} {
					if enabled.Mode != "" {
						features = append(features, enabled)
					}
				}

				name := fmt.Sprintf("dataPlane=%q docker=%q gpu=%q", dataPlaneMode, dockerMode, gpuMode)

				t.Run(name, func(t *testing.T) {
					t.Parallel()

					pod, err := runtime.WorkspacePod(featureIntent(features))
					require.NoError(t, err)

					manifest, err := DecodeManifest(pod, runtimeContainerName)
					require.NoError(t, err)
					assert.Equal(t, "3f2a9c", manifest.Fingerprint)
					assert.Equal(t, features, manifest.EnabledFeatures(), "manifest entries and enabled Features must match one to one")

					if dockerMode == "" {
						return
					}

					sidecarManifest, err := DecodeManifest(pod, DockerContainerName)
					require.NoError(t, err)
					assert.Equal(t, manifest, sidecarManifest, "every rc-kube container gets the same Pod Manifest")
					assert.Equal(t, gpuMode == string(runtimedef.GPUModeHostDevice) || gpuMode == string(runtimedef.GPUModeNVProxy),
						manifest.GPU != nil && manifest.GPU.DockerCDI, "only a DRA GPU with NVIDIA device nodes asks the sidecar for a CDI spec")
				})
			}
		}
	}
}

func TestRenderFeaturesRejects(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	t.Run("rejects a Feature without a renderer", func(t *testing.T) {
		t.Parallel()

		_, err := runtime.WorkspacePod(featureIntent([]runtimedef.EnabledFeature{{Name: "lxcfs", Mode: "Enabled"}}))
		require.ErrorContains(t, err, `no renderer for Feature "lxcfs"`)
	})

	t.Run("rejects a mode the renderer does not know", func(t *testing.T) {
		t.Parallel()

		_, err := runtime.WorkspacePod(featureIntent([]runtimedef.EnabledFeature{{Name: runtimedef.FeatureGPU, Mode: string(runtimedef.GPUModeDisabled)}}))
		require.ErrorContains(t, err, `unsupported GPU mode "Disabled"`)
	})

	t.Run("rejects a Data Plane on a runtime without Features", func(t *testing.T) {
		t.Parallel()

		windows, err := Resolve(Target{OS: corev1.Windows})
		require.NoError(t, err)

		_, err = windows.WorkspacePod(WorkspacePodIntent{
			Metadata:  metav1.ObjectMeta{Name: "windows"},
			Image:     testWindowsImage,
			HomeClaim: "windows-home",
			DataPlane: &dataplane.Intent{GatewaySPIFFEID: "spiffe://example.com/gateway"},
		})
		require.ErrorContains(t, err, "the Data Plane needs an enabled dataPlane Feature, which a windows runtime does not resolve")
	})
}

func TestDecodeManifest(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	pod, err := runtime.WorkspacePod(featureIntent(nil))
	require.NoError(t, err)

	t.Run("decodes the manifest of the runtime container", func(t *testing.T) {
		t.Parallel()

		manifest, err := DecodeManifest(pod, runtimeContainerName)
		require.NoError(t, err)
		assert.Equal(t, &podmanifest.Manifest{
			APIVersion:  podmanifest.APIVersion,
			Fingerprint: "3f2a9c",
		}, manifest)
	})

	t.Run("fails for a missing container", func(t *testing.T) {
		t.Parallel()

		_, err := DecodeManifest(pod, DockerContainerName)
		require.ErrorContains(t, err, "has no docker container")
	})

	t.Run("fails for a container without a manifest", func(t *testing.T) {
		t.Parallel()

		legacy := pod.DeepCopy()
		legacy.Spec.Containers[0].Args = nil

		_, err := DecodeManifest(legacy, runtimeContainerName)
		require.ErrorContains(t, err, "has no --manifest argument")
	})
}
