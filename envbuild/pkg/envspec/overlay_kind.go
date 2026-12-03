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
	// OverlayKindNix builds/mounts a Nix closure overlay.
	OverlayKindNix OverlayKind = "nix"
	// OverlayKindWeights mounts model weights as a read-only overlay.
	OverlayKindWeights OverlayKind = "weights"
)

var overlayKindValues = []OverlayKind{
	OverlayKindOCI,
	OverlayKindPixi,
	OverlayKindProto,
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

// JSONSchema returns the JSON Schema of OverlayKind.
func (OverlayKind) JSONSchema() *jsonschema.Schema {
	return enumSchema(overlayKindValues)
}
