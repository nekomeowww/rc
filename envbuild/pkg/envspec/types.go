package envspec

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/invopop/jsonschema"
	"go.yaml.in/yaml/v4"
)

const (
	// SchemaVersionV1 is the canonical schema version identifier for EnvSpec v1.
	SchemaVersionV1 = "envspec/v1"

	// PlatformOSLinux targets Linux containers.
	PlatformOSLinux = "linux"
	// PlatformOSWindows targets Windows containers.
	PlatformOSWindows = "windows"
	// PlatformOSDarwin targets macOS hosts.
	PlatformOSDarwin = "darwin"

	// PlatformArchAMD64 targets x86_64 CPUs.
	PlatformArchAMD64 = "amd64"
	// PlatformArchARM64 targets 64-bit ARM CPUs.
	PlatformArchARM64 = "arm64"

	// OverlayKindOCI mounts an OCI image artifact directly.
	OverlayKindOCI = "oci"
	// OverlayKindPixi builds/mounts a Pixi environment overlay.
	OverlayKindPixi = "pixi"
	// OverlayKindProto builds/mounts a proto toolchain overlay.
	OverlayKindProto = "proto"
	// OverlayKindNix builds/mounts a Nix closure overlay.
	OverlayKindNix = "nix"
	// OverlayKindWeights mounts model weights as a read-only overlay.
	OverlayKindWeights = "weights"

	// DefaultOverlayMountRoot is where an overlay without mountPath is built
	// and mounted, as <root>/<name>.
	DefaultOverlayMountRoot = "/opt/rc/setups"
	// MaxOverlayFilesBytes bounds the inline files of one overlay, so a spec
	// with a few lockfiles still fits a WorkspaceSetupJob.
	// REVIEW: the bound is per overlay and nothing bounds the spec as a
	// whole. The controller copies it into a ConfigMap, whose data the API
	// server caps at 1 MiB, so six full overlays pass Validate and fail only
	// there. Decide whether Validate should bound the whole spec.
	// Reference: ValidateConfigMap in
	// https://github.com/kubernetes/kubernetes/blob/v1.31.0/pkg/apis/core/validation/validation.go
	MaxOverlayFilesBytes = 192 << 10
	// PixiManifestFile is the manifest a pixi overlay is built from.
	PixiManifestFile = "pixi.toml"
	// PixiLockFile is the default lockfile of a pixi overlay.
	PixiLockFile = "pixi.lock"
	// ProtoToolsFile is the tool list a proto overlay is built from.
	ProtoToolsFile = ".prototools"

	// DefaultWorkdir is the default runtime working directory.
	DefaultWorkdir = "/workspace"
	// DefaultInlineFileMode is the default octal file permission for inline files.
	DefaultInlineFileMode = "0644"
	// DefaultBasePreset is the default base image catalog preset used by auto-detection.
	DefaultBasePreset = "default"

	// PackageManagerAuto auto-detects the container OS package manager.
	PackageManagerAuto = "auto"

	// ToolManagerAuto defaults to mise when installing user-space tools.
	ToolManagerAuto = "auto"
	// ToolManagerMise installs user-space tools via mise.
	ToolManagerMise = "mise"
	// ToolManagerProto installs user-space tools via proto.
	ToolManagerProto = "proto"
)

// EnvSpec is a strictly single-container, deterministic filesystem and process-env recipe.
type EnvSpec struct {
	SchemaVersion string       `json:"schemaVersion" yaml:"schemaVersion" jsonschema:"enum=envspec/v1"`
	Platform      PlatformSpec `json:"platform" yaml:"platform"`
	Base          BaseSpec     `json:"base" yaml:"base"`
	System        *SystemSpec  `json:"system,omitempty" yaml:"system,omitempty"`
	Overlays      []OverlayRef `json:"overlays,omitempty" yaml:"overlays,omitempty"`
	UserSpace     *UserSpec    `json:"userSpace,omitempty" yaml:"userSpace,omitempty"`
	Runtime       RuntimeSpec  `json:"runtime,omitempty" yaml:"runtime,omitempty"`
}

// PlatformSpec identifies the target OS, CPU architecture, and optional ABI/GPU constraints.
type PlatformSpec struct {
	OS            string `json:"os" yaml:"os" jsonschema:"enum=linux,enum=windows,enum=darwin"`
	Arch          string `json:"arch" yaml:"arch" jsonschema:"enum=amd64,enum=arm64"`
	Libc          string `json:"libc,omitempty" yaml:"libc,omitempty"`
	CUDADriverMin string `json:"cudaDriverMin,omitempty" yaml:"cudaDriverMin,omitempty"`
}

