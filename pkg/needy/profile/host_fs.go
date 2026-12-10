package profile

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
)

// HostFS is the identity-path projection of an executor's filesystem into the
// actor (`host_fs:`). It accepts either a boolean shorthand (`host_fs: false`
// or `host_fs: true`) or a mapping table (`host_fs: { ... }`).
// Exactly one of Bool and Table is set.
type HostFS struct {
	// Bool is the boolean shorthand (`host_fs: true` or `host_fs: false`).
	Bool *bool
	// Table is the mapping form (`host_fs: { ... }`).
	Table *HostFSTable
}

// HostFSTable is the mapping form of `host_fs:`.
type HostFSTable struct {
	// Enabled controls whether host_fs projection is active (`true` when
	// absent).
	Enabled *bool `json:"enabled,omitzero"`
	// From is the optional executor name (`local`) or `executor:<name>`.
	From *string `json:"from,omitzero"`
	// Mode is the path projection mode (`identity` when absent).
	Mode *HostFSMode `json:"mode,omitzero"`
	// Writable controls whether projected roots allow writes unless matched by
	// read_only (`true` when absent).
	Writable *bool `json:"writable,omitzero"`
	// Tmp controls how `/tmp` and `/private/tmp` are mapped (`hybrid` when
	// absent).
	Tmp *HostFSTmpMode `json:"tmp,omitzero"`
	// CWD controls how the driving program's working directory is chosen
	// (`identity` when absent).
	CWD *HostFSCWDMode `json:"cwd,omitzero"`
	// Roots lists explicit executor root directories to project.
	Roots []string `json:"roots,omitzero"`
	// ReadOnly lists executor-side path patterns forced read-only.
	ReadOnly []string `json:"read_only,omitzero"`
	// ExcludePreset is the built-in exclusion preset (`default` when absent).
	ExcludePreset *ExcludePreset `json:"exclude_preset,omitzero"`
	// Exclude lists additional executor-side path patterns hidden from the
	// actor.
	Exclude []string `json:"exclude,omitzero"`
}

// MarshalJSON writes host_fs in its written form: a boolean or a mapping.
func (h HostFS) MarshalJSON() ([]byte, error) {
	switch {
	case h.Bool != nil && h.Table == nil:
		return []byte(strconv.FormatBool(*h.Bool)), nil
	case h.Table != nil && h.Bool == nil:
		out, err := json.Marshal(h.Table)
		if err != nil {
			return nil, fmt.Errorf("marshal: %w", err)
		}

		return out, nil
	}

	return nil, errors.New("host_fs sets exactly one of Bool and Table")
}

// UnmarshalJSON reads a boolean shorthand or a host_fs mapping.
func (h *HostFS) UnmarshalJSON(data []byte) error {
	switch jsonKind(data) {
	case 'n':
		return nil
	case 't':
		var enabled bool

		err := json.Unmarshal(data, &enabled)
		if err != nil {
			return fmt.Errorf("unmarshal: %w", err)
		}

		*h = HostFS{Bool: &enabled}

		return nil
	case '{':
		var table HostFSTable

		err := strictUnmarshal(data, &table)
		if err != nil {
			return err
		}

		*h = HostFS{Table: &table}

		return nil
	}

	return fmt.Errorf("invalid host_fs %s: expected a boolean or a mapping", data)
}

// HostFSMode is how executor paths are projected into the actor.
type HostFSMode string

// The host_fs projection modes.
const (
	// HostFSModeIdentity mounts non-OS executor roots at identical paths inside
	// the actor.
	HostFSModeIdentity HostFSMode = "identity"
)

// UnmarshalJSON reads a known host_fs mode.
func (m *HostFSMode) UnmarshalJSON(data []byte) error {
	return unmarshalEnum(data, m, "host_fs mode", HostFSModeIdentity)
}

// HostFSTmpMode is how `/tmp` and macOS `/private/tmp` are projected into the
// actor.
type HostFSTmpMode string

// The host_fs tmp modes.
const (
	// HostFSTmpModeHybrid routes ordinary files under `/tmp` and `/private/tmp`
	// to the executor while keeping actor-local Unix sockets on actor tmpfs.
	HostFSTmpModeHybrid HostFSTmpMode = "hybrid"
	// HostFSTmpModePrivateTmp projects `/private/tmp` directly and leaves the
	// actor's `/tmp` independent.
	HostFSTmpModePrivateTmp HostFSTmpMode = "private-tmp"
	// HostFSTmpModeActor leaves both `/tmp` and `/private/tmp` unprojected.
	HostFSTmpModeActor HostFSTmpMode = "actor"
)

// UnmarshalJSON reads a known host_fs tmp mode.
func (m *HostFSTmpMode) UnmarshalJSON(data []byte) error {
	return unmarshalEnum(data, m, "host_fs tmp mode",
		HostFSTmpModeHybrid,
		HostFSTmpModePrivateTmp,
		HostFSTmpModeActor,
	)
}

// HostFSCWDMode is how the driving program's working directory is chosen under
// `host_fs`.
type HostFSCWDMode string

// The host_fs cwd modes.
const (
	// HostFSCWDModeIdentity uses the executor's real workspace path.
	HostFSCWDModeIdentity HostFSCWDMode = "identity"
	// HostFSCWDModeWorkspace keeps `actor.workspace.path`.
	HostFSCWDModeWorkspace HostFSCWDMode = "workspace"
)

// UnmarshalJSON reads a known host_fs cwd mode.
func (m *HostFSCWDMode) UnmarshalJSON(data []byte) error {
	return unmarshalEnum(data, m, "host_fs cwd mode",
		HostFSCWDModeIdentity,
		HostFSCWDModeWorkspace,
	)
}

// ExcludePreset is a built-in sensitive and conflict-isolation exclusion preset
// for `host_fs`.
type ExcludePreset string

// The host_fs exclusion presets.
const (
	// ExcludePresetDefault excludes credentials, WAN caches/trash, and
	// conflicting local agent state.
	ExcludePresetDefault ExcludePreset = "default"
	// ExcludePresetMinimal excludes only OS keychain paths.
	ExcludePresetMinimal ExcludePreset = "minimal"
	// ExcludePresetNone applies no built-in exclusions.
	ExcludePresetNone ExcludePreset = "none"
)

// UnmarshalJSON reads a known host_fs exclude preset.
func (p *ExcludePreset) UnmarshalJSON(data []byte) error {
	return unmarshalEnum(data, p, "host_fs exclude_preset",
		ExcludePresetDefault,
		ExcludePresetMinimal,
		ExcludePresetNone,
	)
}
