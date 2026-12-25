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
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/dataplane"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/docker"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/gpu"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// renderedFeatures is the result of every Feature renderer of one Pod: the
// one Pod Manifest that every rc-kube container of the Pod receives, and the
// Pod changes of each Feature.
type renderedFeatures struct {
	manifest *podmanifest.Manifest
	// encoded is the --manifest argument of manifest.
	encoded   string
	dataPlane dataplane.Patch
	docker    docker.Patch
}

// manifestArgs returns the leading rc-kube run arguments of container: the
// container name and the Pod Manifest.
func (r renderedFeatures) manifestArgs(container string) []string {
	return []string{
		"--" + podmanifest.ContainerFlag + "=" + container,
		"--" + podmanifest.ManifestFlag + "=" + r.encoded,
	}
}

// renderFeatures runs the renderer of each enabled Feature of intent and
// encodes the Pod Manifest. Every enabled Feature needs the Pod intent of its
// renderer, and a Pod intent without its enabled Feature is an error, so
// manifest entries and status.runtime.features match one to one.
func (runtime Runtime) renderFeatures(intent WorkspacePodIntent) (renderedFeatures, error) {
	manifest := &podmanifest.Manifest{
		APIVersion:  podmanifest.APIVersion,
		Fingerprint: intent.RuntimeFingerprint,
	}
	rendered := renderedFeatures{manifest: manifest}

	unknown := lo.Reject(intent.Features, func(feature runtimedef.EnabledFeature, _ int) bool {
		return slices.Contains([]runtimedef.Feature{
			runtimedef.FeatureDataPlane,
			runtimedef.FeatureDocker,
			runtimedef.FeatureGPU,
		}, feature.Name)
	})
	if len(unknown) > 0 {
		return renderedFeatures{}, fmt.Errorf("render Pod Features: no renderer for Feature %q", unknown[0].Name)
	}

	dataPlaneFeature, hasDataPlane := findFeature(intent.Features, runtimedef.FeatureDataPlane)

	var err error

	switch {
	case intent.DataPlane != nil && intent.DataPlane.Insecure:
		if hasDataPlane {
			return renderedFeatures{}, errors.New("render Pod Features: an insecure Data Plane must not have a dataPlane Feature")
		}

		rendered.dataPlane, manifest.DataPlane, manifest.Development = dataplane.RenderInsecure(*intent.DataPlane)
	case intent.DataPlane != nil && hasDataPlane:
		rendered.dataPlane, manifest.DataPlane, err = dataplane.Render(dataPlaneFeature, *intent.DataPlane)
		if err != nil {
			return renderedFeatures{}, err
		}
	case intent.DataPlane != nil:
		return renderedFeatures{}, fmt.Errorf("render Pod Features: the Data Plane needs an enabled %s Feature, which a %s runtime does not resolve", runtimedef.FeatureDataPlane, runtime.os)
	case hasDataPlane:
		return renderedFeatures{}, fmt.Errorf("render Pod Features: the %s Feature has no Data Plane config", runtimedef.FeatureDataPlane)
	}

	dockerFeature, hasDocker := findFeature(intent.Features, runtimedef.FeatureDocker)
	if hasDocker != (intent.Docker != nil) {
		return renderedFeatures{}, fmt.Errorf("render Pod Features: the %s Feature and the Docker sidecar config must come together", runtimedef.FeatureDocker)
	}

	if hasDocker {
		dockerIntent := docker.Intent{
			Lazy:           intent.Docker.Lazy,
			RegistryMirror: intent.Docker.RegistryMirror,
			Group:          AgentUserID,
		}
		if intent.Docker.usesBlockVolume() {
			dockerIntent.DataRoot = dockerBlockDataRoot
		}

		rendered.docker, manifest.Docker, err = docker.Render(dockerFeature, dockerIntent)
		if err != nil {
			return renderedFeatures{}, err
		}
	}

	if gpuFeature, ok := findFeature(intent.Features, runtimedef.FeatureGPU); ok {
		// NOTICE: the renderer attaches ContainerResourceClaims to the
		// Docker sidecar as well as to the runtime container, so a GPU DRA
		// claim reaches dockerd.
		manifest.GPU, err = gpu.Render(gpuFeature, gpu.Intent{DockerClaim: intent.GPUClaim && hasDocker})
		if err != nil {
			return renderedFeatures{}, err
		}
	}

	rendered.encoded, err = podmanifest.Encode(manifest)
	if err != nil {
		return renderedFeatures{}, fmt.Errorf("render the Pod Manifest: %w", err)
	}

	return rendered, nil
}

// emptyManifestArgs returns the rc-kube run arguments of a runtime container
// whose Pod has no Features and no Resolved Runtime, such as an environment
// editor.
func emptyManifestArgs() ([]string, error) {
	rendered := renderedFeatures{manifest: &podmanifest.Manifest{APIVersion: podmanifest.APIVersion}}

	encoded, err := podmanifest.Encode(rendered.manifest)
	if err != nil {
		return nil, fmt.Errorf("render the Pod Manifest: %w", err)
	}

	rendered.encoded = encoded

	return rendered.manifestArgs(runtimeContainerName), nil
}

func findFeature(features []runtimedef.EnabledFeature, name runtimedef.Feature) (runtimedef.EnabledFeature, bool) {
	return lo.Find(features, func(feature runtimedef.EnabledFeature) bool { return feature.Name == name })
}

// DecodeManifest returns the Pod Manifest that the container named container
// of pod runs with, from its --manifest argument. It fails when the container
// is missing or has no manifest, as a Pod rendered before the manager
// rendered one.
func DecodeManifest(pod *corev1.Pod, container string) (*podmanifest.Manifest, error) {
	all := slices.Concat(pod.Spec.InitContainers, pod.Spec.Containers)

	found, ok := lo.Find(all, func(c corev1.Container) bool { return c.Name == container })
	if !ok {
		return nil, fmt.Errorf("pod %s has no %s container", pod.Name, container)
	}

	prefix := "--" + podmanifest.ManifestFlag + "="

	for _, arg := range slices.Concat(found.Command, found.Args) {
		if arg == "--" {
			break
		}

		encoded, ok := strings.CutPrefix(arg, prefix)
		if ok {
			return podmanifest.Decode(encoded)
		}
	}

	return nil, fmt.Errorf("container %s of pod %s has no %s argument", container, pod.Name, prefix)
}
