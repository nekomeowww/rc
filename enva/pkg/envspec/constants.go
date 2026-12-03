package envspec

const (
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

	// DefaultWorkdir is the default runtime working directory.
	DefaultWorkdir = "/workspace"
	// DefaultInlineFileMode is the default octal file permission for inline files.
	DefaultInlineFileMode = "0644"
	// DefaultBasePreset is the default base image catalog preset used by auto-detection.
	DefaultBasePreset = "default"

	// RuntimeUser is the non-root user a Workspace runs as, and the user of
	// the images built from an EnvSpec.
	RuntimeUser = "agent"
	// RuntimeUserHome is the home directory of RuntimeUser.
	RuntimeUserHome = "/home/agent"
	// RuntimeUID is the numeric UID of RuntimeUser.
	RuntimeUID = 1000
	// RuntimeGID is the numeric GID of RuntimeUser.
	RuntimeGID = 1000
)
