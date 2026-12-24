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

package devicectrl

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	configobj "github.com/nekomeowww/rc/internal/objects/configs"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
)

// withLabelFilteredCache makes the cached client hide Secrets without
// metadata.LabelSecretConsumer, as the manager's label-filtered cache does.
func withLabelFilteredCache() harnessOption {
	return func(h *harness) {
		h.r.Client = interceptor.NewClient(h.cached.Wrap(h.base), interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				err := c.Get(ctx, key, obj, opts...)
				if secret, ok := obj.(*corev1.Secret); ok && err == nil && !configobj.HasCacheLabel(secret) {
					return apierrors.NewNotFound(corev1.Resource("secrets"), key.Name)
				}

				return err
			},
		})
	}
}

func TestDeviceSecretCacheLabel(t *testing.T) {
	t.Parallel()

	secretLabel := func(t *testing.T, h *harness, name string) string {
		t.Helper()

		var secret corev1.Secret
		require.NoError(t, h.base.Get(h.ctx, client.ObjectKey{Namespace: testNamespace, Name: name}, &secret))

		return secret.Labels[metadata.LabelSecretConsumer]
	}

	t.Run("labels the Secrets it creates", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-label")
		dev.Spec.Attachments = []devicesv1alpha1.DeviceWorkspaceAttachment{{WorkspaceName: "ws-label", Alias: "primary"}}
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), dev}, withLabelFilteredCache())

		h.mustReconcile(dev.Name)

		for _, name := range []string{
			deviceobj.DeviceTokenSecretName(dev.Name),
			deviceobj.DeviceInternalTokenSecretName(dev.Name),
			deviceobj.WorkspaceDevicesSecretName("ws-label"),
		} {
			assert.Equal(t, configobj.SecretConsumerDevices, secretLabel(t, h, name), name)
		}
	})

	t.Run("labels existing Secrets the label-filtered cache cannot see", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-hidden")
		dev.Spec.Attachments = []devicesv1alpha1.DeviceWorkspaceAttachment{{WorkspaceName: "ws-hidden", Alias: "primary"}}
		token := &corev1.Secret{
			Name:      deviceobj.DeviceTokenSecretName(dev.Name),
			Namespace: testNamespace,
			Data:      map[string][]byte{deviceobj.DeviceTokenSecretKey: []byte("existing-token")},
		}
		manifest := &corev1.Secret{
			Name:      deviceobj.WorkspaceDevicesSecretName("ws-hidden"),
			Namespace: testNamespace,
			Labels:    map[string]string{deviceobj.LabelWorkspaceDevices: "ws-hidden"},
		}
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), dev, token, manifest}, withLabelFilteredCache())

		h.mustReconcile(dev.Name)

		assert.Equal(t, configobj.SecretConsumerDevices, secretLabel(t, h, token.Name))
		assert.Equal(t, configobj.SecretConsumerDevices, secretLabel(t, h, manifest.Name))

		var kept corev1.Secret
		require.NoError(t, h.base.Get(h.ctx, client.ObjectKeyFromObject(token), &kept))
		assert.Equal(t, []byte("existing-token"), kept.Data[deviceobj.DeviceTokenSecretKey], "an existing token is kept")

		var attached corev1.Secret
		require.NoError(t, h.base.Get(h.ctx, client.ObjectKeyFromObject(manifest), &attached))
		assert.Equal(t, []byte("existing-token"), attached.Data["token-primary"], "the entry is written from the live Secret")
	})
}