// BaseSpec selects the base Runner Image by catalog preset or explicit OCI image reference.
type BaseSpec struct {
	Preset string `json:"preset,omitempty" yaml:"preset,omitempty" jsonschema:"minLength=1"`
	Image  string `json:"image,omitempty" yaml:"image,omitempty" jsonschema:"minLength=1"`
}

// SystemSpec describes immutable image-build mutations layered onto the base image.
type SystemSpec struct {
	PackageManager string        `json:"packageManager,omitempty" yaml:"packageManager,omitempty"`
	Packages       []string      `json:"packages,omitempty" yaml:"packages,omitempty"`
	Layers         []SystemLayer `json:"layers,omitempty" yaml:"layers,omitempty"`
	// NOTICE: there is no Dockerfile source: the in-place builder runs shell
	// steps, not a Dockerfile frontend (see docs/adr/0014-build-envspecs-with-workspace-setup-jobs.md).
	Env map[string]EnvValue `json:"env,omitempty" yaml:"env,omitempty"`
}

// JSONSchemaExtend adds enum constraints to SystemSpec properties without exceeding line length limits.
func (SystemSpec) JSONSchemaExtend(schema *jsonschema.Schema) {
	if prop, ok := schema.Properties.Get("packageManager"); ok {
		prop.Enum = []any{
			PackageManagerAuto,
			"apt",
			"apk",
			"dnf",
			"pacman",
		}
	}
}

// UnmarshalJSON decodes SystemSpec strictly and rejects the V1-disallowed dockerfile field.
func (b *SystemSpec) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return err
	}
	for k := range raw {
		if strings.EqualFold(k, "dockerfile") {
			return fmt.Errorf(
				"system.dockerfile is not supported in %s; use system.layers run steps",
				SchemaVersionV1,
			)
		}
	}

	type systemAlias SystemSpec
	var alias systemAlias
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&alias); err != nil {
		return err
	}
	*b = SystemSpec(alias)
	return nil
}

// UnmarshalYAML decodes SystemSpec strictly and rejects the V1-disallowed dockerfile field.
func (b *SystemSpec) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(value.Content); i += 2 {
			if strings.EqualFold(value.Content[i].Value, "dockerfile") {
				return fmt.Errorf(
					"system.dockerfile is not supported in %s; use system.layers run steps",
					SchemaVersionV1,
				)
			}
		}
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	if err := enc.Encode(value); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}

	type systemAlias SystemSpec
	var alias systemAlias
	dec := yaml.NewDecoder(&buf)
	dec.KnownFields(true)
	if err := dec.Decode(&alias); err != nil {
		return err
	}
	*b = SystemSpec(alias)
	return nil
}

// SystemLayer represents a single ordered build step: either a Dev Container Feature or a shell run command.
type SystemLayer struct {
	Name    string               `json:"name,omitempty" yaml:"name,omitempty"`
	Feature *DevContainerFeature `json:"feature,omitempty" yaml:"feature,omitempty"`
	Run     string               `json:"run,omitempty" yaml:"run,omitempty"`
	Env     map[string]EnvValue  `json:"env,omitempty" yaml:"env,omitempty"`
}

// DevContainerFeature references an OCI Dev Container Feature and its typed options.
type DevContainerFeature struct {
	Ref  string                 `json:"ref" yaml:"ref"`
	With map[string]OptionValue `json:"with,omitempty" yaml:"with,omitempty"`
}

// OptionKind identifies the concrete scalar type stored inside an OptionValue.
type OptionKind string

const (
	// OptionKindString indicates a string option value.
	OptionKindString OptionKind = "string"
	// OptionKindBool indicates a boolean option value.
	OptionKindBool OptionKind = "bool"
	// OptionKindInt64 indicates a 64-bit signed integer option value.
	OptionKindInt64 OptionKind = "int64"
)

// OptionValue is a deterministic Dev Container Feature option restricted to string, bool, or int64.
// Floating-point numbers are explicitly rejected to guarantee canonical JCS serialization.
type OptionValue struct {
	kind    OptionKind
	strVal  string
	boolVal bool
	intVal  int64
}

