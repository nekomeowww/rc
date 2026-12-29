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

// Package credentials defines the non-secret wire contract shared between
// rc-manager and rc-kube for staging Workspace-level credentials from
// Kubernetes Secret volumes into memory-backed tmpfs with strict ownership and
// permissions.
package credentials

const (
	// SourcesMountPath is where kubelet mounts the read-only Projected volume
	// carrying raw Secret keys for Linux Workspace credentials.
	SourcesMountPath = "/run/rc/secret-sources"

	// ConfigMountPath is where kubelet mounts the Workspace-owned ConfigMap
	// containing the non-secret staging manifest.
	ConfigMountPath = "/run/rc/credentials-config"

	// StagedMountPath is the dedicated memory-backed tmpfs directory where
	// rc-kube materializes UID-1000 0600/0400 copies of Workspace credentials.
	// Keeping it separate from /run/rc lets the docker sidecar resolve
	// credential symlinks read-only without ever exposing rc-kube.sock.
	StagedMountPath = "/run/rc-credentials"

	// ManifestFileName is the ConfigMap key holding the JSON StagingManifest.
	ManifestFileName = "staging.json"

	// StageSubcommand is the rc-kube subcommand that materializes staged
	// Workspace credentials before lifecycle Initializers run.
	StageSubcommand = "stage-credentials"

	// ManifestFlag passes the path to the JSON StagingManifest.
	ManifestFlag = "credentials-manifest"

	// StagedDirFlag passes the tmpfs directory for materialized copies.
	StagedDirFlag = "credentials-staged-dir"

	// HomeFlag overrides the target home directory for staging.
	HomeFlag = "home"

	// WorkspaceAliasOwner is the permanent synthetic owner ID registered in
	// Supervisor aliases so per-process WorkspaceExec --credential sessions
	// never delete Workspace-level credential symlinks on process exit.
	WorkspaceAliasOwner = "_workspace"

	// WorkspaceSSHConfigPrefix is the filename prefix for Workspace-level SSH
	// config fragments under ~/.ssh/config.d/. Because Kubernetes DNS-1123
	// Credential names cannot contain '_', this never collides with per-process
	// "rc-<name>.conf" fragments, and ASCII '-' (45) < '_' (95) guarantees
	// per-process fragments always take OpenSSH first-match precedence over
	// Workspace-level fragments.
	WorkspaceSSHConfigPrefix = "rc_workspace_"
)

// StagedFile describes one Secret-backed credential file to materialize into
// tmpfs and expose via symlink at Target.
type StagedFile struct {
	// Source is the relative path under StagingManifest.SourcesDir.
	Source string `json:"source"`
	// Target is the clean absolute path where the symlink is created.
	Target string `json:"target"`
	// Mode is the octal Unix file mode for the materialized copy (defaults to 0600).
	Mode uint32 `json:"mode,omitempty"`
}

// SSHConfigFragment describes a Workspace-level SSHPrivateKey.Config snippet
// rendered under ~/.ssh/config.d/.
type SSHConfigFragment struct {
	// Name is the Credential resource name.
	Name string `json:"name"`
	// IdentityFile is expanded for ${identityFile}.
	IdentityFile string `json:"identityFile"`
	// KnownHostsFile is expanded for ${knownHostsFile}.
	KnownHostsFile string `json:"knownHostsFile"`
	// Config is the raw OpenSSH config fragment text.
	Config string `json:"config"`
}

// StagingManifest is the non-secret plan written by rc-manager into a
// Workspace-owned ConfigMap and executed by rc-kube inside the Pod.
type StagingManifest struct {
	// SourcesDir is the directory containing read-only Secret files.
	SourcesDir string `json:"sourcesDir"`
	// Files lists every credential file to copy into tmpfs and symlink.
	Files []StagedFile `json:"files,omitempty"`
	// SSHFragments lists Workspace-level SSHPrivateKey.Config fragments.
	SSHFragments []SSHConfigFragment `json:"sshFragments,omitempty"`
}
