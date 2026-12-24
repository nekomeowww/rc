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
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
)

// hideSecret makes the Device controller's cache miss the Secret named name
// while hidden is true, as an informer that has not seen its create yet.
func hideSecret(h *harness, name string, hidden *atomic.Bool) {
	h.r.Client = h.cached.Wrap(interceptor.NewClient(h.base, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, isSecret := obj.(*corev1.Secret); isSecret && key.Name == name && hidden.Load() {
				return apierrors.NewNotFound(schema.GroupResource{Resource: "secrets"}, name)
			}

			return c.Get(ctx, key, obj, opts...)
		},
	}))
}

// manifestOf returns the Workspace devices manifest and the Secret data as the
// server holds them.
func manifestOf(t *testing.T, h *harness, workspace string) (deviceobj.WorkspaceManifest, map[string][]byte) {
	t.Helper()

	var sec corev1.Secret
	require.NoError(t, h.base.Get(h.ctx, client.ObjectKey{Namespace: testNamespace, Name: deviceobj.WorkspaceDevicesSecretName(workspace)}, &sec))

	var manifest deviceobj.WorkspaceManifest
	require.NoError(t, json.Unmarshal(sec.Data[deviceobj.WorkspaceDevicesManifestKey], &manifest))

	return manifest, sec.Data
}

func TestDeviceDetach(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// syncAttachments detached a Workspace by editing the devices Secret it
	// read from the cache. The attach wrote that Secret directly, without an
	// expectation, so a detach that ran before the cache showed the new
	// Secret found no entry, succeeded, and dropped the Workspace from
	// status.attachedWorkspaces. The Secret kept the Device's entry and token,
	// and no later pass knew to remove them.
	//
	// The detach now reads the Secret from the API server, because dropping
	// the Workspace from status is the last record of the entry.
	t.Run("removes the entry the cache does not show yet before forgetting the Workspace", func(t *testing.T) {
		t.Parallel()

		dev := sampleDevice("duo-detach-lag")
		dev.Spec.Attachments = []devicesv1alpha1.DeviceWorkspaceAttachment{
			{
				WorkspaceName: "ws-lag",
				Alias:         "duo",
			},
		}
		h := newHarness(t, []client.Object{sampleDeviceDefinition(), dev})

		var hidden atomic.Bool
		hideSecret(h, deviceobj.WorkspaceDevicesSecretName("ws-lag"), &hidden)

		h.mustReconcile(dev.Name)
		require.Equal(t, []string{"ws-lag"}, h.device(dev.Name).Status.AttachedWorkspaces)

		hidden.Store(true)
		h.updateSpec(dev.Name, func(d *devicesv1alpha1.Device) {
			d.Spec.Attachments = nil
		})
		h.mustReconcile(dev.Name)

		manifest, data := manifestOf(t, h, "ws-lag")
		assert.Empty(t, manifest.Devices, "the detached Device has no entry")
		assert.NotContains(t, data, "token-duo", "the detached Device's token is revoked")
		assert.Empty(t, h.device(dev.Name).Status.AttachedWorkspaces)
	})
}
