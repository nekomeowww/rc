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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

func TestBuildRuntimePodDevicesSecret(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		osName       corev1.OSName
		rckubeImage  string
		homeClaim    string
		homeHostPath string
		wantMount    string
	}{
		{
			name:        "mounts devices Secret on Linux Workspace Pod",
			osName:      corev1.Linux,
			rckubeImage: "example.com/rc/rc-kube:latest",
			homeClaim:   "ws-home",
			wantMount:   "/run/rc/devices",
		},
		{
			name:      "mounts devices Secret on Windows Workspace Pod",
			osName:    corev1.Windows,
			homeClaim: "ws-home",
			wantMount: `C:\run\rc\devices`,
		},
		{
			name:         "omits devices Secret on Darwin Workspace Pod",
			osName:       rcplatform.Darwin,
			homeHostPath: "/Users/agent/home",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			runtime, err := rcplatform.Resolve(rcplatform.Target{OS: testCase.osName})
			require.NoError(t, err)

			ws := &workspacesv1alpha1.Workspace{
				ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
					Name:      "ws-dev",
					Namespace: "default",
				},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					OS: testCase.osName,
				},
			}
			resolved := &ResolvedWorkspace{
				Runtime:       runtime,
				Image:         "example.com/rc/runner:latest",
				HomeClaimName: testCase.homeClaim,
				HomeHostPath:  testCase.homeHostPath,
				RCKubeImage:   testCase.rckubeImage,
			}

			pod, err := BuildRuntimePod(ws, resolved)
			require.NoError(t, err)

			var devVol *corev1.Volume

			for i := range pod.Spec.Volumes {
				if pod.Spec.Volumes[i].Name == rcplatform.DevicesVolumeName {
					devVol = &pod.Spec.Volumes[i]
					break
				}
			}

			if testCase.wantMount == "" {
				assert.Nil(t, devVol)

				return
			}

			require.NotNil(t, devVol)
			require.NotNil(t, devVol.Projected)
			require.Len(t, devVol.Projected.Sources, 1)
			require.NotNil(t, devVol.Projected.Sources[0].Secret)
			assert.Equal(t, deviceobj.WorkspaceDevicesSecretName(ws.Name), devVol.Projected.Sources[0].Secret.Name)

			require.Len(t, pod.Spec.Containers, 1)

			var devMount *corev1.VolumeMount

			for i := range pod.Spec.Containers[0].VolumeMounts {
				if pod.Spec.Containers[0].VolumeMounts[i].Name == rcplatform.DevicesVolumeName {
					devMount = &pod.Spec.Containers[0].VolumeMounts[i]
					break
				}
			}

			require.NotNil(t, devMount)
			assert.Equal(t, testCase.wantMount, devMount.MountPath)
			assert.True(t, devMount.ReadOnly)
		})
	}
}