// StringOption constructs a string OptionValue.
func StringOption(v string) OptionValue {
	return OptionValue{
		kind:   OptionKindString,
		strVal: v,
	}
}

// BoolOption constructs a boolean OptionValue.
func BoolOption(v bool) OptionValue {
	return OptionValue{
		kind:    OptionKindBool,
		boolVal: v,
	}
}

// Int64Option constructs an int64 OptionValue.
func Int64Option(v int64) OptionValue {
	return OptionValue{
		kind:   OptionKindInt64,
		intVal: v,
	}
}

// Kind returns the scalar kind of this option value.
func (o OptionValue) Kind() OptionKind {
	return o.kind
}

// IsZero reports whether the OptionValue is unset.
func (o OptionValue) IsZero() bool {
	return o.kind == ""
}

// StringVal returns the underlying string and true when Kind is OptionKindString.
func (o OptionValue) StringVal() (string, bool) {
	if o.kind != OptionKindString {
		return "", false
	}
	return o.strVal, true
}

// BoolVal returns the underlying bool and true when Kind is OptionKindBool.
func (o OptionValue) BoolVal() (bool, bool) {
	if o.kind != OptionKindBool {
		return false, false
	}
	return o.boolVal, true
}

// Int64Val returns the underlying int64 and true when Kind is OptionKindInt64.
func (o OptionValue) Int64Val() (int64, bool) {
	if o.kind != OptionKindInt64 {
		return 0, false
	}
	return o.intVal, true
}

// Any returns the underlying Go scalar (string, bool, or int64), or nil if unset.
func (o OptionValue) Any() any {
	switch o.kind {
	case OptionKindString:
		return o.strVal
	case OptionKindBool:
		return o.boolVal
	case OptionKindInt64:
		return o.intVal
	default:
		return nil
	}
}

// MarshalJSON encodes OptionValue as its underlying JSON scalar.
func (o OptionValue) MarshalJSON() ([]byte, error) {
	switch o.kind {
	case OptionKindString:
		return json.Marshal(o.strVal)
	case OptionKindBool:
		return json.Marshal(o.boolVal)
	case OptionKindInt64:
		return json.Marshal(o.intVal)
	default:
		return nil, errors.New("option value has unset or unsupported kind")
	}
}

// UnmarshalJSON decodes a JSON scalar into OptionValue, rejecting floats, null, arrays, and objects.
func (o *OptionValue) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()

	var raw any
	if err := dec.Decode(&raw); err != nil {
		return err
	}

	opt, err := optionValueFromDecoded(raw)
	if err != nil {
		return err
	}
	*o = opt
	return nil
}

// MarshalYAML encodes OptionValue as its underlying YAML scalar.
func (o OptionValue) MarshalYAML() (any, error) {
	switch o.kind {
	case OptionKindString:
		return o.strVal, nil
	case OptionKindBool:
		return o.boolVal, nil
	case OptionKindInt64:
		return o.intVal, nil
	default:
		return nil, errors.New("option value has unset or unsupported kind")
	}
}

// UnmarshalYAML decodes a YAML scalar into OptionValue, rejecting floats, null, sequences, and mappings.
func (o *OptionValue) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.ScalarNode {
		return fmt.Errorf("feature option must be a string, bool, or int64 scalar")
	}

	switch value.Tag {
	case "!!str":
		*o = StringOption(value.Value)
		return nil
	case "!!bool":
		var b bool
		if err := value.Decode(&b); err != nil {
			return err
		}
		*o = BoolOption(b)
		return nil
	case "!!int":
		var n int64
		if err := value.Decode(&n); err != nil {
			return fmt.Errorf("feature option integer out of int64 range: %w", err)
		}
		*o = Int64Option(n)
		return nil
	case "!!float":
		return fmt.Errorf("feature option %q is a float; only string, bool, or int64 are allowed", value.Value)
	default:
		return fmt.Errorf("feature option has unsupported YAML tag %q; only string, bool, or int64 are allowed", value.Tag)
	}
}

func optionValueFromDecoded(raw any) (OptionValue, error) {
	switch v := raw.(type) {
	case string:
		return StringOption(v), nil
	case bool:
		return BoolOption(v), nil
	case json.Number:
		s := v.String()
		if strings.ContainsAny(s, ".eE") {
			return OptionValue{}, fmt.Errorf(
				"feature option %q is a float; only string, bool, or int64 are allowed",
				s,
			)
		}
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return OptionValue{}, fmt.Errorf("feature option %q is not a valid int64: %w", s, err)
		}
		return Int64Option(n), nil
	case int64:
		return Int64Option(v), nil
	case int:
		return Int64Option(int64(v)), nil
	default:
		return OptionValue{}, fmt.Errorf("feature option must be string, bool, or int64, got %T", raw)
	}
}

