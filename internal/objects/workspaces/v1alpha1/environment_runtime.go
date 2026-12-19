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
	"maps"
	"path"
	"slices"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/builder"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

func NewEditorPod(environment *workspacesv1alpha1.WorkspaceEnvironment, draftClaimName, image, rcKubeImage string) (*corev1.Pod, error) {
	platform, err := rcplatform.Resolve(rcplatform.Target{OS: environment.Spec.OS, Placement: rcplatform.Placement{
		NodeSelector: environment.Spec.NodeSelector, Tolerations: environment.Spec.Tolerations,
	}})
	if err != nil {
		return nil, err
	}

	topology, err := EnvironmentEditorTopologyHash(environment)
	if err != nil {
		return nil, err
	}

	intent := rcplatform.EditorPodIntent{
		Metadata: metav1.ObjectMeta{
			Name:      environment.Name + "-editor",
			Namespace: environment.Namespace,
			Labels:    map[string]string{EnvironmentManagedByLabel: environment.Name},
			Annotations: map[string]string{
				EnvironmentEditorTopologyAnnotation: topology,
			},
		},
		Image:           image,
		HomeClaim:       draftClaimName,
		ServiceAccount:  DefaultWorkspaceServiceAccount,
		TranscriptScope: "environment/" + string(environment.UID) + "/" + draftClaimName,
		RCKubeImage:     rcKubeImage,
		Resources:       environment.Spec.Resources,
		ResizePolicy:    environment.Spec.ResizePolicy,
	}
	// A Prefix environment is edited where its build and Workspaces mount
	// it, so what an edit session installs keeps its paths. The home is
	// scratch space, so tool managers install into the prefix too.
	if environment.Spec.Scope == workspacesv1alpha1.EnvironmentScopePrefix {
		prefixPath := path.Join(envspec.DefaultOverlayMountRoot, environment.Name)
		intent.PrefixPath = prefixPath

		toolEnv := builder.ToolDataDirEnv(platform.MountPath(path.Join(prefixPath, builder.ToolDataDirName)))

		for _, name := range slices.Sorted(maps.Keys(toolEnv)) {
			intent.Env = append(intent.Env, corev1.EnvVar{
				Name:  name,
				Value: toolEnv[name],
			})
		}
	}

	return platform.EnvironmentEditorPod(intent)
}
