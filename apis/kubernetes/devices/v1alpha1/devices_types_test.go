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

package v1alpha1

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestSchemeRegistration(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, AddToScheme(scheme))

	for _, kind := range []string{
		"DeviceDefinition",
		"DeviceDefinitionList",
		"Device",
		"DeviceList",
		"DeviceWarmPool",
		"DeviceWarmPoolList",
	} {
		gvk := SchemeGroupVersion.WithKind(kind)
		assert.True(t, scheme.Recognizes(gvk), "scheme should recognize %s", gvk)
	}
}

func TestPodRequirementsDeepCopy(t *testing.T) {
	t.Parallel()

	src := &Device{
		Spec: DeviceSpec{
			DefinitionRef: DeviceDefinitionRef{
				Name: "iphone-duo-ios-27-2",
			},
			Pod: &runtimedef.PodRequirements{
				HostUsers: ptr.To(false),
				NodeSelector: map[string]string{
					"accelerator": "gpu",
				},
			},
		},
	}

	copied := src.DeepCopy()
	require.NotNil(t, copied.Spec.Pod)
	copied.Spec.Pod.NodeSelector["accelerator"] = "changed"
	*copied.Spec.Pod.HostUsers = true

	assert.Equal(t, "gpu", src.Spec.Pod.NodeSelector["accelerator"])
	assert.False(t, *src.Spec.Pod.HostUsers)
}