// JSONSchema returns the JSON Schema for OptionValue (string, boolean, or integer only).
func (OptionValue) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		OneOf: []*jsonschema.Schema{
			{
				Type: "string",
			},
			{
				Type: "boolean",
			},
			{
				Type: "integer",
			},
		},
	}
}

// OverlayRef declares a read-only capability overlay mounted into the Workspace.
//
// oci and weights overlays mount the image named by Ref. pixi and proto
// overlays are built from Files: pixi from pixi.toml (and the lockfile named
// by LockPath, pixi.lock by default, when present), proto from .prototools.
type OverlayRef struct {
	Name      string `json:"name" yaml:"name" jsonschema:"minLength=1,maxLength=63,pattern=^[a-z0-9][a-z0-9._-]*$"`
	Kind      string `json:"kind" yaml:"kind" jsonschema:"enum=oci,enum=pixi,enum=proto,enum=nix,enum=weights"`
	Ref       string `json:"ref,omitempty" yaml:"ref,omitempty"`
	LockPath  string `json:"lockPath,omitempty" yaml:"lockPath,omitempty"`
	EnvName   string `json:"envName,omitempty" yaml:"envName,omitempty"`
	MountPath string `json:"mountPath,omitempty" yaml:"mountPath,omitempty"`
	Default   bool   `json:"default,omitempty" yaml:"default,omitempty"`
	// Files holds the inputs of a built overlay by relative path, such as
	// pixi.toml and pixi.lock. They are written into the overlay before it is
	// built and stay in it.
	Files map[string]string `json:"files,omitempty" yaml:"files,omitempty"`
}

// UserSpec describes mutable user-space tools, dotfiles, inline files, and lifecycle scripts.
type UserSpec struct {
	ToolManager string            `json:"toolManager,omitempty" yaml:"toolManager,omitempty"`
	Tools       map[string]string `json:"tools,omitempty" yaml:"tools,omitempty"`
	Dotfiles    *DotfilesSpec     `json:"dotfiles,omitempty" yaml:"dotfiles,omitempty"`
	Files       []InlineFile      `json:"files,omitempty" yaml:"files,omitempty"`
	Setup       []LifecycleStep   `json:"setup,omitempty" yaml:"setup,omitempty"`
	Maintenance []LifecycleStep   `json:"maintenance,omitempty" yaml:"maintenance,omitempty"`
}

// JSONSchemaExtend adds enum constraints to UserSpec properties.
func (UserSpec) JSONSchemaExtend(schema *jsonschema.Schema) {
	if prop, ok := schema.Properties.Get("toolManager"); ok {
		prop.Enum = []any{
			ToolManagerAuto,
			ToolManagerMise,
			ToolManagerProto,
		}
	}
}

// DotfilesSpec configures cloning and installing a user dotfiles repository.
type DotfilesSpec struct {
	Repository     string `json:"repository" yaml:"repository" jsonschema:"minLength=1"`
	Ref            string `json:"ref,omitempty" yaml:"ref,omitempty"`
	TargetPath     string `json:"targetPath,omitempty" yaml:"targetPath,omitempty"`
	InstallCommand string `json:"installCommand,omitempty" yaml:"installCommand,omitempty"`
	SecretRef      string `json:"secretRef,omitempty" yaml:"secretRef,omitempty"`
}

// InlineFile describes a non-sensitive configuration file materialized under ~/* or /workspace/*.
type InlineFile struct {
	Path      string `json:"path" yaml:"path" jsonschema:"minLength=3"`
	Content   string `json:"content" yaml:"content"`
	Mode      string `json:"mode,omitempty" yaml:"mode,omitempty" jsonschema:"pattern=^[0-7]{3,4}$"`
	Overwrite bool   `json:"overwrite,omitempty" yaml:"overwrite,omitempty"`
}

// EnvValueType distinguishes literal environment values from secret references.
type EnvValueType string

