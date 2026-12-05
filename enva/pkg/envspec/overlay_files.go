package envspec

// Overlay input files of EnvSpec v1. A built overlay is built from the files
// its OverlayRef.Files holds, keyed by these names. They are part of the
// EnvSpec v1 contract: the toolchain detectors that write OverlayRef.Files
// and the builder that reads them follow these names.
const (
	// PixiManifestFile is the manifest a pixi overlay is built from. Every
	// pixi overlay carries it.
	PixiManifestFile = "pixi.toml"
	// PixiLockFile is the lockfile a pixi overlay installs from when it is
	// present and LockPath names no other file.
	PixiLockFile = "pixi.lock"
	// ProtoToolsFile is the tool list a proto overlay is built from. Every
	// proto overlay carries it.
	ProtoToolsFile = ".prototools"
	// MiseConfigFile is a mise overlay's mise config. A mise overlay
	// carries it, ToolVersionsFile, or both.
	MiseConfigFile = "mise.toml"
	// ToolVersionsFile is the asdf tool list a mise overlay reads too.
	ToolVersionsFile = ".tool-versions"
)

// RequiredFiles returns the input files an overlay of kind k must carry in
// OverlayRef.Files. Kinds mounted from their ref take no files and return
// nil.
//
// TODO: nix overlays have no defined inputs yet and return nil; define them
// when the builder learns to build nix overlays.
func (k OverlayKind) RequiredFiles() []string {
	switch k {
	case OverlayKindPixi:
		return []string{
			PixiManifestFile,
		}
	case OverlayKindProto:
		return []string{
			ProtoToolsFile,
		}
	default:
		return nil
	}
}

// OptionalFiles returns the input files an overlay of kind k reads when
// OverlayRef.Files carries them. A mise overlay carries at least one of
// its optional files.
func (k OverlayKind) OptionalFiles() []string {
	switch k {
	case OverlayKindPixi:
		return []string{
			PixiLockFile,
		}
	case OverlayKindMise:
		return []string{
			MiseConfigFile,
			ToolVersionsFile,
		}
	default:
		return nil
	}
}
