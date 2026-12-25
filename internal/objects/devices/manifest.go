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
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
)

// ErrAliasInUse reports an attach under an alias another Device of the same
// Workspace already holds. Tokens are keyed by alias, so the two Devices
// would share one token key.
var ErrAliasInUse = errors.New("alias is used by another Device of the Workspace")

// WorkspaceManifest is the JSON document a Workspace devices Secret holds
// under WorkspaceDevicesManifestKey. The Workspace Pod mounts it at
// /run/rc/devices/manifest.json, next to one token-<alias> key per Device.
type WorkspaceManifest struct {
	Devices []WorkspaceManifestEntry `json:"devices"`
}

// WorkspaceManifestEntry describes one Device attached to a Workspace.
type WorkspaceManifestEntry struct {
	Name      string                                 `json:"name"`
	Alias     string                                 `json:"alias"`
	Platform  devicesv1alpha1.DevicePlatform         `json:"platform"`
	Driver    devicedef.DriverKind                   `json:"driverKind"`
	Model     string                                 `json:"model"`
	Service   string                                 `json:"serviceName"`
	Endpoints []devicesv1alpha1.DeviceEndpointStatus `json:"endpoints,omitempty"`
}

// NewWorkspaceManifestEntry describes dev, attached under alias, from its
// status.
func NewWorkspaceManifestEntry(dev *devicesv1alpha1.Device, alias string) WorkspaceManifestEntry {
	if alias == "" {
		alias = dev.Name
	}

	return WorkspaceManifestEntry{
		Name:      dev.Name,
		Alias:     alias,
		Platform:  dev.Status.Platform,
		Driver:    dev.Status.DriverKind,
		Model:     dev.Status.Model,
		Service:   dev.Status.ServiceName,
		Endpoints: dev.Status.Endpoints,
	}
}

// AttachToWorkspaceManifest returns a copy of the Workspace devices Secret
// data with entry and its token added, or replacing the entry of the same
// Device. changed is false when data already holds both, so the caller writes
// nothing. A manifest that does not parse is an error: overwriting it would
// drop the entries of other Devices. An alias another Device holds is
// ErrAliasInUse.
func AttachToWorkspaceManifest(data map[string][]byte, entry WorkspaceManifestEntry, token string) (map[string][]byte, bool, error) {
	manifest, err := parseWorkspaceManifest(data)
	if err != nil {
		return nil, false, err
	}

	if j := slices.IndexFunc(manifest.Devices, func(e WorkspaceManifestEntry) bool {
		return e.Alias == entry.Alias && e.Name != entry.Name
	}); j >= 0 {
		return nil, false, fmt.Errorf("attach Device %s as %q: %w: %s", entry.Name, entry.Alias, ErrAliasInUse, manifest.Devices[j].Name)
	}

	next := maps.Clone(data)
	if next == nil {
		next = make(map[string][]byte)
	}

	i := slices.IndexFunc(manifest.Devices, func(e WorkspaceManifestEntry) bool { return e.Name == entry.Name })
	if i < 0 {
		manifest.Devices = append(manifest.Devices, entry)
	} else {
		if previous := manifest.Devices[i].Alias; previous != entry.Alias {
			delete(next, tokenKey(previous))
		}

		manifest.Devices[i] = entry
	}

	next[tokenKey(entry.Alias)] = []byte(token)

	return finishWorkspaceManifest(data, next, manifest)
}

// DetachFromWorkspaceManifest returns a copy of the Workspace devices Secret
// data without the entry and token of deviceName. changed is false when the
// Device was not attached.
func DetachFromWorkspaceManifest(data map[string][]byte, deviceName string) (map[string][]byte, bool, error) {
	manifest, err := parseWorkspaceManifest(data)
	if err != nil {
		return nil, false, err
	}

	next := maps.Clone(data)

	manifest.Devices = slices.DeleteFunc(manifest.Devices, func(e WorkspaceManifestEntry) bool {
		if e.Name != deviceName {
			return false
		}

		delete(next, tokenKey(e.Alias))

		return true
	})

	if len(data[WorkspaceDevicesManifestKey]) == 0 {
		return data, false, nil
	}

	return finishWorkspaceManifest(data, next, manifest)
}

func parseWorkspaceManifest(data map[string][]byte) (WorkspaceManifest, error) {
	var manifest WorkspaceManifest

	raw := data[WorkspaceDevicesManifestKey]
	if len(raw) == 0 {
		return manifest, nil
	}

	err := json.Unmarshal(raw, &manifest)
	if err != nil {
		return manifest, fmt.Errorf("unmarshal Workspace devices manifest: %w", err)
	}

	return manifest, nil
}

func finishWorkspaceManifest(before, next map[string][]byte, manifest WorkspaceManifest) (map[string][]byte, bool, error) {
	raw, err := json.Marshal(manifest)
	if err != nil {
		return nil, false, fmt.Errorf("marshal Workspace devices manifest: %w", err)
	}

	next[WorkspaceDevicesManifestKey] = raw

	if maps.EqualFunc(before, next, bytes.Equal) {
		return before, false, nil
	}

	return next, true, nil
}

func tokenKey(alias string) string {
	return "token-" + alias
}
