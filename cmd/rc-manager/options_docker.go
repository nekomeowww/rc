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

package main

import (
	"fmt"
	"strings"

	"github.com/spf13/pflag"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/yaml"

	workspacescontroller "github.com/nekomeowww/rc/internal/controllers/workspaces"
)

// DockerOptions configures on-demand DinD sidecar support for Workspaces.
type DockerOptions struct {
	RuntimeClass              string
	AllowUnsafeDefaultRuntime bool
	DinDImage                 string
	NodeSelector              string
	Tolerations               string
	StorageClass              string
	StorageVolumeMode         string
	DefaultStorage            string
	RegistryMirror            string
	Lazy                      bool
}

// AddFlags binds the --docker-* flags onto fs.
func (o *DockerOptions) AddFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.RuntimeClass, "docker-runtime-class", "",
		"VM-isolated RuntimeClass forced onto Workspaces with spec.docker.enabled=true "+
			"(for example kata-runtime). Empty disables spec.docker unless "+
			"--docker-allow-unsafe-default-runtime is set.")
	fs.BoolVar(&o.AllowUnsafeDefaultRuntime, "docker-allow-unsafe-default-runtime", false,
		"Allow spec.docker without a VM RuntimeClass. Intended only for local development clusters such as kind.")
	fs.StringVar(&o.DinDImage, "docker-dind-image", workspacescontroller.DefaultDockerDinDImage,
		"Docker-in-Docker sidecar image for Workspaces that enable spec.docker.")
	fs.StringVar(&o.NodeSelector, "docker-node-selector", "",
		"Node selector for Workspaces that enable spec.docker, as key=value pairs separated by commas.")
	fs.StringVar(&o.Tolerations, "docker-tolerations", "",
		"Tolerations for Workspaces that enable spec.docker, as a JSON or YAML list of Kubernetes tolerations.")
	fs.StringVar(&o.StorageClass, "docker-storage-class", "",
		"StorageClass for /var/lib/docker volumes (used for ephemeral Generic Ephemeral Volumes "+
			"and as default for spec.docker.volume). Empty falls back to guest tmpfs for ephemeral storage.")
	fs.StringVar(&o.StorageVolumeMode, "docker-storage-volume-mode", workspacescontroller.DockerStorageVolumeModeFilesystem,
		"VolumeMode for ephemeral /var/lib/docker Generic Ephemeral Volumes: 'filesystem' or 'block' (recommended for Kata overlay2).")
	fs.StringVar(&o.DefaultStorage, "docker-default-storage", workspacescontroller.DefaultDockerStorageSize,
		"Default /var/lib/docker storage size when spec.docker.volume is omitted or has no size.")
	fs.StringVar(&o.RegistryMirror, "docker-registry-mirror", "",
		"Optional registry mirror URL passed to dockerd as --registry-mirror.")
	fs.BoolVar(&o.Lazy, "docker-lazy", false,
		"Socket-activate dockerd on first client connection using rc-kube docker-lazy.")
}

// Build validates the Docker flags and returns a DockerConfig.
func (o *DockerOptions) Build() (workspacescontroller.DockerConfig, error) {
	selector, err := labels.ConvertSelectorToLabelsMap(o.NodeSelector)
	if err != nil {
		return workspacescontroller.DockerConfig{}, fmt.Errorf("--docker-node-selector: %w", err)
	}

	var parsedTolerations []corev1.Toleration
	if strings.TrimSpace(o.Tolerations) != "" {
		err := yaml.UnmarshalStrict([]byte(o.Tolerations), &parsedTolerations)
		if err != nil {
			return workspacescontroller.DockerConfig{}, fmt.Errorf("--docker-tolerations: %w", err)
		}
	}

	var parsedStorage resource.Quantity
	if strings.TrimSpace(o.DefaultStorage) != "" {
		parsedStorage, err = resource.ParseQuantity(o.DefaultStorage)
		if err != nil {
			return workspacescontroller.DockerConfig{}, fmt.Errorf("--docker-default-storage: %w", err)
		}
	}

	volumeMode := strings.ToLower(strings.TrimSpace(o.StorageVolumeMode))
	if volumeMode == "" {
		volumeMode = workspacescontroller.DockerStorageVolumeModeFilesystem
	}

	if volumeMode != workspacescontroller.DockerStorageVolumeModeFilesystem && volumeMode != workspacescontroller.DockerStorageVolumeModeBlock {
		return workspacescontroller.DockerConfig{}, fmt.Errorf("--docker-storage-volume-mode: unsupported mode %q (want %q or %q)",
			o.StorageVolumeMode,
			workspacescontroller.DockerStorageVolumeModeFilesystem,
			workspacescontroller.DockerStorageVolumeModeBlock,
		)
	}

	return workspacescontroller.DockerConfig{
		RuntimeClass:              o.RuntimeClass,
		AllowUnsafeDefaultRuntime: o.AllowUnsafeDefaultRuntime,
		DinDImage:                 o.DinDImage,
		NodeSelector:              selector,
		Tolerations:               parsedTolerations,
		StorageClass:              o.StorageClass,
		StorageVolumeMode:         volumeMode,
		DefaultStorage:            parsedStorage,
		RegistryMirror:            o.RegistryMirror,
		Lazy:                      o.Lazy,
	}, nil
}
