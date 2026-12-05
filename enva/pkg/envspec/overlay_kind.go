package envspec

import (
	"github.com/invopop/jsonschema"
)

// OverlayKind is how an overlay is produced: mounted from an image or built
// from its inline files.
type OverlayKind string

const (
	// OverlayKindOCI mounts an OCI image artifact directly.
	OverlayKindOCI OverlayKind = "oci"
	// OverlayKindPixi builds/mounts a Pixi environment overlay.
	OverlayKindPixi OverlayKind = "pixi"
	// OverlayKindProto builds/mounts a proto toolchain overlay.
	OverlayKindProto OverlayKind = "proto"
	// OverlayKindMise builds/mounts the tools of a mise.toml or
	// .tool-versions, installed with mise.
	OverlayKindMise OverlayKind = "mise"
	// OverlayKindNix builds/mounts a Nix closure overlay.
	OverlayKindNix OverlayKind = "nix"
	// OverlayKindWeights mounts model weights as a read-only overlay.
	OverlayKindWeights OverlayKind = "weights"
)

var overlayKindValues = []OverlayKind{
	OverlayKindOCI,
	OverlayKindPixi,
	OverlayKindProto,
	OverlayKindMise,
	OverlayKindNix,
	OverlayKindWeights,
}

// String returns the overlay kind name.
func (k OverlayKind) String() string {
	return string(k)
}

// Valid reports whether k is an overlay kind EnvSpec v1 accepts.
func (k OverlayKind) Valid() bool {
	return enumValid(overlayKindValues, k)
}

// Built reports whether overlays of kind k are built from their inline
// files, rather than mounted from the image their ref names.
func (k OverlayKind) Built() bool {
	switch k {
	case OverlayKindPixi, OverlayKindProto, OverlayKindMise, OverlayKindNix:
		return true
	default:
		return false
	}
}

// JSONSchema returns the JSON Schema of OverlayKind.
func (OverlayKind) JSONSchema() *jsonschema.Schema {
	return enumSchema(overlayKindValues)
}
