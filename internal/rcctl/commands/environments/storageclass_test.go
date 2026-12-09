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

package environments

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubernetesfake "k8s.io/client-go/kubernetes/fake"
)

const (
	testCSIDriver        = "hostpath.csi.example.com"
	testCSIClass         = "csi-example"
	testLocalPathClass   = "local-path"
	testOtherCSIClass    = "csi-other"
	testLocalProvisioner = "rancher.io/local-path"
)

func newTestStorageClass(name, provisioner string, isDefault bool) *storagev1.StorageClass {
	class := &storagev1.StorageClass{
		ObjectMeta: metav1.ObjectMeta{
			Name: name,
		},
		Provisioner: provisioner,
	}
	if isDefault {
		class.Annotations = map[string]string{
			defaultStorageClassAnnotation: "true",
		}
	}

	return class
}

func newTestCSIDriver() *storagev1.CSIDriver {
	return &storagev1.CSIDriver{
		ObjectMeta: metav1.ObjectMeta{
			Name: testCSIDriver,
		},
	}
}

func TestResolveDefaultStorageClass(t *testing.T) {
	t.Parallel()

	for _, scenario := range []struct {
		name    string
		objects []runtime.Object
		want    string
		errors  []string
	}{
		{
			name: "the default class when a CSI driver provisions it",
			objects: []runtime.Object{
				newTestCSIDriver(),
				newTestStorageClass(testCSIClass, testCSIDriver, true),
				newTestStorageClass(testLocalPathClass, testLocalProvisioner, false),
			},
			want: testCSIClass,
		},
		{
			name: "the beta default annotation",
			objects: []runtime.Object{
				newTestCSIDriver(),
				&storagev1.StorageClass{
					ObjectMeta: metav1.ObjectMeta{
						Name: testCSIClass,
						Annotations: map[string]string{
							betaDefaultStorageClassAnnotation: "true",
						},
					},
					Provisioner: testCSIDriver,
				},
			},
			want: testCSIClass,
		},
		{
			name: "lists the CSI classes when the default cannot clone",
			objects: []runtime.Object{
				newTestCSIDriver(),
				newTestStorageClass(testLocalPathClass, testLocalProvisioner, true),
				newTestStorageClass(testOtherCSIClass, testCSIDriver, false),
				newTestStorageClass(testCSIClass, testCSIDriver, false),
			},
			errors: []string{
				`default StorageClass "local-path"`,
				"rancher.io/local-path",
				"csi-example, csi-other",
			},
		},
		{
			name: "lists the CSI classes without a default",
			objects: []runtime.Object{
				newTestCSIDriver(),
				newTestStorageClass(testCSIClass, testCSIDriver, false),
			},
			errors: []string{
				"no default StorageClass",
				testCSIClass,
			},
		},
		{
			name: "refuses to pick between several defaults",
			objects: []runtime.Object{
				newTestCSIDriver(),
				newTestStorageClass(testCSIClass, testCSIDriver, true),
				newTestStorageClass(testOtherCSIClass, testCSIDriver, true),
			},
			errors: []string{
				"several default StorageClasses",
				"csi-example, csi-other",
			},
		},
		{
			name: "says when no class can clone",
			objects: []runtime.Object{
				newTestStorageClass(testLocalPathClass, testLocalProvisioner, true),
			},
			errors: []string{
				"no StorageClass is provisioned by a CSI driver",
			},
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()

			name, err := resolveDefaultStorageClass(context.Background(), kubernetesfake.NewClientset(scenario.objects...))

			if len(scenario.errors) == 0 {
				require.NoError(t, err)
				assert.Equal(t, scenario.want, name)

				return
			}

			require.Error(t, err)

			for _, want := range scenario.errors {
				require.ErrorContains(t, err, want)
			}

			assert.ErrorContains(t, err, "--storage-class")
		})
	}
}
