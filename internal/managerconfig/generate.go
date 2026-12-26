//go:build ignore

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
	"log"

	"github.com/nekomeowww/rc/pkg/cfval/cfvalgen"
)

const (
	devices    = "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1."
	workspaces = "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1."
	configs    = "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1."
)

func main() {
	deviceRequest := cfvalgen.Projection{
		Name: "projectDeviceRequest",
		From: devices + "DeviceSpec",
		To:   devices + "DeviceRuntimeDefaults",
		Fields: []cfvalgen.Mapping{
			{To: "RuntimeClassName"},
			{To: "GPU"},
			{To: "IdleTimeout"},
			{To: "StorageSize", From: "Storage.Size"},
			{To: "StorageClassName", From: "Storage.StorageClassName"},
			{To: "VolumeMode", From: "Storage.VolumeMode"},
		},
	}
	var names []string
	for _, m := range deviceRequest.Fields {
		names = append(names, m.To)
	}
	err := cfvalgen.Write(cfvalgen.Config{
		Type:                "ManagerConfig",
		EmptyStringsInherit: true,
		Fields: []cfvalgen.Selection{
			{Name: "deviceFields", Type: deviceRequest.To, Fields: names},
		},
		Projects: []cfvalgen.Projection{
			deviceRequest,
			{
				Name: "projectDevicePool",
				From: devices + "DeviceWarmPoolSpec",
				To:   devices + "DeviceSpec",
				Fields: []cfvalgen.Mapping{
					{To: "Image"},
					{To: "RuntimeClassName"},
					{To: "DriverOverride"},
					{To: "Resources"},
					{To: "GPU"},
					{To: "Storage"},
					{To: "Pod"},
					{To: "ServiceAccountName"},
					{To: "ImagePullSecrets"},
				},
			},
			{
				Name: "projectWorkspace",
				From: workspaces + "WorkspaceSpec",
				To:   "homeTarget",
				Fields: []cfvalgen.Mapping{
					{To: "runtimeClass", From: "RuntimeClassName"},
					{To: "image", From: "Image"},
					{To: "docker", From: "Docker"},
					{To: "storage", From: "Storage"},
					{To: "automountServiceAccountToken", From: "AutomountServiceAccountToken"},
					{To: "os", From: "OS"},
				},
			},
			{
				Name: "projectWorkspacePool",
				From: workspaces + "WorkspaceWarmPoolSpec",
				To:   "homeTarget",
				Fields: []cfvalgen.Mapping{
					{To: "runtimeClass", From: "RuntimeClassName"},
					{To: "image", From: "Image"},
					{To: "docker", From: "Docker"},
					{To: "storage", From: "Storage"},
				},
			},
			{
				Name: "projectRuntimeMatch",
				From: configs + "RuntimeDefinitionMatch",
				To:   "RuleMatcher",
				Fields: []cfvalgen.Mapping{
					{To: "MatchNamespaces", From: "Namespaces"},
					{To: "MatchRuntimeClasses", From: "RuntimeClasses"},
					{To: "MatchLabels", From: "Labels"},
					{To: "MatchAnnotations", From: "Annotations"},
					{To: "When"},
				},
			},
		},
		Registries: []cfvalgen.Registry{
			{
				Type:    "RolloutsConfig",
				Name:    "rolloutFields",
				Element: "rolloutField",
				Factory: "bindRollout",
				Tag:     "rollout",
				Options: []string{"notblank"},
			},
		},
	})
	if err != nil {
		log.Fatal(err)
	}
}
