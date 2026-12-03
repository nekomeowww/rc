package envspec

// OverlayRef declares a read-only capability overlay mounted into the Workspace.
//
// oci and weights overlays mount the image named by Ref. pixi and proto
// overlays are built from Files: pixi from pixi.toml (and the lockfile named
// by LockPath, pixi.lock by default, when present), proto from .prototools.
type OverlayRef struct {
	Name      string      `json:"name" yaml:"name" jsonschema:"minLength=1,maxLength=63,pattern=^[a-z0-9][a-z0-9._-]*$"`
	Kind      OverlayKind `json:"kind" yaml:"kind"`
	Ref       string      `json:"ref,omitempty" yaml:"ref,omitempty"`
	LockPath  string      `json:"lockPath,omitempty" yaml:"lockPath,omitempty"`
	EnvName   string      `json:"envName,omitempty" yaml:"envName,omitempty"`
	MountPath string      `json:"mountPath,omitempty" yaml:"mountPath,omitempty"`
	Default   bool        `json:"default,omitempty" yaml:"default,omitempty"`
	// Files holds the inputs of a built overlay by relative path, such as
	// pixi.toml and pixi.lock. They are written into the overlay before it is
	// built and stay in it.
	Files map[string]string `json:"files,omitempty" yaml:"files,omitempty"`
}