const (
	// EnvValueTypeLiteral stores an inline non-sensitive string value.
	EnvValueTypeLiteral EnvValueType = "literal"
	// EnvValueTypeSecret stores a secret reference identifier (never plaintext secret bytes).
	EnvValueTypeSecret EnvValueType = "secret"
)

// EnvValue unifies literal env vars and secret references with UI metadata.
// Label is UI-only and excluded from buildKey and contentHash.
type EnvValue struct {
	Type  EnvValueType `json:"type" yaml:"type" jsonschema:"enum=literal,enum=secret"`
	Label string       `json:"label,omitempty" yaml:"label,omitempty"`
	Value string       `json:"value" yaml:"value" jsonschema:"minLength=1"`
}

// LifecycleStep describes an initialization or maintenance shell step.
type LifecycleStep struct {
	Name    string              `json:"name,omitempty" yaml:"name,omitempty"`
	Workdir string              `json:"workdir,omitempty" yaml:"workdir,omitempty"`
	Timeout string              `json:"timeout,omitempty" yaml:"timeout,omitempty"`
	Env     map[string]EnvValue `json:"env,omitempty" yaml:"env,omitempty"`
	Run     string              `json:"run" yaml:"run"`
}

// RuntimeSpec describes runtime process environment, PATH prepends, and interactive shell hooks.
type RuntimeSpec struct {
	Workdir     string              `json:"workdir,omitempty" yaml:"workdir,omitempty"`
	Env         map[string]EnvValue `json:"env,omitempty" yaml:"env,omitempty"`
	PathPrepend []string            `json:"pathPrepend,omitempty" yaml:"pathPrepend,omitempty"`
	ShellHook   string              `json:"shellHook,omitempty" yaml:"shellHook,omitempty"`
}

// LockMode controls whether floating tags/locks may resolve to newer digests or must stay frozen.
type LockMode string

const (
	// LockModeFloating allows floating refs to resolve to their current digests.
	LockModeFloating LockMode = "floating"
	// LockModeFrozen requires pinned digests and lockfiles for reproducible execution.
	LockModeFrozen LockMode = "frozen"
)

// ResolvedEnv is the immutable, digest-pinned output produced by compiling an EnvSpec.
type ResolvedEnv struct {
	BuildKey    string            `json:"buildKey" yaml:"buildKey"`
	ContentHash string            `json:"contentHash" yaml:"contentHash"`
	Image       string            `json:"image" yaml:"image"`
	Overlays    []ResolvedOverlay `json:"overlays,omitempty" yaml:"overlays,omitempty"`
	Runtime     RuntimeSpec       `json:"runtime,omitempty" yaml:"runtime,omitempty"`
}

// ResolvedOverlay is a resolved, mountable read-only overlay artifact.
type ResolvedOverlay struct {
	Name       string          `json:"name" yaml:"name"`
	Image      string          `json:"image" yaml:"image"`
	MountPath  string          `json:"mountPath" yaml:"mountPath"`
	SubPath    string          `json:"subPath,omitempty" yaml:"subPath,omitempty"`
	Default    bool            `json:"default,omitempty" yaml:"default,omitempty"`
	Activation *ActivationSpec `json:"activation,omitempty" yaml:"activation,omitempty"`
}

// ActivationSpec describes how a mounted overlay activates into the runtime process environment.
type ActivationSpec struct {
	PathPrepend   []string          `json:"pathPrepend,omitempty" yaml:"pathPrepend,omitempty"`
	Env           map[string]string `json:"env,omitempty" yaml:"env,omitempty"`
	JupyterPath   string            `json:"jupyterPath,omitempty" yaml:"jupyterPath,omitempty"`
	ShellHookPath string            `json:"shellHookPath,omitempty" yaml:"shellHookPath,omitempty"`
}

// ParseJSON decodes a JSON EnvSpec strictly (rejecting unknown fields and system.dockerfile) and validates it.
func ParseJSON(data []byte) (*EnvSpec, error) {
	var spec EnvSpec
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&spec); err != nil {
		return nil, fmt.Errorf("parse envspec json: %w", err)
	}
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	return &spec, nil
}

// ParseYAML decodes a YAML EnvSpec strictly (rejecting unknown fields and system.dockerfile) and validates it.
func ParseYAML(data []byte) (*EnvSpec, error) {
	var spec EnvSpec
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&spec); err != nil {
		return nil, fmt.Errorf("parse envspec yaml: %w", err)
	}
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	return &spec, nil
}
