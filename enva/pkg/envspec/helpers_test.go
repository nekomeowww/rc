package envspec

const (
	testPixiLock     = "pixi.lock"
	testNodeTool     = "node"
	testPixiManifest = "[workspace]\n"
	testPixiLockBody = "version: 6\n"
	testPixiName     = "pixi"
	testGoFeatureRef = "registry.example.com/features/go:1"
)

// testPixiManifestFile is pixi.ManifestFile, spelled out until the
// toolchain packages land in this stack.
const testPixiManifestFile = "pixi.toml"
