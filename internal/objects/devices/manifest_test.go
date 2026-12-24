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

package devices

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkspaceManifest(t *testing.T) {
	t.Parallel()

	entry := WorkspaceManifestEntry{
		Name:    "duo",
		Alias:   "primary",
		Service: "rc-device-duo",
	}

	t.Run("attaches an entry and its token to empty data", func(t *testing.T) {
		t.Parallel()

		data, changed, err := AttachToWorkspaceManifest(nil, entry, "tok")
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, []byte("tok"), data["token-primary"])

		var manifest WorkspaceManifest
		require.NoError(t, json.Unmarshal(data[WorkspaceDevicesManifestKey], &manifest))
		assert.Equal(t, []WorkspaceManifestEntry{entry}, manifest.Devices)
	})

	// ROOT CAUSE:
	//
	// Entries are keyed by Device name, but tokens by alias alone, and the
	// attach did not check that another Device already used the alias. A
	// second Device attached as "primary" replaced the first one's
	// token-primary, and detaching either deleted the token the other
	// needed.
	//
	// The attach now refuses an alias another Device holds.
	t.Run("refuses an alias another Device holds", func(t *testing.T) {
		t.Parallel()

		data, _, err := AttachToWorkspaceManifest(nil, entry, "tok")
		require.NoError(t, err)

		other := entry
		other.Name = "duo-2"

		_, changed, err := AttachToWorkspaceManifest(data, other, "other-tok")
		require.ErrorIs(t, err, ErrAliasInUse)
		assert.False(t, changed)
		assert.Equal(t, []byte("tok"), data["token-primary"], "the first Device keeps its token")
	})

	t.Run("reports no change when the entry and token are already attached", func(t *testing.T) {
		t.Parallel()

		data, _, err := AttachToWorkspaceManifest(nil, entry, "tok")
		require.NoError(t, err)

		again, changed, err := AttachToWorkspaceManifest(data, entry, "tok")
		require.NoError(t, err)
		assert.False(t, changed)
		assert.Equal(t, data, again)
	})

	t.Run("replaces the token of a renamed alias", func(t *testing.T) {
		t.Parallel()

		data, _, err := AttachToWorkspaceManifest(nil, entry, "tok")
		require.NoError(t, err)

		renamed := entry
		renamed.Alias = "secondary"

		data, changed, err := AttachToWorkspaceManifest(data, renamed, "tok")
		require.NoError(t, err)
		assert.True(t, changed)
		assert.NotContains(t, data, "token-primary")
		assert.Contains(t, data, "token-secondary")
	})

	t.Run("keeps entries of other Devices", func(t *testing.T) {
		t.Parallel()

		other := WorkspaceManifestEntry{Name: "other", Alias: "other"}
		data, _, err := AttachToWorkspaceManifest(nil, other, "other-tok")
		require.NoError(t, err)

		data, _, err = AttachToWorkspaceManifest(data, entry, "tok")
		require.NoError(t, err)

		data, changed, err := DetachFromWorkspaceManifest(data, entry.Name)
		require.NoError(t, err)
		assert.True(t, changed)
		assert.NotContains(t, data, "token-primary")
		assert.Equal(t, []byte("other-tok"), data["token-other"])

		var manifest WorkspaceManifest
		require.NoError(t, json.Unmarshal(data[WorkspaceDevicesManifestKey], &manifest))
		assert.Equal(t, []WorkspaceManifestEntry{other}, manifest.Devices)
	})

	t.Run("reports no change when detaching a Device that is not attached", func(t *testing.T) {
		t.Parallel()

		_, changed, err := DetachFromWorkspaceManifest(map[string][]byte{}, entry.Name)
		require.NoError(t, err)
		assert.False(t, changed)
	})

	t.Run("rejects a corrupted manifest instead of overwriting it", func(t *testing.T) {
		t.Parallel()

		corrupt := map[string][]byte{WorkspaceDevicesManifestKey: []byte("{invalid-json")}

		_, _, err := AttachToWorkspaceManifest(corrupt, entry, "tok")
		require.ErrorContains(t, err, "unmarshal Workspace devices manifest")

		_, _, err = DetachFromWorkspaceManifest(corrupt, entry.Name)
		require.ErrorContains(t, err, "unmarshal Workspace devices manifest")
	})
}
