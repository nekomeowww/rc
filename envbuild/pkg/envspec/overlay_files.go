package envspec

// TODO: these file names belong to the pixi and proto toolchains, not to the
// EnvSpec schema. Move them into per-toolchain packages when overlay kinds are
// split into their own packages.
const (
	// PixiManifestFile is the manifest a pixi overlay is built from.
	PixiManifestFile = "pixi.toml"
	// PixiLockFile is the default lockfile of a pixi overlay.
	PixiLockFile = "pixi.lock"
	// ProtoToolsFile is the tool list a proto overlay is built from.
	ProtoToolsFile = ".prototools"
)
